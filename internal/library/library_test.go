package library

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/plex"
	"github.com/tipii/plextui/internal/plextest"
)

func server(t *testing.T) (*plextest.Server, media.Backend, []media.Section) {
	t.Helper()
	s := plextest.New()
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	b := plex.New(h.URL, plextest.Token)
	secs, err := b.Sections(context.Background())
	if err != nil || len(secs) != 2 {
		t.Fatalf("sections = %v, %v; want the movie and show ones", secs, err)
	}
	return s, b, secs
}

func fetch(t *testing.T, b media.Backend, sec media.Section, prev *Library, full bool) *Library {
	t.Helper()
	l, err := Sync(context.Background(), b, sec, prev, full, nil)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func titles(es []Entry) (out []string) {
	for _, e := range es {
		out = append(out, e.Title)
	}
	return out
}

// Listings carry two genres of three; filtering on them would miss items.
func TestGenresAreComplete(t *testing.T) {
	srv, b, secs := server(t)
	l := fetch(t, b, secs[0], nil, false)
	for _, e := range l.Entries() {
		if len(e.Genres) != 3 {
			t.Fatalf("%s has genres %v, want all 3", e.Title, e.Genres)
		}
	}
	n := srv.Requests["/library/sections/1/genre"]
	again := fetch(t, b, secs[0], l, false)
	if srv.Requests["/library/sections/1/genre"] != n {
		t.Error("genres refetched though nothing changed")
	}
	if len(again.Entries()[0].Genres) != 3 {
		t.Error("genres lost when carried over")
	}
	srv.NoGenres = true
	if l := fetch(t, b, secs[0], nil, false); !l.GenresPartial || !l.Stale(secs[0], time.Now().Add(2*time.Minute)) {
		t.Error("a failed genre index should be flagged and retried")
	}
}

func TestTruncatedListingFails(t *testing.T) {
	srv, b, secs := server(t)
	srv.Truncate = true
	if l, err := Sync(context.Background(), b, secs[0], nil, false, nil); err == nil {
		t.Fatalf("a truncated listing was accepted with %d items", len(l.Items))
	}
}

// A change made while a sync is running must survive its older answer.
func TestChangeDuringSyncSurvives(t *testing.T) {
	_, b, secs := server(t)
	old := fetch(t, b, secs[0], nil, false)
	key := "100"
	old.SetWatch("101", media.Watch{ViewCount: 9}) // before the sync: the server knows better
	time.Sleep(2 * time.Millisecond)
	next := fetch(t, b, secs[0], old.Clone(), false)
	old.MarkWatched(key, true)
	next.CarryOver(old)
	if it, _ := next.Item(key); !it.Watched() {
		t.Error("marking watched during a sync was undone by it")
	}
	if it, _ := next.Item("101"); it.ViewCount == 9 {
		t.Error("a change from before the sync overrode the server")
	}
}

func TestStale(t *testing.T) {
	now := time.Now()
	sec := media.Section{UUID: "u", ContentChangedAt: 5}
	l := Build(sec, nil, now)
	if l.Stale(sec, now.Add(time.Minute)) {
		t.Error("stale after a minute")
	}
	if !l.Stale(sec, now.Add(MaxAge+time.Second)) {
		t.Error("not stale past MaxAge")
	}
	sec.ContentChangedAt = 6
	if !l.Stale(sec, now) || !(*Library)(nil).Stale(sec, now) {
		t.Error("changed content / no snapshot must be stale")
	}
}

func TestSaveLoad(t *testing.T) {
	_, b, secs := server(t)
	dir := t.TempDir()
	l := fetch(t, b, secs[1], nil, false)
	older := l.Clone()
	l.MarkWatched("1000", true)
	if err := l.Save(dir); err != nil {
		t.Fatal(err)
	}
	if err := older.Save(dir); err != nil { // a slow save finishing late
		t.Fatal(err)
	}
	got := LoadAll(dir)
	if len(got) != 1 || len(got[0].Items) != len(l.Items) {
		t.Fatalf("loaded %d libraries", len(got))
	}
	if got[0].Entries()[0].State() != Watched {
		t.Error("an older snapshot overwrote a newer one")
	}
	a, _ := Dir("http://x", "alice")
	c, _ := Dir("http://x", "bob")
	if a == c {
		t.Error("two accounts share snapshots")
	}
}

func TestFilter(t *testing.T) {
	_, b, secs := server(t)
	es := fetch(t, b, secs[0], nil, false).Entries()
	var f Filter
	f = f.Toggle(ByGenre, "Horror").Toggle(ByGenre, "Comedy").Toggle(ByResolution, "4K").WithWatch(Unwatched)
	got := f.Apply(es)
	if len(got) == 0 || len(got) == len(es) {
		t.Fatalf("filter matched %d of %d", len(got), len(es))
	}
	for _, e := range got {
		if !(slices.Contains(e.Genres, "Horror") || slices.Contains(e.Genres, "Comedy")) || e.Resolution != "4K" || e.Watched() {
			t.Errorf("%s shouldn't match", e.Title)
		}
	}
	// Every option's count is what selecting it gives.
	for _, o := range f.Options(es) {
		if o.Selected || !o.Group.Exclusive() && len(f.sel[o.Group]) > 0 {
			continue
		}
		if n := len(f.Toggle(o.Group, o.Value).Apply(es)); n != o.Count {
			t.Errorf("%s %s says %d, gives %d", o.Group, o.Value, o.Count, n)
		}
	}
	if got := titles(Filter{Text: "electric"}.Apply(es)); len(got) == 0 {
		t.Error("“electric” should find Électric")
	}
	if n := len(f.Toggle(ByGenre, "Horror").Toggle(ByGenre, "Comedy").Toggle(ByResolution, "4K").WithWatch(Any).Apply(es)); n != len(es) {
		t.Errorf("clearing leaves %d of %d", n, len(es))
	}
	if !f.Has(ByGenre, "Horror") {
		t.Error("Toggle changed its receiver")
	}
}

func TestSort(t *testing.T) {
	es := []Entry{
		{Item: media.Item{Key: "1", Title: "The Zoo", SortTitle: "Zoo", Year: 1990}},
		{Item: media.Item{Key: "2", Title: "Écho"}},
		{Item: media.Item{Key: "3", Title: "Alpha", Year: 2000}},
		{Item: media.Item{Key: "4", Title: "fox", Year: 1980}},
	}
	for spec, want := range map[Spec][]string{
		{SortTitle, false}: {"Alpha", "Écho", "fox", "The Zoo"},
		{SortYear, true}:   {"Alpha", "The Zoo", "fox", "Écho"},
		{SortYear, false}:  {"fox", "The Zoo", "Alpha", "Écho"}, // unknown last either way
	} {
		Sort(es, spec)
		if got := titles(es); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", spec, got, want)
		}
	}
	if s := ParseSpec("duration:asc", media.Show); s != NewSpec(SortTitle) {
		t.Errorf("a field shows don't have gave %v", s)
	}
}

