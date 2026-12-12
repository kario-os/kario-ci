package shell

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

func musicWAV(t *testing.T, path string, frames int) {
	t.Helper()
	le := binary.LittleEndian
	b := make([]byte, 44+2*frames)
	copy(b, "RIFF")
	le.PutUint32(b[4:], uint32(36+2*frames))
	copy(b[8:], "WAVEfmt ")
	le.PutUint32(b[16:], 16)
	le.PutUint16(b[20:], 1)
	le.PutUint16(b[22:], 1)
	le.PutUint32(b[24:], 44100)
	le.PutUint32(b[28:], 88200)
	le.PutUint16(b[32:], 2)
	le.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	le.PutUint32(b[40:], uint32(2*frames))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMusicLibrary(t *testing.T) {
	dir := t.TempDir()
	l := &musicLib{dir: dir, infos: map[string]probed{}, files: map[string]*musicEntry{}}
	musicWAV(t, filepath.Join(dir, "loose.wav"), 44100)
	musicWAV(t, filepath.Join(dir, "Band", "Album", "image.wav"), 3*44100)
	os.WriteFile(filepath.Join(dir, "Band", "Album", "image.cue"), []byte("REM REPLAYGAIN_ALBUM_GAIN -4.00 dB\nPERFORMER \"Band\"\nTITLE \"Album\"\nFILE \"image.wav\" WAVE\nTRACK 01 AUDIO\nTITLE \"First\"\nREM REPLAYGAIN_TRACK_GAIN -2.00 dB\nINDEX 01 00:00:00\nTRACK 02 AUDIO\nTITLE \"Second\"\nINDEX 01 00:01:00\n"), 0o600)
	musicWAV(t, filepath.Join(dir, ".hidden", "x.wav"), 100)
	os.Symlink("/etc", filepath.Join(dir, "link"))
	list := l.scan()
	var ids []string
	for _, tr := range list {
		ids = append(ids, tr.ID)
	}
	want := []string{"music:loose.wav", "music:Band/Album/image.cue#1", "music:Band/Album/image.cue#2"}
	if strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Fatalf("tracks %v, want %v (the image is not listed on its own; hidden folders and links are skipped)", ids, want)
	}
	first := list[1]
	if first.Title != "First" || first.Album != "Album" || first.Folder != "Band/Album" || first.Format != "WAV 16/44.1" || first.From != "cue" || first.LenMS != 1000 || !first.Lossless {
		t.Fatalf("%+v", first)
	}
	if list[0].Album == "" {
		t.Fatal("a loose track gets the library's own album name")
	}
	if s := first.spec(gainTrack); s.GainDB != -2 || s.Track != 1 || s.Media != first.ID {
		t.Fatalf("track gain: %+v", s)
	}
	if s := list[2].spec(gainTrack); s.GainDB != -4 {
		t.Fatalf("no track gain falls back to the album's: %+v", s)
	}
	if s := first.spec(""); s.GainDB != 0 {
		t.Fatalf("ReplayGain off: %+v", s)
	}
	if _, ok := l.find("music:Band/Album/image.wav"); ok {
		t.Fatal("the image is not a track of its own")
	}
	musicWAV(t, filepath.Join(dir, "new.wav"), 100)
	if _, ok := l.find("music:new.wav"); !ok {
		t.Fatal("a file added since the last listing is found")
	}
}

