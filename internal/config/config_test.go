package config

import (
	"slices"
	"testing"
)

// The addresses from signing in belong to the server that was signed in
// to, not to one set by hand or in the environment.
func TestRoams(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	saved := Config{ServerURL: "https://home", PlexToken: "t", ServerID: "id",
		ServerAddresses: []string{"https://home", "https://away"}, ServerRelays: []string{"https://relay"}}
	if err := saved.Save(); err != nil {
		t.Fatal(err)
	}
	c, _ := Load()
	if !c.Roams() || c.ServerKey() != "id" {
		t.Errorf("after signing in: roams %v, key %q", c.Roams(), c.ServerKey())
	}
	c.ServerURL = "https://relay"
	if !c.Roams() || c.ServerKey() != "id" {
		t.Error("signed in through the relay, it doesn't roam")
	}
	c.ServerURL = "http://typed"
	if c.Roams() || c.ServerKey() != "http://typed" {
		t.Errorf("another server: roams %v, key %q", c.Roams(), c.ServerKey())
	}

	t.Setenv("PLEXTUI_SERVER_URL", "http://env")
	c, _ = Load()
	if c.Roams() {
		t.Error("PLEXTUI_SERVER_URL doesn't win")
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PLEXTUI_SERVER_URL", "")
	if c, _ = Load(); !c.Roams() || !slices.Equal(c.ServerAddresses, saved.ServerAddresses) {
		t.Errorf("the file lost its server: %+v", c)
	}
}
