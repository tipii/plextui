// Package tui is the terminal interface.
//
//   - tui.go       the model, connecting and syncing
//   - keys.go      input
//   - nav.go       the browser's levels and rows
//   - view.go      layout, lists, grids and the details pane
//   - home.go      the home screen
//   - playback.go  playing and reporting to the server
//   - modals.go    filters, sorting, search, info, help and prompts
//   - settings.go  the settings screen
//   - signin.go    signing in to Plex through the browser
//   - art.go       posters
//
// Everything shown comes from the library snapshots, which only Update
// touches; goroutines get clones and answer with messages.
package tui

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/NimbleMarkets/ntcharts/v2/picture"

	"github.com/tipii/plextui/internal/config"
	"github.com/tipii/plextui/internal/imgcache"
	"github.com/tipii/plextui/internal/library"
	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/player"
	"github.com/tipii/plextui/internal/plex"
)

type screen int

const (
	screenHome screen = iota
	screenLibrary
	screenSettings
)

const (
	checkEvery   = time.Minute     // how often the server's libraries are looked at
	saveEvery    = 5 * time.Second // how soon local changes reach the disk
	checkTimeout = 15 * time.Second
	toastFor     = 6 * time.Second
)

type Model struct {
	cfg     config.Config
	connect func(config.Config) media.Backend
	auth    *plex.Auth
	backend media.Backend // nil until configured
	player  *player.Player
	reports *reporter

	// conn numbers the connection; answers from an earlier one are dropped.
	conn   int
	ctx    context.Context
	cancel context.CancelFunc

	serverName string
	route      media.Route // where the server was last found
	dir        string      // where this account's snapshots are
	sections   []media.Section
	libs       []*library.Library
	savedRev   map[string]int
	saving     bool

	checking  bool
	checkedAt time.Time
	checked   bool // the server has answered at least once
	connErr   error
	syncQueue []queued
	syncing   *syncJob
	syncErr   error

	width, height int
	screen        screen
	back          screen // where settings returns to
	frames        []frame
	rows          []row
	base          []library.Entry // the current level unfiltered
	typing        bool
	input         textinput.Model
	home          home
	settings      settings
	modal         modal
	art           *artStore

	np     *nowPlaying
	playID int

	toast    string
	toastErr bool
	toastAt  time.Time
}

type queued struct {
	sec  media.Section
	full bool // genres too, even if nothing seems to have changed
}

type syncJob struct {
	queued
	done, total atomic.Int64
}

type (
	tickMsg     time.Time
	playerMsg   struct{}
	stepMsg     int // asked for in mpv's window
	sectionsMsg struct {
		conn     int
		name     string
		route    media.Route
		sections []media.Section
		err      error
	}
	syncedMsg struct {
		conn int
		uuid string
		lib  *library.Library
		err  error
	}
	savedMsg struct {
		conn int
		revs map[string]int
		err  error
	}
)

// New builds the interface. connect makes a backend from a valid config.
func New(cfg config.Config, p *player.Player, connect func(config.Config) media.Backend) *Model {
	m := &Model{cfg: cfg, connect: connect, auth: plex.NewAuth(""), player: p, reports: newReporter(),
		savedRev: map[string]int{}, frames: []frame{{level: levelLibraries, title: "Libraries"}}, input: textinput.New()}
	m.input.Prompt = ""
	m.art = newArtStore()
	m.home.seed = uint64(time.Now().UnixNano())
	if cfg.Home == "library" {
		m.screen = screenLibrary
	}
	if !cfg.IsValid() {
		m.screen = screenSettings
	}
	m.open()
	return m
}

// Connect is the usual connect function.
func Connect(cfg config.Config) media.Backend {
	if !cfg.Roams() {
		return plex.New(cfg.ServerURL, cfg.PlexToken)
	}
	s := plex.Server{ID: cfg.ServerID, Token: cfg.PlexToken}
	for _, u := range cfg.ServerAddresses {
		s.Routes = append(s.Routes, media.Route{URL: u})
	}
	for _, u := range cfg.ServerRelays {
		s.Routes = append(s.Routes, media.Route{URL: u, Relay: true})
	}
	return s.Client()
}

// open (re)connects with the current config, showing what's on disk.
func (m *Model) open() {
	if m.cancel != nil {
		m.cancel()
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.conn++
	m.backend, m.libs, m.sections, m.serverName = nil, nil, nil, ""
	m.route = media.Route{}
	m.connErr, m.syncErr, m.syncQueue, m.syncing = nil, nil, nil, nil
	m.checking, m.checked, m.checkedAt = false, false, time.Time{}
	m.frames = m.frames[:1]
	m.savedRev, m.saving = map[string]int{}, false
	if m.cfg.IsValid() {
		m.backend = m.connect(m.cfg)
		imgcache.SetNamespace(m.cfg.ServerKey())
		if dir, err := library.Dir(m.cfg.ServerKey(), m.cfg.PlexToken); err == nil {
			m.dir = dir
			m.libs = library.LoadAll(dir)
			for _, l := range m.libs {
				m.sections = append(m.sections, l.Section)
			}
		}
	}
	m.art.reset(m.backend, config.On(m.cfg.Images))
	m.refresh()
}

// reconnect moves to another server or account: it ends what's playing on
// this one and starts over with the current config.
func (m *Model) reconnect() tea.Cmd {
	var last tea.Cmd
	if m.np != nil {
		last = tea.Batch(m.finish(m.player.State()), m.closePlayer())
		m.np = nil
	}
	m.saving = false
	if save := m.save(); save != nil {
		save()
	}
	m.open()
	return tea.Batch(last, m.check())
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(tick(), m.waitPlayer(), m.waitStep(), m.check(), picture.QueryKittySupport())
}

func tick() tea.Cmd { return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) }) }

