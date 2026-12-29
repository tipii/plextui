package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tipii/plextui/internal/library"
	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/textutil"
)

// modal is a box over the screen that takes all input while it's open.
type modal interface {
	key(m *Model, msg tea.KeyPressMsg) tea.Cmd
	view(m *Model) string
}

// box frames lines, w wide outside and h lines tall inside.
func box(w, h int, title string, lines []string) string {
	inner := w - 4
	return modalStyle.Width(w).Render(fit(title+"\n"+strings.Join(lines, "\n"), inner, h+1))
}

func (m *Model) modalSize(maxW int) (w, h int) {
	return max(min(m.width-4, maxW), 24), max(m.height*7/10-3, 4)
}

// window is the part of n lines to show, h at a time, with cursor in it.
func window(cursor, n, h int) (from, to int) {
	from = max(min(cursor-h/2, n-h), 0)
	return from, min(from+h, n)
}

func moveKey(k string, cursor, n, page int) int {
	switch k {
	case "up", "k", "ctrl+p":
		cursor--
	case "down", "j", "ctrl+n":
		cursor++
	case "pgup":
		cursor -= page
	case "pgdown":
		cursor += page
	case "home", "g":
		cursor = 0
	case "end", "G":
		cursor = n - 1
	}
	return max(min(cursor, n-1), 0)
}

// --- filters ---

type filterModal struct{ cursor int }

func (d *filterModal) key(m *Model, msg tea.KeyPressMsg) tea.Cmd {
	f := m.frame()
	opts := f.filter.Options(m.base)
	switch k := msg.String(); k {
	case "esc", "f", "q":
		m.modal = nil
	case "c", "F":
		f.filter = library.Filter{Text: f.filter.Text}
		m.rebuild()
	case "space", "enter", "x":
		if d.cursor < len(opts) {
			o := opts[d.cursor]
			f.filter = f.filter.Toggle(o.Group, o.Value)
			m.rebuild()
			// Stay on the same option if the list changed around it.
			for i, n := range f.filter.Options(m.base) {
				if n.Group == o.Group && n.Value == o.Value {
					d.cursor = i
				}
			}
		}
	case "right", "l", "tab": // the next group
		for i := d.cursor; i < len(opts); i++ {
			if opts[i].Group != opts[d.cursor].Group {
				d.cursor = i
				break
			}
		}
	case "left", "h", "shift+tab": // the start of this group, or the one before
		i := d.cursor - 1
		for i > 0 && opts[i-1].Group == opts[i].Group {
			i--
		}
		d.cursor = max(i, 0)
	default:
		d.cursor = moveKey(k, d.cursor, len(opts), 10)
	}
	return nil
}

func (d *filterModal) view(m *Model) string {
	f := m.frame()
	w, h := m.modalSize(52)
	opts := f.filter.Options(m.base)
	d.cursor = max(min(d.cursor, len(opts)-1), 0)
	var lines []string
	at := 0
	for i, o := range opts {
		if i == 0 || opts[i-1].Group != o.Group {
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, faintStyle.Render(o.Group.String()))
		}
		check := "○ "
		if !o.Group.Exclusive() {
			check = "☐ "
		}
		if o.Selected {
			check = accentStyle.Render("● ")
			if !o.Group.Exclusive() {
				check = accentStyle.Render("☑ ")
			}
		}
		n := fmt.Sprint(o.Count)
		name := ansi.Truncate(o.Value, w-14, "…")
		pad := strings.Repeat(" ", max(w-10-lipgloss.Width(name)-len(n), 1))
		if i == d.cursor {
			at = len(lines)
			name = headerStyle.Render(name)
		}
		lines = append(lines, "  "+check+name+pad+faintStyle.Render(n))
	}
	from, to := window(at, len(lines), h-2)
	lines = lines[from:to]
	for len(lines) < h-2 {
		lines = append(lines, "")
	}
	note := "space select · tab next group · c clear"
	if l := m.frameLib(); l != nil && l.GenresPartial {
		note = "genres are incomplete: the server didn't list them all"
	}
	lines = append(lines, "", faintStyle.Render(note))
	title := headerStyle.Render("Filters") + faintStyle.Render(fmt.Sprintf("  %d of %d", len(m.rows), len(m.base)))
	return box(w, h, title, lines)
}

// --- sorting ---

type sortModal struct {
	kind   media.Kind
	cursor int
}

func newSortModal(k media.Kind, cur library.Spec) *sortModal {
	d := &sortModal{kind: k}
	for i, f := range library.SortFields(k) {
		if f == cur.Field {
			d.cursor = i
		}
	}
	return d
}

