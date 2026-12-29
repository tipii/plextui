package tui

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/NimbleMarkets/ntcharts/v2/picture"
	"github.com/charmbracelet/x/ansi"

	"github.com/tipii/plextui/internal/library"
	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/textutil"
)

// Every screen is a title, a gap, the body, two rows for what's playing
// and the footer.
const (
	chromeRows   = 5
	headingRows  = 2 // the list's heading and the gap under it
	paneWidth    = 40
	paneMinWidth = 100 // narrower terminals get the list alone
)

func (m *Model) bodyHeight() int { return max(m.height-chromeRows, 1) }
func (m *Model) listRows() int   { return max(m.bodyHeight()-headingRows, 1) }

func (m *Model) gridCols() int { return max(m.width/m.cardWidth(), 1) }
func (m *Model) gridRows() int { return max(m.listRows()/m.cardHeight(), 1) }

func (m *Model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true
	v.WindowTitle = "plextui"
	if m.width == 0 {
		return v
	}
	var path []string
	body := ""
	switch m.screen {
	case screenHome:
		path, body = []string{"Home"}, m.homeView()
	case screenSettings:
		path, body = []string{"Settings"}, m.settingsView()
	default:
		for _, f := range m.frames[min(1, len(m.frames)-1):] {
			path = append(path, f.title)
		}
		body = m.libraryView()
	}
	if m.serverName != "" {
		path = append([]string{m.serverName}, path...)
	}
	title := headerStyle.Render("plextui") + "  " + faintStyle.Render(strings.Join(path, " / "))
	out := strings.Join([]string{
		ansi.Truncate(title, m.width, "…"), "",
		fit(body, m.width, m.bodyHeight()),
		fit(m.playingView(), m.width, 2),
		m.footer(),
	}, "\n")
	if m.modal != nil {
		out = m.overlay(out, m.modal.view(m))
	}
	v.SetContent(out)
	return v
}

// fit makes s exactly h lines, none wider than w, so nothing can push the
// rows under it off the screen.
func fit(s string, w, h int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for i, l := range lines {
		if lipgloss.Width(l) > w {
			lines[i] = ansi.Truncate(l, w, "")
		}
	}
	return strings.Join(lines, "\n") + strings.Repeat("\n", h-len(lines))
}

func (m *Model) overlay(bg, box string) string {
	// Kitty images are encoded in the text's colors: dimming would break them.
	if m.art.mode != picture.PictureKitty {
		bg = faintStyle.Render(ansi.Strip(bg))
	}
	x, y := max((m.width-lipgloss.Width(box))/2, 0), max((m.height-lipgloss.Height(box))/2, 0)
	return lipgloss.NewCompositor(lipgloss.NewLayer(bg), lipgloss.NewLayer(box).X(x).Y(y).Z(1)).Render()
}

// emptyText says why there's nothing to show.
func (m *Model) emptyText() string {
	switch {
	case m.backend == nil:
		return faintStyle.Render("No server set up yet: press , to sign in with Plex.")
	case m.connErr != nil:
		return errStyle.Render("Can't reach the server: "+m.connErr.Error()) + "\n\n" +
			faintStyle.Render("Trying again every minute; R tries now.")
	case m.syncing != nil || !m.checked:
		return faintStyle.Render("Reading your libraries for the first time…")
	case m.syncErr != nil:
		return errStyle.Render("Reading the library failed: " + m.syncErr.Error())
	case len(m.sections) == 0:
		return faintStyle.Render("This server has no movie or TV libraries.")
	}
	return faintStyle.Render("Nothing here.")
}

func (m *Model) libraryView() string {
	f := m.frame()
	head := m.heading()
	if len(m.rows) == 0 {
		msg := m.emptyText()
		if len(m.base) > 0 {
			msg = faintStyle.Render("Nothing matches. F clears the filters.")
		}
		return head + "\n\n" + msg
	}
	if m.grid() {
		return head + "\n\n" + m.gridView()
	}
	w, pane := m.width, m.hasPane()
	if pane {
		w -= paneWidth + 3
	}
	var lines []string
	for i := f.top; i < min(f.top+m.listRows(), len(m.rows)); i++ {
		lines = append(lines, m.line(m.rows[i], i == f.cursor, w))
	}
	list := strings.Join(lines, "\n")
	if pane {
		list = lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(w+3).Render(list),
			fit(m.pane(), paneWidth, m.listRows()))
	}
	return head + "\n\n" + list
}