func (m *Model) waitPlayer() tea.Cmd {
	return func() tea.Msg { <-m.player.Changes(); return playerMsg{} }
}

func (m *Model) waitStep() tea.Cmd {
	return func() tea.Msg { return stepMsg(<-m.player.Steps()) }
}

// check asks the server for its libraries, to find which need a sync.
func (m *Model) check() tea.Cmd {
	if m.backend == nil || m.checking {
		return nil
	}
	m.checking, m.checkedAt = true, time.Now()
	b, conn, parent := m.backend, m.conn, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, checkTimeout)
		defer cancel()
		msg := sectionsMsg{conn: conn}
		if msg.err = b.Locate(ctx); msg.err != nil {
			return msg
		}
		if msg.sections, msg.err = b.Sections(ctx); msg.err == nil {
			msg.name, _ = b.ServerName(ctx)
		}
		msg.route = b.Route()
		return msg
	}
}

func (m *Model) applySections(msg sectionsMsg) tea.Cmd {
	m.checking = false
	m.connErr = msg.err
	if msg.err != nil {
		return nil // what's on disk stays up, labelled with its age
	}
	if msg.name != "" {
		m.serverName = msg.name
	}
	if msg.route.Relay && !m.route.Relay {
		m.say("connected through Plex's relay, which limits quality")
	}
	m.route = msg.route
	first := !m.checked
	m.checked = true
	m.sections = msg.sections
	var libs []*library.Library
	for _, s := range msg.sections {
		l := m.libByUUID(s.UUID)
		if l != nil {
			l.Section.Title, l.Section.Key = s.Title, s.Key
			libs = append(libs, l)
		}
		// Every launch syncs: only the server knows what was watched
		// elsewhere meanwhile.
		if first || l.Stale(s, time.Now()) {
			m.enqueueSync(s, false)
		}
	}
	for _, l := range m.libs {
		if !slices.Contains(libs, l) {
			_ = library.Purge(m.dir, l.Section.UUID) // deleted on the server
		}
	}
	m.libs = libs
	m.refresh()
	return m.nextSync()
}

func (m *Model) enqueueSync(s media.Section, full bool) {
	if m.syncing != nil && m.syncing.sec.UUID == s.UUID && !full {
		return
	}
	for i, q := range m.syncQueue {
		if q.sec.UUID == s.UUID {
			m.syncQueue[i] = queued{s, q.full || full}
			return
		}
	}
	m.syncQueue = append(m.syncQueue, queued{s, full})
}

// nextSync starts the next queued sync, unless one is running.
func (m *Model) nextSync() tea.Cmd {
	if m.syncing != nil || len(m.syncQueue) == 0 || m.backend == nil {
		return nil
	}
	job := &syncJob{queued: m.syncQueue[0]}
	m.syncQueue = m.syncQueue[1:]
	m.syncing = job
	b, conn, ctx, prev := m.backend, m.conn, m.ctx, m.libByUUID(job.sec.UUID).Clone()
	return func() tea.Msg {
		l, err := library.Sync(ctx, b, job.sec, prev, job.full, func(done, total int) {
			job.done.Store(int64(done))
			job.total.Store(int64(total))
		})
		return syncedMsg{conn, job.sec.UUID, l, err}
	}
}

func (m *Model) applySync(msg syncedMsg) tea.Cmd {
	m.syncing = nil
	m.syncErr = msg.err
	if msg.err == nil {
		old := m.libByUUID(msg.uuid)
		msg.lib.CarryOver(old)
		var libs []*library.Library
		for _, s := range m.sections {
			if s.UUID == msg.uuid {
				libs = append(libs, msg.lib)
			} else if l := m.libByUUID(s.UUID); l != nil {
				libs = append(libs, l)
			}
		}
		m.libs = libs
		m.refresh()
	}
	return tea.Batch(m.nextSync(), m.save(), m.wantArt())
}

// resync refetches everything, genres included.
func (m *Model) resync() tea.Cmd {
	if m.backend == nil {
		return nil
	}
	if !m.checked || m.connErr != nil {
		return m.check()
	}
	for _, s := range m.sections {
		m.enqueueSync(s, true)
	}
	m.say("refreshing every library from the server")
	return m.nextSync()
}

