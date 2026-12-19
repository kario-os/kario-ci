package shell

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/media/jpegscale"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The media library (Android's MediaStore): photos belong to the system,
// not to the app that took them, and live where no app can read them. An
// app sees a photo when the user hands it over (the picker, the camera
// viewfinder) or when it holds the photos permission.

type mediaItem struct {
	ID     string   `json:"id"` // p<N>
	Name   string   `json:"name"`
	W      int      `json:"w"`
	H      int      `json:"h"`
	At     int64    `json:"at"`
	Size   int64    `json:"size"`
	Ext    string   `json:"ext,omitempty"`    // png | jpg | webm | mp4 ("" from before JPEG support: png)
	DurMS  int64    `json:"dur_ms,omitempty"` // videos
	Grants []string `json:"grants,omitempty"` // apps the user handed it to
	probes int      // a video's tries of probeVideos while one is out or to be made again
	// A video's probes: when the tries under way began, when the last
	// tries ended without its size or still, and their last failure.
	probeAt, probeEnd time.Time
	probeErr          string
}

// video: a video, not a photo. Its size, length and still (the thumbnail)
// come from mediad (probeVideos); W is 0 until then.
func (it *mediaItem) video() bool { return it.Ext == "webm" || it.Ext == "mp4" }

func (it *mediaItem) ext() string {
	if it.Ext == "" {
		return "png"
	}
	return it.Ext
}

type mediaStore struct {
	dir   string
	items []*mediaItem
	byID  map[string]*mediaItem // items by ID, made again when their number changes
	seq   int
	cache map[string]*FrameImage
	side  func() int // the side thumbnails are stored at (Core.thumbStore); thumbSide when nil
	fails photoFails // photos whose file is no picture
	added addedThumbs
	// locked: dir is in the credential class, not open yet; the library
	// is empty and takes nothing (lockedMedia).
	locked bool
}

// lockedMedia stands for the library in dir until the credential class
// opens: nothing there is read or written.
func lockedMedia(dir string) *mediaStore {
	return &mediaStore{dir: dir, cache: map[string]*FrameImage{}, locked: true}
}

const (
	maxPhotoBytes = 8 << 20
	maxPhotoSide  = 4096
	// The album's own photos (the camera's, a computer's, a backup's, an
	// old phone's) may be a 48- or 50-megapixel camera's. A baseline JPEG
	// is decoded reduced by its DCT (media/jpegscale) to what is drawn of
	// it, so its memory is that of the picture made; a PNG or a
	// progressive JPEG is decoded whole (a progressive one keeps 4 bytes a
	// sample until its last scan) and keeps maxPhotoSide.
	maxAlbumBytes = 32 << 20
	maxAlbumSide  = 8192
	thumbSide     = 240 // a photo grid's cell; older, smaller thumbnails are made again
)

// sampleVersion: libraries seeded before it get the samples added since,
// and lose the drawn placeholders that stood in for photos before.
const sampleVersion = 2

// openMedia opens the library in dir. It starts with the image's sample
// photos and videos (examples: share/phone/examples, its photos and videos
// folders), or drawn photos without them.
func openMedia(dir, examples string, logf func(string, ...any)) *mediaStore {
	m := &mediaStore{dir: dir, cache: map[string]*FrameImage{}}
	_ = os.MkdirAll(filepath.Join(dir, "thumbs"), 0o700)
	if left, _ := filepath.Glob(filepath.Join(dir, libraryCopy)); len(left) > 0 {
		for _, p := range left {
			_ = os.Remove(p)
		}
		logf("media: removed %d copies cut short", len(left))
	}
	readState(logf, filepath.Join(dir, "index.json"), &m.items)
	for _, it := range m.items {
		var n int
		if _, err := fmt.Sscanf(it.ID, "p%d", &n); err == nil {
			m.seq = max(m.seq, n)
		}
	}
	mark := filepath.Join(dir, "samples")
	if raw, _ := os.ReadFile(mark); len(m.items) == 0 || strings.TrimSpace(string(raw)) != fmt.Sprint(sampleVersion) {
		m.seed(examples)
		_ = statefile.Write(mark, []byte(fmt.Sprint(sampleVersion)), 0o600)
	}
	return m
}

// sampleName is the library name of a sample photo or video.
func sampleName(base string) string { return tr.T("Sample: %s", base) }

