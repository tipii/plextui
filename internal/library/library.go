// Package library holds the local snapshot of a video library: the single
// source for browsing, filtering, searching and the home screen.
//
// What makes it safe to rely on:
//
//   - A sync replaces the snapshot whole or not at all; a failed or
//     truncated one leaves the previous snapshot in place.
//   - There is one copy of everything. Shows' watched counts, seasons and
//     the home rows are derived from the episodes, so they can't disagree.
//   - Watch state changed here while a sync was running survives it
//     (CarryOver), rather than flicking back to the older answer.
//   - Snapshots belong to one server and one account (Dir).
package library

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tipii/plextui/internal/media"
)

// schema is bumped when the file's shape changes; other versions are ignored.
const schema = 1

// MaxAge is how old a snapshot may get while the app is open. Watch state
// changed on another device shows up within this long.
const MaxAge = 10 * time.Minute

// Library is one section's snapshot. It is not safe for concurrent use:
// the UI owns it, and hands Clone()s to goroutines.
type Library struct {
	Schema   int           `json:"schema"`
	Section  media.Section `json:"section"`
	SyncedAt time.Time     `json:"synced_at"` // when the last full sync started
	// GenresPartial is set when the full genre index couldn't be fetched,
	// leaving only the few genres listings carry.
	GenresPartial bool         `json:"genres_partial,omitempty"`
	Items         []media.Item `json:"items"`

	changes []change
	byKey   map[string]int
	shows   map[string]*showData
	rev     int
}

type change struct {
	at    time.Time
	key   string
	watch media.Watch
}

type showData struct {
	episodes []int // indexes into Items, in running order
	watched  int
	started  bool
	added    time.Time
	viewed   time.Time
}

// Build makes a Library from items.
func Build(sec media.Section, items []media.Item, at time.Time) *Library {
	l := &Library{Schema: schema, Section: sec, SyncedAt: at, Items: items}
	l.index()
	return l
}

// Sync fetches a section in full. prev, if any, lends its genre index when
// the server's content hasn't changed since; full forces a refetch.
func Sync(ctx context.Context, b media.Backend, sec media.Section, prev *Library, full bool, progress media.Progress) (*Library, error) {
	started := time.Now()
	kinds := []media.Kind{media.Movie}
	if sec.Kind == media.Show {
		kinds = []media.Kind{media.Show, media.Episode}
	}
	var items []media.Item
	for _, k := range kinds {
		got, err := b.Items(ctx, sec.Key, k, progress)
		if err != nil {
			return nil, err
		}
		items = append(items, got...)
	}
	l := Build(sec, items, started)

	if !full && prev != nil && !prev.GenresPartial && prev.Section.ContentChangedAt == sec.ContentChangedAt {
		for i := range l.Items {
			if j, ok := prev.byKey[l.Items[i].Key]; ok && len(prev.Items[j].Genres) > 0 {
				l.Items[i].Genres = prev.Items[j].Genres
			}
		}
		return l, nil
	}
	genres, err := b.Genres(ctx, sec.Key, sec.Kind)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		l.GenresPartial = true
		return l, nil
	}
	for i := range l.Items {
		if g := genres[l.Items[i].Key]; len(g) > 0 {
			slices.Sort(g)
			l.Items[i].Genres = g
		}
	}
	return l, nil
}

// Stale reports whether the snapshot should be synced again, given the
// section as the server describes it now.
func (l *Library) Stale(sec media.Section, now time.Time) bool {
	return l == nil || l.GenresPartial && now.Sub(l.SyncedAt) > time.Minute ||
		l.Section.ContentChangedAt != sec.ContentChangedAt || now.Sub(l.SyncedAt) > MaxAge
}

// CarryOver applies the watch changes made to old since l's sync started:
// the server may have answered before it heard of them.
func (l *Library) CarryOver(old *Library) {
	if old == nil {
		return
	}
	for _, c := range old.changes {
		if !c.at.Before(l.SyncedAt) {
			l.set(c)
		}
	}
	l.rev = old.rev + 1
}

// SetWatch records an item's new watch state.
func (l *Library) SetWatch(key string, w media.Watch) { l.set(change{time.Now(), key, w}) }

