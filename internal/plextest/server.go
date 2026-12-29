// Package plextest is a stand-in Plex server with a made-up library, for
// tests and for trying plextui without a real one (go run
// ./internal/plextest/demo). It copies the behaviour plextui depends on,
// including that listings carry only an item's first two genres.
package plextest

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"encoding/json"
)

const Token = "test-token"

// ID is the server's machine identifier.
const ID = "plextest-server"

// Item is a movie, show, or episode. Episodes point at their show.
type Item struct {
	Key, Type, Title string
	Year             int
	Genres           []string
	Rating           float64
	Cert, Res        string
	Added            int64
	Show             string
	Season, Index    int

	Markers []Marker

	Views  int
	Offset int64 // ms
	Viewed int64
}

// Marker is an intro or credits, in ms.
type Marker struct {
	Type  string `json:"type"`
	Start int64  `json:"startTimeOffset"`
	End   int64  `json:"endTimeOffset"`
	Final bool   `json:"final,omitempty"`
}

// Length is how long every file plays.
const Length = 20 * time.Second

// Server is an http.Handler. Lock it to change Items.
type Server struct {
	sync.Mutex
	Items     map[string]*Item
	Order     []string
	Changed   int64
	Down      bool           // answer 500 to everything
	Truncate  bool           // stop short when listing
	NoGenres  bool           // fail the genre index
	Requests  map[string]int // by path
	Timeline  []string       // "key state ms"
	Scrobbles []string
	ID        string   // machine identifier, if not the usual one
	Tokens    []string // sent along when asking for /identity
}

func New() *Server {
	s := &Server{Items: map[string]*Item{}, Changed: 1, Requests: map[string]int{}}
	now := time.Now().Unix()
	genres := []string{"Action", "Comedy", "Drama", "Horror", "Science Fiction", "Thriller"}
	first := []string{"Silent", "Amber", "Last", "Hollow", "Électric", "Broken", "Midnight", "Paper"}
	second := []string{"Harbour", "Signal", "Garden", "Orbit", "Winter"}
	for i := range 40 {
		s.Add(&Item{Key: fmt.Sprint(100 + i), Type: "movie", Title: first[i%8] + " " + second[i%5], Year: 1978 + i*7%47,
			Genres: []string{genres[i%6], genres[(i+2)%6], genres[(i+3)%6]}, Rating: 5 + float64(i*13%50)/10,
			Cert: []string{"PG", "R", "PG-13"}[i%3], Res: []string{"1080", "4k", "720"}[i%3], Added: now - int64(i)*86400,
			Views: i % 4 / 3})
	}
	s.Items["103"].Views, s.Items["103"].Offset, s.Items["103"].Viewed = 0, 5000, now-3600
	for i, t := range []string{"The Lighthouse Keepers", "Night Shift", "Cartographers"} {
		show := fmt.Sprint(1000 * (i + 1))
		s.Add(&Item{Key: show, Type: "show", Title: t, Year: 2012 + 4*i, Genres: genres[i : i+3], Rating: 7.5 + float64(i)/2, Cert: "TV-14", Added: now - 9e6})
		for season := range 3 {
			for ep := range 6 {
				it := &Item{Key: fmt.Sprintf("%d0%d%d", i+1, season+1, ep+1), Type: "episode", Title: fmt.Sprintf("Chapter %d", season*6+ep+1),
					Show: show, Season: season + 1, Index: ep + 1, Res: "1080", Added: now - int64(90-30*season)*86400 + int64(ep), Year: 2012 + season,
					Markers: []Marker{{"credits", 17000, 20000, true}, {"intro", 2000, 9000, false}}}
				if i == 0 && (season == 0 || ep < 2 && season == 1) {
					it.Views, it.Viewed = 1, now-int64(7200-60*(season*6+ep))
				}
				s.Add(it)
			}
		}
	}
	return s
}

// Add adds an item.
func (s *Server) Add(it *Item) {
	s.Items[it.Key] = it
	s.Order = append(s.Order, it.Key)
}

// Remove deletes one, as if on the server.
func (s *Server) Remove(key string) {
	s.Lock()
	defer s.Unlock()
	delete(s.Items, key)
	s.Order = slices.DeleteFunc(s.Order, func(k string) bool { return k == key })
	s.Changed++
}

