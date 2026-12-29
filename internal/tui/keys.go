package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tipii/plextui/internal/library"
	"github.com/tipii/plextui/internal/media"
)

type binding struct{ key, desc string }

var helpSections = []struct {
	title string
	keys  []binding
}{
	{"Browse", []binding{
		{"enter →", "open / play"}, {"esc ←", "back"}, {"↑ ↓ j k", "move"}, {"g G", "top / bottom"},
		{"pgup pgdn", "move a page"}, {"tab", "home / library"}, {"1–9", "go to a library"}, {"v", "list / posters"},
		{"i", "info: cast, files, plot"}, {"w", "mark watched / unwatched"}, {"t", "play the trailer"},
		{"P", "play the show's next episode"},
	}},
	{"Find", []binding{
		{"/", "filter this list as you type"}, {"f", "filters: genre, decade, …"}, {"u", "all / unwatched / in progress"},
		{"F", "clear the filters"}, {"o", "sort"}, {"s", "search every library"},
	}},
	{"Playback", []binding{
		{"space", "pause / resume"}, {"< >", "back / forward 10s"}, {"p n", "previous / next episode"},
		{"S", "skip the intro or credits"},
		{"- +", "volume"}, {"m", "mute"}, {"x", "stop"},
	}},
	{"App", []binding{
		{"R", "refresh from the server"}, {",", "settings"}, {"?", "this help"}, {"ctrl+q", "quit"},
	}},
}

func (m *Model) key(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	if k == "ctrl+c" || k == "ctrl+q" {
		return tea.Quit
	}
	switch {
	case m.modal != nil:
		return m.modal.key(m, msg)
	case m.typing:
		return m.typingKey(msg)
	case m.screen == screenSettings:
		return m.settingsKey(msg)
	}

	switch k {
	case "tab":
		if m.screen == screenHome {
			m.screen = screenLibrary
			m.rebuild()
		} else {
			m.screen = screenHome
		}
		return nil
	case ",":
		m.back, m.screen = m.screen, screenSettings
		return nil
	case "?":
		m.modal = helpModal()
		return nil
	case "s":
		return m.openSearch()
	case "R":
		return m.resync()
	case "i":
		return m.openInfo()
	case "w":
		return m.toggleWatched()
	case "t":
		if key, _, ok := m.current(); ok {
			return m.playTrailer(key)
		}
		return nil
	case "P":
		return m.playNextUp()
	}
	if len(k) == 1 && k >= "1" && k <= "9" {
		if i := int(k[0] - '1'); i < len(m.sections) {
			m.screen = screenLibrary
			m.frames = m.frames[:1]
			m.openSection(m.sections[i])
		}
		return nil
	}
	if cmd, ok := m.playbackKey(k); ok {
		return cmd
	}
	if m.screen == screenHome {
		return m.homeKey(k)
	}
	return m.libraryKey(k)
}

func (m *Model) openSection(s media.Section) {
	m.frames[0].key = s.UUID
	m.push(frame{level: levelItems, uuid: s.UUID, title: s.Title})
}

func (m *Model) libraryKey(k string) tea.Cmd {
	f := m.frame()
	cols, page := 1, m.listRows()
	if m.grid() {
		cols, page = m.gridCols(), m.gridRows()*m.gridCols()
		switch k {
		case "left", "h":
			m.moveTo(f.cursor - 1)
			return nil
		case "right", "l":
			m.moveTo(f.cursor + 1)
			return nil
		}
	}
	switch k {
	case "up", "k":
		if f.cursor >= cols {
			m.moveTo(f.cursor - cols)
		}
	case "down", "j":
		m.moveTo(f.cursor + cols)
	case "pgup", "ctrl+u":
		m.moveTo(f.cursor - page)
	case "pgdown", "ctrl+d":
		m.moveTo(f.cursor + page)
	case "home", "g":
		m.moveTo(0)
	case "end", "G":
		m.moveTo(len(m.rows) - 1)
	case "enter", "right", "l":
		return m.enter()
	case "esc":
		if f.filter.Text != "" {
			f.filter.Text = ""
			m.rebuild()
			return nil
		}
		m.pop()
	case "backspace", "left", "h":
		m.pop()
	case "v":
		if l := m.frameLib(); l != nil && (f.level == levelItems || f.level == levelSeasons) {
			v := m.viewSetting(l.Section.Kind)
			if *v == "grid" {
				*v = "list"
			} else {
				*v = "grid"
			}
			m.saveConfig()
			m.scroll()
		}
	case "/":
		if m.base == nil {
			return m.openSearch() // seasons and libraries: nothing to narrow
		}
		m.typing = true
		m.input.SetValue(f.filter.Text)
		m.input.CursorEnd()
		return m.input.Focus()
	case "f":
		if m.base != nil {
			m.modal = &filterModal{}
		}
	case "F":
		f.filter = library.Filter{}
		m.rebuild()
	case "u":
		if m.base != nil {
			next := map[library.WatchFilter]library.WatchFilter{library.Any: library.Unwatched, library.Unwatched: library.InProgress}
			f.filter = f.filter.WithWatch(next[f.filter.Watch()])
			m.rebuild()
		}
	case "o":
		if l := m.frameLib(); l != nil && f.level == levelItems {
			m.modal = newSortModal(l.Section.Kind, m.sortSpec(l.Section.Kind))
		}
	}
	return nil
}