func (l *Library) set(c change) {
	i, ok := l.byKey[c.key]
	if !ok {
		return
	}
	l.changes = append(l.changes, c)
	l.Items[i].Watch = c.watch
	l.shows = nil
	l.rev++
}

// MarkWatched applies watched / unwatched to an item, or to every episode
// of a season or show, as the server does.
func (l *Library) MarkWatched(key string, watched bool) {
	for _, it := range l.Playables(key) {
		w := media.Watch{}
		if watched {
			w = media.Watch{ViewCount: it.ViewCount + 1, LastViewedAt: time.Now()}
		}
		l.SetWatch(it.Key, w)
	}
}

// Playables returns the movie or episodes a key stands for.
func (l *Library) Playables(key string) []media.Item {
	if it, ok := l.Item(key); ok && it.Kind != media.Show {
		return []media.Item{it}
	}
	var out []media.Item
	for _, it := range l.Items {
		if it.Kind == media.Episode && (it.ShowKey == key || it.SeasonKey == key) {
			out = append(out, it)
		}
	}
	return out
}

func (l *Library) index() {
	l.byKey = make(map[string]int, len(l.Items))
	for i, it := range l.Items {
		l.byKey[it.Key] = i
	}
	l.shows = nil
}

// show returns a show's derived data, computing all shows' on first use.
func (l *Library) show(key string) *showData {
	if l.shows == nil {
		l.shows = map[string]*showData{}
		for i, it := range l.Items {
			if it.Kind != media.Episode {
				continue
			}
			d := l.shows[it.ShowKey]
			if d == nil {
				d = &showData{}
				l.shows[it.ShowKey] = d
			}
			d.episodes = append(d.episodes, i)
			if it.Watched() {
				d.watched++
			}
			d.started = d.started || it.Watched() || it.InProgress()
			d.added = later(d.added, it.AddedAt)
			d.viewed = later(d.viewed, it.LastViewedAt)
		}
		for _, d := range l.shows {
			slices.SortStableFunc(d.episodes, func(a, b int) int {
				x, y := &l.Items[a], &l.Items[b]
				return cmp.Or(cmp.Compare(seasonOrder(x.Season), seasonOrder(y.Season)), cmp.Compare(x.Index, y.Index))
			})
		}
	}
	if d := l.shows[key]; d != nil {
		return d
	}
	return &showData{}
}

