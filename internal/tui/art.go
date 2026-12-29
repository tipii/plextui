package tui

import (
	"bytes"
	"context"
	"crypto/sha1"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NimbleMarkets/ntcharts/v2/picture"

	"github.com/tipii/plextui/internal/chafa"
	"github.com/tipii/plextui/internal/imgcache"
	"github.com/tipii/plextui/internal/media"
)

// size is a picture's footprint in cells. Cells are about twice as tall as
// wide, so 4:3 cells makes a 2:3 poster.
type size struct{ w, h int }

var (
	posterPane = size{20, 15}
	stillPane  = size{32, 9} // 16:9
)

const (
	maxPics    = 250
	artRetry   = 2 * time.Minute
	artTimeout = 30 * time.Second
)

type artID struct {
	path string // the server's path, which changes when the artwork does
	size size
}

// artStore fetches and holds pictures: Kitty graphics where the terminal
// has them, else chafa if installed, else half-blocks.
type artStore struct {
	backend media.Backend
	enabled bool
	pics    map[artID]*picture.Model
	asked   map[artID]time.Time
	chafa   map[artID]string
	// term is a picture never drawn. The terminal says once what it can do
	// and how big its cells are, usually before there's any other to hear.
	term picture.Model

	mode     picture.PictureMode
	applied  picture.KittyCapability
	useChafa bool
}

type (
	artMsg struct {
		id  artID
		img image.Image
	}
	chafaMsg struct {
		id  artID
		out string
	}
)

func newArtStore() *artStore {
	a := &artStore{mode: picture.PictureGlyph, term: picture.New()}
	a.reset(nil, false)
	return a
}

func (a *artStore) reset(b media.Backend, enabled bool) {
	a.backend, a.enabled = b, enabled
	a.pics, a.asked, a.chafa = map[artID]*picture.Model{}, map[artID]time.Time{}, map[artID]string{}
}

// want fetches the pictures not held yet. ids is all that's on screen;
// when too many are held, the others are let go.
func (a *artStore) want(ids []artID) tea.Cmd {
	if !a.enabled || a.backend == nil {
		return nil
	}
	if len(a.pics) > maxPics {
		keep := map[artID]bool{}
		for _, id := range ids {
			keep[id] = true
		}
		for id := range a.pics {
			if !keep[id] {
				delete(a.pics, id)
				delete(a.asked, id)
				delete(a.chafa, id)
			}
		}
	}
	var cmds []tea.Cmd
	for _, id := range ids {
		if id.path == "" || a.pics[id] != nil || time.Since(a.asked[id]) < artRetry {
			continue
		}
		a.asked[id] = time.Now()
		cmds = append(cmds, fetchArt(a.backend, id))
	}
	return tea.Batch(cmds...)
}

func fetchArt(b media.Backend, id artID) tea.Cmd {
	return func() tea.Msg {
		data, _ := imgcache.Get(id.path, 0, 0)
		if len(data) == 0 {
			ctx, cancel := context.WithTimeout(context.Background(), artTimeout)
			defer cancel()
			var err error
			if data, err = b.Image(ctx, id.path); err != nil {
				return nil // a placeholder shows; asked again later
			}
			_ = imgcache.Put(id.path, 0, 0, data)
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			_ = imgcache.Delete(id.path, 0, 0)
			return nil
		}
		return artMsg{id, img}
	}
}

func (a *artStore) apply(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case chafaMsg:
		a.chafa[msg.id] = msg.out
	case artMsg:
		// The id is derived from the artwork, so a terminal that still has
		// an image under it from an earlier run has the right one.
		h := sha1.Sum(fmt.Appendf(nil, "%s|%v", msg.id.path, msg.id.size))
		// Drawn for cells of another shape, it wouldn't fill its own.
		cellW, cellH := a.term.CellPixelSize()
		p := picture.NewWithConfig(picture.Config{
			KittyID:         256 + (int(h[0])<<16|int(h[1])<<8|int(h[2]))%(1<<24-256),
			Fit:             picture.FitCover,
			CellPixelWidth:  cellW,
			CellPixelHeight: cellH,
		})
		p.SetSize(msg.id.size.w, msg.id.size.h)
		a.pics[msg.id] = &p
		return tea.Batch(a.setMode(&p), p.SetImage(msg.img), a.renderChafa(msg.id))
	}
	return nil
}

func (a *artStore) setMode(p *picture.Model) tea.Cmd {
	if p.Mode() == a.mode {
		return nil
	}
	return p.Toggle()
}

func (a *artStore) renderChafa(id artID) tea.Cmd {
	if !a.useChafa {
		return nil
	}
	return func() tea.Msg {
		path, err := imgcache.Path(id.path, 0, 0)
		if err != nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, _ := chafa.Render(ctx, path, id.size.w, id.size.h)
		return chafaMsg{id, out}
	}
}

// capability switches renderer once the terminal has said whether it does
// Kitty graphics, and again if a late answer overturns a timeout.
func (a *artStore) capability() tea.Cmd {
	c := picture.KittySupported()
	if c == picture.KittyCapabilityUnknown || c == a.applied {
		return nil
	}
	a.applied = c
	kitty := c == picture.KittyCapabilitySupported
	a.useChafa = !kitty && chafa.Available()
	if kitty {
		a.mode = picture.PictureKitty
	}
	var cmds []tea.Cmd
	for id, p := range a.pics {
		cmds = append(cmds, a.setMode(p), a.renderChafa(id))
	}
	return tea.Batch(cmds...)
}

// forward passes on the messages pictures send themselves, and what the
// terminal says about itself.
func (a *artStore) forward(msg tea.Msg) tea.Cmd {
	cmds := []tea.Cmd{a.term.Update(msg)}
	for _, p := range a.pics {
		cmds = append(cmds, p.Update(msg))
	}
	return tea.Batch(cmds...)
}

// has reports whether a picture is ready to draw.
func (a *artStore) has(id artID) bool {
	return a.useChafa && a.chafa[id] != "" || a.pics[id] != nil && a.pics[id].View().Content != ""
}

// view is a picture, or a blank of the same size.
func (a *artStore) view(id artID) string {
	if out := a.chafa[id]; a.useChafa && out != "" {
		return out
	}
	if p := a.pics[id]; p != nil {
		if s := p.View().Content; s != "" {
			return s
		}
	}
	line := strings.Repeat(" ", id.size.w)
	lines := make([]string, id.size.h)
	for i := range lines {
		lines[i] = line
	}
	mid := (id.size.w - 1) / 2
	lines[id.size.h/2] = line[:mid] + faintStyle.Render("▷") + line[mid+1:]
	return strings.Join(lines, "\n")
}
