// Command demo serves the made-up library on localhost, for trying plextui
// without a Plex server.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"

	"github.com/tipii/plextui/internal/plextest"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:32499", "where to listen")
	flag.Parse()
	fmt.Printf("PLEXTUI_SERVER_URL=http://%s PLEXTUI_PLEX_TOKEN=%s plextui\n", *addr, plextest.Token)
	if err := http.ListenAndServe(*addr, plextest.New()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
