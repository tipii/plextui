package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/tipii/plextui/internal/config"
	"github.com/tipii/plextui/internal/imgcache"
	"github.com/tipii/plextui/internal/player"
	"github.com/tipii/plextui/internal/textutil"
)

type settings struct {
	cursor  int
	editing bool
	field   textinput.Model
	err     error
	images  string // the poster cache's size, worked out on demand
}

// setting is one line of the screen: a text (edited) or a choice (cycled).
type setting struct {
	name, note string
	secret     bool
	signIn     bool // opens the sign-in, and has no value
	text       func(*config.Config) *string
	flag       func(*config.Config) **bool
	cycle      []string // values text takes in turn; the first is the default
}

var settingList = []setting{
	{name: "Sign in with Plex", note: "enter opens plex.tv in your browser, then lists your servers", signIn: true},
	{name: "Server URL", note: "e.g. http://192.168.1.10:32400", text: func(c *config.Config) *string { return &c.ServerURL }},
	{name: "Plex token", note: "X-Plex-Token; kept in the config file, readable only by you", secret: true,
		text: func(c *config.Config) *string { return &c.PlexToken }},
	{name: "Opens on", cycle: []string{"home", "library"}, text: func(c *config.Config) *string { return &c.Home }},
	{name: "Posters", flag: func(c *config.Config) **bool { return &c.Images }},
	{name: "Play next episode", note: "go on by itself when one ends", flag: func(c *config.Config) **bool { return &c.Autoplay }},
	{name: "Intros and credits", note: "ask: S skips them; auto: they're skipped; off", cycle: []string{"ask", "auto", "off"},
		text: func(c *config.Config) *string { return &c.SkipIntros }},
	{name: "Save progress", note: "resume points and watched state, on the server", flag: func(c *config.Config) **bool { return &c.ReportPlayback }},
	{name: "Audio language", note: "original, or codes in order of preference, e.g. fr,en", text: func(c *config.Config) *string { return &c.AudioLang }},
	{name: "Subtitle language", note: "codes in order of preference, e.g. fr,en", text: func(c *config.Config) *string { return &c.SubLang }},
	{name: "mpv options", note: "e.g. --fs; used from the next time mpv starts", text: func(c *config.Config) *string { return &c.MpvArgs }},
}

func (m *Model) settingsKey(msg tea.KeyPressMsg) tea.Cmd {
	s := &m.settings
	cur := settingList[s.cursor]
	k := msg.String()
	if s.editing {
		switch k {
		case "esc":
			s.editing, s.err = false, nil
			return nil
		case "enter":
			return m.commitSetting(cur, strings.TrimSpace(s.field.Value()))
		}
		return m.forwardToInput(msg)
	}
	switch k {
	case "esc", ",", "q":
		if m.backend != nil {
			m.screen = m.back
		}
	case "R":
		return m.resync()
	case "C":
		if err := imgcache.Purge(); err != nil {
			m.fail(err)
			return nil
		}
		m.art.reset(m.backend, m.art.enabled)
		s.images = ""
		m.say("posters cleared")
	case "enter", "space":
		switch {
		case cur.signIn:
			return m.openSignIn()
		case cur.flag != nil:
			p := cur.flag(&m.cfg)
			v := !config.On(*p)
			*p = &v
			if m.art.enabled != config.On(m.cfg.Images) {
				m.art.reset(m.backend, config.On(m.cfg.Images))
				m.scroll()
			}
			m.saveConfig()
		case cur.cycle != nil:
			p := cur.text(&m.cfg)
			// Not set, or nonsense, counts as the first.
			*p = cur.cycle[(max(slices.Index(cur.cycle, *p), 0)+1)%len(cur.cycle)]
			m.saveConfig()
		default:
			s.editing = true
			s.field = textinput.New()
			s.field.Prompt = ""
			s.field.SetWidth(max(m.width-26, 10))
			s.field.SetValue(*cur.text(&m.cfg))
			s.field.CursorEnd()
			return s.field.Focus()
		}
	default:
		s.cursor = moveKey(k, s.cursor, len(settingList), len(settingList))
	}
	return nil
}

