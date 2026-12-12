package shell

import (
	"bytes"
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
}

const (
	maxPhotoBytes = 8 << 20
	maxPhotoSide  = 4096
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
			_, _ = m.add(raw, name, at)
		}
	}
	if len(m.items) > 0 {
		return
	}
	for i, name := range []string{tr.T("Seaside"), tr.T("Valley"), tr.T("Evening")} {
		if raw, err := encodePNG(samplePhoto(fmt.Sprintf("gen:sample%d", i), 480, 360)); err == nil {
			_, _ = m.add(raw, sampleName(name), time.Now().Add(-time.Duration(3-i)*time.Hour))
		}
	}
}

func (m *mediaStore) save() {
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

// add stores a PNG or JPEG (the format is read from the data, its header
// checked before decoding) and makes its thumbnail.
func (m *mediaStore) add(raw []byte, name string, at time.Time) (*mediaItem, error) {
	img, cfg, format, err := decodePhoto(raw)
	if err != nil {
		return nil, err
	}
	m.seq++
	it := &mediaItem{ID: fmt.Sprintf("p%d", m.seq), Name: name, W: cfg.Width, H: cfg.Height, At: at.Unix(), Size: int64(len(raw)),
		Ext: map[string]string{"png": "png", "jpeg": "jpg"}[format]}
	if err := statefile.Write(m.path(it), raw, 0o600); err != nil {
		return nil, err
	}
	m.storeThumb(it.ID, img)
	m.items = append(m.items, it)
	m.save()
	return it, nil
}

// addVideo copies a video into the library; probeVideos fills in the rest.
// ext is its container (webm), the file at path may have no extension.
func (m *mediaStore) addVideo(path, name, ext string, at time.Time) (*mediaItem, error) {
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

// decode is the picture in the file at path, remembered in p when it is
// none (p nil: not).
func (p *photoFails) decode(path string) (image.Image, error) {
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
	raw := make([]byte, st.Size())
	if _, err := io.ReadFull(f, raw); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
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

// photoImage decodes and scales a photo to fit maxW x maxH (cached); a
// video's is none, its file not read, and a damaged photo's file is read
// once while it is the same file (photoFails).
func (c *Core) photoImage(src string, maxW, maxH int, secure bool) *FrameImage {
	it := c.media.get(src)
	if it == nil || it.video() || !c.mediaAllowed(c.current(), it) {
		return nil
	}
	key := fmt.Sprintf("%s@%dx%d", it.ID, maxW, maxH)
	if f := c.media.cache[key]; f != nil {
		return &FrameImage{W: f.W, H: f.H, RGB: f.RGB, Secure: secure}
	}
	img, err := c.media.fails.decode(c.media.path(it))
	if err != nil {
		return nil
	}
	scale := math.Min(float64(maxW)/float64(it.W), float64(maxH)/float64(it.H))
	w, h := max(1, int(float64(it.W)*scale)), max(1, int(float64(it.H)*scale))
	small := scaleCrop(img, w, h)
	pix := make([]byte, w*h*3)
	for i := 0; i < w*h; i++ {
		copy(pix[3*i:3*i+3], small.Pix[4*i:4*i+3])
	}
	f := encodeRGB(w, h, pix, false, false)
	if len(c.media.cache) > 64 {
		c.media.cache = map[string]*FrameImage{}
	}
	c.media.cache[key] = f
	return &FrameImage{W: f.W, H: f.H, RGB: f.RGB, Secure: secure}
}

// thumbImage is a photo's or a video's stored thumbnail for a cell of
// side, a photo's made again when missing or narrower.
func (c *Core) thumbImage(it *mediaItem, side int) *media.Frame {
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
