package shell

import (
	"crypto/hmac"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/hifi"
	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/audio/tags"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The music library: the files under media/music, with their folders (an
// album copied from a computer stays an album folder). Tracks come from
// the files' headers and tags (audio/musicfile): cue sheets and SACD
// images become their tracks, and the files a cue sheet plays are not
// listed again on their own. Apps see "music:<path in the library>" and,
// for a track of a cue sheet or an SACD image, "#<n>"; never a file path.
//
// The index lives in memory, refreshed by size and modification time on
// every listing, so files added over USB (or any other way) show up and
// removed ones go.

type musicLib struct {
	dir   string
	gid   int        // audiodGroup's, 0 without it
	mu    sync.Mutex // the index; saving files
	infos map[string]probed
	files map[string]*musicEntry
	list  []musicTrack

	logMu  sync.Mutex
	logged map[string]time.Time // refusals logged in the last minute, by app, ref and reason
}

type stamp struct {
	size int64
	mod  time.Time
}

type probed struct {
	stamp
	info musicfile.Info
	err  error
}

// musicEntry is one file's tracks, kept while it and (for a cue sheet)
// its folder do not change.
type musicEntry struct {
	stamp
	dirMod time.Time
	tracks []musicfile.Track
	err    error
}

// musicTrack is a library track: what media.list gives (ui.MediaItem) and
// where it is.
type musicTrack struct {
	ui.MediaItem
	path  string
	index int
	mt    musicfile.Track
}

var (
	musicLibsMu sync.Mutex
	musicLibs   = map[*Core]*musicLib{}
)

// music is the Core's library. Opening it removes the copies from the
// computer a crash or a power cut left (removeCutCopies): every copy gets
// the library here first, so none of this Shell's is under way yet.
func (c *Core) music() *musicLib {
	musicLibsMu.Lock()
	defer musicLibsMu.Unlock()
	l := musicLibs[c]
	if l == nil {
		l = &musicLib{dir: c.musicDir(), gid: lookupGroup(audiodGroup), infos: map[string]probed{}, files: map[string]*musicEntry{}}
		l.removeCutCopies(c.log.Printf)
		musicLibs[c] = l
	}
	return l
}

const maxMusicDepth = 8

// phone-audiod plays the library's tracks by their paths, as a user of
// its own (docs/17 §5.8): media/ is its group's to pass through (the
// photos in it stay the Shell's alone), the library's folders its to
// list and its files to read; the Shell alone writes them. What an older
// Shell made (0700, 0600: a phone back from an older image) or anything
// else put there is given to the group at the next scan, before audiod is
// asked to play it.
const (
	audiodGroup   = "phone-audiod"
	mediaDirMode  = 0o710
	musicDirMode  = 0o750
	musicFileMode = 0o640
)

// lookupGroup is the group's number, 0 where there is none (a developer
// machine; the selftest's audiod runs as the Shell).
func lookupGroup(name string) int {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0
	}
	gid, _ := strconv.Atoi(g.Gid)
	return gid
}

// dirMode is what the library's folders are made with.
func (l *musicLib) dirMode() fs.FileMode {
	if l.gid == 0 {
		return 0o700
	}
	return musicDirMode
}

// share gives the folder or file at p audiod's group with mode, as far as
// it lacks them; never through a link.
func (l *musicLib) share(p string, mode fs.FileMode) {
	if l.gid == 0 {
		return
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.IsDir() && !fi.Mode().IsRegular() {
		return
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Gid) != l.gid {
		_ = os.Lchown(p, -1, l.gid)
	}
	if fi.Mode().Perm() != mode {
		_ = os.Chmod(p, mode)
	}
}

// shareTop shares media/ and the library's top.
func (l *musicLib) shareTop() {
	l.share(filepath.Dir(l.dir), mediaDirMode)
	l.share(l.dir, musicDirMode)
}

// mkdirs makes the folder dir of root (the library) and those above it,
// each shared.
func (l *musicLib) mkdirs(root *os.Root, dir string) error {
	if err := root.MkdirAll(dir, l.dirMode()); err != nil {
		return err
	}
	for d := filepath.Clean(dir); d != "." && d != string(filepath.Separator); d = filepath.Dir(d) {
		l.share(filepath.Join(l.dir, d), musicDirMode)
	}
	return nil
}

func stampOf(fi fs.FileInfo) stamp { return stamp{fi.Size(), fi.ModTime()} }

// probe reads a file's info, from the cache while the file is unchanged.
func (l *musicLib) probe(p string) (musicfile.Info, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return musicfile.Info{}, err
	}
	if c, ok := l.infos[p]; ok && c.stamp == stampOf(fi) {
		return c.info, c.err
	}
	i, err := musicfile.Probe(p)
	if c := i.Tags.Cover; c != nil {
		// The index keeps that there is a cover, not the image.
		i.Tags.Cover = &tags.Cover{MIME: c.MIME, Offset: c.Offset, Size: c.Size}
	}
	l.infos[p] = probed{stampOf(fi), i, err}
	return i, err
}

