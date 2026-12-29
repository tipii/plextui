package library

import (
	"cmp"
	"slices"
	"strings"

	"github.com/tipii/plextui/internal/media"
)

// SortField is what a list is ordered by.
type SortField string

const (
	SortTitle     SortField = "title"
	SortYear      SortField = "year"
	SortAdded     SortField = "added"
	SortRating    SortField = "rating"
	SortDuration  SortField = "duration"
	SortViewed    SortField = "viewed"
	SortUnwatched SortField = "unwatched"
)

var sortLabels = map[SortField]string{
	SortTitle: "Title", SortYear: "Release date", SortAdded: "Date added", SortRating: "Rating",
	SortDuration: "Duration", SortViewed: "Last watched", SortUnwatched: "Unwatched episodes",
}

func (f SortField) Label() string { return sortLabels[f] }

// SortFields are the orderings a section offers.
func SortFields(k media.Kind) []SortField {
	if k == media.Show {
		return []SortField{SortTitle, SortAdded, SortYear, SortRating, SortViewed, SortUnwatched}
	}
	return []SortField{SortTitle, SortAdded, SortYear, SortRating, SortDuration, SortViewed}
}

// Spec is a field and a direction, written "added:desc" in the config.
type Spec struct {
	Field SortField
	Desc  bool
}

// NewSpec is f in its natural direction: titles and durations ascending,
// everything else newest / highest first.
func NewSpec(f SortField) Spec { return Spec{f, f != SortTitle && f != SortDuration} }

func (s Spec) String() string {
	if s.Desc {
		return string(s.Field) + ":desc"
	}
	return string(s.Field) + ":asc"
}

func (s Spec) Arrow() string {
	if s.Desc {
		return "↓"
	}
	return "↑"
}

// ParseSpec reads a config value, falling back to title order.
func ParseSpec(v string, k media.Kind) Spec {
	field, dir, _ := strings.Cut(strings.ToLower(strings.TrimSpace(v)), ":")
	if !slices.Contains(SortFields(k), SortField(field)) {
		return NewSpec(SortTitle)
	}
	s := NewSpec(SortField(field))
	switch dir {
	case "asc":
		s.Desc = false
	case "desc":
		s.Desc = true
	}
	return s
}

// Sort orders entries in place. Ties, and entries missing the value, fall
// back to the title; missing values go last whichever way it runs.
func Sort(in []Entry, s Spec) {
	type keyed struct {
		e     Entry
		title string
	}
	ks := make([]keyed, len(in))
	for i, e := range in {
		ks[i] = keyed{e, fold(cmp.Or(e.SortTitle, e.Title))}
	}
	slices.SortStableFunc(ks, func(a, b keyed) int {
		c, missing := compare(a.e, b.e, s.Field)
		if s.Field == SortTitle {
			c = cmp.Compare(a.title, b.title)
		}
		if s.Desc && !missing {
			c = -c
		}
		return cmp.Or(c, cmp.Compare(a.title, b.title), cmp.Compare(a.e.Key, b.e.Key))
	})
	for i, k := range ks {
		in[i] = k.e
	}
}

func compare(a, b Entry, f SortField) (c int, missing bool) {
	last := func(aMissing, bMissing bool) (int, bool) {
		switch {
		case aMissing && !bMissing:
			return 1, true
		case bMissing && !aMissing:
			return -1, true
		}
		return 0, false
	}
	switch f {
	case SortYear:
		if c, m := last(a.Year == 0, b.Year == 0); m {
			return c, true
		}
		return cmp.Or(cmp.Compare(a.Year, b.Year), cmp.Compare(a.Released, b.Released)), false
	case SortAdded:
		if c, m := last(a.AddedAt.IsZero(), b.AddedAt.IsZero()); m {
			return c, true
		}
		return a.AddedAt.Compare(b.AddedAt), false
	case SortRating:
		if c, m := last(a.Rating == 0, b.Rating == 0); m {
			return c, true
		}
		return cmp.Compare(a.Rating, b.Rating), false
	case SortDuration:
		if c, m := last(a.Duration == 0, b.Duration == 0); m {
			return c, true
		}
		return cmp.Compare(a.Duration, b.Duration), false
	case SortViewed:
		if c, m := last(a.LastViewedAt.IsZero(), b.LastViewedAt.IsZero()); m {
			return c, true
		}
		return a.LastViewedAt.Compare(b.LastViewedAt), false
	case SortUnwatched:
		return cmp.Compare(a.Episodes-a.WatchedEp, b.Episodes-b.WatchedEp), false
	}
	return 0, false
}
