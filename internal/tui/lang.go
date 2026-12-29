package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/language"

	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/player"
)

const audioOriginal = "original"

// lang brings a language code to one form: fr, fra, fre and fr-CA are all
// "fr". "" if it isn't one.
func lang(code string) string {
	t, err := language.Parse(strings.TrimSpace(code))
	if err != nil || t == language.Und {
		return ""
	}
	b, _ := t.Base()
	return b.String()
}

// parseLangs reads "fr,en".
func parseLangs(s string) ([]string, error) {
	var out []string
	for _, c := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		l := lang(c)
		if l == "" {
			return nil, fmt.Errorf("%q isn't a language code; use fr, en, ja…", c)
		}
		out = append(out, l)
	}
	return out, nil
}

// chooseTracks applies the language settings to a file.
func (m *Model) chooseTracks(f *player.File, d *media.Detail) {
	v := d.Versions[0]
	if m.cfg.AudioLang == audioOriginal {
		f.Audio = originalAudio(v.Audio, d.Countries)
	} else if want, _ := parseLangs(m.cfg.AudioLang); len(want) > 0 {
		f.Audio = audioIn(v.Audio, want)
	}
	spoken := ""
	if f.Audio > 0 {
		spoken = lang(v.Audio[f.Audio-1].Language)
	} else if len(v.Audio) == 1 {
		spoken = lang(v.Audio[0].Language)
	}

	f.SubLangs, _ = parseLangs(m.cfg.SubLang)
	selected := -1
	for _, want := range f.SubLangs {
		if want == spoken || slices.ContainsFunc(v.SubLangs, func(l string) bool { return lang(l) == want }) {
			break // nothing to show, or mpv finds it in the file by itself
		}
		if selected = slices.IndexFunc(v.Subtitles, func(s media.Subtitle) bool { return lang(s.Language) == want }); selected >= 0 {
			break
		}
	}
	for i, s := range v.Subtitles {
		f.Subtitles = append(f.Subtitles, player.Subtitle{URL: m.backend.Stream(s.Path).URL,
			Title: s.Title, Language: s.Language, Select: i == selected})
	}
}

// audioIn is the first track in the best available language, from 1; 0 if
// there's none.
func audioIn(tracks []media.Audio, want []string) int {
	for _, w := range want {
		for i, t := range tracks {
			if lang(t.Language) == w && !aside.MatchString(t.Title) {
				return i + 1
			}
		}
	}
	return 0
}

var (
	aside = regexp.MustCompile(`(?i)comment|descri|\bAD\b`)
	// "VO", "V.O.", "Original"; not "VOF" or "VOST".
	markedVO = regexp.MustCompile(`(?i)(^|[^\pL])(v\.?o\.?|original|originale)([^\pL]|$)`)
)

// originalAudio finds the track in the original language, from 1, or 0
// when nothing tells. Plex doesn't say outright, so it goes by the track's
// own marking, then by the countries of origin.
func originalAudio(tracks []media.Audio, countries []string) int {
	for i, t := range tracks {
		if !aside.MatchString(t.Title) && (t.Original || markedVO.MatchString(t.Title)) {
			return i + 1
		}
	}
	for _, c := range countries {
		if n := audioIn(tracks, spokenIn[c]); n > 0 {
			return n
		}
	}
	return 0
}

// spokenIn maps countries, as Plex names them, to the languages their
// films are mostly in.
var spokenIn = map[string][]string{
	"United States of America": {"en"}, "United States": {"en"}, "USA": {"en"},
	"United Kingdom": {"en"}, "Ireland": {"en"}, "Australia": {"en"}, "New Zealand": {"en"},
	"Canada": {"en", "fr"}, "France": {"fr"}, "Belgium": {"fr", "nl"}, "Switzerland": {"de", "fr", "it"},
	"Germany": {"de"}, "West Germany": {"de"}, "Austria": {"de"}, "Netherlands": {"nl"}, "Italy": {"it"},
	"Spain": {"es", "ca"}, "Mexico": {"es"}, "Argentina": {"es"}, "Chile": {"es"}, "Colombia": {"es"},
	"Portugal": {"pt"}, "Brazil": {"pt"}, "Japan": {"ja"}, "South Korea": {"ko"}, "Korea": {"ko"},
	"China": {"zh", "yue"}, "Hong Kong": {"yue", "zh"}, "Taiwan": {"zh"}, "India": {"hi", "ta", "te", "ml"},
	"Thailand": {"th"}, "Vietnam": {"vi"}, "Indonesia": {"id"}, "Iran": {"fa"}, "Israel": {"he"}, "Turkey": {"tr"},
	"Russia": {"ru"}, "Soviet Union": {"ru"}, "Ukraine": {"uk"}, "Poland": {"pl"}, "Czech Republic": {"cs"},
	"Czechoslovakia": {"cs"}, "Hungary": {"hu"}, "Romania": {"ro"}, "Bulgaria": {"bg"}, "Greece": {"el"},
	"Sweden": {"sv"}, "Norway": {"no", "nb"}, "Denmark": {"da"}, "Finland": {"fi"}, "Iceland": {"is"},
	"Egypt": {"ar"}, "Lebanon": {"ar"}, "Morocco": {"ar", "fr"}, "Algeria": {"ar", "fr"}, "Tunisia": {"ar", "fr"},
}