// save writes changed snapshots in the background. They count as saved
// once that has worked, so quitting meanwhile (Shutdown) saves them again.
func (m *Model) save() tea.Cmd {
	if m.saving {
		return nil
	}
	revs := map[string]int{}
	var changed []*library.Library
	for _, l := range m.libs {
		// SyncedAt is folded in: a fresh sync may carry the old revision.
		if rev := l.Rev() + int(l.SyncedAt.UnixNano()); m.savedRev[l.Section.UUID] != rev {
			revs[l.Section.UUID] = rev
			changed = append(changed, l.Clone())
		}
	}
	if len(changed) == 0 {
		return nil
	}
	m.saving = true
	dir, conn := m.dir, m.conn
	return func() tea.Msg {
		for _, l := range changed {
			if err := l.Save(dir); err != nil {
				return savedMsg{conn: conn, err: err}
			}
		}
		return savedMsg{conn: conn, revs: revs}
	}
}

func (m *Model) libByUUID(uuid string) *library.Library {
	for _, l := range m.libs {
		if l.Section.UUID == uuid {
			return l
		}
	}
	return nil
}

// find looks an item up in every library.
func (m *Model) find(key string) (*library.Library, media.Item, bool) {
	for _, l := range m.libs {
		if it, ok := l.Item(key); ok {
			return l, it, true
		}
	}
	return nil, media.Item{}, false
}

// refresh recomputes everything derived from the snapshots.
func (m *Model) refresh() {
	m.rebuild()
	m.home.rebuild(m.libs)
}

func (m *Model) say(format string, a ...any) {
	m.toast, m.toastErr, m.toastAt = fmt.Sprintf(format, a...), false, time.Now()
}

func (m *Model) fail(err error) {
	m.toast, m.toastErr, m.toastAt = err.Error(), true, time.Now()
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.update(msg)
	return m, tea.Batch(cmd, m.art.capability())
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	if picture.IsPictureMsg(msg) { // whatever is being typed in
		return m.art.forward(msg)
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.scroll()
		// Another font size changes the cells too.
		return tea.Batch(m.wantArt(), picture.RequestCellSize())
	case tea.KeyPressMsg:
		return tea.Batch(m.key(msg), m.wantArt())
	case tea.PasteMsg:
		return m.paste(msg)
	case tickMsg:
		now := time.Time(msg)
		cmds := []tea.Cmd{tick(), m.report(now)}
		if now.Sub(m.checkedAt) >= checkEvery {
			cmds = append(cmds, m.check())
		}
		if now.Unix()%int64(saveEvery/time.Second) == 0 {
			cmds = append(cmds, m.save())
		}
		if m.toast != "" && now.Sub(m.toastAt) > toastFor {
			m.toast = ""
		}
		return tea.Batch(cmds...)
	case sectionsMsg:
		if msg.conn != m.conn {
			return nil
		}
		return tea.Batch(m.applySections(msg), m.wantArt())
	case syncedMsg:
		if msg.conn != m.conn {
			return nil
		}
		return m.applySync(msg)
	case savedMsg:
		if msg.conn != m.conn {
			return nil
		}
		m.saving = false
		for uuid, rev := range msg.revs {
			m.savedRev[uuid] = rev
		}
		if msg.err != nil {
			m.fail(fmt.Errorf("couldn't save the library to disk: %w", msg.err))
		}
		return nil
	case playerMsg:
		return tea.Batch(m.waitPlayer(), m.playerChanged(), m.wantArt())
	case stepMsg:
		return tea.Batch(m.waitStep(), m.step(int(msg)))
	case detailMsg:
		return m.applyDetail(msg)
	case freshMsg:
		return m.applyFresh(msg)
	case markedMsg:
		return m.applyMarked(msg)
	case playErrMsg:
		return m.applyPlayErr(msg)
	case infoMsg:
		if im, ok := m.modal.(*infoModal); ok && im.of == msg.key {
			im.apply(msg)
		}
		return nil
	case pinMsg:
		return m.applyPin(msg)
	case serversMsg:
		return m.applyServers(msg)
	case reachedMsg:
		return m.applyReached(msg)
	case artMsg, chafaMsg:
		return m.art.apply(msg)
	}
	return m.forwardToInput(msg) // cursor blinks and the like
}

// Shutdown ends playback and saves, once the interface has closed. It
// waits for the server to hear where playback stopped, within reason.
func (m *Model) Shutdown() {
	var last tea.Cmd
	if m.np != nil {
		last = m.finish(m.player.State())
		m.np = nil
	}
	m.player.Close()
	if last != nil {
		done := make(chan tea.Msg, 1)
		go func() { done <- last() }()
		select {
		case msg := <-done:
			if f, ok := msg.(freshMsg); ok {
				m.applyFresh(f)
			}
		case <-time.After(6 * time.Second):
		}
	}
	m.cancel()
	m.saving = false
	if save := m.save(); save != nil {
		save()
	}
}
