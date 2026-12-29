package player

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/tipii/plextui/internal/media"
	"github.com/tipii/plextui/internal/plex"
	"github.com/tipii/plextui/internal/plextest"
)

func setup(t *testing.T) (*Player, func(key string, start time.Duration) File) {
	t.Helper()
	if err := Available(); err != nil {
		t.Skip(err)
	}
	h := httptest.NewServer(plextest.New())
	t.Cleanup(h.Close)
	b := plex.New(h.URL, plextest.Token)
	p := New("--no-config", "--vo=null", "--ao=null")
	t.Cleanup(p.Close)
	return p, func(key string, start time.Duration) File {
		return File{Stream: b.Stream("/library/parts/" + key + "/file.wav"), Title: key, Start: start}
	}
}

func wait(t *testing.T, p *Player, what string, ok func(State) bool) State {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if s := p.State(); ok(s) {
			return s
		}
	}
	t.Fatalf("timed out waiting for %s: %+v", what, p.State())
	return State{}
}

func TestPlay(t *testing.T) {
	t.Parallel()
	p, file := setup(t)
	if err := p.Play(1, file("100", 8*time.Second)); err != nil {
		t.Fatal(err)
	}
	s := wait(t, p, "playback", func(s State) bool { return s.Duration > 0 && s.Position > 8*time.Second })
	if s.Duration != plextest.Length || s.Position > 12*time.Second {
		t.Errorf("started at %v of %v, want 8s of 20s", s.Position, s.Duration)
	}
	// Replacing a file isn't an end, and the start doesn't carry over.
	if err := p.Play(2, file("101", 0)); err != nil {
		t.Fatal(err)
	}
	s = wait(t, p, "the second file", func(s State) bool { return s.Duration > 0 && s.Position > 0 })
	if s.ID != 2 || s.End != NotEnded || s.Position > 5*time.Second {
		t.Errorf("second file: %+v", s)
	}
	// An older request arriving late is ignored.
	if err := p.Play(1, file("100", 0)); err != nil || p.State().ID != 2 {
		t.Errorf("a stale Play took over: %v, %+v", err, p.State())
	}
	if err := p.Play(3, file("102", 19*time.Second)); err != nil {
		t.Fatal(err)
	}
	wait(t, p, "the end", func(s State) bool { return s.End == Finished })
}

func TestFailuresAndClosing(t *testing.T) {
	t.Parallel()
	p, file := setup(t)
	bad := file("100", 0)
	bad.Stream.Headers = nil // no token: 401
	if err := p.Play(1, bad); err != nil {
		t.Fatal(err)
	}
	if s := wait(t, p, "an error", func(s State) bool { return s.End != NotEnded }); s.End != Failed || s.Err == "" {
		t.Errorf("a refused file gave %+v", s)
	}
	if err := p.Play(2, file("100", 5*time.Second)); err != nil {
		t.Fatal(err)
	}
	wait(t, p, "playback", func(s State) bool { return s.Position > 5*time.Second })
	_ = p.command("quit") // what q does in mpv's window
	if s := wait(t, p, "closing", func(s State) bool { return s.End != NotEnded }); s.End != Closed || s.Position < 5*time.Second {
		t.Errorf("closing mpv gave %+v; the position must survive", s)
	}
	if err := p.Play(3, file("101", 0)); err != nil {
		t.Fatalf("playing after mpv was closed: %v", err)
	}
	wait(t, p, "playback in a new mpv", func(s State) bool { return s.ID == 3 && s.Position > 0 })
}

// A real file with French (default) and English audio and subtitles.
func TestLanguages(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	dir := t.TempDir()
	srt, mkv := dir+"/s.srt", dir+"/m.mkv"
	if err := os.WriteFile(srt, []byte("1\n00:00:00,000 --> 00:00:19,000\nx\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=300:d=20", "-f", "lavfi", "-i", "sine=500:d=20",
		"-i", srt, "-i", srt, "-map", "0", "-map", "1", "-map", "2", "-map", "3", "-c:a", "flac", "-c:s", "srt",
		"-metadata:s:a:0", "language=fre", "-metadata:s:a:1", "language=eng",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:1", "language=fre", "-disposition:a:0", "default", mkv).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
	p, _ := setup(t)
	play := func(id int, f File, audio, sub string) {
		t.Helper()
		f.Stream = media.Stream{URL: mkv, Headers: []string{}}
		if err := p.Play(id, f); err != nil {
			t.Fatal(err)
		}
		wait(t, p, "playback", func(s State) bool { return s.ID == id && s.Position > 300*time.Millisecond })
		if s := p.State(); s.AudioLang != audio || s.SubLang != sub {
			t.Errorf("play %d: audio %q, subtitles %q; want %q, %q", id, s.AudioLang, s.SubLang, audio, sub)
		}
	}
	play(1, File{Audio: 2, SubLangs: []string{"fr"}}, "eng", "fre")
	play(2, File{Audio: 1, SubLangs: []string{"fr"}}, "fre", "") // spoken already
	play(3, File{Audio: 2, SubLangs: []string{"de"}, Subtitles: []Subtitle{{URL: srt, Title: "Deutsch", Language: "ger", Select: true}}}, "eng", "ger")
}