// scan refreshes the index.
func (l *musicLib) scan() []musicTrack {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.shareTop()
	var files []string
	_ = filepath.WalkDir(l.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(l.dir, p)
		if rel == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if strings.Count(rel, string(filepath.Separator)) >= maxMusicDepth {
				return filepath.SkipDir
			}
			l.share(p, musicDirMode)
			return nil
		}
		if d.Type().IsRegular() {
			l.share(p, musicFileMode)
			if musicfile.IsMusic(d.Name()) {
				files = append(files, p)
			}
		}
		return nil
	})
	keep := map[string]bool{}
	hidden := map[string]bool{}
	for _, p := range files {
		keep[p] = true
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		var dirMod time.Time
		if musicfile.IsSheet(p) {
			if di, err := os.Stat(filepath.Dir(p)); err == nil {
				dirMod = di.ModTime()
			}
		}
		e := l.files[p]
		if e == nil || e.stamp != stampOf(fi) || !e.dirMod.Equal(dirMod) || musicfile.IsSheet(p) && depsChanged(e, l) {
			ts, err := musicfile.Expand(p, l.probe)
			e = &musicEntry{stamp: stampOf(fi), dirMod: dirMod, tracks: ts, err: err}
			l.files[p] = e
		}
		for _, t := range e.tracks {
			for _, u := range t.Uses {
				hidden[u] = true
			}
		}
	}
	for p := range l.files {
		if !keep[p] {
			delete(l.files, p)
		}
	}
	for p := range l.infos {
		if _, err := os.Stat(p); err != nil {
			delete(l.infos, p)
		}
	}
	var out []musicTrack
	for _, p := range files {
		e := l.files[p]
		if e == nil || e.err != nil || hidden[p] {
			continue
		}
		for _, t := range e.tracks {
			out = append(out, l.item(p, t))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Folder != b.Folder:
			return a.Folder < b.Folder
		case a.Album != b.Album:
			return a.Album < b.Album
		case a.Disc != b.Disc:
			return a.Disc < b.Disc
		case a.Number != b.Number:
			return a.Number < b.Number
		case a.path != b.path:
			return a.path < b.path
		}
		return a.index < b.index
	})
	l.list = out
	return out
}

// depsChanged: a file a cue sheet plays changed since it was read.
func depsChanged(e *musicEntry, l *musicLib) bool {
	for _, t := range e.tracks {
		for _, u := range t.Uses {
			fi, err := os.Stat(u)
			if c, ok := l.infos[u]; err != nil || !ok || c.stamp != stampOf(fi) {
				return true
			}
		}
	}
	return false
}

var lossless = map[string]bool{musicfile.FLAC: true, musicfile.PCM: true, musicfile.ALAC: true, musicfile.APE: true,
	musicfile.WavPack: true, musicfile.DSD: true, musicfile.DST: true}