func (d *sortModal) key(m *Model, msg tea.KeyPressMsg) tea.Cmd {
	fields := library.SortFields(d.kind)
	switch k := msg.String(); k {
	case "esc", "o", "q":
		m.modal = nil
	case "enter", "space":
		spec, cur := library.NewSpec(fields[d.cursor]), m.sortSpec(d.kind)
		if spec.Field == cur.Field { // picking it again turns it around
			spec.Desc = !cur.Desc
		}
		if d.kind == media.Show {
			m.cfg.SortShow = spec.String()
		} else {
			m.cfg.SortMovie = spec.String()
		}
		m.saveConfig()
		m.modal = nil
		m.frame().key, m.frame().cursor = "", 0
		m.rebuild()
	default:
		d.cursor = moveKey(k, d.cursor, len(fields), len(fields))
	}
	return nil
}

func (d *sortModal) view(m *Model) string {
	cur := m.sortSpec(d.kind)
	var lines []string
	for i, f := range library.SortFields(d.kind) {
		line := "  " + f.Label()
		if f == cur.Field {
			line += " " + cur.Arrow()
		}
		if i == d.cursor {
			line = accentStyle.Render("│ ") + headerStyle.Render(strings.TrimSpace(line))
		}
		lines = append(lines, line)
	}
	lines = append(lines, "", faintStyle.Render("enter apply, again to reverse"))
	return box(36, len(lines), headerStyle.Render("Sort by"), lines)
}

// --- search ---

type searchModal struct {
	field  textinput.Model
	kind   int
	cursor int
	hits   []library.Hit
}

var searchKinds = []struct {
	label string
	kind  media.Kind
}{{"All", ""}, {"Movies", media.Movie}, {"Shows", media.Show}, {"Episodes", media.Episode}}

func (m *Model) openSearch() tea.Cmd {
	d := &searchModal{field: textinput.New()}
	d.field.Prompt = "› "
	d.field.Placeholder = "title, or show and episode"
	w, _ := m.modalSize(90)
	d.field.SetWidth(w - 8)
	m.modal = d
	return d.field.Focus()
}

func (d *searchModal) run(m *Model) {
	d.cursor = 0
	d.hits = library.Search(m.libs, d.field.Value(), searchKinds[d.kind].kind, 100)
}

func (d *searchModal) input(m *Model, msg tea.Msg) tea.Cmd {
	before := d.field.Value()
	var cmd tea.Cmd
	d.field, cmd = d.field.Update(msg)
	if d.field.Value() != before {
		d.run(m)
	}
	return cmd
}

func (d *searchModal) key(m *Model, msg tea.KeyPressMsg) tea.Cmd {
	switch k := msg.String(); k {
	case "esc":
		m.modal = nil
	case "tab":
		d.kind = (d.kind + 1) % len(searchKinds)
		d.run(m)
	case "enter":
		if d.cursor < len(d.hits) {
			m.modal = nil
			m.jump(d.hits[d.cursor].Key)
		}
	case "up", "down", "pgup", "pgdown", "ctrl+n", "ctrl+p":
		d.cursor = moveKey(k, d.cursor, len(d.hits), 10)
	default:
		return d.input(m, msg)
	}
	return nil
}

func (d *searchModal) view(m *Model) string {
	w, h := m.modalSize(90)
	title := headerStyle.Render("Search") + " "
	for i, k := range searchKinds {
		style := faintStyle
		if i == d.kind {
			style = headerStyle
		}
		title += " " + style.Render(k.label)
	}
	lines := []string{d.field.View(), ""}
	from, to := window(d.cursor, len(d.hits), h-2)
	for i := from; i < to; i++ {
		e := d.hits[i].Entry
		name, extra := textutil.SafeText(e.Title), year(e.Year)
		if e.Kind == media.Episode {
			extra = e.ShowTitle + " " + episodeCode(e.Item)
		}
		kind := fmt.Sprintf("%-8s", e.Kind)
		name = ansi.Truncate(name, max(w-20, 8), "…")
		bar := "  "
		if i == d.cursor {
			bar, name = accentStyle.Render("│ "), headerStyle.Render(name)
		}
		lines = append(lines, bar+faintStyle.Render(kind)+glyph(e.State())+" "+name+faintStyle.Render("  "+extra))
	}
	if len(d.hits) == 0 && d.field.Value() != "" {
		lines = append(lines, faintStyle.Render("no matches"))
	}
	return box(w, h, title, lines)
}

// --- scrolling text: help and info ---

type textModal struct {
	title string
	lines func(w int) []string
	top   int
}

func (d *textModal) key(m *Model, msg tea.KeyPressMsg) tea.Cmd {
	w, h := m.modalSize(96)
	switch k := msg.String(); k {
	case "esc", "q", "?", "i", "enter":
		m.modal = nil
	default:
		d.top = moveKey(k, d.top, max(len(d.lines(w-4))-h+1, 1), h)
	}
	return nil
}