type object = map[string]any

func (s *Server) meta(it *Item, full bool) object {
	tags := []object{}
	for i, g := range it.Genres {
		if full || i < 2 {
			tags = append(tags, object{"tag": g})
		}
	}
	o := object{"ratingKey": it.Key, "type": it.Type, "title": it.Title, "year": it.Year, "audienceRating": it.Rating,
		"contentRating": it.Cert, "addedAt": it.Added, "Genre": tags, "duration": Length.Milliseconds(),
		"thumb":   "/library/metadata/" + it.Key + "/thumb/1",
		"summary": "Nobody remembers who built it, or why the lamp still turns. " + it.Title + " follows the few who stayed behind to find out."}
	if it.Views > 0 {
		o["viewCount"] = it.Views
	}
	if it.Offset > 0 {
		o["viewOffset"] = it.Offset
	}
	if it.Viewed > 0 {
		o["lastViewedAt"] = it.Viewed
	}
	if sh := s.Items[it.Show]; sh != nil {
		o["parentRatingKey"], o["parentTitle"], o["parentIndex"], o["index"] = it.Show+"-"+fmt.Sprint(it.Season), fmt.Sprintf("Season %d", it.Season), it.Season, it.Index
		o["grandparentRatingKey"], o["grandparentTitle"], o["grandparentThumb"] = sh.Key, sh.Title, "/library/metadata/"+sh.Key+"/thumb/1"
		o["originallyAvailableAt"] = fmt.Sprintf("%d-0%d-1%d", it.Year, it.Season, it.Index)
	}
	if it.Type != "show" {
		part := object{"key": "/library/parts/" + it.Key + "/file.wav"}
		if full {
			part["Stream"] = []object{{"streamType": 1}, {"streamType": 3, "key": "/library/streams/" + it.Key, "displayTitle": "English", "languageCode": "eng"}}
		}
		o["Media"] = []object{{"videoResolution": it.Res, "videoCodec": "hevc", "audioCodec": "eac3", "audioChannels": 6, "container": "mkv", "Part": []object{part}}}
	}
	if full {
		// Real servers send these next to the lower-case fields.
		o["rating"] = it.Rating
		o["Rating"] = []object{{"image": "imdb://image.rating", "value": it.Rating, "type": "audience"}}
		o["guid"], o["Guid"] = "plex://"+it.Type+"/"+it.Key, []object{{"id": "imdb://tt" + it.Key}}
		o["Director"], o["Role"] = []object{{"tag": "Ada Marsh"}}, []object{{"tag": "Jo Field"}, {"tag": "Sam Reyes"}}
	}
	return o
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.Lock()
	defer s.Unlock()
	path, q := r.URL.Path, r.URL.Query()
	s.Requests[path]++
	if s.Down {
		http.Error(w, "down", http.StatusInternalServerError)
		return
	}
	if path == "/identity" { // open to anyone, as on a real server
		s.Tokens = append(s.Tokens, r.Header.Get("X-Plex-Token"))
		_ = json.NewEncoder(w).Encode(object{"MediaContainer": object{"machineIdentifier": cmp.Or(s.ID, ID)}})
		return
	}
	// Only the header counts: a token in a URL would be a leak.
	if r.Header.Get("X-Plex-Token") != Token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	send := func(mc object) { _ = json.NewEncoder(w).Encode(object{"MediaContainer": mc}) }
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "/":
		send(object{"friendlyName": "Demo"})
	case path == "/library/sections/all":
		send(object{"Directory": []object{
			{"key": "1", "type": "movie", "title": "Movies", "uuid": "uuid-movies", "contentChangedAt": s.Changed},
			{"key": "2", "type": "show", "title": "TV Shows", "uuid": "uuid-shows", "contentChangedAt": s.Changed},
			{"key": "3", "type": "artist", "title": "Music", "uuid": "uuid-music", "contentChangedAt": s.Changed}}})
	case strings.HasSuffix(path, "/genre"):
		if s.NoGenres {
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		var dirs []object
		for _, g := range s.genres(q.Get("type")) {
			dirs = append(dirs, object{"key": g, "title": g})
		}
		send(object{"Directory": dirs})
	case strings.HasPrefix(path, "/library/sections/"):
		s.list(q.Get("type"), q.Get("genre"), q.Get("X-Plex-Container-Start"), q.Get("X-Plex-Container-Size"), send)
	case strings.HasPrefix(path, "/library/metadata/"):
		it := s.Items[parts[2]]
		if it == nil {
			http.NotFound(w, r)
			return
		}
		o := s.meta(it, true)
		if q.Get("includeMarkers") == "1" && len(it.Markers) > 0 {
			o["Marker"] = it.Markers
		}
		send(object{"Metadata": []object{o}})
	case path == "/:/timeline":
		s.timeline(q.Get("ratingKey"), q.Get("state"), q.Get("time"))
	case path == "/:/scrobble", path == "/:/unscrobble":
		s.Scrobbles = append(s.Scrobbles, parts[1]+" "+q.Get("key"))
		for _, it := range s.Items {
			if it.Type == "show" || q.Get("key") != it.Key && q.Get("key") != it.Show && q.Get("key") != it.Show+"-"+fmt.Sprint(it.Season) {
				continue
			}
			it.Offset = 0
			if parts[1] == "scrobble" {
				it.Views, it.Viewed = it.Views+1, time.Now().Unix()
			} else {
				it.Views, it.Viewed = 0, 0
			}
		}
	case path == "/photo/:/transcode":
		_ = png.Encode(w, poster(q.Get("url")))
	case strings.HasPrefix(path, "/library/parts/"):
		http.ServeContent(w, r, "file.wav", time.Time{}, bytes.NewReader(wav))
	case strings.HasPrefix(path, "/library/streams/"):
		fmt.Fprint(w, "1\n00:00:01,000 --> 00:00:10,000\nHello\n")
	default:
		http.NotFound(w, r)
	}
}

