// Package player plays video in an mpv window, driven over its JSON IPC
// socket. mpv starts with the first file and is reused for the next ones;
// if the user closes it, the next Play starts another.
package player

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/tipii/plextui/internal/media"
)

// ErrNotRunning is returned by commands sent while nothing is playing.
var ErrNotRunning = errors.New("nothing is playing")

// End is why a file stopped.
type End int

const (
	NotEnded End = iota
	Finished     // played to the end
	Closed       // the user closed mpv, or it died
	Failed       // mpv couldn't play it; see State.Err
)

// File is something to play.
type File struct {
	Stream    media.Stream
	Title     string
	Start     time.Duration
	Audio     int      // the audio track, counting from 1; 0 lets mpv choose
	SubLangs  []string // preferred subtitle languages, best first
	Subtitles []Subtitle
	Skips     []Skip
}

// Skip is a stretch that can be skipped.
type Skip struct {
	Name     string // "the intro"
	From, To time.Duration
	// Auto skips it without asking, the first time it comes up. Going
	// back into it is taken as wanting to see it.
	Auto bool
}

// Subtitle is an external subtitle file.
type Subtitle struct {
	URL, Title, Language string
	Select               bool
}

// State is a snapshot of playback. ID says which Play it belongs to; the
// position stays at its last value after the end.
type State struct {
	ID        int
	Position  time.Duration
	Duration  time.Duration
	Paused    bool
	Buffering bool
	Volume    float64
	Muted     bool
	End       End
	Err       string
	AudioLang string
	SubLang   string // "" when no subtitles are showing
	Skip      string // name of what Skip would skip just now, "" for nothing
}

// Player owns the mpv process.
type Player struct {
	extraArgs []string
	changes   chan struct{}
	steps     chan int

	playMu sync.Mutex // serializes Play and Close

	mu      sync.Mutex
	proc    *process
	closed  bool
	state   State
	loadReq int        // request id of the current file's loadfile
	entry   int64      // mpv's id for the current file, once it has answered
	loaded  bool       // the current file has started
	subs    []Subtitle // to add once the current file is open
	skips   []Skip     // the current file's
	skip    int        // which of them the position is in, -1 for none
}

// process is one mpv run.
type process struct {
	cmd    *exec.Cmd
	conn   net.Conn
	dir    string
	exited chan struct{}
	reqID  int
}

// New returns a Player that passes extraArgs to mpv. Nothing starts yet.
func New(extraArgs ...string) *Player {
	return &Player{extraArgs: extraArgs, changes: make(chan struct{}, 1), steps: make(chan int, 1), skip: -1, state: State{Volume: 100}}
}

// SetArgs changes the extra mpv options, from the next time it starts.
func (p *Player) SetArgs(args ...string) {
	p.playMu.Lock()
	defer p.playMu.Unlock()
	p.extraArgs = args
}

// Available reports why video can't be played, or nil.
func Available() error {
	if _, err := exec.LookPath("mpv"); err != nil {
		return errors.New("mpv isn't installed")
	}
	return nil
}