func (d *textModal) view(m *Model) string {
	w, h := m.modalSize(96)
	lines := d.lines(w - 4)
	h = min(h, len(lines))
	d.top = max(min(d.top, len(lines)-h), 0)
	title := headerStyle.Render(d.title)
	if d.top+h < len(lines) {
		title += faintStyle.Render("  ↓ more")
	}
	return box(w, h, title, lines[d.top:d.top+h])
}

func helpModal() *textModal {
	return &textModal{title: "Keys", lines: func(w int) []string {
		const colW = 44
		cols := max(w/colW, 1)
		var out []string
		for _, s := range helpSections {
			out = append(out, faintStyle.Render(s.title))
			rows := (len(s.keys) + cols - 1) / cols
			for r := range rows {
				line := ""
				for c := range cols {
					if i := c*rows + r; i < len(s.keys) {
						b := s.keys[i]
						cell := accentStyle.Render(b.key) + strings.Repeat(" ", max(10-lipgloss.Width(b.key), 1)) + b.desc
						line += cell + strings.Repeat(" ", max(colW-lipgloss.Width(cell), 1))
					}
				}
				out = append(out, line)
			}
			out = append(out, "")
		}
		return out[:len(out)-1]
	}}
}

type infoModal struct {
	textModal
	of     string
	item   media.Item
	detail *media.Detail
	err    error
}

type infoMsg struct {
	key    string
	detail *media.Detail
	err    error
}

func (d *infoModal) apply(msg infoMsg) { d.detail, d.err = msg.detail, msg.err }

// openInfo shows what the snapshot knows at once, and fetches the rest.
func (m *Model) openInfo() tea.Cmd {
	key, _, ok := m.current()
	if !ok {
		return nil
	}
	_, it, found := m.find(key)
	if !found { // a season: show its show
		key = m.frame().show
		if _, it, found = m.find(key); !found {
			return nil
		}
	}
	d := &infoModal{of: key, item: it}
	d.title = it.Title
	if it.Kind == media.Episode {
		d.title = it.ShowTitle + " · " + episodeCode(it) + " · " + it.Title
	}
	d.lines = d.body
	m.modal = d
	b := m.backend
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()
		det, err := b.Detail(ctx, key)
		return infoMsg{key, det, err}
	}
}

func (d *infoModal) body(w int) []string {
	it := d.item
	var out []string
	text := func(style lipgloss.Style, s string) {
		if s != "" {
			out = append(out, strings.Split(wrap(style, s, w), "\n")...)
		}
	}
	field := func(name string, vals []string) {
		if len(vals) > 0 {
			text(lipgloss.NewStyle(), name+": "+strings.Join(vals, ", "))
		}
	}
	if d.detail != nil && d.detail.Tagline != "" {
		text(faintStyle, d.detail.Tagline)
	}
	facts := factsOf(library.Entry{Item: it})
	if it.Kind == media.Show {
		facts = facts[:len(facts)-1] // counts aren't known here
	}
	text(faintStyle, strings.Join(facts, " · "))
	out = append(out, "")
	text(lipgloss.NewStyle(), it.Summary)
	out = append(out, "")
	field("Genres", it.Genres)
	switch {
	case d.err != nil:
		text(errStyle, "Couldn't get the rest from the server: "+d.err.Error())
	case d.detail == nil:
		text(faintStyle, "asking the server for more…")
	default:
		field("Director", d.detail.Directors)
		field("Writer", d.detail.Writers)
		field("Cast", d.detail.Cast[:min(len(d.detail.Cast), 12)])
		if d.detail.Studio != "" {
			field("Studio", []string{d.detail.Studio})
		}
		for _, v := range d.detail.Versions {
			line := v.Label
			if n := len(v.Subtitles); n > 0 {
				line += fmt.Sprintf(" · external subtitles: %d", n)
			}
			field("File", []string{line})
		}
	}
	return out
}

// --- prompts ---

type promptOption struct {
	label string
	do    func(*Model) tea.Cmd // nil just closes
}

type promptModal struct {
	title, text string
	options     []promptOption
	cursor      int
}

func (d *promptModal) key(m *Model, msg tea.KeyPressMsg) tea.Cmd {
	switch k := msg.String(); k {
	case "esc", "q":
		m.modal = nil
	case "enter", "space":
		m.modal = nil
		if do := d.options[d.cursor].do; do != nil {
			return do(m)
		}
	default:
		d.cursor = moveKey(k, d.cursor, len(d.options), 1)
	}
	return nil
}

func (d *promptModal) view(*Model) string {
	lines := []string{d.text, ""}
	for i, o := range d.options {
		if i == d.cursor {
			lines = append(lines, accentStyle.Render("│ ")+headerStyle.Render(o.label))
		} else {
			lines = append(lines, "  "+o.label)
		}
	}
	return box(50, len(lines), headerStyle.Render(ansi.Truncate(d.title, 46, "…")), lines)
}