func (m *Model) commitSetting(cur setting, v string) tea.Cmd {
	s := &m.settings
	before := m.cfg
	if cur.name == "Server URL" {
		v = config.NormalizeServerURL(v)
		if s.err = config.ValidateServerURL(v); s.err != nil {
			return nil
		}
	}
	switch cur.name {
	case "Audio language":
		if v = strings.ToLower(v); v != audioOriginal {
			_, s.err = parseLangs(v)
		}
	case "Subtitle language":
		v = strings.ToLower(v)
		_, s.err = parseLangs(v)
	}
	if s.err != nil {
		return nil
	}
	*cur.text(&m.cfg) = v
	if cur.name == "Server URL" && !m.cfg.Roams() { // the old server's
		m.cfg.ServerID, m.cfg.ServerAddresses, m.cfg.ServerRelays = "", nil, nil
	}
	s.editing, s.err = false, nil
	m.saveConfig()
	p, args := m.player, strings.Fields(m.cfg.MpvArgs)
	setArgs := func() tea.Msg { p.SetArgs(args...); return nil }
	if m.cfg.ServerURL == before.ServerURL && m.cfg.PlexToken == before.PlexToken {
		return setArgs
	}
	return m.reconnect()
}

func (m *Model) settingsView() string {
	s := &m.settings
	var out []string
	for i, f := range settingList {
		bar, name := "  ", fmt.Sprintf("%-20s", f.name)
		if i == s.cursor {
			bar, name = accentStyle.Render("│ "), headerStyle.Render(name)
		}
		val := ""
		switch {
		case i == s.cursor && s.editing:
			val = s.field.View()
		case f.signIn:
		case f.flag != nil:
			val = "off"
			if config.On(*f.flag(&m.cfg)) {
				val = "on"
			}
		default:
			val = *f.text(&m.cfg)
			if f.secret && val != "" {
				val = strings.Repeat("•", 12)
			}
			if f.cycle != nil && !slices.Contains(f.cycle, val) {
				val = f.cycle[0]
			}
			if val == "" {
				val = faintStyle.Render("not set")
			}
		}
		out = append(out, bar+name+val)
		if i == s.cursor && s.err != nil {
			out = append(out, "    "+errStyle.Render(s.err.Error()))
		} else if i == s.cursor && f.note != "" {
			out = append(out, "    "+faintStyle.Render(f.note))
		}
	}
	if m.route.URL != "" && m.route.URL != m.cfg.ServerURL {
		how := ""
		if m.route.Relay {
			how = faintStyle.Render("  (Plex's relay)")
		}
		out = append(out, "", "  Connected at        "+m.route.URL+how)
	}
	out = append(out, "", headerStyle.Render("Libraries"))
	for _, l := range m.libs {
		out = append(out, fmt.Sprintf("  %-20s%d items, synced %s", l.Section.Title, len(l.Items), ago(l.SyncedAt)))
	}
	if len(m.libs) == 0 {
		out = append(out, "  "+m.emptyText())
	}
	if s.images == "" {
		if st, err := imgcache.GetStats(); err == nil {
			s.images = fmt.Sprintf("%d files, %s", st.Files, textutil.HumanBytes(st.Bytes))
		}
	}
	out = append(out, "", headerStyle.Render("On this computer"))
	if m.dir != "" {
		out = append(out, "  Library copies      "+m.dir)
	}
	out = append(out, "  Posters             "+s.images)
	if path, err := config.Path(); err == nil {
		out = append(out, "  Config              "+path)
	}
	if w := config.LastLoadWarning; w != nil {
		out = append(out, "  "+errStyle.Render("The config file couldn't be read: "+w.Err.Error()))
	}
	if err := player.Available(); err != nil {
		out = append(out, "  "+errStyle.Render("Nothing can be played: "+err.Error()))
	}
	return strings.Join(out, "\n")
}
