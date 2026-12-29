package tui

import (
	"image"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/tipii/plextui/internal/config"
	"github.com/tipii/plextui/internal/library"
	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/player"
	"github.com/tipii/plextui/internal/plextest"
)

func TestMain(m *testing.M) {
	// Never the real config or cache.
	dir, err := os.MkdirTemp("", "plextui-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir+"/config")
	os.Setenv("XDG_CACHE_HOME", dir+"/cache")
	openBrowser = func(string) {} // nor a real browser
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// app runs a Model the way bubbletea does: commands in goroutines, their
// messages handled one at a time.
type app struct {
	t    *testing.T
	m    *Model
	msgs chan tea.Msg
	url  string
}

func start(t *testing.T, srv *plextest.Server) *app {
	t.Helper()
	h := httptest.NewServer(srv)
	t.Cleanup(h.Close)
	return launch(t, h.URL)
}

func launch(t *testing.T, url string) *app {
	t.Helper()
	off := false
	return launchWith(t, config.Config{ServerURL: url, PlexToken: plextest.Token, Home: "library", Images: &off})
}

func launchWith(t *testing.T, cfg config.Config) *app {
	t.Helper()
	a := &app{t: t, url: cfg.ServerURL, msgs: make(chan tea.Msg, 1000),
		m: New(cfg, player.New("--no-config", "--vo=null", "--ao=null"), Connect)}
	t.Cleanup(a.m.player.Close)
	a.run(a.m.Init())
	a.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	return a
}

func (a *app) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		switch msg := cmd().(type) {
		case nil:
		case tea.BatchMsg:
			for _, c := range msg {
				a.run(c)
			}
		default:
			a.msgs <- msg
		}
	}()
}

func (a *app) send(msg tea.Msg) {
	_, cmd := a.m.Update(msg)
	a.run(cmd)
}