func (m *mediaStore) seed(examples string) {
	var files []string
	if examples != "" {
		photos, _ := filepath.Glob(filepath.Join(examples, "photos", "*.jpg"))
		videos, _ := filepath.Glob(filepath.Join(examples, "videos", "*.webm"))
		files = append(photos, videos...)
	}
	have := map[string]bool{}
	for _, it := range append([]*mediaItem(nil), m.items...) {
		if strings.HasPrefix(it.Name, sampleName("")) && it.ext() == "png" && len(files) > 0 {
			m.remove(it)
			continue
		}
		have[it.Name] = true
	}
	// Newest first in the library: the first file in name order last.
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	for i, f := range files {
		ext := filepath.Ext(f)
		name := sampleName(strings.TrimSuffix(filepath.Base(f), ext))
		if have[name] {
			continue
		}
		at := time.Now().Add(-time.Duration(len(files)-i) * time.Hour)
		if ext == ".webm" {
			_, _ = m.addVideo(f, name, strings.TrimPrefix(filepath.Ext(f), "."), at)
		} else if raw, err := os.ReadFile(f); err == nil {
			m.addSample(raw, name, at)
		}
	}
	if len(m.items) > 0 {
		return
	}
	for i, name := range []string{tr.T("Seaside"), tr.T("Valley"), tr.T("Evening")} {
		if raw, err := encodePNG(samplePhoto(fmt.Sprintf("gen:sample%d", i), 480, 360)); err == nil {
			m.addSample(raw, sampleName(name), time.Now().Add(-time.Duration(3-i)*time.Hour))
		}
	}
}

// addSample is add with the thumbnail made before it returns: the samples
// are seeded as the library opens, before a frame, and a Shell stopped at
// once leaves no goroutine writing into the library.
func (m *mediaStore) addSample(raw []byte, name string, at time.Time) {
	if _, j, err := m.storePhoto(raw, name, at); err == nil {
		j.make(nil)
	}
}

func (m *mediaStore) save() {
	if m.locked {
		return
	}
	raw, _ := json.MarshalIndent(m.items, "", "  ")
	_ = statefile.Write(filepath.Join(m.dir, "index.json"), raw, 0o600)
}

// decodePhoto decodes a PNG or JPEG another process handed over: the size
// and the header (format, sides) are checked before decoding, so a picture
// that declares a huge size cannot make the Shell allocate it.
func decodePhoto(raw []byte) (image.Image, image.Config, string, error) {
	if len(raw) > maxPhotoBytes {
		return nil, image.Config{}, "", errors.New("photo too large")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxPhotoSide || cfg.Height > maxPhotoSide {
		return nil, cfg, format, errors.New("not a usable PNG or JPEG")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	return img, cfg, format, err
}

// readPhoto is decodePhoto of what r holds, read no further than a photo
// may be long.
func readPhoto(r io.Reader) (image.Image, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxPhotoBytes+1))
	if err != nil {
		return nil, err
	}
	img, _, _, err := decodePhoto(raw)
	return img, err
}

var (
	errAlbumPhoto = errors.New("not a PNG or JPEG the album takes")
	errHeaderSeen = errors.New("the header checked")
)

// decodeAlbum decodes a photo of the album, a PNG or a JPEG whose header
// (format, sides) is checked against what the album takes before anything
// is allocated for its pixels; a JPEG is decoded reduced by its DCT, no
// smaller than w × h (0 × 0: whole), so a 48-megapixel photo drawn in a
// frame takes the memory of a picture a little larger than what is drawn.
// The config is the photo's own size. The callers bound what r holds.
func decodeAlbum(r io.Reader, w, h int) (image.Image, image.Config, string, error) {
	return readAlbum(r, w, h, true)
}

// albumHeader is decodeAlbum's check of raw's header alone: no pixel is
// decoded.
func albumHeader(raw []byte) (image.Config, string, error) {
	_, cfg, format, err := readAlbum(bytes.NewReader(raw), 0, 0, false)
	return cfg, format, err
}