func TestShowsDeriveFromEpisodes(t *testing.T) {
	_, b, secs := server(t)
	l := fetch(t, b, secs[1], nil, false)
	next, ok := l.NextUp("1000")
	if !ok || next.Season != 2 || next.Index != 3 {
		t.Fatalf("next up = S%dE%d, want S2E3", next.Season, next.Index)
	}
	cw := ContinueWatching([]*Library{l}, 10)
	if len(cw) != 1 || cw[0].Key != next.Key {
		t.Fatalf("continue watching = %v", titles(cw))
	}
	l.MarkWatched("1000-1", false)
	if e, _ := l.Item("1000"); l.entry(e).WatchedEp != 2 {
		t.Errorf("show counts %d watched after unmarking season 1, want 2", l.entry(e).WatchedEp)
	}
	l.MarkWatched("1000", true)
	if _, ok := l.NextUp("1000"); ok || l.Seasons("1000")[2].Watched != 6 {
		t.Error("marking the show watched didn't reach every episode")
	}
}

func TestSearch(t *testing.T) {
	_, b, secs := server(t)
	libs := []*Library{fetch(t, b, secs[0], nil, false), fetch(t, b, secs[1], nil, false)}
	if h := Search(libs, "night", "", 20); len(h) == 0 || h[0].Title != "Night Shift" {
		t.Errorf("“night” gave %v first", h[0].Title)
	}
	if h := Search(libs, "lighthouse chapter 9", "", 20); len(h) != 1 || h[0].Kind != media.Episode {
		t.Errorf("show + episode search gave %d hits", len(h))
	}
	if h := Search(libs, "cartografers", media.Show, 20); len(h) != 0 && h[0].Title != "Cartographers" {
		t.Error("fuzzy search is off")
	}
	if h := Search(libs, "cartgrphrs", "", 20); len(h) == 0 || h[0].Title != "Cartographers" {
		t.Error("a mistyped title found nothing")
	}
}
