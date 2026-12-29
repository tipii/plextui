package plex

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/plextest"
)

// serve runs h at addr, or anywhere if that's empty.
func serve(t *testing.T, addr string, h http.Handler) *httptest.Server {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	if addr != "" {
		l, err := net.Listen("tcp", strings.TrimPrefix(addr, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		s.Listener.Close()
		s.Listener = l
	}
	s.Start()
	t.Cleanup(s.Close)
	return s
}

func roamer(routes ...media.Route) *Client {
	return Server{ID: plextest.ID, Token: plextest.Token, Routes: routes}.Client()
}

func TestMovingBetweenAddresses(t *testing.T) {
	ctx := context.Background()
	srv := plextest.New()
	home, away := serve(t, "", srv), serve(t, "", srv)
	c := roamer(media.Route{URL: home.URL}, media.Route{URL: away.URL, Relay: true})
	works := func(where string) {
		t.Helper()
		if _, err := c.ServerName(ctx); err != nil {
			t.Error(err)
		}
		if got := c.Stream("/x").URL; got != where+"/x" {
			t.Errorf("at %s, want %s", got, where)
		}
	}
	works(home.URL)
	locate := func(where string, relay bool) {
		t.Helper()
		if err := c.Locate(ctx); err != nil || c.Route() != (media.Route{URL: where, Relay: relay}) {
			t.Errorf("Locate found %+v, %v; want %s", c.Route(), err, where)
		}
	}
	locate(home.URL, false)

	home.Close() // left the house
	if err := c.SetWatched(ctx, "100", true); err != nil {
		t.Errorf("the first request after moving: %v", err)
	}
	if len(srv.Scrobbles) != 1 {
		t.Errorf("made it %d times", len(srv.Scrobbles))
	}
	works(away.URL)
	locate(away.URL, true)

	back := serve(t, home.URL, srv)
	works(away.URL) // nothing wrong with it
	locate(home.URL, false)
	works(home.URL)

	back.Close()
	away.Close()
	start := time.Now()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := c.ServerName(ctx); err == nil {
				t.Error("nobody's there, yet it worked")
			}
		})
	}
	wg.Wait()
	if err := c.Locate(ctx); !errors.Is(err, errGone) {
		t.Errorf("nobody there: %v", err)
	}
	if d := time.Since(start); d > findAgain {
		t.Errorf("took %v to notice", d)
	}
	serve(t, away.URL, srv)
	time.Sleep(findAgain)
	works(away.URL)
}

// Somewhere else, the saved local address can be silent, or another
// machine. That one mustn't be sent the token.
func TestStartingSomewhereElse(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	stranger := &plextest.Server{ID: "another", Requests: map[string]int{}}
	other, right := serve(t, "", stranger), serve(t, "", plextest.New())
	c := roamer(media.Route{URL: "http://" + silent.Addr().String()}, media.Route{URL: other.URL}, media.Route{URL: right.URL})
	start := time.Now()
	if _, err := c.Sections(context.Background()); err != nil {
		t.Error(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("waited %v for an address that never answers", d)
	}
	if len(stranger.Requests) != 1 || stranger.Tokens[0] != "" {
		t.Errorf("the other machine got %v, tokens %q", stranger.Requests, stranger.Tokens)
	}

	// Giving up says nothing about the server.
	c = roamer(media.Route{URL: "http://" + silent.Addr().String()}, media.Route{URL: right.URL})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.ServerName(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("called off: %v", err)
	}
	if _, err := c.ServerName(context.Background()); err != nil {
		t.Errorf("after one that was called off: %v", err)
	}
}

func TestMarkers(t *testing.T) {
	srv := plextest.New()
	srv.Items["2012"].Markers = append(srv.Items["2012"].Markers, plextest.Marker{Type: "commercial", Start: 1, End: 2})
	h := serve(t, "", srv)
	d, err := New(h.URL, plextest.Token).Detail(context.Background(), "2012")
	if err != nil {
		t.Fatal(err)
	}
	want := []media.Marker{{Start: 2 * time.Second, End: 9 * time.Second}, {Credits: true, Start: 17 * time.Second, End: 20 * time.Second, Final: true}}
	if len(d.Markers) != 2 || d.Markers[0] != want[0] || d.Markers[1] != want[1] {
		t.Errorf("markers = %+v, want %+v", d.Markers, want)
	}
}

// A request that may have arrived isn't made again elsewhere: it could
// count a play twice.
func TestNothingIsSentTwice(t *testing.T) {
	ctx := context.Background()
	srv := plextest.New()
	var dropped atomic.Int32
	flaky := serve(t, "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/:/scrobble" {
			srv.ServeHTTP(w, r)
			return
		}
		dropped.Add(1)
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	c := roamer(media.Route{URL: flaky.URL}, media.Route{URL: serve(t, "", srv).URL})
	if err := c.SetWatched(ctx, "100", true); err == nil {
		t.Error("an unanswered request passed for done")
	}
	if n := dropped.Load(); n != 1 || len(srv.Scrobbles) != 0 {
		t.Errorf("made %d times, then %d elsewhere", n, len(srv.Scrobbles))
	}
	if _, err := c.ServerName(ctx); err != nil {
		t.Errorf("the next request: %v", err)
	}
}