func readAlbum(r io.Reader, w, h int, decode bool) (image.Image, image.Config, string, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	head, _ := br.Peek(24)
	var cfg image.Config
	switch {
	case bytes.HasPrefix(head, []byte("\xff\xd8")):
		img, err := jpegscale.Decode(br, jpegscale.Options{W: w, H: h, Check: func(hd jpegscale.Header) error {
			cfg.Width, cfg.Height = hd.W, hd.H
			side := maxAlbumSide
			if hd.Progressive {
				side = maxPhotoSide
			}
			switch {
			case hd.W <= 0 || hd.H <= 0 || hd.W > side || hd.H > side:
				return errAlbumPhoto
			case !decode:
				return errHeaderSeen
			}
			return nil
		}})
		if errors.Is(err, errHeaderSeen) {
			err = nil
		}
		return img, cfg, "jpeg", err
	case len(head) == 24 && bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")) && string(head[12:16]) == "IHDR":
		cfg.Width, cfg.Height = int(binary.BigEndian.Uint32(head[16:])), int(binary.BigEndian.Uint32(head[20:]))
		if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxPhotoSide || cfg.Height > maxPhotoSide {
			return nil, cfg, "png", errAlbumPhoto
		}
		if !decode {
			return nil, cfg, "png", nil
		}
		img, err := png.Decode(br)
		return img, cfg, "png", err
	}
	return nil, cfg, "", errAlbumPhoto
}

// add stores a PNG or JPEG: its size and header (format, sides) are
// checked and its file written before it returns; its thumbnail is made
// off the loop (addedThumbs). One whose data past the header is damaged is
// taken, a damaged photo of the library (photoFails).
func (m *mediaStore) add(raw []byte, name string, at time.Time) (*mediaItem, error) {
	it, j, err := m.storePhoto(raw, name, at)
	if err != nil {
		return nil, err
	}
	m.added.add(j)
	return it, nil
}

// storePhoto is add but for the thumbnail, whose job it returns.
func (m *mediaStore) storePhoto(raw []byte, name string, at time.Time) (*mediaItem, addedThumb, error) {
	if m.locked {
		return nil, addedThumb{}, errCredentialLocked()
	}
	if len(raw) > maxAlbumBytes {
		return nil, addedThumb{}, errors.New("photo too large")
	}
	cfg, format, err := albumHeader(raw)
	if err != nil {
		return nil, addedThumb{}, err
	}
	m.seq++
	it := &mediaItem{ID: fmt.Sprintf("p%d", m.seq), Name: name, W: cfg.Width, H: cfg.Height, At: at.Unix(), Size: int64(len(raw)),
		Ext: map[string]string{"png": "png", "jpeg": "jpg"}[format]}
	if err := statefile.Write(m.path(it), raw, 0o600); err != nil {
		return nil, addedThumb{}, err
	}
	m.items = append(m.items, it)
	m.save()
	return it, addedThumb{photo: m.path(it), thumb: m.thumb(it.ID), side: m.thumbSide(), fails: &m.fails}, nil
}

// addVideo copies a video into the library; probeVideos fills in the rest.
// ext is its container (webm), the file at path may have no extension.
func (m *mediaStore) addVideo(path, name, ext string, at time.Time) (*mediaItem, error) {
	if m.locked {
		return nil, errCredentialLocked()
	}
	src, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	tmp, n, err := copyToLibrary(m.dir, src)
	if err != nil {
		return nil, err
	}
	return m.adoptVideo(tmp, name, ext, n, at)
}

// libraryCopy names the temporary files copyToLibrary writes; openMedia
// removes those a power cut or a crash left.
const libraryCopy = ".copy-*"

// copyToLibrary writes what r reads to a temporary file in dir, whole on
// the disk when it returns; it can run off the loop.
func copyToLibrary(dir string, r io.Reader) (string, int64, error) {
	f, err := os.CreateTemp(dir, libraryCopy)
	if err != nil {
		return "", 0, err
	}
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = syncFile(f.Name())
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", 0, err
	}
	return f.Name(), n, nil
}

// adoptVideo makes the video copyToLibrary wrote at tmp a new item. The
// index's write syncs the directory the file was renamed in, so the index
// never names a file that is not whole on the disk.
func (m *mediaStore) adoptVideo(tmp, name, ext string, size int64, at time.Time) (*mediaItem, error) {
	if m.locked {
		_ = os.Remove(tmp)
		return nil, errCredentialLocked()
	}
	m.seq++
	it := &mediaItem{ID: fmt.Sprintf("p%d", m.seq), Name: name, At: at.Unix(), Ext: ext, Size: size}
	if err := os.Rename(tmp, m.path(it)); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	m.items = append(m.items, it)
	m.save()
	return it, nil
}