func (l *musicLib) item(p string, t musicfile.Track) musicTrack {
	rel, _ := filepath.Rel(l.dir, p)
	rel = filepath.ToSlash(rel)
	id := "music:" + rel
	if t.Index > 0 {
		id += "#" + strconv.Itoa(t.Index)
	}
	folder := path.Dir(rel)
	if folder == "." {
		folder = ""
	}
	m := musicTrack{
		MediaItem: ui.MediaItem{ID: id, Kind: ui.MediaAudio, Title: t.Title, Artist: t.Artist, LenMS: int(t.LenMS()),
			Album: t.Album, AlbumArtist: t.AlbumArtist, Number: t.Number, Disc: t.Disc, Genre: t.Genre, Year: t.Date,
			Folder: folder, Format: t.Info.Label(), Quality: t.Info.Quality(), Codec: t.Info.Codec,
			Rate: t.Info.Rate, Bits: t.Info.Bits, Channels: t.Info.Channels, Lossless: lossless[t.Info.Codec],
			ReplayGain: t.HasTrackGain || t.HasAlbumGain, Cover: t.Cover},
		path: p, index: t.Index, mt: t,
	}
	if fi, err := os.Stat(p); err == nil {
		m.Size, m.At = fi.Size(), fi.ModTime().Unix()
	}
	switch {
	case musicfile.IsSheet(p):
		m.From = "cue"
	case musicfile.IsImage(p):
		m.From = "sacd"
	}
	if m.AlbumArtist == "" {
		m.AlbumArtist = m.Artist
	}
	if m.Album == "" {
		// Loose tracks: the bucket a player shows as an album of its own.
		m.Album = tr.T("Music on this phone")
	}
	return m
}

// find looks a track up by its media ID, scanning again if it is not in
// the last listing (a file added since).
func (l *musicLib) find(id string) (musicTrack, bool) {
	if !strings.HasPrefix(id, "music:") {
		return musicTrack{}, false
	}
	l.mu.Lock()
	list := l.list
	l.mu.Unlock()
	for pass := 0; pass < 2; pass++ {
		for _, t := range list {
			if t.ID == id {
				return t, true
			}
		}
		list = l.scan()
	}
	return musicTrack{}, false
}

// ReplayGain modes of audio.play.
const (
	gainTrack = "track"
	gainAlbum = "album"
)

// spec is what audiod plays for a track, with the ReplayGain the mode
// picks (falling back to the other kind when the tags lack it).
func (t musicTrack) spec(mode string) hifi.Spec {
	s := hifi.Spec{Path: t.path, Track: t.index, Media: t.ID, Ref: musicRef(t.ID), Title: t.Title, Label: t.Format}
	mt := t.mt
	track := func() bool {
		if mt.HasTrackGain {
			s.GainDB, s.Peak = mt.TrackGain, mt.TrackPeak
		}
		return mt.HasTrackGain
	}
	album := func() bool {
		if mt.HasAlbumGain {
			s.GainDB, s.Peak = mt.AlbumGain, mt.AlbumPeak
		}
		return mt.HasAlbumGain
	}
	switch mode {
	case gainTrack:
		_ = track() || album()
	case gainAlbum:
		_ = album() || track()
	}
	if math.IsNaN(s.GainDB) {
		s.GainDB = 0
	}
	return s
}

// Log lines name a track by its ref, never by its media ID: the IDs are
// paths in the library, the user's names for folders and songs. A ref is
// the start of an HMAC of the ID under a key drawn as the Shell starts:
// the same track keeps its ref until then (in audiod's lines too, the
// track's spec carries it), and a log does not tell which file it was.
var musicRefKey = func() []byte {
	k := make([]byte, 32)
	crand.Read(k)
	return k
}()

func musicRef(id string) string {
	m := hmac.New(sha256.New, musicRefKey)
	m.Write([]byte(id))
	return hex.EncodeToString(m.Sum(nil))[:8]
}

// A refused audio.play is logged once a minute for the same app, track and
// reason (an app may ask again and again), and at most maxMusicRefusals
// lines a minute (the IDs are the app's to make up).
const (
	musicRefusalEvery = time.Minute
	maxMusicRefusals  = 32
)

func (l *musicLib) refused(lg *log.Logger, app, id, why string) {
	ref := musicRef(id)
	key := app + " " + ref + " " + why
	now := time.Now()
	l.logMu.Lock()
	defer l.logMu.Unlock()
	for k, at := range l.logged {
		if now.Sub(at) >= musicRefusalEvery {
			delete(l.logged, k)
		}
	}
	if _, ok := l.logged[key]; ok || len(l.logged) >= maxMusicRefusals {
		return
	}
	if l.logged == nil {
		l.logged = map[string]time.Time{}
	}
	l.logged[key] = now
	lg.Printf("%s: music %s not opened: %s", app, ref, why)
}

