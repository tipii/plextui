package tui

import (
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/tipii/plextui/internal/config"
	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/plex"
	"github.com/tipii/plextui/internal/plextest"
)

// signIn is an app that hasn't been set up, with acc for plex.tv.
func signIn(t *testing.T, acc *plextest.Account) (a *app, opened chan string) {
	t.Helper()
	opened = make(chan string, 10)
	old := openBrowser
	openBrowser = func(link string) { opened <- link }
	t.Cleanup(func() { openBrowser = old })
	h := httptest.NewServer(acc)
	t.Cleanup(h.Close)
	off := false
	a = launchWith(t, config.Config{Images: &off})
	a.m.auth = plex.NewAuth(h.URL)
	a.m.auth.Poll = 5 * time.Millisecond
	return a, opened
}

func resource(t *testing.T, name, addr string) plextest.Resource {
	t.Helper()
	u, err := url.Parse(addr)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	return plextest.Resource{Name: name, Provides: "server", ClientIdentifier: plextest.ID, AccessToken: plextest.Token,
		Owned: true, Presence: true, PublicAddressMatches: true,
		Connections: []plextest.Connection{{Address: u.Hostname(), Port: port, Local: true}}}
}

func finishInBrowser(acc *plextest.Account) {
	acc.Lock()
	defer acc.Unlock()
	acc.SignedIn = true
}

func TestSignIn(t *testing.T) {
	h := httptest.NewServer(plextest.New())
	defer h.Close()
	gone := httptest.NewServer(nil)
	gone.Close()
	acc := &plextest.Account{Resources: []plextest.Resource{resource(t, "Attic", gone.URL), resource(t, "Basement", h.URL)}}
	a, opened := signIn(t, acc)
	a.wants("Sign in with Plex", "opens plex.tv") // where a first run starts
	a.press("enter")
	a.until("the link", func() bool { return strings.Contains(a.screen(), "waiting for you") })
	if link := <-opened; !strings.HasPrefix(link, "https://app.plex.tv/auth#?") {
		t.Errorf("opened %s", link)
	}
	finishInBrowser(acc)
	a.until("the servers", func() bool { return strings.Contains(a.screen(), "Choose a server") })
	a.wants("Attic", "Basement")

	a.press("enter") // the first can't be reached: nothing changes
	a.until("the failure", func() bool { return strings.Contains(a.screen(), "Couldn't connect") })
	if a.m.cfg.IsValid() || a.m.backend != nil {
		t.Error("set up with a server that can't be reached")
	}
	a.press("down", "enter")
	a.synced()
	a.wants("connected to Basement")
	if a.m.modal != nil || a.m.screen != screenHome {
		t.Errorf("left on screen %v with modal %v", a.m.screen, a.m.modal)
	}
	if saved, _ := config.Load(); saved.ServerURL != h.URL || saved.PlexToken != plextest.Token {
		t.Errorf("saved %q with token %q", saved.ServerURL, saved.PlexToken)
	}
}

// With one server there's nothing to choose.
func TestSignInOneServer(t *testing.T) {
	h := httptest.NewServer(plextest.New())
	defer h.Close()
	a, _ := signIn(t, &plextest.Account{SignedIn: true, Resources: []plextest.Resource{resource(t, "Demo", h.URL)}})
	a.press("enter")
	a.synced()
	a.wants("connected to Demo")
}

func TestSignInCancelledOrFailed(t *testing.T) {
	h := httptest.NewServer(plextest.New())
	defer h.Close()
	acc := &plextest.Account{Resources: []plextest.Resource{resource(t, "Demo", h.URL)}}
	a, _ := signIn(t, acc)
	a.press("enter")
	a.until("the link", func() bool { return strings.Contains(a.screen(), "waiting for you") })
	d := a.m.modal.(*signInModal)
	a.press("esc")
	if d.ctx.Err() == nil {
		t.Error("still asking plex.tv after esc")
	}
	// An answer that was already on its way changes nothing.
	a.send(reachedMsg{of: d, server: plex.Server{Name: "Late", Token: "t"}, route: media.Route{URL: h.URL}})
	if a.m.cfg.IsValid() || a.m.modal != nil {
		t.Error("a cancelled sign-in went through")
	}

	acc.Lock()
	acc.Expired = true
	acc.Unlock()
	a.press("enter")
	a.until("the expiry", func() bool { return strings.Contains(a.screen(), "expired") })
	acc.Lock()
	acc.Expired, acc.SignedIn, acc.Resources = false, true, nil
	acc.Unlock()
	a.press("enter")
	a.until("the empty account", func() bool { return strings.Contains(a.screen(), "has no servers") })
}

func TestSignInFits(t *testing.T) {
	a, _ := signIn(t, &plextest.Account{})
	many := make([]plex.Server, 30)
	for i := range many {
		many[i] = plex.Server{Name: strings.Repeat("Long name ", 12) + strconv.Itoa(i), Owner: strings.Repeat("someone ", 12)}
	}
	link := "https://app.plex.tv/auth#?" + strings.Repeat("x", 120)
	for _, size := range [][2]int{{40, 12}, {80, 24}, {200, 60}} {
		a.m.width, a.m.height = size[0], size[1]
		for what, d := range map[string]*signInModal{
			"starting": {}, "waiting": {link: link}, "failed": {err: plex.ErrPinExpired},
			"choosing": {servers: many, cursor: 29}, "retrying": {servers: many, cursor: 29, err: plex.ErrPinExpired},
		} {
			a.m.modal = d
			out := a.m.View().Content
			if w, h := lipgloss.Width(out), lipgloss.Height(out); h != size[1] || w > size[0] {
				t.Errorf("%s at %v is %dx%d", what, size, w, h)
			}
			if d.servers != nil && !strings.Contains(a.screen(), "│ Long") {
				t.Errorf("%s at %v doesn't show the cursor:\n%s", what, size, a.screen())
			}
		}
	}
}

// Signed in at one address, the server is found at another: at the next
// start and while running, with the same copy of the library.
func TestServerMoves(t *testing.T) {
	srv := plextest.New()
	home, away := httptest.NewServer(srv), httptest.NewServer(srv)
	defer home.Close()
	defer away.Close()
	res := resource(t, "Demo", home.URL)
	res.Connections = append(res.Connections, resource(t, "Demo", away.URL).Connections...)
	a, _ := signIn(t, &plextest.Account{SignedIn: true, Resources: []plextest.Resource{res}})
	a.press("enter")
	a.synced()
	if a.m.cfg.ServerURL != home.URL || a.m.route.URL != home.URL {
		t.Errorf("signed in at %s, found at %s", a.m.cfg.ServerURL, a.m.route.URL)
	}
	dir := a.m.dir

	home.Close()
	a.run(a.m.check())
	a.until("the move", func() bool { return a.m.route.URL == away.URL })
	if a.m.connErr != nil || a.m.dir != dir || len(a.m.libs) != 2 {
		t.Errorf("after moving: %v, %d libraries in %s", a.m.connErr, len(a.m.libs), a.m.dir)
	}
	a.press(",")
	a.wants("Connected at        " + away.URL)
	a.m.Shutdown()

	cfg, _ := config.Load()
	b := launchWith(t, cfg)
	if len(b.m.libs) != 2 {
		t.Error("the saved libraries weren't shown at the next start")
	}
	b.synced()
	if b.m.route.URL != away.URL || b.m.dir != dir {
		t.Errorf("next start: at %s, in %s", b.m.route.URL, b.m.dir)
	}
	b.m.Shutdown()
}