func (m *Model) enter() tea.Cmd {
	r, ok := m.selected()
	if !ok {
		return nil
	}
	f := m.frame()
	switch {
	case r.sec != nil:
		m.openSection(*r.sec)
	case r.season != nil:
		m.push(seasonFrame(f.uuid, f.show, *r.season))
	case r.entry.Kind == media.Show:
		next := frame{level: levelSeasons, uuid: f.uuid, show: r.key, title: r.entry.Title}
		if up, ok := m.frameLib().NextUp(r.key); ok {
			next.key = up.SeasonKey
		}
		m.push(next)
		if len(m.frames) == 0 || m.frame().show != r.key {
			m.say("%s has no episodes", r.entry.Title)
		}
	default:
		return m.play(r.key, resumeAsk)
	}
	return nil
}

// typingKey edits the text filter, applying it on every keystroke.
func (m *Model) typingKey(msg tea.KeyPressMsg) tea.Cmd {
	f := m.frame()
	switch msg.String() {
	case "enter":
		m.typing = false
		m.input.Blur()
		return nil
	case "esc":
		m.typing = false
		m.input.Blur()
		f.filter.Text = ""
		m.rebuild()
		return nil
	case "up", "down", "pgup", "pgdown":
		return m.libraryKey(msg.String())
	}
	return m.forwardToInput(msg)
}

// forwardToInput sends msg to whichever text field is being edited.
func (m *Model) forwardToInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	if m.typing {
		m.input, cmd = m.input.Update(msg)
		if f := m.frame(); f.filter.Text != m.input.Value() {
			f.filter.Text = m.input.Value()
			// Typing starts from the best place: the first match.
			f.key, f.cursor = "", 0
			m.rebuild()
		}
		return cmd
	}
	if s, ok := m.modal.(*searchModal); ok {
		return s.input(m, msg)
	}
	if m.settings.editing {
		m.settings.field, cmd = m.settings.field.Update(msg)
		return cmd
	}
	return nil
}

func (m *Model) paste(msg tea.PasteMsg) tea.Cmd {
	msg.Content = strings.TrimSpace(msg.Content)
	return m.forwardToInput(msg)
}

type markedMsg struct {
	conn    int
	key     string
	title   string
	watched bool
	err     error
}

// toggleWatched marks the current item. A whole season or show asks first:
// it can't be undone episode by episode.
func (m *Model) toggleWatched() tea.Cmd {
	key, title, ok := m.current()
	if !ok || m.backend == nil {
		return nil
	}
	l := m.frameLib()
	if m.screen == screenHome {
		l, _, _ = m.find(key)
	}
	if l == nil {
		return nil
	}
	items := l.Playables(key)
	if len(items) == 0 {
		return nil
	}
	watched := false
	for _, it := range items {
		watched = watched || !it.Watched()
	}
	b, conn := m.backend, m.conn
	mark := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
		defer cancel()
		return markedMsg{conn, key, title, watched, b.SetWatched(ctx, key, watched)}
	}
	if len(items) == 1 {
		return mark
	}
	m.modal = &promptModal{
		title:   title,
		text:    fmt.Sprintf("Mark all %d episodes as %s?", len(items), watchedWord(watched)),
		options: []promptOption{{"Yes", func(*Model) tea.Cmd { return mark }}, {"No", nil}},
	}
	return nil
}

func watchedWord(w bool) string {
	if w {
		return "watched"
	}
	return "unwatched"
}

// applyMarked changes the snapshot only once the server has agreed.
func (m *Model) applyMarked(msg markedMsg) tea.Cmd {
	if msg.conn != m.conn {
		return nil
	}
	if msg.err != nil {
		m.fail(fmt.Errorf("couldn't mark %s: %w", msg.title, msg.err))
		return nil
	}
	for _, l := range m.libs {
		if len(l.Playables(msg.key)) > 0 {
			l.MarkWatched(msg.key, msg.watched)
		}
	}
	m.say("%s marked %s", msg.title, watchedWord(msg.watched))
	m.refresh()
	return m.wantArt()
}

func (m *Model) saveConfig() {
	if err := m.cfg.Save(); err != nil {
		m.fail(fmt.Errorf("couldn't save the settings: %w", err))
	}
}

// ago is a short age: "just now", "5m ago".
func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
