// Command plextui is a terminal client for the movies and shows on a Plex
// server.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tipii/plextui/internal/config"
	"github.com/tipii/plextui/internal/player"
	"github.com/tipii/plextui/internal/tui"
	"github.com/tipii/plextui/internal/version"
)

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	importPlexctl := flag.Bool("import-plexctl", false, "copy the server and token from ~/.plexctl.yaml, then start")
	flag.Usage = func() {
		path, _ := config.Path()
		fmt.Fprintf(flag.CommandLine.Output(), "plextui %s: movies and shows from a Plex server, in the terminal\n\n"+
			"Settings live in %s, editable in the app (press , there).\n\n", version.String(), path)
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	if *showVersion {
		fmt.Println("plextui", version.String())
		return
	}
	if err := run(*importPlexctl); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(importPlexctl bool) error {
	cfg, _ := config.Load()
	if importPlexctl {
		if err := cfg.ImportPlexctl(); err != nil {
			return err
		}
		if err := cfg.Save(); err != nil {
			return err
		}
	}
	m := tui.New(cfg, player.New(strings.Fields(cfg.MpvArgs)...), tui.Connect)
	_, err := tea.NewProgram(m).Run()
	m.Shutdown()
	return err
}
