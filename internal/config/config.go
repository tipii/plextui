// Package config loads plextui settings from a TOML file with env overrides.
package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

type Config struct {
	// ServerURL is the Plex server, e.g. http://192.168.1.10:32400.
	ServerURL string `toml:"server_url"`
	// ServerID, ServerAddresses and ServerRelays are written by signing in:
	// what the server calls itself, and everywhere it may be found, best
	// first. Relays go through Plex's servers. See Roams.
	ServerID        string   `toml:"server_id,omitempty"`
	ServerAddresses []string `toml:"server_addresses,omitempty"`
	ServerRelays    []string `toml:"server_relays,omitempty"`
	// PlexToken is the X-Plex-Token of the account to watch as.
	PlexToken string `toml:"plex_token,omitempty"`
	// Home is the opening screen: "home" (default) or "library".
	Home string `toml:"home,omitempty"`
	// Images shows posters. On unless set to false.
	Images *bool `toml:"images,omitempty"`
	// Autoplay goes on to the next episode. On unless set to false.
	Autoplay *bool `toml:"autoplay,omitempty"`
	// ReportPlayback saves progress and watched state on the server. On
	// unless set to false.
	ReportPlayback *bool `toml:"report_playback,omitempty"`
	// SkipIntros is what to do about intros and credits: "ask" (default),
	// "auto" to skip them, or "off".
	SkipIntros string `toml:"skip_intros,omitempty"`
	// AudioLang is the audio to play: "original", or language codes, best
	// first ("fr,en"). Empty leaves it to mpv.
	AudioLang string `toml:"audio_lang,omitempty"`
	// SubLang is the subtitles to show, as language codes, best first.
	// Empty leaves it to mpv.
	SubLang string `toml:"sub_lang,omitempty"`
	// MpvArgs are extra mpv options, space-separated ("--fs --volume=80").
	MpvArgs string `toml:"mpv_args,omitempty"`
	// Written by o and v: how movies and shows are ordered and drawn.
	SortMovie string `toml:"sort_movie,omitempty"`
	SortShow  string `toml:"sort_show,omitempty"`
	ViewMovie string `toml:"view_movie,omitempty"` // "list" (default) or "grid"
	ViewShow  string `toml:"view_show,omitempty"`

	// overrides records the env vars Load applied (see Save). Unexported,
	// so the TOML encoder never sees it.
	overrides []override
}

// Path returns the config file location: $XDG_CONFIG_HOME/plextui/config.toml,
// falling back to ~/.config/plextui/config.toml. We resolve this manually
// (instead of os.UserConfigDir) because the Go stdlib points at
// ~/Library/Application Support on macOS, and plextui standardizes on the
// XDG-style ~/.config layout across platforms.
func Path() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "plextui", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "plextui", "config.toml"), nil
}

// LoadWarning describes a non-fatal problem encountered during Load — e.g.
// a malformed TOML file. The app surfaces this in the settings screen so
// the user knows why their config isn't taking effect.
type LoadWarning struct {
	Path string
	Err  error
	// BackupPath is set once Save has copied the unparseable file aside
	// before overwriting it, so the settings screen can say where it went.
	BackupPath string
}

func (w LoadWarning) Error() string { return w.Err.Error() }

// LastLoadWarning is set by Load when something non-fatal goes wrong
// (TOML parse error, unreadable file). nil when the file was missing or
// parsed cleanly.
var LastLoadWarning *LoadWarning

// envVars are the PLEXTUI_* overrides Load applies on top of the file.
var envVars = []struct {
	name  string
	field func(*Config) *string
}{
	{"PLEXTUI_SERVER_URL", func(c *Config) *string { return &c.ServerURL }},
	{"PLEXTUI_PLEX_TOKEN", func(c *Config) *string { return &c.PlexToken }},
}

// override remembers one env var Load applied, and what the file said
// underneath it, so Save can write the file's value back instead of the
// env's. Without this, a token kept out of the file on purpose (env from
// a secret manager) would land in it the first time the sort modal or
// settings screen saved.
type override struct {
	field   func(*Config) *string
	fileVal string
	envVal  string
}

