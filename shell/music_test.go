package shell

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/kario-os/kario/statefile"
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

// phone-audiod plays the library's files by their paths as a user of its
// own (docs/17 §5.8), through its group: media/ is the group's to pass
// through, the folders to list, the files to read. What the computer
// copies in, and what an older Shell made (0700 and 0600: a phone back
// from an older image) once the library is scanned; never through a
// link, and nothing in hidden folders. Without the group nothing changes.
func TestMusicSharedWithAudiod(t *testing.T) {
	gid := os.Getgid()
	if groups, _ := os.Getgroups(); len(groups) > 0 {
		for _, g := range groups {
			if g != gid && g != 0 {
				gid = g
				break
			}
		}
	}
	base := t.TempDir()
	media := filepath.Join(base, "media")
	dir := filepath.Join(media, "music")
	musicWAV(t, filepath.Join(dir, "Old", "a.wav"), 100)
	musicWAV(t, filepath.Join(dir, ".hidden", "b.wav"), 100)
	os.WriteFile(filepath.Join(base, "secret.flac"), []byte("fLaC"), 0o600)
	os.Symlink(filepath.Join(base, "secret.flac"), filepath.Join(dir, "link.flac"))
	l := &musicLib{dir: dir, gid: gid, infos: map[string]probed{}, files: map[string]*musicEntry{}}
	is := func(p string, mode os.FileMode, group int) {
		t.Helper()
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if g := int(fi.Sys().(*syscall.Stat_t).Gid); fi.Mode().Perm() != mode || g != group {
			t.Errorf("%s: %o group %d, want %o group %d", p, fi.Mode().Perm(), g, mode, group)
		}
	}
	l.scan()
	is(media, 0o710, gid)
	is(dir, 0o750, gid)
	is(filepath.Join(dir, "Old"), 0o750, gid)
	is(filepath.Join(dir, "Old", "a.wav"), 0o640, gid)
	is(filepath.Join(dir, ".hidden", "b.wav"), 0o600, os.Getgid())
	is(filepath.Join(base, "secret.flac"), 0o600, os.Getgid())
	if _, err := l.usbSave("New/Disc 1/01.flac", strings.NewReader("fLaC")); err != nil {
		t.Fatal(err)
	}
	if err := l.usbMakeDir("Live/2024"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"New", "New/Disc 1", "Live", "Live/2024"} {
		is(filepath.Join(dir, d), 0o750, gid)
	}
	is(filepath.Join(dir, "New", "Disc 1", "01.flac"), 0o640, gid)

	alone := &musicLib{dir: filepath.Join(base, "alone", "music"), infos: map[string]probed{}, files: map[string]*musicEntry{}}
	if _, err := alone.usbSave("New/01.flac", strings.NewReader("fLaC")); err != nil {
		t.Fatal(err)
	}
	alone.scan()
	is(filepath.Join(alone.dir, "New"), 0o700, os.Getgid())
	is(filepath.Join(alone.dir, "New", "01.flac"), 0o600, os.Getgid())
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

// A track the computer copies into Music is whole on the disk before it
// takes its name, and its folder is synced after the rename: a power cut
// leaves the whole track or none. A copy that does not sync is refused
// and leaves nothing. Before, the copy was renamed with its blocks still
// in the page cache, and after a power cut a track just copied could come
// back empty under its name.
func TestMusicCopyWholeBeforeItsName(t *testing.T) {
	dir := t.TempDir()
	l := &musicLib{dir: dir, infos: map[string]probed{}, files: map[string]*musicEntry{}}
	album := filepath.Join(dir, "Album")
	var seen []string
	statefile.WatchSyncs(func(p string) {
		if p != album && filepath.Dir(p) != album {
			return
		}
		raw, _ := os.ReadFile(p)
		_, err := os.Lstat(filepath.Join(album, "01.flac"))
		seen = append(seen, fmt.Sprintf("%s %q named=%v", filepath.Base(p), raw, err == nil))
	})
	t.Cleanup(func() { statefile.WatchSyncs(nil) })
	if got, err := l.usbSave("Album/01.flac", strings.NewReader("fLaC")); err != nil || got != "Album/01.flac" {
		t.Fatalf("%q %v", got, err)
	}
	if len(seen) != 2 || !regexp.MustCompile(`^\.copy-[0-9a-z]+ "fLaC" named=false$`).MatchString(seen[0]) || seen[1] != `Album "" named=true` {
		t.Fatalf("synced %q, want the copy whole before its rename, then its folder", seen)
	}

	saved := syncFile
	t.Cleanup(func() { syncFile = saved })
	syncFile = func(string) error { return syscall.EIO }
	if got, err := l.usbSave("Album/02.flac", strings.NewReader("fLaC")); !errors.Is(err, syscall.EIO) {
		t.Fatalf("a copy that did not sync: %q %v", got, err)
	}
	ents, _ := os.ReadDir(album)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != "01.flac" {
		t.Fatalf("after a copy that did not sync the album holds %q", names)
	}
}

// A copy from the computer cut short by a crash or a power cut (the
// temporary file usbSave writes beside the track, which neither the
// computer nor the user sees) is gone once the Shell opens the library,
// in whatever folder it is; tracks and other files stay, and so does a
// copy under way once the library is open. Before, it stayed for good: up
// to 9 GB a copy, that nobody could see or delete.
func TestMusicCopiesCutShortRemoved(t *testing.T) {
	c, logs := musicCore(t)
	dir := c.musicDir()
	deep := filepath.Join("A", "B", "C", "D", "E", "F", "G", "H")
	cut := []string{filepath.Join("Album", ".copy-x"), ".copy-1k", filepath.Join(deep, ".copy-9z")}
	kept := []string{filepath.Join("Album", "01.flac"), filepath.Join("Album", ".DS_Store"), filepath.Join(deep, "09.flac")}
	put := func(name string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("half a track"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	there := func(name string) bool {
		_, err := os.Lstat(filepath.Join(dir, name))
		return err == nil
	}
	for _, name := range append(cut, kept...) {
		put(name)
	}
	l := c.music()
	for _, name := range cut {
		if there(name) {
			t.Errorf("%s: still there once the library is opened", name)
		}
	}
	for _, name := range kept {
		if !there(name) {
			t.Errorf("%s: removed", name)
		}
	}
	if want := "music: removed 3 copies cut short\n"; logs.String() != want {
		t.Errorf("logged %q, want %q", logs.String(), want)
	}

	under := filepath.Join("Album", ".copy-y")
	put(under)
	if c.music() != l {
		t.Fatal("the library was opened again")
	}
	if !there(under) {
		t.Error("a copy under way while the library is open was removed")
	}
}
