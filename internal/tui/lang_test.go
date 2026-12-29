package tui

import (
	"testing"

	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/player"
	"github.com/tipii/plextui/internal/plex"
)

func TestChooseTracks(t *testing.T) {
	a := func(title, lang string) media.Audio { return media.Audio{Title: title, Language: lang} }
	multi := []media.Audio{a("VFF", "fra"), a("Commentary", "eng"), a("English 5.1", "eng")}
	for name, c := range map[string]struct {
		audio     []media.Audio
		countries []string
		inside    []string // subtitles in the file
		external  []string
		wantAudio int
		wantSub   int // the external one selected, -1 for none
	}{
		"American film, French dub first": {multi, []string{"United States of America"}, nil, []string{"eng", "fre"}, 3, 1},
		"French film, English dub":        {multi, []string{"France"}, nil, []string{"fre"}, 1, -1},
		"marked VO, country unknown":      {[]media.Audio{a("VF", "fra"), a("VO", "jpn")}, nil, nil, []string{"fra"}, 2, 0},
		"nothing to go by":                {multi, nil, nil, []string{"fra"}, 0, 0},
		"French subtitles in the file":    {multi, []string{"United Kingdom"}, []string{"eng", "fre"}, []string{"fra"}, 3, -1},
		"VOF isn't VO":                    {[]media.Audio{a("VOF", "fra"), a("", "eng")}, []string{"Ireland"}, nil, nil, 2, -1},
	} {
		m := &Model{backend: plex.New("http://x", "t")}
		m.cfg.AudioLang, m.cfg.SubLang = "original", "fr"
		v := media.Version{Audio: c.audio, SubLangs: c.inside}
		for _, l := range c.external {
			v.Subtitles = append(v.Subtitles, media.Subtitle{Path: "/" + l, Language: l})
		}
		var f player.File
		m.chooseTracks(&f, &media.Detail{Countries: c.countries, Versions: []media.Version{v}})
		sub := -1
		for i, s := range f.Subtitles {
			if s.Select {
				sub = i
			}
		}
		if f.Audio != c.wantAudio || sub != c.wantSub {
			t.Errorf("%s: audio %d, subtitles %d; want %d, %d", name, f.Audio, sub, c.wantAudio, c.wantSub)
		}
	}
	if _, err := parseLangs("french"); err == nil {
		t.Error("“french” isn't a code, and should be refused")
	}
}
