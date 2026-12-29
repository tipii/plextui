package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tipii/plextui/internal/library"
	"github.com/tipii/plextui/internal/media"
)

const (
	homeRowLimit = 30
	homeHeading  = 2 // a row's title and the gap after its cards
)

type homeRow struct {
	title   string
	entries []library.Entry
	resume  bool // enter plays from where it was left
	cursor  int
	left    int
}

type home struct {
	rows []homeRow
	row  int
	seed uint64
}

// rebuild recomputes the rows, keeping each cursor on its item.
func (h *home) rebuild(libs []*library.Library) {
	var rows []homeRow
	add := func(title string, es []library.Entry, resume bool) {
		if len(es) > 0 {
			rows = append(rows, homeRow{title: title, entries: es, resume: resume})
		}
	}
	add("Continue watching", library.ContinueWatching(libs, homeRowLimit), true)
	for _, l := range libs {
		add("Recently added · "+l.Section.Title, l.RecentlyAdded(homeRowLimit), false)
	}
	add("Unwatched picks", library.Picks(libs, h.seed, homeRowLimit), false)

	on := ""
	if h.row < len(h.rows) {
		on = h.rows[h.row].title
	}
	h.row = min(h.row, max(len(rows)-1, 0))
	for i := range rows {
		if rows[i].title == on {
			h.row = i
		}
		for _, old := range h.rows {
			if old.title != rows[i].title {
				continue
			}
			rows[i].left = old.left
			rows[i].cursor = min(old.cursor, len(rows[i].entries)-1)
			for j, e := range rows[i].entries {
				if old.cursor > 0 && e.Key == old.entries[old.cursor].Key {
					rows[i].cursor = j
				}
			}
		}
	}
	h.rows = rows
}

func (h *home) selected() (library.Entry, bool) {
	if h.row >= len(h.rows) {
		return library.Entry{}, false
	}
	r := h.rows[h.row]
	return r.entries[r.cursor], true
}

func (m *Model) homeKey(k string) tea.Cmd {
	h := &m.home
	if h.row >= len(h.rows) {
		return nil
	}
	r := &h.rows[h.row]
	switch k {
	case "up", "k":
		h.row = max(h.row-1, 0)
	case "down", "j":
		h.row = min(h.row+1, len(h.rows)-1)
	case "left", "h":
		r.cursor = max(r.cursor-1, 0)
	case "right", "l":
		r.cursor = min(r.cursor+1, len(r.entries)-1)
	case "home", "g":
		r.cursor = 0
	case "end", "G":
		r.cursor = len(r.entries) - 1
	case "enter":
		e := r.entries[r.cursor]
		switch {
		case r.resume:
			return m.play(e.Key, resumeAuto)
		case e.Kind == media.Show:
			m.jump(e.Key)
		default:
			return m.play(e.Key, resumeAsk)
		}
	}
	return nil
}

// homeWindow is the rows and cards on screen.
func (m *Model) homeWindow() (first, rows, cols int) {
	rowH := m.cardHeight() + homeHeading
	full := max(m.bodyHeight()/rowH, 1)
	first = max(min(m.home.row-full+1, len(m.home.rows)-full), 0)
	if m.home.row < first {
		first = m.home.row
	}
	return first, (m.bodyHeight() + rowH - 1) / rowH, m.gridCols()
}

func (m *Model) homeView() string {
	if len(m.home.rows) == 0 {
		return m.emptyText()
	}
	first, n, cols := m.homeWindow()
	var out []string
	for i := first; i < min(first+n, len(m.home.rows)); i++ {
		r := &m.home.rows[i]
		r.left = max(min(r.left, r.cursor), r.cursor-cols+1, 0)
		style := boldStyle
		if i == m.home.row {
			style = headerStyle
		}
		more := ""
		if len(r.entries) > cols {
			more = faintStyle.Render(fmt.Sprintf("  %d of %d", r.cursor+1, len(r.entries)))
		}
		out = append(out, " "+style.Render(r.title)+more)
		var cards []string
		for j := r.left; j < min(r.left+cols, len(r.entries)); j++ {
			e := r.entries[j]
			cards = append(cards, m.card(entryCard(e), i == m.home.row && j == r.cursor))
		}
		out = append(out, lipgloss.JoinHorizontal(lipgloss.Top, cards...), "")
	}
	return strings.Join(out, "\n")
}

func left(it media.Item) string {
	if it.Duration <= it.ViewOffset {
		return "in progress"
	}
	return runtime(max(it.Duration-it.ViewOffset, time.Minute)) + " left"
}

// posterOf is the upright artwork for an item: an episode's own is a still.
func posterOf(it media.Item) string {
	if it.Kind == media.Episode {
		if it.ShowThumb != "" {
			return it.ShowThumb
		}
		return it.SeasonThumb
	}
	return it.Thumb
}
