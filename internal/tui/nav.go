package tui

import (
	"github.com/tipii/plextui/internal/library"
	"github.com/tipii/plextui/internal/media"
)

type level int

const (
	levelLibraries level = iota
	levelItems           // a library's movies or shows
	levelSeasons
	levelEpisodes
)

// frame is one level of the browser. It stores what it's about, not the
// rows: those are always worked out afresh from the snapshot, so going
// back never shows an old state.
type frame struct {
	level  level
	uuid   string
	show   string
	season string
	title  string
	filter library.Filter

	cursor, top int
	key         string // the row under the cursor, to stay on it
}

// row is one line or card. Exactly one of sec, season and entry is set.
type row struct {
	key    string
	sec    *media.Section
	season *library.Season
	entry  *library.Entry
}

func (m *Model) frame() *frame { return &m.frames[len(m.frames)-1] }

func (m *Model) frameLib() *library.Library { return m.libByUUID(m.frame().uuid) }

// rebuild works out the current level's rows, keeping the cursor on the
// same item if it's still there. Levels whose show or library is gone are
// closed.
func (m *Model) rebuild() {
	for len(m.frames) > 1 {
		f := m.frame()
		l := m.libByUUID(f.uuid)
		if l == nil && !m.hasSection(f.uuid) || f.show != "" && len(l.Episodes(f.show, f.season)) == 0 {
			m.frames = m.frames[:len(m.frames)-1]
			continue
		}
		break
	}
	f := m.frame()
	m.rows, m.base = nil, nil
	l := m.libByUUID(f.uuid)
	switch f.level {
	case levelLibraries:
		for i := range m.sections {
			m.rows = append(m.rows, row{key: m.sections[i].UUID, sec: &m.sections[i]})
		}
	case levelSeasons:
		for _, s := range l.Seasons(f.show) {
			m.rows = append(m.rows, row{key: s.Key, season: &s})
		}
	case levelItems, levelEpisodes:
		if f.level == levelItems {
			m.base = l.Entries()
			if l != nil {
				library.Sort(m.base, m.sortSpec(l.Section.Kind))
			}
		} else {
			m.base = l.Episodes(f.show, f.season)
		}
		for _, e := range f.filter.Apply(m.base) {
			m.rows = append(m.rows, row{key: e.Key, entry: &e})
		}
	}
	if f.key != "" {
		for i, r := range m.rows {
			if r.key == f.key {
				f.cursor = i
				break
			}
		}
	}
	m.moveTo(f.cursor)
}

func (m *Model) hasSection(uuid string) bool {
	for _, s := range m.sections {
		if s.UUID == uuid {
			return true
		}
	}
	return false
}

func (m *Model) sortSpec(k media.Kind) library.Spec {
	if k == media.Show {
		return library.ParseSpec(m.cfg.SortShow, k)
	}
	return library.ParseSpec(m.cfg.SortMovie, k)
}

// moveTo puts the cursor on row i, within bounds, and scrolls to it.
func (m *Model) moveTo(i int) {
	f := m.frame()
	f.cursor = max(min(i, len(m.rows)-1), 0)
	f.key = ""
	if len(m.rows) > 0 {
		f.key = m.rows[f.cursor].key
	}
	m.scroll()
}

// scroll keeps the cursor in view, moving as little as possible.
func (m *Model) scroll() {
	f := m.frame()
	cols, visible := 1, m.listRows()
	if m.grid() {
		cols, visible = m.gridCols(), m.gridRows()
	}
	line, lines := f.cursor/cols, (len(m.rows)+cols-1)/cols
	f.top = max(min(f.top, line, lines-visible), 0)
	if line >= f.top+visible {
		f.top = line - visible + 1
	}
}

func (m *Model) selected() (row, bool) {
	if f := m.frame(); f.cursor < len(m.rows) {
		return m.rows[f.cursor], true
	}
	return row{}, false
}

// push opens a level.
func (m *Model) push(f frame) {
	m.frames = append(m.frames, f)
	m.typing = false
	m.rebuild()
}

// pop goes back one level.
func (m *Model) pop() bool {
	if len(m.frames) == 1 {
		return false
	}
	m.frames = m.frames[:len(m.frames)-1]
	m.typing = false
	m.rebuild()
	return true
}

func seasonFrame(uuid, show string, s library.Season) frame {
	return frame{level: levelEpisodes, uuid: uuid, show: show, season: s.Key, title: s.Title}
}

// jump opens the browser on an item, wherever it is.
func (m *Model) jump(key string) {
	l, it, ok := m.find(key)
	if !ok {
		return
	}
	m.screen = screenLibrary
	uuid := l.Section.UUID
	m.frames = append(m.frames[:1:1], frame{level: levelItems, uuid: uuid, title: l.Section.Title, key: key})
	m.frames[0].key = uuid
	switch it.Kind {
	case media.Show:
		m.frames = append(m.frames, frame{level: levelSeasons, uuid: uuid, show: key, title: it.Title})
		if next, ok := l.NextUp(key); ok {
			m.frame().key = next.SeasonKey
		}
	case media.Episode:
		m.frames[1].key = it.ShowKey
		ep := seasonFrame(uuid, it.ShowKey, library.Season{Key: it.SeasonKey, Title: it.SeasonTitle})
		ep.key = key
		m.frames = append(m.frames, frame{level: levelSeasons, uuid: uuid, show: it.ShowKey, title: it.ShowTitle, key: it.SeasonKey}, ep)
	}
	m.rebuild()
}

// grid reports whether the current level is drawn as posters.
func (m *Model) grid() bool {
	f := m.frame()
	l := m.libByUUID(f.uuid)
	if l == nil {
		return false
	}
	switch f.level {
	case levelItems, levelSeasons:
		return *m.viewSetting(l.Section.Kind) == "grid"
	}
	return false
}

func (m *Model) viewSetting(k media.Kind) *string {
	if k == media.Show {
		return &m.cfg.ViewShow
	}
	return &m.cfg.ViewMovie
}

// current is the item the keys act on, on the home screen or in the
// browser: its key (of an item or a season) and title.
func (m *Model) current() (key, title string, ok bool) {
	if m.screen == screenHome {
		if e, ok := m.home.selected(); ok {
			return e.Key, e.Title, true
		}
		return "", "", false
	}
	r, ok := m.selected()
	switch {
	case !ok || m.screen != screenLibrary || r.sec != nil:
		return "", "", false
	case r.season != nil:
		return r.key, m.frame().title + ", " + r.season.Title, true
	}
	return r.key, r.entry.Title, true
}