func TestMusicFromTheComputer(t *testing.T) {
	dir := t.TempDir()
	l := &musicLib{dir: dir, infos: map[string]probed{}, files: map[string]*musicEntry{}}
	got, err := l.usbSave("Album/01.flac", strings.NewReader("fLaC"))
	if err != nil || got != "Album/01.flac" {
		t.Fatalf("%q %v", got, err)
	}
	if got, _ := l.usbSave("Album/01.flac", strings.NewReader("fLaC")); got != "Album/01 (2).flac" {
		t.Fatalf("a taken name: %q", got)
	}
	if _, err := l.usbSave("Album/cover.jpg", strings.NewReader("jpeg")); err != nil {
		t.Fatalf("a cover picture: %v", err)
	}
	for _, bad := range []string{"../x.flac", "Album/../../x.flac", ".hidden/x.flac", "a/\x01.flac", "x.exe", strings.Repeat("d/", 10) + "x.flac"} {
		if _, err := l.usbSave(bad, strings.NewReader("x")); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	ents, ok := l.usbList("")
	if !ok || len(ents) != 1 || ents[0].name != "Album" || !ents[0].dir {
		t.Fatalf("top: %+v", ents)
	}
	ents, ok = l.usbList("Album")
	if !ok || len(ents) != 3 {
		t.Fatalf("album: %+v", ents)
	}
	if _, _, err := l.usbOpen("Album/01.flac"); err != nil {
		t.Fatal(err)
	}
	os.Symlink("/etc/passwd", filepath.Join(dir, "Album", "p.flac"))
	if _, _, err := l.usbOpen("Album/p.flac"); err == nil {
		t.Fatal("a link out of the library opened")
	}
	if err := l.usbMakeDir("Live/2024"); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "Album", ".copy-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

// A link in the library that leads out of it (absolute or relative) gets
// the computer nothing outside: no folder made, no file written, listed or
// read. A link that stays inside works as its target.
func TestMusicLinksStayInside(t *testing.T) {
	base := t.TempDir()
	dir, out := filepath.Join(base, "music"), filepath.Join(base, "outside")
	l := &musicLib{dir: dir, infos: map[string]probed{}, files: map[string]*musicEntry{}}
	if _, err := l.usbSave("Album/01.flac", strings.NewReader("fLaC")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(out, "secret.flac"), []byte("fLaC"), 0o600)
	os.Symlink(out, filepath.Join(dir, "away"))
	os.Symlink("../outside", filepath.Join(dir, "up"))
	os.Symlink("Album", filepath.Join(dir, "alias"))
	for _, link := range []string{"away", "up"} {
		if err := l.usbMakeDir(link + "/made"); err == nil {
			t.Errorf("%s: made a folder through the link", link)
		}
		if _, err := l.usbSave(link+"/new/x.flac", strings.NewReader("fLaC")); err == nil {
			t.Errorf("%s: saved through the link", link)
		}
		if _, err := l.usbSave(link+"/x.flac", strings.NewReader("fLaC")); err == nil {
			t.Errorf("%s: saved into the link's target", link)
		}
		if _, ok := l.usbList(link); ok {
			t.Errorf("%s: listed the link's target", link)
		}
		if _, _, err := l.usbOpen(link + "/secret.flac"); err == nil {
			t.Errorf("%s: opened a file outside", link)
		}
	}
	ents, _ := os.ReadDir(out)
	if len(ents) != 1 || ents[0].Name() != "secret.flac" {
		t.Fatalf("outside the library: %v", ents)
	}
	if f, _, err := l.usbOpen("alias/01.flac"); err != nil {
		t.Fatalf("a link inside the library: %v", err)
	} else {
		f.Close()
	}
	if got, err := l.usbSave("alias/02.flac", strings.NewReader("fLaC")); err != nil || got != "alias/02.flac" {
		t.Fatalf("saved through a link inside: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Album", "02.flac")); err != nil {
		t.Fatal(err)
	}
}

// musicCore is a Core with an empty music library and the log it writes.
func musicCore(t *testing.T) (*Core, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	c := &Core{log: log.New(logs, "", 0), cfg: Config{StateDir: t.TempDir()}}
	t.Cleanup(func() {
		musicLibsMu.Lock()
		delete(musicLibs, c)
		musicLibsMu.Unlock()
	})
	return c, logs
}

var musicRefusalLine = regexp.MustCompile(`^(\S+): music ([0-9a-f]{8}) not opened: (.+)$`)

// musicRefusals are the log's lines of refused audio.plays: app, ref and
// reason.
func musicRefusals(logs string) [][]string {
	var out [][]string
	for _, l := range strings.Split(logs, "\n") {
		if m := musicRefusalLine.FindStringSubmatch(l); m != nil {
			out = append(out, m[1:])
		}
	}
	return out
}

// musicPrivate: the log has no part of the paths the tests ask for.
func musicPrivate(t *testing.T, logs string) {
	t.Helper()
	for _, s := range []string{"Secret", "Song", "Music", ".flac", ".wav", "home", "/u/"} {
		if strings.Contains(logs, s) {
			t.Errorf("the log has %q:\n%s", s, logs)
		}
	}
}

// A track that is not in the library is refused with one line in the log,
// naming the track by its ref: media IDs are paths in the library, the
// user's names for folders and songs. The Shell logged nothing of it.
// Asked for again within the minute, it is not logged again.
func TestMusicPlayRefusedLogged(t *testing.T) {
	c, logs := musicCore(t)
	asks := []string{"music:home/u/Music/Secret Song.flac", "/home/u/Music/Secret Song.flac", "music:Music/Secret Song.flac#2"}
	refs := map[string]bool{}
	for i, media := range asks {
		for range 3 {
			if _, _, err := c.musicPlay("com.test.player", ui.AudioPlayArgs{Media: media}); err == nil {
				t.Fatalf("%s played", media)
			}
		}
		got := musicRefusals(logs.String())
		if len(got) != i+1 {
			t.Fatalf("%d refusals logged for %d tracks asked for three times each:\n%s", len(got), i+1, logs)
		}
		if app, why := got[i][0], got[i][2]; app != "com.test.player" || why != "no such track" {
			t.Errorf("logged as %q", got[i])
		}
		refs[got[i][1]] = true
	}
	if len(refs) != len(asks) {
		t.Errorf("%d tracks, refs %v", len(asks), refs)
	}
	musicPrivate(t, logs.String())
}

// audiod names a track it refuses by the ref in the track's spec: the one
// the Shell's own lines give that track.
func TestMusicRefInSpec(t *testing.T) {
	c, logs := musicCore(t)
	p := filepath.Join(c.musicDir(), "Music", "Secret Song.wav")
	musicWAV(t, p, 44100)
	const id = "music:Music/Secret Song.wav"
	specRef := func() string {
		t.Helper()
		req, _, err := c.musicPlay("com.test.player", ui.AudioPlayArgs{Media: id})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(req["track"])
		var track struct{ Path, Ref string }
		if err := json.Unmarshal(raw, &track); err != nil || track.Path != p {
			t.Fatalf("the track's spec %s", raw)
		}
		return track.Ref
	}
	ref := specRef()
	if !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(ref) || specRef() != ref {
		t.Fatalf("the track's ref %q", ref)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	c.music().scan()
	if _, _, err := c.musicPlay("com.test.player", ui.AudioPlayArgs{Media: id}); err == nil {
		t.Fatal("a removed track played")
	}
	if got := musicRefusals(logs.String()); len(got) != 1 || got[0][1] != ref {
		t.Fatalf("the spec's ref is %s; logged:\n%s", ref, logs)
	}
	musicPrivate(t, logs.String())
}

// A minute on, the same refusal is logged again; another app's is a line
// of its own; an app making IDs up gets at most maxMusicRefusals lines a
// minute.
func TestMusicRefusalsLimited(t *testing.T) {
	c, logs := musicCore(t)
	play := func(app, media string) {
		t.Helper()
		if _, _, err := c.musicPlay(app, ui.AudioPlayArgs{Media: media}); err == nil {
			t.Fatalf("%s played", media)
		}
	}
	logged := func(want int) {
		t.Helper()
		if got := musicRefusals(logs.String()); len(got) != want {
			t.Fatalf("%d refusals logged, want %d:\n%s", len(got), want, logs)
		}
	}
	play("com.test.player", "music:gone.flac")
	play("com.test.player", "music:gone.flac")
	logged(1)
	play("com.test.other", "music:gone.flac")
	logged(2)
	l := c.music()
	l.logMu.Lock()
	for k, at := range l.logged {
		l.logged[k] = at.Add(-musicRefusalEvery)
	}
	l.logMu.Unlock()
	play("com.test.player", "music:gone.flac")
	logged(3)
	for i := range 2 * maxMusicRefusals {
		play("com.test.player", fmt.Sprintf("music:made-up-%d.flac", i))
	}
	logged(2 + maxMusicRefusals)
}