// Play replaces what's playing with f. id tags the State that follows.
func (p *Player) Play(id int, f File) error {
	p.playMu.Lock()
	defer p.playMu.Unlock()
	p.mu.Lock()
	if p.closed || id < p.state.ID { // a later Play got here first
		p.mu.Unlock()
		return nil
	}
	proc := p.proc
	p.mu.Unlock()
	if proc == nil {
		var err error
		if proc, err = p.start(); err != nil {
			return err
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.offer("")
	p.skips, p.skip = slices.Clone(f.Skips), -1
	p.state = State{ID: id, Position: f.Start, Volume: p.state.Volume, Muted: p.state.Muted}
	p.entry, p.loaded, p.loadReq = 0, false, -1
	p.subs = f.Subtitles
	aid := any("auto")
	if f.Audio > 0 {
		aid = f.Audio
	}
	start := "none"
	if f.Start > 0 {
		start = fmt.Sprintf("%.3f", f.Start.Seconds())
	}
	// Set as properties rather than loadfile options, whose syntax changed
	// between mpv versions. The token is only ever in the headers.
	cmds := [][]any{
		{"set_property", "http-header-fields", f.Stream.Headers},
		{"set_property", "aid", aid},
		{"set_property", "sid", "auto"},
		{"set_property", "start", start},
		{"set_property", "force-media-title", f.Title},
		{"set_property", "force-window", "yes"}, // stays open between episodes
		{"set_property", "pause", false},
	}
	if len(f.SubLangs) > 0 { // otherwise the user's mpv config decides
		cmds = append(cmds, []any{"set_property", "slang", f.SubLangs},
			// Nobody needs a film subtitled in the language it's spoken in,
			// bar the lines that aren't.
			[]any{"set_property", "subs-with-matching-audio", "forced"})
	}
	for _, c := range append(cmds, []any{"loadfile", f.Stream.URL, "replace"}) {
		if err := p.write(c...); err != nil {
			return err
		}
	}
	p.loadReq = p.proc.reqID
	return nil
}

func (p *Player) start() (*process, error) {
	if err := Available(); err != nil {
		return nil, err
	}
	// A fresh private directory: at a guessable path in /tmp another local
	// user could be waiting to receive the server token.
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = os.TempDir()
	}
	dir, err := os.MkdirTemp(base, "plextui-mpv-")
	if err != nil {
		return nil, err
	}
	sock := filepath.Join(dir, "mpv.sock")
	// The user's own mpv config applies, apart from what would fight the
	// server's resume points or hide the end of a file.
	args := append([]string{"--idle=yes", "--no-terminal", "--keep-open=no", "--ytdl=no",
		"--no-resume-playback", "--save-position-on-quit=no"}, p.extraArgs...)
	args = append(args, "--input-ipc-server="+sock)
	proc := &process{cmd: exec.Command("mpv", args...), dir: dir, exited: make(chan struct{})}
	if err := proc.cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("starting mpv: %w", err)
	}
	go func() { _ = proc.cmd.Wait(); close(proc.exited) }()
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if proc.conn, err = net.Dial("unix", sock); err == nil {
			break
		}
		select {
		case <-proc.exited:
			_ = os.RemoveAll(dir)
			return nil, errors.New("mpv exited as it started (check mpv_args and your mpv config)")
		default:
		}
		if time.Now().After(deadline) {
			_ = proc.cmd.Process.Kill()
			_ = os.RemoveAll(dir)
			return nil, errors.New("mpv started but didn't answer")
		}
	}
	p.mu.Lock()
	p.proc = proc
	// As with keys bound by an mpv script, the user's input.conf wins, and
	// mpv's defaults don't.
	for name, keys := range map[string]string{stepKeys: stepBindings, skipKeys: skipBindings} {
		_ = p.write("define-section", name, keys, "default")
	}
	_ = p.write("enable-section", stepKeys, "allow-hide-cursor+allow-vo-dragging")
	for i, prop := range []string{"time-pos", "duration", "pause", "paused-for-cache", "volume", "mute",
		"current-tracks/audio/lang", "current-tracks/sub/lang"} {
		_ = p.write("observe_property", i+1, prop)
	}
	p.mu.Unlock()
	go p.read(proc)
	return proc, nil
}

// write sends a command. Caller holds mu.
func (p *Player) write(args ...any) error {
	if p.proc == nil {
		return ErrNotRunning
	}
	p.proc.reqID++
	b, err := json.Marshal(map[string]any{"command": args, "request_id": p.proc.reqID})
	if err != nil {
		return err
	}
	_ = p.proc.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err = p.proc.conn.Write(append(b, '\n'))
	return err
}

func (p *Player) command(args ...any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.write(args...)
}

