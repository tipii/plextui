package tui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	goruntime "runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tipii/plextui/internal/detach"
	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/plex"
	"github.com/tipii/plextui/internal/textutil"
)

// signInModal goes from a link to open, to a list of servers, to a
// connection. Nothing is changed until a server has taken the new token.
type signInModal struct {
	ctx     context.Context
	cancel  context.CancelFunc
	link    string // empty until plex.tv has given one
	copied  bool
	servers []plex.Server // empty until signed in
	cursor  int
	trying  bool // connecting to the server under the cursor
	err     error
}

// Answers carry the modal they're for: one that was closed gets none.
type (
	pinMsg struct {
		of  *signInModal
		pin plex.Pin
		err error
	}
	serversMsg struct {
		of      *signInModal
		servers []plex.Server
		err     error
	}
	reachedMsg struct {
		of     *signInModal
		server plex.Server
		route  media.Route
		err    error
	}
)

func (m *Model) openSignIn() tea.Cmd {
	d := &signInModal{}
	d.ctx, d.cancel = context.WithCancel(context.Background())
	m.modal = d
	auth := m.auth
	return func() tea.Msg {
		pin, err := auth.NewPin(d.ctx)
		return pinMsg{d, pin, err}
	}
}

func (m *Model) applyPin(msg pinMsg) tea.Cmd {
	d := msg.of
	if m.modal != d {
		return nil
	}
	if d.err = msg.err; d.err != nil {
		return nil
	}
	d.link = msg.pin.URL()
	auth := m.auth
	return tea.Batch(browse(d.link), func() tea.Msg {
		token, err := auth.Wait(d.ctx, msg.pin)
		if err != nil {
			return serversMsg{of: d, err: err}
		}
		servers, err := auth.Servers(d.ctx, token)
		if err == nil && len(servers) == 0 {
			err = errors.New("this Plex account has no servers")
		}
		return serversMsg{d, servers, err}
	})
}

func (m *Model) applyServers(msg serversMsg) tea.Cmd {
	d := msg.of
	if m.modal != d {
		return nil
	}
	d.servers, d.err = msg.servers, msg.err
	if len(d.servers) == 1 {
		return d.try()
	}
	return nil
}

// try connects to the server under the cursor.
func (d *signInModal) try() tea.Cmd {
	d.trying, d.err = true, nil
	s := d.servers[d.cursor]
	return func() tea.Msg {
		route, err := s.Reach(d.ctx)
		return reachedMsg{d, s, route, err}
	}
}

func (m *Model) applyReached(msg reachedMsg) tea.Cmd {
	d := msg.of
	if m.modal != d {
		return nil
	}
	d.trying = false
	if d.err = msg.err; d.err != nil {
		return nil // the list is still there, to try again or another
	}
	d.close(m)
	m.cfg.ServerURL, m.cfg.PlexToken = msg.route.URL, msg.server.Token
	m.cfg.ServerID, m.cfg.ServerAddresses, m.cfg.ServerRelays = msg.server.ID, nil, nil
	for _, r := range msg.server.Routes {
		if r.Relay {
			m.cfg.ServerRelays = append(m.cfg.ServerRelays, r.URL)
		} else {
			m.cfg.ServerAddresses = append(m.cfg.ServerAddresses, r.URL)
		}
	}
	if m.screen == screenSettings {
		m.screen = m.back
	}
	switch name := textutil.SafeText(msg.server.Name); {
	case m.cfg.FromEnv():
		m.say("connected to %s until you quit: PLEXTUI_* variables are set, and win at the next start", name)
	case msg.route.Relay:
		m.say("connected to %s through Plex's relay, which limits quality", name)
	default:
		m.say("connected to %s", name)
	}
	m.saveConfig()
	cmd := m.reconnect()
	m.route = msg.route // known, and said, already
	return cmd
}

func (d *signInModal) close(m *Model) {
	d.cancel()
	m.modal = nil
}

func (d *signInModal) key(m *Model, msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch {
	case k == "esc" || k == "q":
		d.close(m)
	case d.trying:
	case len(d.servers) > 0:
		if k == "enter" || k == "space" {
			return d.try()
		}
		d.cursor = moveKey(k, d.cursor, len(d.servers), 10)
	case d.err != nil:
		if k == "enter" {
			d.cancel()
			return m.openSignIn()
		}
	case d.link != "":
		switch k {
		case "enter":
			return browse(d.link)
		case "c":
			d.copied = true
			return tea.SetClipboard(d.link)
		}
	}
	return nil
}

func (d *signInModal) view(m *Model) string {
	w, h := m.modalSize(76)
	inner := w - 4
	var lines []string
	text := func(style lipgloss.Style, s string) {
		lines = append(lines, strings.Split(wrap(style, s, inner), "\n")...)
	}
	note := "esc cancel"
	switch {
	case len(d.servers) > 0:
		// Room for the gap, the note, and what went wrong.
		from, to := window(d.cursor, len(d.servers), max(h-4, 1))
		for i := from; i < to; i++ {
			lines = append(lines, d.serverLine(i, inner))
		}
		note = "enter connect · esc cancel"
		if d.trying {
			note = "connecting… · esc cancel"
		}
		if d.err != nil {
			lines = append(lines, "")
			text(errStyle, "Couldn't connect: "+d.err.Error())
		}
	case d.err != nil:
		text(errStyle, "Couldn't sign in: "+d.err.Error())
		note = "enter try again · esc close"
	case d.link == "":
		text(faintStyle, "asking plex.tv for a link…")
	default:
		text(lipgloss.NewStyle(), "Sign in on the page that opened in your browser. If none did, open this link, on any device:")
		lines = append(lines, "")
		for _, l := range strings.Split(ansi.Hardwrap(d.link, inner, false), "\n") {
			lines = append(lines, accentStyle.Hyperlink(d.link).Render(l))
		}
		lines = append(lines, "", faintStyle.Render("waiting for you to sign in…"))
		note = "enter open again · c copy link · esc cancel"
		if d.copied {
			note = "enter open again · link copied · esc cancel"
		}
	}
	lines = append(lines, "", faintStyle.Render(note))
	title := "Sign in with Plex"
	if len(d.servers) > 0 {
		title = "Choose a server"
	}
	return box(w, min(len(lines), max(m.height-3, 1)), headerStyle.Render(title), lines)
}

func (d *signInModal) serverLine(i, w int) string {
	s := d.servers[i]
	extra := ""
	if s.Owner != "" {
		extra += "  shared by " + textutil.SafeText(s.Owner)
	}
	if !s.Online {
		extra += "  offline"
	}
	extra = ansi.Truncate(extra, max(w/2, 1), "…")
	name := ansi.Truncate(textutil.SafeText(s.Name), max(w-2-lipgloss.Width(extra), 1), "…")
	if i == d.cursor {
		return accentStyle.Render("│ ") + headerStyle.Render(name) + faintStyle.Render(extra)
	}
	return "  " + name + faintStyle.Render(extra)
}

func browse(link string) tea.Cmd {
	return func() tea.Msg { openBrowser(link); return nil }
}

// openBrowser opens link if there's a browser to open it with. The link is
// on screen too, so nothing is said when there isn't.
var openBrowser = func(link string) {
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "darwin":
		cmd = exec.Command("open", link)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", link)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return // over SSH, say: xdg-open would look for a text browser
		}
		cmd = exec.Command("xdg-open", link)
	}
	_ = detach.Command(cmd).Run()
}