func (m *Model) hasPane() bool {
	return m.width >= paneMinWidth && m.frame().level != levelLibraries && !m.grid()
}

// heading names the list, its order and its filters, with the count they
// leave: a filtered list always says so.
func (m *Model) heading() string {
	f := m.frame()
	if m.typing {
		return headerStyle.Render("Filter: ") + m.input.View() + faintStyle.Render(fmt.Sprintf("  %d of %d", len(m.rows), len(m.base)))
	}
	title := map[level]string{levelLibraries: "Libraries", levelSeasons: "Seasons", levelEpisodes: "Episodes"}[f.level]
	if f.level == levelItems {
		title = f.title
		if l := m.frameLib(); l != nil {
			s := m.sortSpec(l.Section.Kind)
			title += " · " + strings.ToLower(s.Field.Label()) + " " + s.Arrow()
		}
	}
	out := headerStyle.Render(title)
	if m.base == nil {
		return out
	}
	if !f.filter.Active() {
		return out + faintStyle.Render(fmt.Sprintf("  %d", len(m.base)))
	}
	for _, c := range f.filter.Chips() {
		out += " " + lipgloss.NewStyle().Reverse(true).Foreground(accent).Render(" "+c+" ")
	}
	return out + faintStyle.Render(fmt.Sprintf("  %d of %d", len(m.rows), len(m.base)))
}

func glyph(s library.WatchFilter) string {
	switch s {
	case library.Watched:
		return "✓"
	case library.InProgress:
		return "◐"
	}
	return " "
}

// line is one list row: mark, title, then columns on the right.
func (m *Model) line(r row, sel bool, w int) string {
	mark, title := " ", ""
	var cols []string
	col := func(width int, s string) { cols = append(cols, fmt.Sprintf("%*s", width, s)) }
	switch {
	case r.sec != nil:
		title = r.sec.Title
		if l := m.libByUUID(r.sec.UUID); l != nil {
			col(14, fmt.Sprintf("%d %ss", len(l.Entries()), r.sec.Kind))
			col(18, "synced "+ago(l.SyncedAt))
		} else {
			col(14, "not synced yet")
		}
	case r.season != nil:
		s := r.season
		title = s.Title
		switch {
		case s.Watched == s.Episodes:
			mark = "✓"
		case s.Watched+s.Started > 0:
			mark = "◐"
		}
		col(8, fmt.Sprintf("%d/%d", s.Watched, s.Episodes))
	default:
		e := r.entry
		mark, title = glyph(e.State()), e.Title
		switch e.Kind {
		case media.Episode:
			title = fmt.Sprintf("%2d. %s", e.Index, title)
			col(4, percent(e.Item))
			col(10, e.Released)
			col(5, e.Resolution)
			col(5, runtime(e.Duration))
		case media.Show:
			col(4, year(e.Year))
			col(4, rating(e.Rating))
			col(8, fmt.Sprintf("%d/%d", e.WatchedEp, e.Episodes))
		default:
			col(4, percent(e.Item))
			col(4, year(e.Year))
			col(4, rating(e.Rating))
			col(5, e.Resolution)
			col(5, runtime(e.Duration))
		}
	}
	right := strings.Join(cols, "  ")
	if w < 60 && len(cols) > 0 { // no room for more than one column
		right = cols[len(cols)-1]
	}
	room := max(w-lipgloss.Width(right)-6, 1)
	title = ansi.Truncate(textutil.SafeText(title), room, "…")
	if m.np != nil && r.key == m.np.item.Key {
		title = playStyle.Render("▶ " + ansi.Truncate(title, max(room-2, 1), "…"))
	} else if sel {
		title = headerStyle.Render(title)
	}
	bar := "  "
	if sel {
		bar = accentStyle.Render("│ ")
	}
	pad := strings.Repeat(" ", max(room-lipgloss.Width(title), 0))
	return bar + accentStyle.Render(mark) + " " + title + pad + "  " + faintStyle.Render(right)
}