func (p *Player) TogglePause() error         { return p.command("cycle", "pause") }
func (p *Player) Seek(d time.Duration) error { return p.command("seek", d.Seconds(), "relative") }
func (p *Player) ToggleMute() error          { return p.command("cycle", "mute") }
func (p *Player) AddVolume(d float64) error {
	return p.command("set_property", "volume", min(max(p.State().Volume+d, 0), 100))
}

// Skip goes to the end of what State.Skip names. It returns false if
// there's nothing to skip.
func (p *Player) Skip() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state.Skip == "" {
		return false
	}
	p.skipNow()
	return true
}

// skipNow skips what's on offer. Caller holds mu.
func (p *Player) skipNow() {
	p.offer("")
	_ = p.write("seek", p.skips[p.skip].To.Seconds(), "absolute+exact")
}

// Show puts a message up in mpv's window for a moment.
func (p *Player) Show(text string) { _ = p.command("show-text", text, showFor.Milliseconds()) }

// Stop closes mpv. The State keeps its position and reports no End: the
// caller asked for it.
func (p *Player) Stop() {
	p.playMu.Lock()
	defer p.playMu.Unlock()
	p.stop()
}

func (p *Player) stop() {
	p.mu.Lock()
	proc := p.proc
	if proc != nil {
		_ = p.write("quit")
		p.proc = nil
	}
	p.mu.Unlock()
	if proc == nil {
		return
	}
	select {
	case <-proc.exited:
	case <-time.After(2 * time.Second):
		_ = proc.cmd.Process.Kill()
	}
	_ = proc.conn.Close()
	_ = os.RemoveAll(proc.dir)
}

// Close stops mpv for good.
func (p *Player) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.Stop()
}

func (p *Player) State() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

// Changes fires, coalesced, when anything but the position changes.
func (p *Player) Changes() <-chan struct{} { return p.changes }

// Steps gives 1 when the next episode is asked for in mpv's window, and -1
// for the previous one.
func (p *Player) Steps() <-chan int { return p.steps }

func (p *Player) step(delta int) {
	select {
	case p.steps <- delta:
	default: // one is waiting already
	}
}

func (p *Player) notify() {
	select {
	case p.changes <- struct{}{}:
	default:
	}
}

type message struct {
	Event     string          `json:"event"`
	Name      string          `json:"name"`
	Data      json.RawMessage `json:"data"`
	Reason    string          `json:"reason"`
	FileError string          `json:"file_error"`
	RequestID int             `json:"request_id"`
	EntryID   int64           `json:"playlist_entry_id"`
	Args      []string        `json:"args"`
}

// The keys that work in mpv's window besides its own: the ones mpv has for
// moving in a playlist, and the ones plextui does. They come back to us as
// client messages. S only counts while there's something to skip; it's
// mpv's for a screenshot.
const (
	stepKeys     = "plextui"
	stepBindings = "n script-message plextui next\n> script-message plextui next\nNEXT script-message plextui next\n" +
		"p script-message plextui previous\n< script-message plextui previous\nPREV script-message plextui previous"
	skipKeys     = "plextui-skip"
	skipBindings = "S script-message plextui skip"

	showFor  = 3 * time.Second
	offerFor = 8 * time.Second
	// tooLate is how near its end a stretch isn't worth skipping any more.
	// A seek to the end may also land just short of it.
	tooLate = time.Second
)

// offer says in mpv's window that S skips name, or takes that back if name
// is empty. Caller holds mu.
func (p *Player) offer(name string) {
	if p.state.Skip == name {
		return
	}
	p.state.Skip = name
	if name == "" {
		_ = p.write("disable-section", skipKeys)
		_ = p.write("show-text", "", 1)
	} else {
		_ = p.write("enable-section", skipKeys, "allow-hide-cursor+allow-vo-dragging")
		_ = p.write("show-text", "S: skip "+name, offerFor.Milliseconds())
	}
	p.notify()
}