// seasonOrder puts specials (season 0) last.
func seasonOrder(n int) int {
	if n == 0 {
		return 1 << 30
	}
	return n
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Item looks an item up by key.
func (l *Library) Item(key string) (media.Item, bool) {
	if l == nil {
		return media.Item{}, false
	}
	i, ok := l.byKey[key]
	if !ok {
		return media.Item{}, false
	}
	return l.Items[i], true
}

// Entry is an item as a list shows it. For shows the counts, dates and
// watch state are those of its episodes.
type Entry struct {
	media.Item
	Episodes  int
	WatchedEp int
}

// State is an entry's overall watch state.
func (e Entry) State() WatchFilter {
	if e.Kind == media.Show {
		switch {
		case e.Episodes > 0 && e.WatchedEp == e.Episodes:
			return Watched
		case e.WatchedEp > 0 || e.ViewOffset > 0:
			return InProgress
		}
		return Unwatched
	}
	switch {
	case e.Item.InProgress():
		return InProgress
	case e.Item.Watched():
		return Watched
	}
	return Unwatched
}

func (l *Library) entry(it media.Item) Entry {
	e := Entry{Item: it}
	if it.Kind == media.Show {
		d := l.show(it.Key)
		e.Episodes, e.WatchedEp = len(d.episodes), d.watched
		e.AddedAt = later(it.AddedAt, d.added)
		e.Watch = media.Watch{LastViewedAt: d.viewed}
		if d.started && d.watched == 0 {
			e.ViewOffset = 1 // started, nothing finished
		}
	}
	return e
}

// Entries returns the section's movies or shows, unordered.
func (l *Library) Entries() []Entry {
	if l == nil {
		return nil
	}
	var out []Entry
	for _, it := range l.Items {
		if it.Kind == l.Section.Kind {
			out = append(out, l.entry(it))
		}
	}
	return out
}

// Episodes returns a show's episodes in running order, specials last;
// seasonKey, if not empty, keeps only that season's.
func (l *Library) Episodes(showKey, seasonKey string) []Entry {
	if l == nil {
		return nil
	}
	var out []Entry
	for _, i := range l.show(showKey).episodes {
		if it := l.Items[i]; seasonKey == "" || it.SeasonKey == seasonKey {
			out = append(out, Entry{Item: it})
		}
	}
	return out
}

// Season is a season with its episodes counted.
type Season struct {
	Key, Title, Thumb          string
	Index                      int
	Episodes, Watched, Started int
}

// Seasons returns a show's seasons, specials last.
func (l *Library) Seasons(showKey string) []Season {
	var out []Season
	for _, e := range l.Episodes(showKey, "") {
		if len(out) == 0 || out[len(out)-1].Key != e.SeasonKey {
			title := e.SeasonTitle
			if title == "" {
				title = fmt.Sprintf("Season %d", e.Season)
			}
			out = append(out, Season{Key: e.SeasonKey, Title: title, Thumb: cmp.Or(e.SeasonThumb, e.ShowThumb), Index: e.Season})
		}
		s := &out[len(out)-1]
		s.Episodes++
		if e.Watched() {
			s.Watched++
		}
		if e.Item.InProgress() {
			s.Started++
		}
	}
	return out
}

// NextUp is the episode to watch next in a show: the one in progress if
// it's the latest played, else the first unwatched after the latest played,
// else the first unwatched. ok is false once everything is watched.
func (l *Library) NextUp(showKey string) (media.Item, bool) {
	eps := l.Episodes(showKey, "")
	last := -1
	for i, e := range eps {
		if !e.LastViewedAt.IsZero() && (last < 0 || e.LastViewedAt.After(eps[last].LastViewedAt)) {
			last = i
		}
	}
	if last >= 0 && eps[last].Item.InProgress() {
		return eps[last].Item, true
	}
	for i := last + 1; i < len(eps); i++ {
		if !eps[i].Watched() {
			return eps[i].Item, true
		}
	}
	for _, e := range eps {
		if !e.Watched() {
			return e.Item, true
		}
	}
	return media.Item{}, false
}

// --- on disk ---

// Dir is where one account's snapshots of one server live. The account
// matters: watch state is per user.
func Dir(serverURL, token string) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(serverURL + "|" + token))
	return filepath.Join(base, "plextui", hex.EncodeToString(sum[:8])), nil
}

// Clone copies l for use on another goroutine.
func (l *Library) Clone() *Library {
	if l == nil {
		return nil
	}
	c := *l
	c.Items = slices.Clone(l.Items)
	c.changes = nil
	c.index()
	return &c
}

// Rev changes whenever the snapshot does.
func (l *Library) Rev() int { return l.rev }

var (
	saveMu sync.Mutex
	saved  = map[string]*Library{} // path → last written
)

// Save writes the snapshot atomically. An older state never overwrites a
// newer one, however the goroutines saving them are scheduled.
func (l *Library) Save(dir string) error {
	if l.Section.UUID == "" || strings.ContainsAny(l.Section.UUID, `/\`) {
		return fmt.Errorf("library %q has no usable id", l.Section.Title)
	}
	path := filepath.Join(dir, l.Section.UUID+".json")
	saveMu.Lock()
	defer saveMu.Unlock()
	if s := saved[path]; s != nil && (s.SyncedAt.After(l.SyncedAt) || s.SyncedAt.Equal(l.SyncedAt) && s.rev > l.rev) {
		return nil
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".snapshot-*")
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	saved[path] = &Library{SyncedAt: l.SyncedAt, rev: l.rev}
	return nil
}

// LoadAll reads the snapshots in dir. Unreadable or outdated ones are
// skipped: the sync that always follows replaces them.
func LoadAll(dir string) []*Library {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var out []*Library
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var l Library
		if json.Unmarshal(b, &l) != nil || l.Schema != schema || l.Section.UUID+".json" != filepath.Base(p) {
			continue
		}
		l.index()
		out = append(out, &l)
	}
	slices.SortFunc(out, func(a, b *Library) int { return cmp.Compare(a.Section.Title, b.Section.Title) })
	return out
}

// Purge deletes a section's snapshot from dir.
func Purge(dir, uuid string) error {
	return os.Remove(filepath.Join(dir, uuid+".json"))
}