func year(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprint(n)
}

func rating(r float64) string {
	if r == 0 {
		return ""
	}
	return fmt.Sprintf("%.1f", r)
}

func percent(it media.Item) string {
	if !it.InProgress() || it.Duration == 0 {
		return ""
	}
	return fmt.Sprintf("%d%%", int(100*it.ViewOffset/it.Duration))
}

func (m *Model) gridView() string {
	f, cols := m.frame(), m.gridCols()
	// The last row may be cut off by the bottom, like any scrolled view.
	rows := (m.listRows() + m.cardHeight() - 1) / m.cardHeight()
	var out []string
	for y := f.top; y < f.top+rows && y*cols < len(m.rows); y++ {
		var cards []string
		for i := y * cols; i < min((y+1)*cols, len(m.rows)); i++ {
			r := m.rows[i]
			info := cardInfo{}
			if r.season != nil {
				info = seasonCard(*r.season)
			} else {
				info = entryCard(*r.entry)
			}
			cards = append(cards, m.card(info, i == f.cursor))
		}
		out = append(out, lipgloss.JoinHorizontal(lipgloss.Top, cards...))
	}
	return strings.Join(out, "\n")
}

func rowPoster(r row) string {
	switch {
	case r.season != nil:
		return r.season.Thumb
	case r.entry != nil:
		return posterOf(r.entry.Item)
	}
	return ""
}

// paneArt is the picture beside the list.
func (m *Model) paneArt() artID {
	r, ok := m.selected()
	if !ok || !m.hasPane() {
		return artID{}
	}
	if r.entry != nil && r.entry.Kind == media.Episode && r.entry.Thumb != "" {
		return artID{r.entry.Thumb, stillPane}
	}
	return artID{rowPoster(r), posterPane}
}

func (m *Model) pane() string {
	r, ok := m.selected()
	if !ok {
		return ""
	}
	var parts []string
	if m.art.enabled {
		parts = append(parts, m.art.view(m.paneArt()), "")
	}
	it := media.Item{}
	var facts []string
	if r.entry != nil {
		it = r.entry.Item
		facts = factsOf(*r.entry)
	} else {
		_, it, _ = m.find(m.frame().show)
		it.Title = r.season.Title
		facts = []string{fmt.Sprintf("%d of %d watched", r.season.Watched, r.season.Episodes)}
	}
	parts = append(parts, wrap(boldStyle, it.Title, paneWidth), wrap(faintStyle, strings.Join(facts, " · "), paneWidth))
	if len(it.Genres) > 0 {
		parts = append(parts, wrap(faintStyle, strings.Join(it.Genres, ", "), paneWidth))
	}
	if it.Summary != "" {
		parts = append(parts, "", wrap(lipgloss.NewStyle(), it.Summary, paneWidth))
	}
	return strings.Join(parts, "\n")
}

func wrap(s lipgloss.Style, text string, w int) string {
	return s.Width(w).Render(textutil.SafeText(textutil.ReflowParagraphs(text)))
}

func factsOf(e library.Entry) []string {
	var out []string
	add := func(s string) {
		if s != "" {
			out = append(out, s)
		}
	}
	if e.Kind == media.Episode {
		add(episodeCode(e.Item))
		add(e.Released)
	} else {
		add(year(e.Year))
	}
	add(runtime(e.Duration))
	add(e.ContentRating)
	add(e.Resolution)
	if e.Rating > 0 {
		add("★ " + rating(e.Rating))
	}
	if e.Kind == media.Show {
		add(fmt.Sprintf("%d of %d watched", e.WatchedEp, e.Episodes))
	} else if e.Item.InProgress() {
		add(left(e.Item))
	} else if e.Watched() {
		add("watched")
	}
	return out
}

