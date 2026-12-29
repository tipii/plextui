package library

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/tipii/plextui/internal/media"
)

// WatchFilter selects by watch state.
type WatchFilter int

const (
	Any WatchFilter = iota
	Unwatched
	InProgress
	Watched
)

func (w WatchFilter) String() string {
	return [...]string{"all", "unwatched", "in progress", "watched"}[w]
}

// Group is one dimension of the filter panel.
type Group int

const (
	ByWatch Group = iota
	ByGenre
	ByDecade
	ByRating
	ByContentRating
	ByResolution
)

// Groups lists them in the panel's order.
var Groups = []Group{ByWatch, ByGenre, ByDecade, ByRating, ByContentRating, ByResolution}

func (g Group) String() string {
	return [...]string{"Watch state", "Genre", "Decade", "Rating", "Certificate", "Resolution"}[g]
}

// Exclusive groups hold one choice at a time; others match any of several.
func (g Group) Exclusive() bool { return g == ByWatch || g == ByRating }

// Filter narrows a list. An entry must match the text and every group that
// has a selection; within a group, any selected value will do.
type Filter struct {
	Text string
	sel  map[Group][]string
}

// Active reports whether anything is filtered.
func (f Filter) Active() bool { return f.Text != "" || len(f.sel) > 0 }

// Has reports whether a value is selected.
func (f Filter) Has(g Group, v string) bool { return slices.Contains(f.sel[g], v) }

// Toggle returns f with a value switched on or off.
func (f Filter) Toggle(g Group, v string) Filter {
	next := map[Group][]string{}
	for k, vs := range f.sel {
		next[k] = slices.Clone(vs)
	}
	switch {
	case f.Has(g, v):
		next[g] = slices.DeleteFunc(next[g], func(s string) bool { return s == v })
	case g.Exclusive():
		next[g] = []string{v}
	default:
		next[g] = append(next[g], v)
	}
	if len(next[g]) == 0 {
		delete(next, g)
	}
	f.sel = next
	return f
}

// Watch is the selected watch state.
func (f Filter) Watch() WatchFilter {
	for _, w := range []WatchFilter{Unwatched, InProgress, Watched} {
		if f.Has(ByWatch, w.String()) {
			return w
		}
	}
	return Any
}

// WithWatch returns f with the watch state replaced.
func (f Filter) WithWatch(w WatchFilter) Filter {
	if cur := f.Watch(); cur != Any {
		f = f.Toggle(ByWatch, cur.String())
	}
	if w != Any {
		f = f.Toggle(ByWatch, w.String())
	}
	return f
}

// Chips describes the active filters, for the list heading.
func (f Filter) Chips() []string {
	var out []string
	if f.Text != "" {
		out = append(out, "“"+f.Text+"”")
	}
	for _, g := range Groups {
		if vs := f.sel[g]; len(vs) > 0 {
			out = append(out, strings.Join(vs, " or "))
		}
	}
	return out
}

// values are what an entry counts as in a group.
func values(e Entry, g Group) []string {
	one := func(s string) []string {
		if s == "" {
			return nil
		}
		return []string{s}
	}
	switch g {
	case ByWatch:
		switch e.State() {
		case InProgress: // started but not finished is still unwatched
			if e.Kind != media.Show && e.Watched() {
				return []string{InProgress.String(), Watched.String()}
			}
			return []string{Unwatched.String(), InProgress.String()}
		case Watched:
			return one(Watched.String())
		}
		return one(Unwatched.String())
	case ByGenre:
		return e.Genres
	case ByDecade:
		if e.Year > 0 {
			return one(fmt.Sprintf("%ds", e.Year/10*10))
		}
	case ByRating:
		var out []string
		for _, n := range []int{9, 8, 7, 6, 5} {
			if e.Rating >= float64(n) {
				out = append(out, fmt.Sprintf("%d+", n))
			}
		}
		return out
	case ByContentRating:
		return one(e.ContentRating)
	case ByResolution:
		return one(e.Resolution)
	}
	return nil
}

func (f Filter) match(e Entry, skip Group) bool {
	for g, want := range f.sel {
		if g == skip {
			continue
		}
		if !slices.ContainsFunc(values(e, g), func(v string) bool { return slices.Contains(want, v) }) {
			return false
		}
	}
	if f.Text == "" {
		return true
	}
	hay := fold(e.Title)
	if e.Year > 0 {
		hay += fmt.Sprintf(" %d", e.Year)
	}
	for _, w := range strings.Fields(fold(f.Text)) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// Apply returns the entries that match, in their given order.
func (f Filter) Apply(in []Entry) []Entry {
	if !f.Active() {
		return in
	}
	var out []Entry
	for _, e := range in {
		if f.match(e, -1) {
			out = append(out, e)
		}
	}
	return out
}

// Option is one value of a group, with how many entries selecting it gives.
type Option struct {
	Group    Group
	Value    string
	Count    int
	Selected bool
}

// Options lists the values worth offering for entries. Each group is
// counted with the other groups' selections applied, so the numbers are
// what you'd get. Selected values are listed even at zero.
func (f Filter) Options(in []Entry) []Option {
	var out []Option
	for _, g := range Groups {
		n := map[string]int{}
		for _, v := range f.sel[g] {
			n[v] = 0
		}
		for _, e := range in {
			ok := f.match(e, g)
			for _, v := range values(e, g) {
				if ok {
					n[v]++
				} else {
					n[v] += 0 // offered, so the panel doesn't jump around
				}
			}
		}
		var opts []Option
		for v, c := range n {
			opts = append(opts, Option{g, v, c, f.Has(g, v)})
		}
		slices.SortFunc(opts, func(a, b Option) int {
			switch g {
			case ByWatch:
				rank := []string{Unwatched.String(), InProgress.String(), Watched.String()}
				return cmp.Compare(slices.Index(rank, a.Value), slices.Index(rank, b.Value))
			case ByDecade, ByRating:
				return cmp.Compare(b.Value, a.Value)
			case ByResolution:
				return cmp.Compare(lines(b.Value), lines(a.Value))
			}
			return cmp.Compare(a.Value, b.Value)
		})
		if len(opts) > 1 || len(f.sel[g]) > 0 {
			out = append(out, opts...)
		}
	}
	return out
}

func lines(res string) int {
	switch res {
	case "4K":
		return 2160
	case "SD":
		return 1
	}
	var n int
	_, _ = fmt.Sscanf(res, "%d", &n)
	return n
}

// fold lower-cases s and drops accents, so "amelie" finds "Amélie".
func fold(s string) string {
	ascii := true
	for i := range len(s) {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if !ascii {
		s = strings.Map(func(r rune) rune {
			if unicode.Is(unicode.Mn, r) {
				return -1
			}
			return r
		}, norm.NFD.String(s))
	}
	return strings.ToLower(s)
}
