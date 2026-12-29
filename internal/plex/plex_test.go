package plex

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/tipii/plextui/internal/plextest"
)

// Details carry both "rating", a number, and "Rating", a list.
func TestDetailWithRatingList(t *testing.T) {
	h := httptest.NewServer(plextest.New())
	defer h.Close()
	for _, key := range []string{"100", "1000", "1011"} { // movie, show, episode
		d, err := New(h.URL, plextest.Token).Detail(context.Background(), key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if key == "100" && d.Rating != 5 {
			t.Errorf("rating = %v, want 5", d.Rating)
		}
	}
}
