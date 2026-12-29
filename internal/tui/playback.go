package tui

import (
	"context"
	"errors"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tipii/plextui/internal/config"
	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/player"
)

const (
	reportEvery    = 10 * time.Second
	requestTimeout = 15 * time.Second
	// playedFraction is how far in something counts as watched, for Plex
	// and here.
	playedFraction = 0.9
)

type resumeMode int

const (
	resumeAsk  resumeMode = iota // ask when there's a resume point
	resumeAuto                   // just resume
)

// nowPlaying is what mpv was last asked to play.
type nowPlaying struct {
	id      int
	item    media.Item
	trailer bool
	before  int // the item's view count when it started

	started bool // the server has been told
	paused  bool
	sentAt  time.Time
}

func (n *nowPlaying) label() string {
	switch {
	case n.trailer:
		return "Trailer: " + n.item.Title
	case n.item.Kind == media.Episode:
		return fmt.Sprintf("%s · %s · %s", n.item.ShowTitle, episodeCode(n.item), n.item.Title)
	}
	return n.item.Title
}

type (
	detailMsg struct {
		conn, id int
		detail   *media.Detail
		trailer  bool
		mode     resumeMode
		key      string
		err      error
	}
	playErrMsg struct {
		id  int
		err error
	}
	// freshMsg is an item's watch state as the server has it now.
	freshMsg struct {
		conn  int
		key   string
		watch media.Watch
		err   error
	}
)

// play starts an item. The server is always asked first, so the resume
// point and the file are current whatever the snapshot says.
func (m *Model) play(key string, mode resumeMode) tea.Cmd {
	if m.backend == nil {
		return nil
	}
	if err := player.Available(); err != nil {
		m.fail(err)
		return nil
	}
	m.playID++
	b, conn, id, original := m.backend, m.conn, m.playID, m.cfg.AudioLang == audioOriginal
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		d, err := b.Detail(ctx, key)
		if err == nil && d.Kind == media.Episode && len(d.Countries) == 0 && original {
			// Only the show says where it's from. Not worth failing over.
			if show, err := b.Detail(ctx, d.ShowKey); err == nil {
				d.Countries = show.Countries
			}
		}
		return detailMsg{conn: conn, id: id, detail: d, mode: mode, key: key, err: err}
	}
}

func (m *Model) playTrailer(key string) tea.Cmd {
	_, it, ok := m.find(key)
	if !ok || m.backend == nil {
		return nil
	}
	if it.Kind == media.Episode {
		key = it.ShowKey
	}
	m.playID++
	b, conn, id := m.backend, m.conn, m.playID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		msg := detailMsg{conn: conn, id: id, trailer: true, key: key}
		d, err := b.Detail(ctx, key)
		if err == nil && d.Trailer == "" {
			err = errors.New("no trailer for " + d.Title)
		}
		if err == nil {
			msg.detail, err = b.Detail(ctx, d.Trailer)
		}
		msg.err = err
		return msg
	}
}

func (m *Model) playNextUp() tea.Cmd {
	show := ""
	if key, _, ok := m.current(); ok {
		if _, it, found := m.find(key); found && it.Kind == media.Show {
			show = key
		} else if found && it.Kind == media.Episode {
			show = it.ShowKey
		}
	}
	if show == "" && m.screen == screenLibrary {
		show = m.frame().show
	}
	l, it, ok := m.find(show)
	if !ok {
		return nil
	}
	next, ok := l.NextUp(show)
	if !ok {
		m.say("every episode of %s is watched", it.Title)
		return nil
	}
	return m.play(next.Key, resumeAuto)
}

func (m *Model) applyDetail(msg detailMsg) tea.Cmd {
	if msg.conn != m.conn || msg.id != m.playID {
		return nil // something else was asked for since
	}
	if msg.err != nil {
		m.fail(msg.err)
		var cmds []tea.Cmd
		if m.np == nil { // don't leave an empty window up after an episode
			cmds = append(cmds, m.closePlayer())
		}
		if errors.Is(msg.err, media.ErrNotFound) {
			cmds = append(cmds, m.check())
			for _, s := range m.sections {
				m.enqueueSync(s, false)
			}
			cmds = append(cmds, m.nextSync())
		}
		return tea.Batch(cmds...)
	}
	d := msg.detail
	if !msg.trailer {
		m.applyWatch(d.Key, d.Watch)
	}
	if len(d.Versions) == 0 {
		m.fail(errors.New(d.Title + " has no file to play"))
		return nil
	}
	if !msg.trailer && msg.mode == resumeAsk && d.ViewOffset > 0 {
		start := func(at time.Duration) func(*Model) tea.Cmd {
			return func(m *Model) tea.Cmd { return m.start(d, at, false) }
		}
		m.modal = &promptModal{title: d.Title, text: "You stopped partway.", options: []promptOption{
			{"Resume from " + clock(d.ViewOffset), start(d.ViewOffset)}, {"Start over", start(0)}}}
		return nil
	}
	at := d.ViewOffset
	if msg.trailer {
		at = 0
	}
	return m.start(d, at, msg.trailer)
}