// wantArt fetches the pictures on screen.
func (m *Model) wantArt() tea.Cmd {
	if m.width == 0 {
		return nil
	}
	var ids []artID
	add := func(path string) { ids = append(ids, artID{path, m.poster()}) }
	switch {
	case m.screen == screenHome:
		first, n, cols := m.homeWindow()
		for i := first; i < min(first+n, len(m.home.rows)); i++ {
			r := m.home.rows[i]
			lo := max(min(r.left, r.cursor), r.cursor-cols+1, 0)
			for j := lo; j < min(lo+cols+1, len(r.entries)); j++ { // and one ahead
				add(posterOf(r.entries[j].Item))
			}
		}
	case m.screen == screenLibrary && m.grid():
		cols := m.gridCols()
		lo := m.frame().top * cols
		for i := lo; i < min(lo+(m.gridRows()+2)*cols, len(m.rows)); i++ {
			add(rowPoster(m.rows[i]))
		}
	case m.screen == screenLibrary:
		ids = append(ids, m.paneArt())
	}
	return m.art.want(ids)
}

func (m *Model) playingView() string {
	if m.np == nil {
		return faintStyle.Render("— nothing playing —")
	}
	st := m.player.State()
	if st.ID != m.np.id || st.Duration == 0 {
		return playStyle.Render("▶ " + m.np.label() + "  opening…")
	}
	info := fmt.Sprintf("  %s / %s", clock(st.Position), clock(st.Duration))
	switch {
	case st.Paused:
		info += "  paused"
	case st.Buffering:
		info += "  buffering…"
	}
	if st.Muted {
		info += "  muted"
	} else if st.Volume != 100 {
		info += fmt.Sprintf("  vol %.0f%%", st.Volume)
	}
	if st.Skip != "" {
		info += "  S: skip " + st.Skip
	}
	name := ansi.Truncate("▶ "+textutil.SafeText(m.np.label()), max(m.width-lipgloss.Width(info), 10), "…")
	done := min(int(float64(m.width)*float64(st.Position)/float64(st.Duration)), m.width)
	return playStyle.Render(name+info) + "\n" + accentStyle.Render(strings.Repeat("━", max(done, 0))) +
		lipgloss.NewStyle().Foreground(muted).Render(strings.Repeat("─", max(m.width-done, 0)))
}

// footer is the keys that matter here, or a message; and on the right,
// always, how current what's on screen is.
func (m *Model) footer() string {
	right := m.freshness()
	room := max(m.width-lipgloss.Width(right)-2, 0)
	var text string
	switch {
	case m.toast != "" && m.toastErr:
		text = errStyle.Render(ansi.Truncate(m.toast, room, "…"))
	case m.toast != "":
		text = ansi.Truncate(m.toast, room, "…")
	default:
		text = faintStyle.Render(ansi.Truncate(m.hints(), room, "…"))
	}
	return ansi.Truncate(text+strings.Repeat(" ", max(m.width-lipgloss.Width(text)-lipgloss.Width(right), 0))+right, m.width, "")
}

func (m *Model) hints() string {
	switch {
	case m.screen == screenSettings:
		return "enter change · R refresh libraries · C clear posters · esc close"
	case m.typing:
		return "enter keep filter · esc clear"
	case m.screen == screenHome:
		return "? help · enter play/open · s search · tab library · i info · w watched"
	case m.base != nil:
		return "? help · / filter · f filters · u unwatched · o sort · v view · i info · w watched"
	}
	return "? help · enter open · esc back · s search · tab home"
}

func (m *Model) freshness() string {
	var oldest time.Time
	for _, l := range m.libs {
		if oldest.IsZero() || l.SyncedAt.Before(oldest) {
			oldest = l.SyncedAt
		}
	}
	age := "nothing synced"
	if !oldest.IsZero() {
		age = "synced " + ago(oldest)
	}
	switch {
	case m.backend == nil:
		return ""
	case m.connErr != nil:
		return errStyle.Render("offline · " + age)
	case m.syncing != nil:
		s := "syncing " + m.syncing.sec.Title
		if n, of := m.syncing.done.Load(), m.syncing.total.Load(); of > 0 {
			s += fmt.Sprintf(" %d/%d", n, of)
		}
		return faintStyle.Render(s)
	case m.syncErr != nil:
		return errStyle.Render("sync failed · " + age)
	case !m.checked:
		return faintStyle.Render("connecting · " + age)
	}
	return faintStyle.Render(cmp.Or(age, ""))
}