var types = map[string]string{"1": "movie", "2": "show", "4": "episode"}

func (s *Server) genres(typ string) []string {
	var out []string
	for _, it := range s.Items {
		if it.Type == types[typ] {
			out = append(out, it.Genres...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (s *Server) list(typ, genre, start, size string, send func(object)) {
	var all []object
	for _, k := range s.Order {
		it := s.Items[k]
		if it.Type == types[typ] && (genre == "" || slices.Contains(it.Genres, genre)) {
			all = append(all, s.meta(it, false))
		}
	}
	from, _ := strconv.Atoi(start)
	n, _ := strconv.Atoi(size)
	total := len(all)
	if s.Truncate {
		all = all[:total/2]
	}
	from = min(from, len(all))
	send(object{"totalSize": total, "Metadata": all[from:min(from+n, len(all))]})
}

// timeline records progress, and counts a play past 90% as Plex does.
func (s *Server) timeline(key, state, at string) {
	s.Timeline = append(s.Timeline, key+" "+state+" "+at)
	it := s.Items[key]
	if it == nil {
		return
	}
	ms, _ := strconv.ParseInt(at, 10, 64)
	it.Viewed = time.Now().Unix()
	if float64(ms) >= 0.9*float64(Length.Milliseconds()) {
		if state == "stopped" {
			it.Views++
			it.Offset = 0
		}
		return
	}
	it.Offset = ms
}

// wav is Length of silence.
var wav = func() []byte {
	const rate = 8000
	n := uint32(rate * int(Length/time.Second))
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, 36+n)
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate), uint16(1), uint16(8)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, n)
	b.Write(bytes.Repeat([]byte{128}, int(n)))
	return b.Bytes()
}()

// poster draws a gradient with a disc, its colors picked by path.
func poster(path string) image.Image {
	h := fnv.New32a()
	h.Write([]byte(path))
	v := h.Sum32()
	r, g, b := int(v&0xff), int(v>>8&0xff), int(v>>16&0xff)
	img := image.NewRGBA(image.Rect(0, 0, 120, 180))
	for y := range 180 {
		for x := range 120 {
			c := color.RGBA{uint8(r * (240 - y) / 240), uint8(g * (60 + y) / 240), uint8(b * (240 - y/2) / 240), 255}
			if dx, dy := x-60, y-int(60+v>>24%60); dx*dx+dy*dy < 900 {
				c = color.RGBA{uint8(255 - r/3), uint8(255 - g/3), uint8(200 - b/3), 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}
