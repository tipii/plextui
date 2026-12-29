package library

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"github.com/sahilm/fuzzy"

	"github.com/tipii/plextui/internal/media"
)

// ContinueWatching is what was left unfinished and the next episode of
// shows being watched, the most recently watched first. Like the rest of
// the home screen it's worked out from the snapshots, so it always agrees
// with what the lists show.
func ContinueWatching(libs []*Library, limit int) []Entry {
	type cand struct {
		e  Entry
		at time.Time
	}
	var cs []cand
	for _, l := range libs {
		for _, e := range l.Entries() {
			switch {
			case e.Kind == media.Movie && e.Item.InProgress():
				cs = append(cs, cand{e, e.LastViewedAt})
			case e.Kind == media.Show && !e.LastViewedAt.IsZero():
				// Specials only count when one was actually started.
				if next, ok := l.NextUp(e.Key); ok && (next.Season != 0 || next.InProgress()) {
					cs = append(cs, cand{Entry{Item: next}, e.LastViewedAt})
				}
			}
		}
	}
	slices.SortStableFunc(cs, func(a, b cand) int { return cmp.Or(b.at.Compare(a.at), cmp.Compare(a.e.Key, b.e.Key)) })
	var out []Entry
	for _, c := range cs[:min(len(cs), limit)] {
		out = append(out, c.e)
	}
	return out
}

// RecentlyAdded is the newest movies or shows (by their newest episode).
func (l *Library) RecentlyAdded(limit int) []Entry {
	es := l.Entries()
	Sort(es, NewSpec(SortAdded))
	return es[:min(len(es), limit)]
}

// Picks is a random handful of unwatched, well-rated entries. The same
// seed gives the same picks, so they don't reshuffle under the cursor.
func Picks(libs []*Library, seed uint64, limit int) []Entry {
	var pool []Entry
	for _, l := range libs {
		for _, e := range l.Entries() {
			if e.State() == Unwatched && e.Rating >= 7 {
				pool = append(pool, e)
			}
		}
	}
	// Ordered by a hash of each key rather than shuffled, so an entry
	// leaving the pool doesn't rearrange the others.
	rank := func(e Entry) uint64 {
		h := fnv.New64a()
		fmt.Fprintf(h, "%d|%s", seed, e.Key)
		return h.Sum64()
	}
	slices.SortFunc(pool, func(a, b Entry) int { return cmp.Compare(rank(a), rank(b)) })
	return pool[:min(len(pool), limit)]
}

// Hit is a search result and the library it's in.
type Hit struct {
	Entry
	Lib *Library
}

// Search looks for query in every title. Plain matches come first (whole
// title, then its start, then a word's start, then anywhere, an episode
// also by its show's name); fuzzy ones only fill in when there are few.
func Search(libs []*Library, query string, kind media.Kind, limit int) []Hit {
	q := fold(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	words := strings.Fields(q)
	type scored struct {
		hit  Hit
		rank int
	}
	var found []scored
	var rest []Hit
	var titles []string
	for _, l := range libs {
		for _, it := range l.Items {
			if kind != "" && it.Kind != kind {
				continue
			}
			title := fold(it.Title)
			rank := -1
			switch {
			case title == q:
				rank = 0
			case strings.HasPrefix(title, q):
				rank = 1
			case strings.Contains(" "+title, " "+q):
				rank = 2
			case containsAll(title, words):
				rank = 3
			case it.Kind == media.Episode && containsAll(title+" "+fold(it.ShowTitle), words):
				rank = 4
			}
			h := Hit{Entry{Item: it}, l}
			if rank < 0 {
				if it.Kind != media.Episode || kind == media.Episode {
					rest, titles = append(rest, h), append(titles, title)
				}
				continue
			}
			rank *= 2
			if it.Kind == media.Episode {
				rank++
			}
			found = append(found, scored{h, rank})
		}
	}
	slices.SortStableFunc(found, func(a, b scored) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.hit.Title, b.hit.Title))
	})
	var out []Hit
	for _, s := range found[:min(len(found), limit)] {
		s.hit.Entry = s.hit.Lib.entry(s.hit.Item)
		out = append(out, s.hit)
	}
	if len(out) < 5 {
		for _, m := range fuzzy.Find(q, titles) {
			if len(out) >= min(limit, 10) {
				break
			}
			h := rest[m.Index]
			h.Entry = h.Lib.entry(h.Item)
			out = append(out, h)
		}
	}
	return out
}

func containsAll(s string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}
