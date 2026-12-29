// Package plex is a small Plex Media Server client for video libraries:
// raw HTTP decoded into structs holding only the fields plextui uses.
package plex

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/version"
)

// clientIdentifier makes Plex see one device per machine, stable across runs.
var clientIdentifier = func() string {
	host, _ := os.Hostname()
	sum := sha1.Sum([]byte(host + "|" + os.Getenv("USER")))
	return "plextui-" + hex.EncodeToString(sum[:8])
}()

var deviceName = func() string {
	if host, err := os.Hostname(); err == nil {
		return host
	}
	return "plextui"
}()

const product = "plextui"

// identify says which app and device is asking, and that we want JSON.
func identify(req *http.Request) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Client-Identifier", clientIdentifier)
	req.Header.Set("X-Plex-Product", product)
	req.Header.Set("X-Plex-Version", version.String())
	req.Header.Set("X-Plex-Device-Name", deviceName)
	req.Header.Set("X-Plex-Platform", runtime.GOOS)
}

// Client talks to one server as one user.
type Client struct {
	http *http.Client
	// pageHTTP has no fixed timeout: pages are bounded by media.PageTimeout.
	pageHTTP *http.Client
	// imageHTTP has its own transport, and imageSem caps it, so a screen
	// of posters can't starve the API calls a view is waiting on.
	imageHTTP *http.Client
	imageSem  chan struct{}
	addr      address
	token     string
}

var _ media.Backend = (*Client)(nil)

// New is a client for a server with one address. See also Server.Client.
func New(serverURL, token string) *Client {
	return &Client{
		http:      &http.Client{Timeout: 15 * time.Second},
		pageHTTP:  &http.Client{},
		imageHTTP: &http.Client{Timeout: 30 * time.Second, Transport: http.DefaultTransport.(*http.Transport).Clone()},
		imageSem:  make(chan struct{}, 6),
		addr:      address{at: media.Route{URL: strings.TrimRight(serverURL, "/")}, good: true},
		token:     token,
	}
}

// get makes a request, to another of the server's addresses if the one in
// use turns out to be gone.
func (c *Client) get(ctx context.Context, hc *http.Client, path string) (*http.Response, error) {
	for again := false; ; again = true {
		route, err := c.addr.get(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, route.URL+path, nil)
		if err != nil {
			return nil, media.RedactErr(err)
		}
		identify(req)
		req.Header.Set("X-Plex-Token", c.token)
		resp, err := hc.Do(req)
		if err == nil {
			return resp, nil
		}
		if !errors.Is(ctx.Err(), context.Canceled) {
			c.addr.lost(route)
		}
		if now, good := c.addr.current(); again || !unsent(err) || good && now == route {
			return nil, media.RedactErr(err)
		}
	}
}

func (c *Client) do(ctx context.Context, hc *http.Client, path string) (*http.Response, error) {
	resp, err := c.get(ctx, hc, path)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	resp.Body.Close()
	short, _, _ := strings.Cut(path, "?")
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return nil, errors.New("the server refused the token (401)")
	case http.StatusNotFound:
		return nil, fmt.Errorf("%s: %w", short, media.ErrNotFound)
	}
	return nil, fmt.Errorf("GET %s: %s", short, resp.Status)
}

func (c *Client) getJSON(ctx context.Context, hc *http.Client, path string, v any) error {
	resp, err := c.do(ctx, hc, path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("reading the server's answer: %w", err)
	}
	return nil
}