// musicPlay is what the shell asks audiod for a music: media ID.
func (c *Core) musicPlay(app string, a ui.AudioPlayArgs) (map[string]any, string, error) {
	l := c.music()
	t, ok := l.find(a.Media)
	if !ok {
		l.refused(c.log, app, a.Media, "no such track")
		return nil, "", fmt.Errorf("no media %q", a.Media)
	}
	req := map[string]any{"app": app, "name": t.Title, "category": audio.Media, "track": t.spec(a.ReplayGain), "start_ms": a.AtMS, "dsd": a.DSD}
	if n, ok := l.find(a.Next); ok {
		req["next"] = n.spec(a.ReplayGain)
	}
	return req, t.Title, nil
}

// musicControl turns a music op into audiod's control request.
func (c *Core) musicControl(a ui.AudioControlArgs) (map[string]any, error) {
	req := map[string]any{"id": a.ID, "op": a.Op}
	switch a.Op {
	case ui.OpSeek:
		req["at_ms"] = max(0, a.AtMS)
	case ui.OpQueue:
		req["next"] = nil
		if a.Next != "" {
			n, ok := c.music().find(a.Next)
			if !ok {
				return nil, fmt.Errorf("no media %q", a.Next)
			}
			req["next"] = n.spec(a.ReplayGain)
		}
	case ui.OpOptions:
		req["dsd"] = a.DSD
	}
	return req, nil
}

// The computer's side (USB sharing, shell/usb.go): the library's folders
// as they are on the phone. What it may add: music in any format played
// here, cue sheets, SACD images, and what albums come with (cover
// pictures, lyrics, rip logs).

var musicCompanions = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".lrc": true, ".txt": true, ".log": true, ".m3u": true, ".m3u8": true}

// Largest file the computer may add to Music: a dual-layer SACD image.
const maxMusicFile = 9 << 30

func errMusicName() error { return errors.New(tr.T("Not a name for a file or folder in Music")) }

// rel checks a path inside the library from the computer: names without
// leading dots, control characters or "..", at most maxMusicDepth deep. The
// result is relative, for the library's root.
func (l *musicLib) rel(name string) (string, error) {
	name = strings.Trim(strings.ReplaceAll(name, "\\", "/"), "/")
	parts := strings.Split(name, "/")
	if name == "" || len(parts) > maxMusicDepth+1 {
		return "", errMusicName()
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.HasPrefix(p, ".") || len(p) > 255 || !utf8.ValidString(p) || strings.TrimSpace(p) == "" {
			return "", errMusicName()
		}
		for _, r := range p {
			if r < 0x20 || r == 0x7f {
				return "", errMusicName()
			}
		}
	}
	return filepath.Join(parts...), nil
}

// root opens the library for the computer's side: every name resolves
// inside it, through links too, and nothing is made or opened outside.
func (l *musicLib) root() (*os.Root, error) {
	_ = os.MkdirAll(l.dir, 0o700)
	l.shareTop()
	return os.OpenRoot(l.dir)
}

// usbList lists a folder of the library ("" the top).
func (l *musicLib) usbList(dir string) ([]musicFileItem, bool) {
	p := "."
	if dir != "" {
		var err error
		if p, err = l.rel(dir); err != nil {
			return nil, false
		}
	}
	root, err := l.root()
	if err != nil {
		return nil, false
	}
	defer root.Close()
	if fi, err := root.Lstat(p); err != nil || !fi.IsDir() {
		return nil, false
	}
	d, err := root.Open(p)
	if err != nil {
		return nil, false
	}
	ents, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return nil, false
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	var out []musicFileItem
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") || e.Type()&fs.ModeSymlink != 0 {
			continue
		}
		fi, err := root.Lstat(filepath.Join(p, e.Name()))
		if err != nil {
			continue
		}
		out = append(out, musicFileItem{name: e.Name(), dir: e.IsDir(), size: fi.Size(), mod: fi.ModTime()})
	}
	return out, true
}