func (a *app) press(keys ...string) {
	special := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "down": tea.KeyDown, "space": tea.KeySpace}
	for _, k := range keys {
		if code, ok := special[k]; ok {
			a.send(tea.KeyPressMsg{Code: code})
			continue
		}
		for _, r := range k {
			a.send(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
}

func (a *app) until(what string, ok func() bool) {
	a.t.Helper()
	timeout := time.After(20 * time.Second)
	for !ok() {
		select {
		case msg := <-a.msgs:
			a.send(msg)
		case <-timeout:
			a.t.Fatalf("timed out waiting for %s; screen:\n%s", what, a.screen())
		}
	}
}

func (a *app) screen() string { return ansi.Strip(a.m.View().Content) }

func (a *app) synced() {
	a.t.Helper()
	a.until("the sync", func() bool { return len(a.m.libs) == 2 && a.m.checked && a.m.syncing == nil })
}

func (a *app) wants(texts ...string) {
	a.t.Helper()
	for _, s := range texts {
		if !strings.Contains(a.screen(), s) {
			a.t.Errorf("%q isn't on screen:\n%s", s, a.screen())
		}
	}
}

func locked[T any](s *plextest.Server, f func() T) T {
	s.Lock()
	defer s.Unlock()
	return f()
}

func TestBrowseAndFilter(t *testing.T) {
	a := start(t, plextest.New())
	a.synced()
	a.wants("Movies", "40 movies", "TV Shows")
	a.press("1", "/", "electric")
	for _, r := range a.m.rows {
		if !strings.Contains(r.entry.Title, "Électric") {
			t.Errorf("%s passed the filter", r.entry.Title)
		}
	}
	a.wants("5 of 40")
	a.press("enter", "u")
	a.wants("“electric”", "unwatched")
	a.press("esc") // clears the text, keeps the rest
	if f := a.m.frame().filter; f.Text != "" || f.Watch() != library.Unwatched {
		t.Errorf("after esc: %+v", f)
	}
	a.press("F", "f")
	a.wants("Filters", "Genre", "Horror", "Decade")
	a.press("tab", "space")
	if n := len(a.m.rows); n == 0 || n == 40 {
		t.Errorf("choosing a genre leaves %d of 40", n)
	}
	a.press("esc", "F", "o", "down", "enter")
	a.wants("date added ↓")
	if a.m.rows[0].key != "100" {
		t.Errorf("newest first gives %s", a.m.rows[0].entry.Title)
	}
	a.press("2", "enter", "enter")
	a.wants("Episodes", "Chapter 1")
	a.press("s", "lighthouse chapter 9", "enter")
	if r, _ := a.m.selected(); r.entry == nil || r.entry.Title != "Chapter 9" {
		t.Errorf("search didn't land on the episode:\n%s", a.screen())
	}
}

func TestMarkWatched(t *testing.T) {
	srv := plextest.New()
	a := start(t, srv)
	a.synced()
	a.press("1", "u")
	key, before := a.m.rows[0].key, len(a.m.rows)
	a.press("w")
	a.until("the mark", func() bool { return len(a.m.rows) == before-1 })
	if locked(srv, func() int { return srv.Items[key].Views }) != 1 {
		t.Error("the server wasn't told")
	}
	// A refused change isn't shown as done.
	a.until("the save", func() bool { return a.m.syncing == nil })
	locked(srv, func() any { srv.Down = true; return nil })
	n := len(a.m.rows)
	a.press("w")
	a.until("the refusal", func() bool { return a.m.toastErr })
	if len(a.m.rows) != n {
		t.Error("marked watched though the server refused")
	}
	locked(srv, func() any { srv.Down = false; return nil })
	a.press("2", "w") // a whole show asks first
	a.wants("Mark all 18 episodes")
	a.press("enter")
	a.until("the show", func() bool { return a.m.rows[0].entry.WatchedEp == 18 })
}

// What's on disk shows at once and is always checked; changes made
// elsewhere, deletions included, arrive with the sync.
func TestRestartShowsServerChanges(t *testing.T) {
	srv := plextest.New()
	a := start(t, srv)
	a.synced()
	a.m.Shutdown()

	locked(srv, func() any { srv.Items["101"].Views = 3; return nil }) // no content change
	srv.Remove("102")
	b := launch(t, a.url)
	if len(b.m.libs) != 2 {
		t.Fatal("the saved libraries weren't shown before the server answered")
	}
	b.synced()
	if _, it, ok := b.m.find("101"); !ok || it.ViewCount != 3 {
		t.Error("a play on another device wasn't picked up")
	}
	if _, _, ok := b.m.find("102"); ok {
		t.Error("a deleted movie is still listed")
	}

	b.m.Shutdown()
	locked(srv, func() any { srv.Down = true; return nil })
	c := launch(t, a.url)
	c.until("the failure", func() bool { return c.m.connErr != nil })
	c.wants("offline", "39 movies") // still browsable, and labelled
}

func TestPlayback(t *testing.T) {
	if err := player.Available(); err != nil {
		t.Skip(err)
	}
	settle = 20 * time.Millisecond
	srv := plextest.New()
	a := start(t, srv)
	a.synced()

	// 103 was left at 5s. Another device has moved on since the sync; the
	// prompt must offer the new point.
	locked(srv, func() any { srv.Items["103"].Offset = 9000; return nil })
	a.m.jump("103")
	a.press("enter")
	a.until("the prompt", func() bool { return a.m.modal != nil })
	a.wants("Resume from 0:09")
	a.press("enter")
	playing := func() bool {
		st := a.m.player.State()
		return a.m.np != nil && st.ID == a.m.np.id && st.Duration > 0 && a.m.np.started
	}
	a.until("playback", playing)
	if pos := a.m.player.State().Position; pos < 9*time.Second {
		t.Errorf("resumed at %v", pos)
	}
	_ = a.m.player.Seek(4 * time.Second)
	a.until("the seek", func() bool { return a.m.player.State().Position > 13*time.Second })
	a.press("x")
	a.until("the new resume point", func() bool {
		_, it, _ := a.m.find("103")
		return it.ViewOffset > 13*time.Second
	})

	// An episode played to its end counts once and the next one starts.
	locked(srv, func() any { srv.Items["2012"].Offset = 19000; return nil })
	a.m.jump("2012")
	a.press("P")
	a.until("an episode", playing)
	first := a.m.np.item.Key
	_ = a.m.player.Seek(18 * time.Second)
	a.until("the next episode", func() bool { return a.m.np != nil && a.m.np.item.Key != first && playing() })
	a.until("the play to be recorded", func() bool { _, it, _ := a.m.find(first); return it.Watched() })
	if n := locked(srv, func() int { return srv.Items[first].Views }); n != 1 {
		t.Errorf("one viewing was counted %d times", n)
	}
	a.m.Shutdown()
	log := locked(srv, func() []string { return slices.Clone(srv.Timeline) })
	if last := log[len(log)-1]; !strings.Contains(last, "stopped") {
		t.Errorf("quitting left the server with %q", last)
	}
}

func TestSkippingAndSteps(t *testing.T) {
	if err := player.Available(); err != nil {
		t.Skip(err)
	}
	settle = 20 * time.Millisecond
	srv := plextest.New()
	srv.Items["2013"].Offset = 1000
	srv.Items["100"].Markers = []plextest.Marker{{Type: "credits", Start: 1000, End: 20000, Final: true}}
	a := start(t, srv)
	a.synced()
	a.press(",", "jjjjjj")
	a.wants("Intros and credits  ask")
	a.press("esc", "S")
	a.wants("nothing to skip")

	playing := func(key string) func() bool {
		return func() bool {
			st := a.m.player.State()
			return a.m.np != nil && a.m.np.item.Key == key && st.ID == a.m.np.id && st.Duration > 0
		}
	}
	a.m.jump("2013")
	a.press("P") // the show's next is its first
	a.until("the first episode", playing("2011"))
	a.send(stepMsg(-1))
	a.wants("no other episode that way")
	a.send(stepMsg(1))
	a.until("the second episode", playing("2012"))
	a.send(stepMsg(1))
	a.until("the third episode", playing("2013"))
	a.until("the offer", func() bool { return strings.Contains(a.screen(), "S: skip the intro") })
	a.press("S")
	a.until("the skip", func() bool { return a.m.player.State().Position > 8900*time.Millisecond })
	if strings.Contains(a.screen(), "S: skip") {
		t.Error("still offers it")
	}

	// By itself, up to and into the next episode.
	a.press(",", "enter", "esc")
	if a.m.cfg.SkipIntros != "auto" {
		t.Fatalf("the setting is %q", a.m.cfg.SkipIntros)
	}
	a.press("n")
	a.until("the fourth episode, past its intro", func() bool { return playing("2014")() && a.m.player.State().Position > 8900*time.Millisecond })
	_ = a.m.player.Seek(8 * time.Second)
	a.until("the fifth episode", playing("2015"))
	a.until("the play to be recorded", func() bool { _, it, _ := a.m.find("2014"); return it.Watched() })

	// Nothing comes after a film: mpv isn't closed without asking.
	a.m.jump("100")
	a.press("enter")
	a.until("the film's credits", func() bool { return playing("100")() && a.m.player.State().Skip == "the credits" })
	a.press("S")
	a.until("the end", func() bool { return a.m.np == nil })
	a.until("the film to count", func() bool { _, it, _ := a.m.find("100"); return it.Watched() })

	a.press(",", "enter", "esc")
	if d := (&media.Detail{Markers: []media.Marker{{End: time.Minute}}}); a.m.cfg.SkipIntros != "off" || a.m.skips(d) != nil {
		t.Errorf("%q still skips", a.m.cfg.SkipIntros)
	}
}

// The terminal gives its cell size once, whatever is going on just then.
// A picture drawn for another one leaves bands in its card.
func TestPicturesKnowTheCellSize(t *testing.T) {
	a := start(t, plextest.New())
	a.synced()
	a.press("1", "/", "e")
	add := func(path string) artID {
		id := artID{path, a.m.poster()}
		a.send(artMsg{id, image.NewRGBA(image.Rect(0, 0, 2, 3))})
		return id
	}
	check := func(id artID, w, h int) {
		t.Helper()
		if gotW, gotH := a.m.art.pics[id].CellPixelSize(); gotW != w || gotH != h {
			t.Errorf("%s is drawn for %dx%d cells, want %dx%d", id.path, gotW, gotH, w, h)
		}
	}
	a.send(uv.CellSizeEvent{Width: 11, Height: 24}) // before there's any picture
	first := add("first")
	check(first, 11, 24)
	a.send(uv.CellSizeEvent{Width: 14, Height: 30}) // zoomed in
	check(first, 14, 30)
	check(add("second"), 14, 30)
}

// Nothing may ever spill past the terminal, whatever its size.
func TestLayoutFits(t *testing.T) {
	a := start(t, plextest.New())
	a.synced()
	a.m.art.enabled = true // placeholders stand in for the posters
	for _, size := range [][2]int{{40, 12}, {80, 24}, {120, 40}, {200, 60}} {
		a.m.width, a.m.height = size[0], size[1]
		check := func(what string) {
			t.Helper()
			out := a.m.View().Content
			if w, h := lipgloss.Width(out), lipgloss.Height(out); h != size[1] || w > size[0] {
				t.Errorf("%s at %v is %dx%d", what, size, w, h)
			}
		}
		a.m.frames = a.m.frames[:1]
		a.m.screen = screenHome
		check("home")
		a.press("j", "l", "j")
		check("home, moved")
		a.press("1")
		check("movies")
		a.press("G")
		check("movies, bottom")
		if r, _ := a.m.selected(); !strings.Contains(a.screen(), r.entry.Title) {
			t.Errorf("the last row isn't visible at %v", size)
		}
		a.press("v")
		check("posters")
		a.press("v", "f")
		check("filters")
		a.press("esc", "o")
		check("sort")
		a.press("esc", "?")
		check("help")
		a.press("esc", "s", "e")
		check("search")
		a.press("esc", "2", "enter")
		check("seasons")
		a.press("enter")
		check("episodes")
		a.press(",")
		check("settings")
		a.press("esc")
	}
}
