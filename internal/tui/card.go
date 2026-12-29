package tui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tipii/plextui/internal/library"
	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/textutil"
)

// cardInfo is what a card shows: a poster with a badge in its corner, a
// title, and a line of facts or a progress bar.
type cardInfo struct {
	art, title string
	facts      []string // as many as fit
	badge      string   // unwatched episodes, or ✓
	done       float64  // drawn as a bar when above 0, followed by left
	left       string
	whole      bool // drop facts that don't fit, rather than cut them
	seen       bool // nothing left to watch: drawn quieter
}

func entryCard(e library.Entry) cardInfo {
	c := cardInfo{art: posterOf(e.Item), title: e.Title, seen: e.State() == library.Watched}
	if c.seen {
		c.badge = "✓"
	}
	if e.Kind == media.Show {
		c.count(e.WatchedEp, e.Episodes)
	} else if e.Item.InProgress() && e.Duration > 0 {
		c.done, c.left = float64(e.ViewOffset)/float64(e.Duration), left(e.Item)
	}
	if e.Kind == media.Episode {
		c.title = e.ShowTitle
		c.facts = []string{episodeCode(e.Item), e.Title}
		if c.done > 0 {
			c.left = episodeCode(e.Item)
		}
		return c
	}
	c.whole = true
	for _, f := range []string{year(e.Year), rating(e.Rating), e.Resolution} {
		if f != "" {
			c.facts = append(c.facts, f)
		}
	}
	return c
}

func seasonCard(s library.Season) cardInfo {
	c := cardInfo{art: s.Thumb, title: s.Title, facts: []string{fmt.Sprintf("%d episodes", s.Episodes)}}
	c.count(s.Watched, s.Episodes)
	return c
}

// count badges how many episodes are left, and shows how far along it is.
func (c *cardInfo) count(watched, total int) {
	switch {
	case total == 0:
	case watched == total:
		c.badge, c.seen = "✓", true
	default:
		c.badge = fmt.Sprint(total - watched)
		if watched > 0 {
			c.done, c.left = float64(watched)/float64(total), fmt.Sprintf("%d/%d", watched, total)
		}
	}
}

// Cards keep a one-cell margin all round the poster. The selected one's
// frame is drawn in it, so moving the cursor shifts nothing.
const cardMargin = 2

// poster is the size cards' posters are drawn at: the largest that leaves
// room for two rows of the home screen and four cards across, or for one
// row on a short terminal. Always 2:3 in pixels.
func (m *Model) poster() size {
	const extra = cardMargin + 2 + homeHeading // a home row, less its poster
	for _, h := range []int{18, 15, 12} {
		if 2*(h+extra) <= m.bodyHeight() && 4*(h*4/3+cardMargin) <= m.width {
			return size{h * 4 / 3, h}
		}
	}
	if 12+extra <= m.bodyHeight() {
		return size{16, 12}
	}
	return size{12, 9}
}

func (m *Model) cardWidth() int { return m.poster().w + cardMargin }

func (m *Model) cardHeight() int {
	if m.art.enabled {
		return m.poster().h + cardMargin + 2
	}
	return cardMargin + 2
}

func (m *Model) card(c cardInfo, sel bool) string {
	size := m.poster()
	w := size.w
	title := ansi.Truncate(textutil.SafeText(c.title), w, "…")
	switch {
	case sel:
		title = headerStyle.Render(title)
	case c.seen:
		title = faintStyle.Render(title)
	default:
		title = boldStyle.Render(title)
	}
	text := lipgloss.NewStyle().Width(w).Render(title) + "\n" + c.meta(w)

	frame := lipgloss.NewStyle().Border(lipgloss.HiddenBorder())
	if !m.art.enabled {
		if frame = frame.Border(lipgloss.RoundedBorder()).BorderForeground(muted); sel {
			frame = frame.BorderForegroundBlend(frameFrom, frameTo, frameFrom)
		}
		return frame.Render(text)
	}
	if sel { // half-blocks, on the poster's side of their cells
		frame = frame.Border(lipgloss.InnerHalfBlockBorder()).BorderForegroundBlend(frameFrom, frameTo, frameFrom)
	}
	id := artID{c.art, size}
	poster := m.art.view(id)
	if !m.art.has(id) {
		poster = blankPoster(c.title, size)
	}
	return frame.Render(badge(poster, c.badge, w)) + "\n" +
		lipgloss.NewStyle().Padding(0, 1).Render(text)
}

// meta is the line under the title: a bar and what's left, or the facts.
func (c cardInfo) meta(w int) string {
	if c.done > 0 {
		bar := max(w-lipgloss.Width(c.left)-1, 1)
		n := min(max(int(c.done*float64(bar)+0.5), 1), bar)
		return accentStyle.Render(strings.Repeat("━", n)) +
			lipgloss.NewStyle().Foreground(muted).Render(strings.Repeat("━", bar-n)) + " " + faintStyle.Render(c.left)
	}
	line := ""
	for i, f := range c.facts {
		f = textutil.SafeText(f)
		if i > 0 {
			f = line + " · " + f
			// Half a title still reads; half a resolution doesn't.
			if c.whole && lipgloss.Width(f) > w {
				break
			}
		}
		line = f
	}
	return lipgloss.NewStyle().Width(w).Render(faintStyle.Render(ansi.Truncate(line, w, "…")))
}

// badge replaces the end of the poster's first line. Cutting the end off
// is safe for Kitty pictures too, whose cells each follow from the last.
func badge(poster, text string, w int) string {
	if text == "" {
		return poster
	}
	first, rest, _ := strings.Cut(poster, "\n")
	text = " " + text + " "
	return ansi.Truncate(first, w-lipgloss.Width(text), "") + "\x1b[m" + badgeStyle.Render(text) + "\n" + rest
}

// blankPoster stands in for artwork that's missing or on its way.
func blankPoster(title string, s size) string {
	return blankStyle.Width(s.w).Height(s.h).MaxHeight(s.h).Render(ansi.Truncate(textutil.SafeText(title), s.w*3, "…"))
}