type musicFileItem struct {
	name string
	dir  bool
	size int64
	mod  time.Time
}

// usbOpen opens a file of the library for the computer.
func (l *musicLib) usbOpen(name string) (*os.File, fs.FileInfo, error) {
	p, err := l.rel(name)
	if err != nil {
		return nil, nil, os.ErrNotExist
	}
	root, err := l.root()
	if err != nil {
		return nil, nil, os.ErrNotExist
	}
	defer root.Close()
	fi, err := root.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, nil, os.ErrNotExist
	}
	f, err := root.Open(p)
	return f, fi, err
}

func (l *musicLib) usbMakeDir(dir string) error {
	p, err := l.rel(dir)
	if err != nil {
		return err
	}
	root, err := l.root()
	if err != nil {
		return err
	}
	defer root.Close()
	return l.mkdirs(root, p)
}

// createTemp is os.CreateTemp in a folder of root.
func createTemp(root *os.Root, dir, prefix string) (*os.File, string, error) {
	for range 10000 {
		name := filepath.Join(dir, prefix+strconv.FormatUint(rand.Uint64(), 36))
		f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if !errors.Is(err, fs.ErrExist) {
			return f, name, err
		}
	}
	return nil, "", &fs.PathError{Op: "createtemp", Path: filepath.Join(dir, prefix+"*"), Err: fs.ErrExist}
}

// musicCopy begins the names of usbSave's temporary files; rel takes no
// name that starts with a dot, so no track or folder is named so.
const musicCopy = ".copy-"

// removeCutCopies removes the temporary files of copies a crash or a power
// cut left, in whatever folder of the library they are.
func (l *musicLib) removeCutCopies(logf func(string, ...any)) {
	n := 0
	_ = filepath.WalkDir(l.dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.HasPrefix(d.Name(), musicCopy) && os.Remove(p) == nil {
			n++
		}
		return nil
	})
	if n > 0 {
		logf("music: removed %d copies cut short", n)
	}
}

// usbSave copies a file from the computer into the library, under a free
// name in its folder (made as needed). The copy runs outside the shell's
// loop (an album image is hundreds of MB); the index sees it at the next
// listing. The file is whole on the disk before it takes its name, and
// the name is synced with its folder: a power cut leaves the whole file,
// or none and a temporary file the library's next opening removes.
func (l *musicLib) usbSave(name string, r io.Reader) (string, error) {
	p, err := l.rel(name)
	if err != nil {
		return "", err
	}
	ext := strings.ToLower(filepath.Ext(p))
	if !musicfile.IsMusic(p) && !musicCompanions[ext] {
		return "", errMusicKind()
	}
	root, err := l.root()
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir := filepath.Dir(p)
	if err := l.mkdirs(root, dir); err != nil {
		return "", err
	}
	tmp, tmpName, err := createTemp(root, dir, musicCopy)
	if err != nil {
		return "", err
	}
	if l.gid != 0 {
		if err = tmp.Chown(-1, l.gid); err == nil {
			err = tmp.Chmod(musicFileMode)
		}
	}
	if err == nil {
		_, err = io.Copy(tmp, io.LimitReader(r, maxMusicFile))
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = syncFile(filepath.Join(l.dir, tmpName))
	}
	if err != nil {
		root.Remove(tmpName)
		return "", err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	got := p
	stem := strings.TrimSuffix(p, filepath.Ext(p))
	for i := 2; ; i++ {
		_, err := root.Lstat(got)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			root.Remove(tmpName)
			return "", err
		}
		got = fmt.Sprintf("%s (%d)%s", stem, i, filepath.Ext(p))
	}
	if err := root.Rename(tmpName, got); err != nil {
		root.Remove(tmpName)
		return "", err
	}
	statefile.SyncDir(filepath.Join(l.dir, filepath.Dir(got)))
	return filepath.ToSlash(got), nil
}

func errMusicKind() error {
	return errors.New(tr.T("Music takes music files (FLAC, WAV, AIFF, ALAC, APE, WavPack, MP3, Ogg, DSF, DFF), cue sheets, SACD images (.iso) and cover pictures"))
}
