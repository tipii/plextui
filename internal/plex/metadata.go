package plex

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tipii/plextui/internal/media"
)

type tag struct {
	Tag string `json:"tag"`
}

// tagList ignores anything but a list, in case a plain field shares its
// name but for the case (as "rating" and "Rating" do).
type tagList []tag

func (l *tagList) UnmarshalJSON(b []byte) error {
	var ts []tag
	if json.Unmarshal(b, &ts) == nil {
		*l = ts
	}
	return nil
}

// flag is a boolean Plex may write as true, 1 or "1".
type flag bool

func (f *flag) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	*f = s == "true" || s == "1"
	return nil
}

// metadata is a Plex item, in listings and on its own.
type metadata struct {
	// Plex sends "Rating", a list of review scores, beside "rating", a
	// number. encoding/json falls back to ignoring case, so without a field
	// of its own the list would be decoded into the number, and fail.
	RatingList json.RawMessage `json:"Rating"`

	RatingKey             string  `json:"ratingKey"`
	Type                  string  `json:"type"`
	Subtype               string  `json:"subtype"`
	Title                 string  `json:"title"`
	TitleSort             string  `json:"titleSort"`
	Summary               string  `json:"summary"`
	Tagline               string  `json:"tagline"`
	Studio                string  `json:"studio"`
	Year                  int     `json:"year"`
	OriginallyAvailableAt string  `json:"originallyAvailableAt"`
	Duration              int64   `json:"duration"`
	Rating                float64 `json:"rating"`
	AudienceRating        float64 `json:"audienceRating"`
	ContentRating         string  `json:"contentRating"`
	Thumb                 string  `json:"thumb"`
	AddedAt               int64   `json:"addedAt"`
	ViewCount             int     `json:"viewCount"`
	ViewOffset            int64   `json:"viewOffset"`
	LastViewedAt          int64   `json:"lastViewedAt"`

	Index                int    `json:"index"`
	ParentIndex          int    `json:"parentIndex"`
	ParentRatingKey      string `json:"parentRatingKey"`
	ParentTitle          string `json:"parentTitle"`
	ParentThumb          string `json:"parentThumb"`
	GrandparentRatingKey string `json:"grandparentRatingKey"`
	GrandparentTitle     string `json:"grandparentTitle"`
	GrandparentThumb     string `json:"grandparentThumb"`

	PrimaryExtraKey string  `json:"primaryExtraKey"`
	Genre           tagList `json:"Genre"`
	Country         tagList `json:"Country"`
	Director        tagList `json:"Director"`
	Writer          tagList `json:"Writer"`
	Role            tagList `json:"Role"`
	Marker          []struct {
		Type  string `json:"type"`
		Start int64  `json:"startTimeOffset"`
		End   int64  `json:"endTimeOffset"`
		Final flag   `json:"final"`
	} `json:"Marker"`
	Media []struct {
		VideoResolution string  `json:"videoResolution"`
		VideoCodec      string  `json:"videoCodec"`
		AudioCodec      string  `json:"audioCodec"`
		AudioChannels   float64 `json:"audioChannels"`
		Container       string  `json:"container"`
		Part            []struct {
			Key    string `json:"key"`
			Stream []struct {
				StreamType   int    `json:"streamType"`
				Key          string `json:"key"`
				DisplayTitle string `json:"displayTitle"`
				Title        string `json:"title"`
				Forced       flag   `json:"forced"`
				Original     flag   `json:"original"`
				LanguageCode string `json:"languageCode"`
			} `json:"Stream"`
		} `json:"Part"`
	} `json:"Media"`
	Extras struct {
		Metadata []metadata `json:"Metadata"`
	} `json:"Extras"`
}