// get is the item of id; a frame of a grid asks for each tile's, which
// went through the library one by one: 2 ms of each frame of a grid of
// 1000 on a PC.
func (m *mediaStore) get(id string) *mediaItem {
	if len(m.byID) != len(m.items) {
		m.byID = make(map[string]*mediaItem, len(m.items))
		for _, it := range slices.Backward(m.items) {
			m.byID[it.ID] = it
		}
	}
	return m.byID[strings.TrimPrefix(id, ui.MediaPrefix)]
}

func (m *mediaStore) path(it *mediaItem) string { return filepath.Join(m.dir, it.ID+"."+it.ext()) }

// remove deletes a photo, its thumbnail and every grant to it.
func (m *mediaStore) remove(it *mediaItem) {
	m.added.drop(m.path(it))
	m.fails.forget(m.path(it))
	_ = os.Remove(m.path(it))
	_ = os.Remove(m.thumb(it.ID))
	_ = os.Remove(legacyThumb(m.thumb(it.ID)))
	for i, x := range m.items {
		if x == it {
			m.items = append(m.items[:i], m.items[i+1:]...)
			break
		}
	}
	m.byID = nil
	m.cache = map[string]*FrameImage{}
	m.save()
}

// thumb is where a photo's or a video's thumbnail is stored (thumbstore.go).
func (m *mediaStore) thumb(id string) string { return filepath.Join(m.dir, "thumbs", id+thumbExt) }

// thumbSource is the picture a thumbnail of it is made again from: none
// for a video, whose still comes from mediad alone (probeVideos); its
// file, a long recording maybe, is no picture.
func (m *mediaStore) thumbSource(it *mediaItem) string {
	if it.video() {
		return ""
	}
	return m.path(it)
}

// storeThumb makes the thumbnail of item id from its picture (a video's
// still) and stores it.
func (m *mediaStore) storeThumb(id string, img image.Image) {
	if it := m.get(id); it != nil {
		m.fails.forget(m.path(it))
	}
	thumbWrite{path: m.thumb(id), old: legacyThumb(m.thumb(id)), f: thumbOf(img, m.thumbSide())}.do()
}

// maxPhotoFails bounds photoFails, cleared when full: above the tiles a
// frame of the widest photo grid and its rows ahead ask for.
const maxPhotoFails = 128

// photoFails remembers the photos whose file was read whole and was no
// picture, by path, with the file each was: one is not opened again while
// it is the same file (inode, size, modification time). Each frame showing
// a damaged photo's tile asks for its thumbnail again, on the loop for a
// renderer without surfaces. The loop and the thumbnail loader share it.
type photoFails struct {
	mu    sync.Mutex
	files map[string]os.FileInfo
}

var errPhotoFailed = errors.New("no picture, the same file as before")

