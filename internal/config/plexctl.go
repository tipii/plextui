package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ImportPlexctl fills in the server and token plexctl is set up with
// (~/.plexctl.yaml), as the home user it was switched to, if any.
func (c *Config) ImportPlexctl() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	path := filepath.Join(home, ".plexctl.yaml")
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var y struct {
		Token    string `yaml:"token"`
		HomeUser struct {
			AccessToken string `yaml:"access_token"`
		} `yaml:"home_user"`
		DefaultServer string `yaml:"default_server"`
		Servers       map[string]struct {
			URL string `yaml:"url"`
		} `yaml:"servers"`
	}
	if err := yaml.Unmarshal(b, &y); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	token := y.HomeUser.AccessToken
	if token == "" {
		token = y.Token
	}
	url := NormalizeServerURL(y.Servers[y.DefaultServer].URL)
	if token == "" || url == "" {
		return errors.New(path + " has no default server or token")
	}
	if err := ValidateServerURL(url); err != nil {
		return fmt.Errorf("server URL in %s: %w", path, err)
	}
	c.ServerURL, c.PlexToken = url, token
	return nil
}
