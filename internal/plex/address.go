package plex

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/tipii/plextui/internal/media"
)

// findAgain is how long a failed search is taken to still hold, so that a
// screen of posters doesn't start one each.
const findAgain = 3 * time.Second

var errGone = errors.New("none of the addresses it had when you signed in answers; if it has moved, sign in again")

// address is where a Client finds its server. With only one route that's
// it; with several, one is looked for before the first request, and again
// whenever the one in use stops working.
type address struct {
	server  Server
	looking chan struct{} // held by the one search at a time

	mu       sync.Mutex
	at       media.Route // the last one that worked, or the first
	good     bool        // no search needed
	failedAt time.Time
	err      error // the last search's
}

// Client is a client for s that moves between its addresses by itself.
func (s Server) Client() *Client {
	c := New("", s.Token)
	c.addr = address{server: s, looking: make(chan struct{}, 1)}
	if len(s.Routes) > 0 {
		c.addr.at = s.Routes[0]
	}
	// A local address may just swallow what's sent to it from elsewhere.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: probeTimeout, KeepAlive: 30 * time.Second}).DialContext
	c.http.Transport, c.pageHTTP.Transport, c.imageHTTP.Transport = tr, tr, tr.Clone()
	return c
}

func (a *address) current() (r media.Route, good bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.at, a.good
}

// get is the address to use, looking for one if need be.
func (a *address) get(ctx context.Context) (media.Route, error) {
	if r, good := a.current(); good {
		return r, nil
	}
	return a.find(ctx, false)
}

// find looks for the best address, unless someone else just did. With
// better set, it does even though there's a good one.
func (a *address) find(ctx context.Context, better bool) (media.Route, error) {
	select {
	case a.looking <- struct{}{}:
		defer func() { <-a.looking }()
	case <-ctx.Done():
		return media.Route{}, ctx.Err()
	}
	a.mu.Lock()
	r, good, err, recent := a.at, a.good, a.err, time.Since(a.failedAt) < findAgain
	a.mu.Unlock()
	if good && !better {
		return r, nil
	}
	if !good && recent {
		return r, err
	}
	r, err = a.server.Reach(ctx)
	if ctx.Err() != nil && err != nil {
		return r, ctx.Err() // called off, which says nothing about the server
	}
	if errors.Is(err, errNowhere) {
		err = errGone
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.good, a.err = err == nil, err; err != nil {
		a.failedAt = time.Now()
		return r, err
	}
	a.at, a.failedAt = r, time.Time{}
	return r, nil
}

// lost says that nothing came back from r. With other addresses to try,
// the next request looks for one first.
func (a *address) lost(r media.Route) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.at == r && a.server.ID != "" {
		a.good = false
	}
}

// Locate moves to a better address if there's one by now: back from the
// relay to the local network, say.
func (c *Client) Locate(ctx context.Context) error {
	r, good := c.addr.current()
	if good && (c.addr.server.ID == "" || r == c.addr.server.Routes[0]) {
		return nil
	}
	_, err := c.addr.find(ctx, true)
	return err
}

func (c *Client) Route() media.Route {
	r, _ := c.addr.current()
	return r
}

// unsent reports whether err came before the request went out, so that
// making it again can't do anything twice.
func unsent(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}
