// Package media defines the types shared by the Plex client, the library
// snapshot and the UI, and the Backend interface the latter two drive.
package media

import (
	"context"
	"errors"
	"time"
)

// Kind is what an Item is.
type Kind string

const (
	Movie   Kind = "movie"
	Show    Kind = "show"
	Episode Kind = "episode"
)

// Section is a video library on the server.
type Section struct {
	Key   string `json:"key"`
	UUID  string `json:"uuid"`
	Title string `json:"title"`
	Kind  Kind   `json:"kind"` // Movie or Show
	// ContentChangedAt is Plex's content-version counter. It moves when
	// items are added, removed or edited, but it is not relied on for
	// watch state, which is refreshed by age instead (library.Stale).
	ContentChangedAt int64 `json:"content_changed_at"`
}

// Item is a movie, show or episode as the snapshot stores it.
type Item struct {
	Kind          Kind          `json:"k"`
	Key           string        `json:"r"`
	Title         string        `json:"t"`
	SortTitle     string        `json:"st,omitempty"`
	Summary       string        `json:"s,omitempty"`
	Year          int           `json:"y,omitempty"`
	Released      string        `json:"rel,omitempty"` // YYYY-MM-DD
	Duration      time.Duration `json:"d,omitempty"`
	Rating        float64       `json:"ra,omitempty"` // 0–10
	ContentRating string        `json:"cr,omitempty"`
	Resolution    string        `json:"res,omitempty"` // "4K", "1080p", …
	Genres        []string      `json:"g,omitempty"`
	Thumb         string        `json:"th,omitempty"` // server path; changes when the art does
	AddedAt       time.Time     `json:"ad,omitzero"`

	// Episodes only.
	ShowKey     string `json:"shk,omitempty"`
	ShowTitle   string `json:"sht,omitempty"`
	ShowThumb   string `json:"shth,omitempty"`
	SeasonKey   string `json:"sek,omitempty"`
	SeasonTitle string `json:"set,omitempty"`
	SeasonThumb string `json:"seth,omitempty"`
	Season      int    `json:"se,omitempty"`
	Index       int    `json:"i,omitempty"`

	Watch
}

// Watch is an item's watch state for the signed-in user.
type Watch struct {
	ViewCount    int           `json:"vc,omitempty"`
	ViewOffset   time.Duration `json:"vo,omitempty"` // resume point
	LastViewedAt time.Time     `json:"lv,omitzero"`
}

func (w Watch) Watched() bool    { return w.ViewCount > 0 }
func (w Watch) InProgress() bool { return w.ViewOffset > 0 }

// Detail is an item fetched live, with everything needed to play and
// describe it.
type Detail struct {
	Item
	Tagline   string
	Studio    string
	Directors []string
	Writers   []string
	Cast      []string
	Versions  []Version
	Countries []string // of origin
	Trailer   string   // rating key of the trailer, "" if none
	Markers   []Marker // in order
}

// Marker is a stretch the server has recognized as an intro or credits. A
// film can have several credits, with a scene in between.
type Marker struct {
	Credits    bool // else an intro
	Start, End time.Duration
	Final      bool // nothing comes after it
}

// Route is an address a server can be reached at.
type Route struct {
	URL string
	// Relay means it goes through Plex's servers, which limit the bitrate.
	Relay bool
}

// Version is one copy of an item (a 4K and a 1080p file, say).
type Version struct {
	Label     string     // "1080p · HEVC · EAC3 5.1 · mkv"
	PartKey   string     // server path of the first file
	Parts     int        // how many files it is split in
	Audio     []Audio    // in file order
	Subtitles []Subtitle // external files
	// SubLangs are the languages of the full subtitles inside the file.
	SubLangs []string
}

// Audio is an audio track. Language is a code, "" if unknown.
type Audio struct {
	Title, Language string
	Original        bool // marked as the original language
}

// Subtitle is an external subtitle file.
type Subtitle struct{ Path, Title, Language string }

// ErrNotFound means the server no longer has the item.
var ErrNotFound = errors.New("no longer on the server")

type PlaybackState string

const (
	Playing PlaybackState = "playing"
	Paused  PlaybackState = "paused"
	Stopped PlaybackState = "stopped"
)

// Stream is a URL plus the headers it needs. The token travels in a header
// so it never shows up in a URL, a window title or an error.
type Stream struct {
	URL     string
	Headers []string
}

// Backend is the server as the snapshot and the UI see it.
type Backend interface {
	// Locate moves to the best address the server answers at just now.
	// The others move by themselves, but only when they have to.
	Locate(ctx context.Context) error
	// Route is the address in use.
	Route() Route
	ServerName(ctx context.Context) (string, error)
	Sections(ctx context.Context) ([]Section, error)
	// Items returns every item of a kind in a section, or an error: never
	// a partial list.
	Items(ctx context.Context, sectionKey string, kind Kind, progress Progress) ([]Item, error)
	// Genres maps item keys to all their genres.
	Genres(ctx context.Context, sectionKey string, kind Kind) (map[string][]string, error)
	// Detail fetches one item live; ErrNotFound if it's gone.
	Detail(ctx context.Context, key string) (*Detail, error)
	// SetWatched marks a movie, episode, season or show.
	SetWatched(ctx context.Context, key string, watched bool) error
	Report(ctx context.Context, key string, s PlaybackState, pos, dur time.Duration) error
	Stream(path string) Stream
	Image(ctx context.Context, path string) ([]byte, error)
}