// send makes a request for its side effect.
func (c *Client) send(ctx context.Context, path string) error {
	resp, err := c.do(ctx, c.http, path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return nil
}

func (c *Client) ServerName(ctx context.Context) (string, error) {
	var body struct {
		MediaContainer struct {
			FriendlyName string `json:"friendlyName"`
		}
	}
	err := c.getJSON(ctx, c.http, "/", &body)
	return body.MediaContainer.FriendlyName, err
}

// Sections returns the movie and TV libraries.
func (c *Client) Sections(ctx context.Context) ([]media.Section, error) {
	var body struct {
		MediaContainer struct {
			Directory []struct {
				Key, Type, Title, UUID string
				ContentChangedAt       int64 `json:"contentChangedAt"`
			}
		}
	}
	if err := c.getJSON(ctx, c.http, "/library/sections/all", &body); err != nil {
		return nil, err
	}
	var out []media.Section
	for _, d := range body.MediaContainer.Directory {
		if d.Type != "movie" && d.Type != "show" {
			continue
		}
		out = append(out, media.Section{Key: d.Key, UUID: d.UUID, Title: d.Title,
			Kind: media.Kind(d.Type), ContentChangedAt: d.ContentChangedAt})
	}
	return out, nil
}

var typeNumber = map[media.Kind]int{media.Movie: 1, media.Show: 2, media.Episode: 4}

// list pages through a section listing.
func (c *Client) list(ctx context.Context, path string, progress media.Progress) ([]metadata, error) {
	return media.FetchAll(ctx, func(ctx context.Context, start int) ([]metadata, int, error) {
		var body struct {
			MediaContainer struct {
				TotalSize *int `json:"totalSize"`
				Metadata  []metadata
			}
		}
		p := fmt.Sprintf("%s&X-Plex-Container-Start=%d&X-Plex-Container-Size=%d", path, start, media.PageSize)
		if err := c.getJSON(ctx, c.pageHTTP, p, &body); err != nil {
			return nil, 0, err
		}
		total := -1
		if body.MediaContainer.TotalSize != nil {
			total = *body.MediaContainer.TotalSize
		}
		return body.MediaContainer.Metadata, total, nil
	}, progress)
}

func (c *Client) Items(ctx context.Context, sectionKey string, kind media.Kind, progress media.Progress) ([]media.Item, error) {
	raw, err := c.list(ctx, fmt.Sprintf("/library/sections/%s/all?type=%d", url.PathEscape(sectionKey), typeNumber[kind]), progress)
	if err != nil {
		return nil, err
	}
	out := make([]media.Item, 0, len(raw))
	seen := make(map[string]bool, len(raw)) // paging a changing list can repeat items
	for _, m := range raw {
		if m.Type != string(kind) || m.RatingKey == "" || seen[m.RatingKey] {
			continue
		}
		seen[m.RatingKey] = true
		out = append(out, m.item())
	}
	return out, nil
}

// Genres asks for each genre's items in turn. Section listings carry only
// an item's first few tags, so filtering on those would miss items.
func (c *Client) Genres(ctx context.Context, sectionKey string, kind media.Kind) (map[string][]string, error) {
	var body struct {
		MediaContainer struct {
			Directory []struct{ Key, Title string }
		}
	}
	sec, typ := url.PathEscape(sectionKey), typeNumber[kind]
	if err := c.getJSON(ctx, c.pageHTTP, fmt.Sprintf("/library/sections/%s/genre?type=%d", sec, typ), &body); err != nil {
		return nil, err
	}
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		first error
		out   = map[string][]string{}
		sem   = make(chan struct{}, 4)
	)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for _, g := range body.MediaContainer.Directory {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			// Some servers give a path here, with the id in it.
			id := g.Key
			if _, after, ok := strings.Cut(id, "genre="); ok {
				id, _, _ = strings.Cut(after, "&")
			}
			items, err := c.list(ctx, fmt.Sprintf("/library/sections/%s/all?type=%d&genre=%s", sec, typ, url.QueryEscape(id)), nil)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if first == nil {
					first = fmt.Errorf("genre %s: %w", g.Title, err)
					cancel()
				}
				return
			}
			for _, m := range items {
				out[m.RatingKey] = append(out[m.RatingKey], g.Title)
			}
		})
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	return out, nil
}

func (c *Client) Detail(ctx context.Context, key string) (*media.Detail, error) {
	var body struct {
		MediaContainer struct{ Metadata []metadata }
	}
	if err := c.getJSON(ctx, c.http, "/library/metadata/"+url.PathEscape(key)+"?includeExtras=1&includeMarkers=1", &body); err != nil {
		return nil, err
	}
	if len(body.MediaContainer.Metadata) == 0 {
		return nil, media.ErrNotFound
	}
	return body.MediaContainer.Metadata[0].detail(), nil
}

func (c *Client) SetWatched(ctx context.Context, key string, watched bool) error {
	verb := "unscrobble"
	if watched {
		verb = "scrobble"
	}
	q := url.Values{"key": {key}, "identifier": {"com.plexapp.plugins.library"}}
	return c.send(ctx, "/:/"+verb+"?"+q.Encode())
}

func (c *Client) Report(ctx context.Context, key string, s media.PlaybackState, pos, dur time.Duration) error {
	q := url.Values{
		"ratingKey": {key}, "key": {"/library/metadata/" + key}, "state": {string(s)},
		"time": {fmt.Sprint(pos.Milliseconds())}, "duration": {fmt.Sprint(dur.Milliseconds())},
	}
	return c.send(ctx, "/:/timeline?"+q.Encode())
}

func (c *Client) Stream(path string) media.Stream {
	return media.Stream{URL: c.Route().URL + path, Headers: []string{
		"X-Plex-Token: " + c.token,
		"X-Plex-Client-Identifier: " + clientIdentifier,
	}}
}

const maxImageBytes = 16 << 20

// Image fetches artwork scaled by the server to poster size.
func (c *Client) Image(ctx context.Context, path string) ([]byte, error) {
	select {
	case c.imageSem <- struct{}{}:
		defer func() { <-c.imageSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	q := url.Values{"width": {"480"}, "height": {"720"}, "minSize": {"1"}, "upscale": {"0"}, "url": {path}}
	resp, err := c.do(ctx, c.imageHTTP, "/photo/:/transcode?"+q.Encode())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err == nil && len(b) > maxImageBytes {
		return nil, fmt.Errorf("image larger than %d bytes", maxImageBytes)
	}
	return b, err
}