func (m metadata) item() media.Item {
	it := media.Item{
		Kind: media.Kind(m.Type), Key: m.RatingKey, Title: m.Title, SortTitle: m.TitleSort,
		Summary: m.Summary, Year: m.Year, Released: m.OriginallyAvailableAt,
		Duration: ms(m.Duration), Rating: m.AudienceRating, ContentRating: m.ContentRating,
		Genres: tags(m.Genre), Thumb: m.Thumb, AddedAt: unix(m.AddedAt),
		Watch: media.Watch{ViewCount: m.ViewCount, ViewOffset: ms(m.ViewOffset), LastViewedAt: unix(m.LastViewedAt)},
	}
	if it.Rating == 0 {
		it.Rating = m.Rating
	}
	if len(m.Media) > 0 {
		it.Resolution = resolution(m.Media[0].VideoResolution)
	}
	if it.Kind == media.Episode {
		it.ShowKey, it.ShowTitle, it.ShowThumb = m.GrandparentRatingKey, m.GrandparentTitle, m.GrandparentThumb
		it.SeasonKey, it.SeasonTitle, it.SeasonThumb = m.ParentRatingKey, m.ParentTitle, m.ParentThumb
		it.Season, it.Index = m.ParentIndex, m.Index
	}
	return it
}

func (m metadata) detail() *media.Detail {
	d := &media.Detail{Item: m.item(), Tagline: m.Tagline, Studio: m.Studio,
		Directors: tags(m.Director), Writers: tags(m.Writer), Cast: tags(m.Role), Countries: tags(m.Country)}
	for _, v := range m.Media {
		if len(v.Part) == 0 {
			continue
		}
		var label []string
		for _, s := range []string{resolution(v.VideoResolution), strings.ToUpper(v.VideoCodec),
			strings.TrimSpace(strings.ToUpper(v.AudioCodec) + " " + channels(v.AudioChannels)), v.Container} {
			if s != "" {
				label = append(label, s)
			}
		}
		ver := media.Version{Label: strings.Join(label, " · "), PartKey: v.Part[0].Key, Parts: len(v.Part)}
		for _, s := range v.Part[0].Stream {
			switch {
			case s.StreamType == 2:
				ver.Audio = append(ver.Audio, media.Audio{Title: s.Title, Language: s.LanguageCode, Original: bool(s.Original)})
			case s.StreamType == 3 && s.Key == "" && !bool(s.Forced):
				ver.SubLangs = append(ver.SubLangs, s.LanguageCode)
			case s.StreamType == 3 && s.Key != "": // external subtitles have a key
				ver.Subtitles = append(ver.Subtitles, media.Subtitle{Path: s.Key, Title: s.DisplayTitle, Language: s.LanguageCode})
			}
		}
		d.Versions = append(d.Versions, ver)
	}
	for _, k := range m.Marker {
		if k.Type == "intro" || k.Type == "credits" {
			d.Markers = append(d.Markers, media.Marker{Credits: k.Type == "credits", Start: ms(k.Start), End: ms(k.End), Final: bool(k.Final)})
		}
	}
	slices.SortFunc(d.Markers, func(a, b media.Marker) int { return cmp.Compare(a.Start, b.Start) })
	// The primary extra is given as a path, /library/metadata/<key>.
	d.Trailer = m.PrimaryExtraKey[strings.LastIndex(m.PrimaryExtraKey, "/")+1:]
	for _, x := range m.Extras.Metadata {
		if d.Trailer == "" && x.Subtype == "trailer" {
			d.Trailer = x.RatingKey
		}
	}
	return d
}

func resolution(r string) string {
	switch r = strings.ToLower(r); r {
	case "":
		return ""
	case "4k", "sd":
		return strings.ToUpper(r)
	}
	if _, err := strconv.Atoi(r); err == nil {
		return r + "p"
	}
	return r
}

func channels(n float64) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "mono"
	case 2:
		return "stereo"
	case 6:
		return "5.1"
	case 8:
		return "7.1"
	}
	return strconv.FormatFloat(n, 'f', -1, 64) + "ch"
}

func tags(ts []tag) []string {
	var out []string
	for _, t := range ts {
		if t.Tag != "" {
			out = append(out, t.Tag)
		}
	}
	return out
}

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

// unix maps the 0 Plex sends for "never" to the zero time.
func unix(s int64) time.Time {
	if s <= 0 {
		return time.Time{}
	}
	return time.Unix(s, 0)
}