// start hands a file to mpv, ending what was playing.
func (m *Model) start(d *media.Detail, at time.Duration, trailer bool) tea.Cmd {
	var cmds []tea.Cmd
	if m.np != nil {
		cmds = append(cmds, m.finish(m.player.State()))
	}
	m.playID++
	id, v := m.playID, d.Versions[0]
	m.np = &nowPlaying{id: id, item: d.Item, trailer: trailer, before: d.ViewCount}
	if v.Parts > 1 {
		m.say("%s is split in %d files; only the first will play", d.Title, v.Parts)
	}
	f := player.File{Stream: m.backend.Stream(v.PartKey), Title: m.np.label(), Start: at}
	if !trailer {
		m.chooseTracks(&f, d)
		f.Skips = m.skips(d)
	}
	p := m.player
	cmds = append(cmds, func() tea.Msg {
		if err := p.Play(id, f); err != nil {
			return playErrMsg{id, err}
		}
		return nil
	})
	return tea.Batch(cmds...)
}

// skips are the intro and credits to offer to skip, or to skip.
func (m *Model) skips(d *media.Detail) []player.Skip {
	if m.cfg.SkipIntros == "off" {
		return nil
	}
	_, more := m.neighbour(d.Item, 1)
	more = more && config.On(m.cfg.Autoplay)
	var out []player.Skip
	for _, k := range d.Markers {
		s := player.Skip{Name: "the intro", From: k.Start, To: k.End, Auto: m.cfg.SkipIntros == "auto"}
		if k.Credits {
			s.Name = "the credits"
		}
		if k.Final {
			// Skipping these ends the file, and starts the next one. When
			// there's none, mpv would close on the last shot: ask.
			s.To, s.Auto = max(k.End, d.Duration), s.Auto && more
		}
		out = append(out, s)
	}
	return out
}

func (m *Model) applyPlayErr(msg playErrMsg) tea.Cmd {
	if m.np != nil && m.np.id == msg.id {
		m.np = nil
		m.fail(msg.err)
	}
	return nil
}

// playerChanged reacts to mpv pausing, ending or being closed.
func (m *Model) playerChanged() tea.Cmd {
	st := m.player.State()
	if m.np == nil || st.ID != m.np.id {
		return nil
	}
	if st.End == player.NotEnded {
		return m.report(time.Now())
	}
	np := m.np
	if st.End == player.Finished {
		st.Position = max(st.Position, st.Duration)
	}
	cmds := []tea.Cmd{m.finish(st)}
	m.np = nil
	switch st.End {
	case player.Failed:
		m.fail(fmt.Errorf("mpv couldn't play %s: %s", np.item.Title, st.Err))
	case player.Finished:
		if next, ok := m.neighbour(np.item, 1); ok && !np.trailer && config.On(m.cfg.Autoplay) {
			return tea.Batch(append(cmds, m.play(next.Key, resumeAuto))...)
		}
	}
	return tea.Batch(append(cmds, m.closePlayer())...)
}

func (m *Model) closePlayer() tea.Cmd {
	p := m.player
	return func() tea.Msg { p.Stop(); return nil }
}

// neighbour is the episode before or after it in the show. Regular
// seasons don't run on into the specials.
func (m *Model) neighbour(it media.Item, delta int) (media.Item, bool) {
	l, _, ok := m.find(it.Key)
	if !ok || it.Kind != media.Episode {
		return media.Item{}, false
	}
	eps := l.Episodes(it.ShowKey, "")
	for i, e := range eps {
		if j := i + delta; e.Key == it.Key && j >= 0 && j < len(eps) && (eps[j].Season == 0) == (e.Season == 0) {
			return eps[j].Item, true
		}
	}
	return media.Item{}, false
}

func (m *Model) playbackKey(k string) (tea.Cmd, bool) {
	var err error
	switch k {
	case "space":
		err = m.player.TogglePause()
	case "<":
		err = m.player.Seek(-10 * time.Second)
	case ">":
		err = m.player.Seek(10 * time.Second)
	case "+", "=":
		err = m.player.AddVolume(5)
	case "-":
		err = m.player.AddVolume(-5)
	case "m":
		err = m.player.ToggleMute()
	case "S":
		if !m.player.Skip() {
			m.say("nothing to skip right now")
		}
	case "x":
		if m.np == nil {
			return nil, true
		}
		cmd := tea.Batch(m.finish(m.player.State()), m.closePlayer())
		m.np = nil
		m.playID++ // forget anything about to start
		return cmd, true
	case "n":
		return m.step(1), true
	case "p":
		return m.step(-1), true
	default:
		return nil, false
	}
	if err != nil && !errors.Is(err, player.ErrNotRunning) {
		m.fail(err)
	}
	return nil, true
}