// moved sees whether the position has come to something to skip, or left
// it. Caller holds mu.
func (p *Player) moved() {
	in := slices.IndexFunc(p.skips, func(s Skip) bool { return p.state.Position >= s.From && p.state.Position < s.To-tooLate })
	if in == p.skip {
		return
	}
	p.skip = in
	p.offer("")
	if in < 0 {
		return
	}
	s := &p.skips[in]
	if !s.Auto {
		p.offer(s.Name)
		return
	}
	s.Auto = false
	_ = p.write("seek", s.To.Seconds(), "absolute+exact")
	_ = p.write("show-text", "Skipped "+s.Name, showFor.Milliseconds())
}

func (p *Player) read(proc *process) {
	sc := bufio.NewScanner(proc.conn)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var m message
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			p.handle(proc, m)
		}
	}
	// mpv is gone. If we didn't ask for that, the user closed it.
	p.mu.Lock()
	mine := p.proc == proc
	if mine {
		p.proc = nil
		if p.state.End == NotEnded {
			p.state.End = Closed
		}
	}
	p.mu.Unlock()
	if mine {
		_ = proc.conn.Close()
		select {
		case <-proc.exited:
		case <-time.After(2 * time.Second):
			_ = proc.cmd.Process.Kill()
		}
		_ = os.RemoveAll(proc.dir)
		p.notify()
	}
}

func (p *Player) handle(proc *process, m message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.proc != proc {
		return
	}
	s := &p.state
	switch m.Event {
	case "client-message":
		if len(m.Args) != 2 || m.Args[0] != "plextui" {
			return
		}
		switch m.Args[1] {
		case "skip":
			if s.Skip != "" {
				p.skipNow()
			}
		case "next":
			p.step(1)
		case "previous":
			p.step(-1)
		}
	case "":
		if m.RequestID != 0 && m.RequestID == p.loadReq {
			var r struct {
				ID int64 `json:"playlist_entry_id"`
			}
			_ = json.Unmarshal(m.Data, &r)
			p.entry = r.ID
		}
	case "start-file":
		// Until the current file starts, what mpv says is about the
		// previous one, and would be taken for this one's position.
		p.loaded = p.entry != 0 && m.EntryID == p.entry
	case "file-loaded":
		if !p.loaded {
			return
		}
		for _, s := range p.subs {
			how := "auto"
			if s.Select {
				how = "select"
			}
			_ = p.write("sub-add", s.URL, how, s.Title, s.Language)
		}
		p.subs = nil
	case "end-file":
		if !p.loaded || m.EntryID != p.entry {
			return
		}
		switch m.Reason {
		case "eof":
			s.End = Finished
		case "error":
			s.End, s.Err = Failed, m.FileError
		case "stop": // the window was closed with mpv's stop, still idling
			s.End = Closed
		default: // quit: the connection is about to drop
			return
		}
		p.loaded = false
		p.offer("")
		p.notify()
	case "property-change":
		switch m.Name {
		case "volume":
			set(m.Data, &s.Volume)
		case "mute":
			set(m.Data, &s.Muted)
		case "pause":
			set(m.Data, &s.Paused)
		case "current-tracks/audio/lang":
			s.AudioLang = ""
			set(m.Data, &s.AudioLang)
		case "current-tracks/sub/lang":
			s.SubLang = ""
			set(m.Data, &s.SubLang)
		case "time-pos", "duration", "paused-for-cache":
			if !p.loaded {
				return
			}
			// Unavailable values are null, which leaves the last one.
			switch m.Name {
			case "time-pos":
				seconds(m.Data, &s.Position)
				p.moved()
				return
			case "duration":
				seconds(m.Data, &s.Duration)
			default:
				set(m.Data, &s.Buffering)
			}
		}
		p.notify()
	}
}

func set[T any](data json.RawMessage, to *T) {
	var v *T
	if json.Unmarshal(data, &v) == nil && v != nil {
		*to = *v
	}
}

func seconds(data json.RawMessage, to *time.Duration) {
	var v *float64
	if json.Unmarshal(data, &v) == nil && v != nil {
		*to = time.Duration(*v * float64(time.Second))
	}
}