// Load reads the config file and applies PLEXTUI_* env overrides. It is
// deliberately lenient: a missing file, a malformed TOML, or absent
// required fields ARE NOT errors — the caller gets back whatever could be
// parsed plus LastLoadWarning set if something was salvageably wrong. The
// TUI surfaces that warning in the settings screen so the user knows why
// their config isn't taking effect.
func Load() (Config, error) {
	var c Config
	LastLoadWarning = nil

	path, err := Path()
	if err != nil {
		return c, nil // best-effort
	}
	if st, statErr := os.Stat(path); statErr == nil {
		// Older versions wrote this 0644; it holds credentials, so
		// tighten it now rather than waiting for the next Save.
		if st.Mode().Perm()&0o077 != 0 {
			_ = os.Chmod(path, 0o600)
		}
		if _, decodeErr := toml.DecodeFile(path, &c); decodeErr != nil {
			LastLoadWarning = &LoadWarning{Path: path, Err: decodeErr}
			fmt.Fprintln(os.Stderr, "warning: invalid config file at", path+":", decodeErr)
		}
	}
	c.ServerURL = NormalizeServerURL(c.ServerURL)

	for _, e := range envVars {
		if v := os.Getenv(e.name); v != "" {
			if e.name == "PLEXTUI_SERVER_URL" {
				v = NormalizeServerURL(v)
			}
			f := e.field(&c)
			c.overrides = append(c.overrides, override{field: e.field, fileVal: *f, envVal: v})
			*f = v
		}
	}
	return c, nil
}

// FromEnv reports whether PLEXTUI_* variables set the server or token.
// They will again at the next start, whatever is saved meanwhile.
func (c Config) FromEnv() bool { return len(c.overrides) > 0 }

// Roams reports whether the server can be looked for at the addresses from
// signing in. Not once server_url is set to anything else, by hand or in
// the environment: then that's the one to use.
func (c Config) Roams() bool {
	return c.ServerID != "" && (slices.Contains(c.ServerAddresses, c.ServerURL) || slices.Contains(c.ServerRelays, c.ServerURL))
}

// ServerKey names the server for what's kept on disk about it. It stays
// the same wherever the server is found.
func (c Config) ServerKey() string {
	if c.Roams() {
		return c.ServerID
	}
	return c.ServerURL
}

// On reads an on-by-default switch.
func On(b *bool) bool { return b == nil || *b }

// NormalizeServerURL trims whitespace (a pasted URL often carries a
// trailing newline or space) and trailing slashes.
func NormalizeServerURL(s string) string { return strings.TrimRight(strings.TrimSpace(s), "/") }

// ValidateServerURL reports why s can't be used as a server URL, or nil.
// Empty is allowed (unset). "192.168.1.10:32400" without a scheme failed
// every request with an opaque "first path segment in URL cannot contain
// colon" before this existed.
func ValidateServerURL(s string) error {
	if s == "" {
		return nil
	}
	if !strings.Contains(s, "://") {
		return fmt.Errorf("must start with http:// or https://")
	}
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("not a valid URL: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("must start with http:// or https://")
	}
	if u.Host == "" {
		return fmt.Errorf("missing host")
	}
	return nil
}

// IsValid reports whether there's enough here to reach a server.
func (c Config) IsValid() bool {
	return c.ServerURL != "" && ValidateServerURL(c.ServerURL) == nil && c.PlexToken != ""
}

// Save writes c to the config file, creating the directory if needed.
// Uses an atomic temp-file-then-rename so a crash never leaves a half-
// written config that would fail to parse on next launch.
//
// The file holds credentials, so it's written 0600 in a 0700 directory
// (and an existing file is tightened, since rename keeps the temp
// file's mode). Fields that came from PLEXTUI_* env vars are written with
// the file's original value unless the user has since changed them.
func (c Config) Save() error {
	path, err := Path()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700) // created 0755 by older versions

	out := c
	for _, o := range c.overrides {
		if f := o.field(&out); *f == o.envVal {
			*f = o.fileVal
		}
	}

	// Load salvages what it can from a malformed file, so writing now
	// would replace the user's hand-edited values with that partial
	// read. Keep the original next to it first.
	if w := LastLoadWarning; w != nil && w.BackupPath == "" {
		backup := path + ".broken"
		if err := copyFile(path, backup); err != nil {
			return fmt.Errorf("backing up unparseable config before overwriting it: %w", err)
		}
		w.BackupPath = backup
	}

	f, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return err
	}
	tmp := f.Name()
	fail := func(err error) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		return fail(err)
	}
	if err := toml.NewEncoder(f).Encode(out); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// copyFile copies src to dst with owner-only permissions.
func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o600)
}