// step plays the next or the previous episode.
func (m *Model) step(delta int) tea.Cmd {
	if m.np == nil {
		return nil
	}
	next, ok := m.neighbour(m.np.item, delta)
	if !ok {
		m.say("no other episode that way")
		m.player.Show("No other episode that way") // it may have been asked for there
		return nil
	}
	return m.play(next.Key, resumeAuto)
}

// --- telling the server ---

// reporter sends reports one at a time, in order: a late "playing" landing
// after "stopped" would leave a ghost session on the server.
type reporter struct{ jobs chan func() }

func newReporter() *reporter {
	r := &reporter{jobs: make(chan func(), 64)}
	go func() {
		for f := range r.jobs {
			f()
		}
	}()
	return r
}

func (r *reporter) do(f func() tea.Msg) tea.Cmd {
	out := make(chan tea.Msg, 1)
	r.jobs <- func() { out <- f() }
	return func() tea.Msg { return <-out }
}

func (m *Model) reporting() bool {
	return m.np != nil && !m.np.trailer && m.backend != nil && config.On(m.cfg.ReportPlayback)
}

// report tells the server about playback: when it starts, when it pauses
// or resumes, and every few seconds.
func (m *Model) report(now time.Time) tea.Cmd {
	st := m.player.State()
	if !m.reporting() || st.ID != m.np.id || st.End != player.NotEnded || st.Duration == 0 {
		return nil
	}
	np := m.np
	if np.started && st.Paused == np.paused && now.Sub(np.sentAt) < reportEvery {
		return nil
	}
	if len(m.reports.jobs) > 2 {
		return nil // the server is slow; don't pile up
	}
	np.started, np.paused, np.sentAt = true, st.Paused, now
	state := media.Playing
	if st.Paused {
		state = media.Paused
	}
	b, key := m.backend, np.item.Key
	return m.reports.do(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		_ = b.Report(ctx, key, state, st.Position, st.Duration) // the next one makes up for it
		return nil
	})
}

// finish reports the end of what's playing and reads the item back, so the
// snapshot holds what the server recorded, not what we suppose it did.
func (m *Model) finish(st player.State) tea.Cmd {
	if !m.reporting() || st.ID != m.np.id || !m.np.started {
		return nil
	}
	b, conn, np := m.backend, m.conn, *m.np
	return m.reports.do(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		msg := freshMsg{conn: conn, key: np.item.Key}
		if msg.err = b.Report(ctx, np.item.Key, media.Stopped, st.Position, st.Duration); msg.err != nil {
			return msg
		}
		time.Sleep(settle)
		d, err := b.Detail(ctx, np.item.Key)
		// Plex counts a play past 90% by itself. Only step in if it hasn't:
		// always marking it as well would count each play twice.
		if err == nil && float64(st.Position) >= playedFraction*float64(st.Duration) && d.ViewCount <= np.before {
			if err = b.SetWatched(ctx, np.item.Key, true); err == nil {
				d, err = b.Detail(ctx, np.item.Key)
			}
		}
		if msg.err = err; err == nil {
			msg.watch = d.Watch
		}
		return msg
	})
}

// settle gives Plex a moment to record a stop before it's read back.
var settle = 400 * time.Millisecond

func (m *Model) applyFresh(msg freshMsg) tea.Cmd {
	if msg.conn != m.conn {
		return nil
	}
	if msg.err != nil {
		m.fail(fmt.Errorf("your progress may not be saved: %w", msg.err))
		return nil
	}
	m.applyWatch(msg.key, msg.watch)
	return m.wantArt()
}

func (m *Model) applyWatch(key string, w media.Watch) {
	if l, it, ok := m.find(key); ok && it.Watch != w {
		l.SetWatch(key, w)
		m.refresh()
	}
}

func episodeCode(it media.Item) string { return fmt.Sprintf("S%02dE%02d", it.Season, it.Index) }

// clock is a position: 4:05, 1:02:03.
func clock(d time.Duration) string {
	s := int(max(d, 0).Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// runtime is a length: 47m, 2h05.
func runtime(d time.Duration) string {
	n := max(int(d.Round(time.Minute).Minutes()), 1)
	switch {
	case d <= 0:
		return ""
	case n < 60:
		return fmt.Sprintf("%dm", n)
	}
	return fmt.Sprintf("%dh%02d", n/60, n%60)
}