// decode is the picture in the file at path, decodeAlbum's no smaller
// than w × h, remembered in p when it is none (p nil: not).
func (p *photoFails) decode(path string, w, h int) (image.Image, error) {
	if p.known(path) {
		return nil, errPhotoFailed
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var img image.Image
	if st.Size() > maxAlbumBytes {
		err = errAlbumPhoto
	} else {
		img, _, _, err = decodeAlbum(f, w, h)
	}
	if p == nil {
		return img, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case err == nil:
		delete(p.files, path)
	case p.files == nil || len(p.files) >= maxPhotoFails:
		p.files = map[string]os.FileInfo{path: st}
	default:
		p.files[path] = st
	}
	return img, err
}

// known: the file at path was no picture and is the same file still.
func (p *photoFails) known(path string) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	was := p.files[path]
	p.mu.Unlock()
	if was == nil {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && os.SameFile(st, was) && st.Size() == was.Size() && st.ModTime().Equal(was.ModTime())
}

func (p *photoFails) forget(path string) {
	p.mu.Lock()
	delete(p.files, path)
	p.mu.Unlock()
}

func (m *mediaStore) thumbSide() int {
	if m.side == nil {
		return thumbSide
	}
	return m.side()
}

func (m *mediaStore) grant(app string, it *mediaItem) {
	for _, g := range it.Grants {
		if g == app {
			return
		}
	}
	it.Grants = append(it.Grants, app)
	m.save()
}

// newestFirst lists the photos, latest first.
func (m *mediaStore) newestFirst() []*mediaItem {
	out := make([]*mediaItem, 0, len(m.items))
	for i := len(m.items) - 1; i >= 0; i-- {
		out = append(out, m.items[i])
	}
	return out
}

func (it *mediaItem) ui() ui.MediaItem {
	kind := "image"
	if it.video() {
		kind = "video"
	}
	return ui.MediaItem{ID: ui.MediaPrefix + it.ID, Kind: kind, Title: it.Name, W: it.W, H: it.H, Size: it.Size, At: it.At, LenMS: int(it.DurMS),
		Mime: map[string]string{"png": "image/png", "jpg": "image/jpeg", "webm": "video/webm", "mp4": "video/mp4"}[it.ext()]}
}

// mediaAllowed: system screens see every photo; an app the photos it was
// handed, or all of them with the photos permission.
func (c *Core) mediaAllowed(a *App, it *mediaItem) bool {
	if a == nil || a.system {
		return true
	}
	if c.broker.holds(a, ui.PermPhotos) {
		return true
	}
	for _, g := range it.Grants {
		if g == a.M.ID {
			return true
		}
	}
	return false
}

// photoImage is a photo scaled to fit maxW x maxH (cached), turned by turn
// quarter turns clockwise (ui.Node's Turn); a video's is none, its file
// not read. A photo not in the cache is decoded off the loop
// (photoDecoder, after the ones shown when ahead: a picture beside the
// one shown) and stands in as its thumbnail, blurred, until a frame after
// it is made; a damaged photo's file is read once while it is the same
// file (photoFails). A picture beside with no thumbnail stored (caches
// cleared, a photo just added) stands in as its size alone, drawn empty:
// a drag is offered it (FrameSide) however far the decoder has got.
func (c *Core) photoImage(src string, maxW, maxH, turn int, secure, ahead bool) *FrameImage {
	it := c.media.get(src)
	if it == nil || it.video() || !c.mediaAllowed(c.current(), it) {
		return nil
	}
	turn = (turn%4 + 4) % 4
	key := fmt.Sprintf("%s@%dx%d", it.ID, maxW, maxH)
	if turn != 0 {
		key += fmt.Sprintf("/%d", turn)
	}
	if f := c.media.cache[key]; f != nil {
		return &FrameImage{W: f.W, H: f.H, RGB: f.RGB, Secure: secure}
	}
	iw, ih := it.W, it.H
	if turn%2 == 1 {
		iw, ih = ih, iw
	}
	scale := math.Min(float64(maxW)/float64(iw), float64(maxH)/float64(ih))
	w, h := max(1, int(float64(iw)*scale)), max(1, int(float64(ih)*scale))
	f := c.photos.get(photoJob{key: key, path: c.media.path(it), fails: &c.media.fails, pw: it.W, ph: it.H, w: w, h: h, turn: turn, ahead: ahead}, c.postFrame)
	if f == nil {
		if s := c.photoStandIn(it, w, h, turn, secure); s != nil || !ahead {
			return s
		}
		return &FrameImage{W: w, H: h, Secure: secure}
	}
	if len(c.media.cache) > 64 {
		c.media.cache = map[string]*FrameImage{}
	}
	c.media.cache[key] = f
	return &FrameImage{W: f.W, H: f.H, RGB: f.RGB, Secure: secure}
}

// thumbImage is a photo's or a video's stored thumbnail for a cell of
// side, a photo's made again when missing or narrower; none while a photo
// just added waits for its own (addedThumbs).
func (c *Core) thumbImage(it *mediaItem, side int) *media.Frame {
	if c.media.added.waiting(c.media.path(it)) {
		return nil
	}
	return loadThumb(c.media.thumb(it.ID), c.media.thumbSource(it), &c.media.fails, min(side, it.W), max(side, c.thumbStore()))
}

// thumbPixels is a photo's thumbnail as inline frame pixels, side × side,
// for renderers without surfaces: the renderer gets what it draws, not
// access to the library.
func (c *Core) thumbPixels(it *mediaItem, side int) *FrameImage {
	key := fmt.Sprintf("thumb:%s@%d", it.ID, side)
	if f := c.media.cache[key]; f != nil {
		return f
	}
	t := c.thumbImage(it, side)
	if t == nil {
		return nil
	}
	f := encodeRGB(side, side, scaleCropRGB(t, side, side).Pix, false, false)
	if len(c.media.cache) > 64 {
		c.media.cache = map[string]*FrameImage{}
	}
	c.media.cache[key] = f
	return f
}

// scaleCrop fills w x h from the centre of img (area averaging). Source
// rows are converted whole (draw's fast paths), not a pixel at a time
// through At, which allocates a colour for each: sending a 2400x1800 photo
// took seconds of the Shell's time on the emulator.
func scaleCrop(img image.Image, w, h int) *image.RGBA {
	b := img.Bounds()
	sw, sh := float64(b.Dx()), float64(b.Dy())
	s := math.Max(float64(w)/sw, float64(h)/sh)
	ox, oy := (sw-float64(w)/s)/2, (sh-float64(h)/s)/2
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	cols := make([]int, w+1)
	for x := range cols {
		cols[x] = int(ox + float64(x)/s)
	}
	row := image.NewRGBA(image.Rect(0, 0, b.Dx(), 1))
	sums := make([]uint32, 4*w)
	last := b.Dx() - 1
	for y := 0; y < h; y++ {
		y0, y1 := int(oy+float64(y)/s), int(oy+float64(y+1)/s)
		clear(sums)
		for yy := y0; yy <= max(y0, y1-1); yy++ {
			draw.Draw(row, row.Rect, img, image.Pt(b.Min.X, b.Min.Y+min(yy, b.Dy()-1)), draw.Src)
			for x := 0; x < w; x++ {
				x0, x1 := cols[x], cols[x+1]
				sum := sums[4*x : 4*x+4 : 4*x+4]
				for xx := x0; xx <= max(x0, x1-1); xx++ {
					i := 4 * min(xx, last)
					p := row.Pix[i : i+3 : i+3]
					sum[0], sum[1], sum[2], sum[3] = sum[0]+uint32(p[0]), sum[1]+uint32(p[1]), sum[2]+uint32(p[2]), sum[3]+1
				}
			}
		}
		for x := 0; x < w; x++ {
			sum, i := sums[4*x:4*x+4], out.PixOffset(x, y)
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = uint8(sum[0]/sum[3]), uint8(sum[1]/sum[3]), uint8(sum[2]/sum[3]), 255
		}
	}
	return out
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	err := png.Encode(&buf, img)
	return buf.Bytes(), err
}

// genPixel is the procedural landscape standing in for photos ("gen:" images
// and the sample photos).
func genPixel(src string, u, v float64) cv.RGB {
	h := fnv.New32a()
	h.Write([]byte(src))
	seed := float64(h.Sum32()%1000) / 1000
	switch {
	case v < 0.55+0.1*math.Sin(u*6+seed*9):
		return cv.RGB{R: uint8(80 + 100*seed), G: uint8(140 + 60*v), B: 230}
	case math.Hypot(u-0.7-0.2*seed, v-0.3) < 0.12:
		return cv.RGB{R: 250, G: 220, B: 90}
	}
	return cv.RGB{R: uint8(40 + 80*seed), G: uint8(120 + 60*u), B: uint8(60 + 40*v)}
}

func samplePhoto(src string, w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := genPixel(src, float64(x)/float64(w), float64(y)/float64(h))
			i := img.PixOffset(x, y)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, 255
		}
	}
	return img
}

// revokeApp drops an uninstalled app from every photo it was handed.
func (m *mediaStore) revokeApp(app string) {
	for _, it := range m.items {
		for i, g := range it.Grants {
			if g == app {
				it.Grants = append(it.Grants[:i], it.Grants[i+1:]...)
				break
			}
		}
	}
	m.save()
}

// MediaInfo is what phone-mediad says about its camera (selftest).
func (c *Core) MediaInfo() map[string]any {
	info := map[string]any{"camera": ""}
	_ = c.broker.rpc(svc.Mediad, svc.MediaInfo, nil, &info)
	if _, ok := info["camera"].(string); !ok {
		info["camera"] = ""
	}
	return info
}
