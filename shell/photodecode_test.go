package shell

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// settlePhotos waits for the photo decoder to have nothing left to do.
func settlePhotos(c *Core) {
	for end := time.Now().Add(raceScale * 10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		c.photos.mu.Lock()
		idle := !c.photos.running
		c.photos.mu.Unlock()
		if idle {
			return
		}
	}
}

func photoViewer(it *mediaItem) *View {
	return newView(ui.Screen{ID: "view", Title: "Photo", Body: []ui.Node{{Kind: ui.KindImage, Src: ui.MediaPrefix + it.ID, Rows: 14}}})
}

// addPhotos adds n copies of jpg to a loopCore's album, booted, its
// screen a phone's.
func addPhotos(t *testing.T, c *Core, jpg []byte, n int) []*mediaItem {
	t.Helper()
	var its []*mediaItem
	if err := c.onLoop(func() error {
		for i := range n {
			it, err := c.media.add(jpg, fmt.Sprintf("p%d", i), time.Now())
			if err != nil {
				return err
			}
			its = append(its, it)
		}
		c.booted = time.Now().Add(-bootDuration)
		c.screenDev = Device{Width: 480, Height: 640, Scale: 2}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	addedThumbsMade(t, c.media)
	return its
}

// heldDecodes is the photo decoder's decode held until the test lets it
// go, the files it decodes counted. Set it while the decoder is idle.
type heldDecodes struct {
	mu      sync.Mutex
	files   []string
	gate    chan struct{}
	started chan string
	once    sync.Once
}

func holdDecodes(c *Core) *heldDecodes {
	d := &heldDecodes{gate: make(chan struct{}), started: make(chan string, 64)}
	c.photos.decode = func(j photoJob, w, h int) (image.Image, error) {
		d.hold(j.path)
		return j.fails.decode(j.path, w, h)
	}
	return d
}

func (d *heldDecodes) hold(path string) {
	d.mu.Lock()
	d.files = append(d.files, path)
	d.mu.Unlock()
	select {
	case d.started <- path:
	default:
	}
	<-d.gate
}

// let lets the decodes go, once however often it is called.
func (d *heldDecodes) let() { d.once.Do(func() { close(d.gate) }) }

// holdAddedThumbs holds the decodes of the thumbnails of the photos added
// to m (addedThumbs) as holdDecodes does the decoder's, each with its
// photo's file open as a decode under way has it, let go when the test
// ends at the latest.
func holdAddedThumbs(t *testing.T, m *mediaStore) *heldDecodes {
	d := &heldDecodes{gate: make(chan struct{}), started: make(chan string, 64)}
	m.added.mu.Lock()
	m.added.decode = func(path string, w, h int) (image.Image, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		d.hold(path)
		img, _, _, err := decodeAlbum(f, w, h)
		return img, err
	}
	m.added.mu.Unlock()
	t.Cleanup(d.let)
	return d
}

// addedThumbsMade waits for the thumbnails of the photos added to m to be
// made (addedThumbs).
func addedThumbsMade(tb testing.TB, m *mediaStore) {
	tb.Helper()
	for end := time.Now().Add(raceScale * 10 * time.Second); ; time.Sleep(time.Millisecond) {
		m.added.mu.Lock()
		idle := !m.added.running
		m.added.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(end) {
			tb.Fatal("the thumbnails of the photos added not made after 10 s")
		}
	}
}

// letAfterStart lets the decodes go once one has begun.
func (d *heldDecodes) letAfterStart() {
	select {
	case <-d.started:
	case <-time.After(raceScale * 10 * time.Second):
	}
	d.let()
}

func (d *heldDecodes) waitStarted(t *testing.T) string {
	t.Helper()
	select {
	case p := <-d.started:
		return p
	case <-time.After(raceScale * 10 * time.Second):
		t.Fatal("no photo decode began")
		return ""
	}
}

func (d *heldDecodes) decoded() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.files)
}

// A photo not in the cache stands in as its thumbnail blurred, upright,
// in the size the photo takes, while the decoder's goroutine decodes it;
// the loop goes on meanwhile (a key, a frame), and the frame after the
// decode has the photo: within a level or so of a whole decode cut to its
// box, though decoded at a quarter by its DCT.
func TestPhotoStandsInUntilDecoded(t *testing.T) {
	c := loopCore(t, t.TempDir())
	jpg := testJPEG(t, 960, 720)
	it := addPhotos(t, c, jpg, 1)[0]
	held := holdDecodes(c)
	img := imageOf(t, frameNow(c, func() { c.sys.stack = append(c.sys.stack[:1], photoViewer(it)) }))
	if img == nil || img.RGB != "" || img.Blur == nil || img.W != 240 || img.H != 180 || img.Blur.W != thumbBlurSide || img.Blur.H != 24 {
		t.Fatalf("the photo being decoded: %+v; want its thumbnail blurred, 32 × 24 for 240 × 180", img)
	}
	blur, _ := base64.StdEncoding.DecodeString(img.Blur.RGB)
	if len(blur) != 3*32*24 {
		t.Fatalf("%d bytes of blur", len(blur))
	}
	px := func(x, y int) []byte { return blur[3*(y*32+x):][:3] }
	// testJPEG's red grows to the right and its green downwards; the
	// stored thumbnail is the photo's middle square, drawn in the middle
	// with its edges drawn on.
	if px(4, 12)[0] >= px(27, 12)[0] || px(16, 0)[1] >= px(16, 23)[1] {
		t.Errorf("the stand-in is not upright: red %d → %d, green %d → %d", px(4, 12)[0], px(27, 12)[0], px(16, 0)[1], px(16, 23)[1])
	}
	if !bytes.Equal(px(0, 5), px(4, 5)) || !bytes.Equal(px(31, 5), px(27, 5)) {
		t.Errorf("the columns beside the middle square are not its edges: %v %v, %v %v", px(0, 5), px(4, 5), px(31, 5), px(27, 5))
	}

	held.waitStarted(t)
	if img := imageOf(t, frameNow(c, func() { c.Key(Named(KeyDown)) })); img == nil || img.Blur == nil {
		t.Fatalf("a frame while the photo is decoded: %+v", img)
	}
	close(held.gate)
	if !c.photos.settle(raceScale * 10 * time.Second) {
		t.Fatal("the decoder made nothing")
	}
	img = imageOf(t, frameNow(c, nil))
	if img == nil || img.RGB == "" || img.Blur != nil || img.W != 240 || img.H != 180 {
		t.Fatalf("the frame after the decode: %+v", img)
	}
	got, _ := base64.StdEncoding.DecodeString(img.RGB)
	ref, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		t.Fatal(err)
	}
	want := scaleCrop(ref, 240, 180)
	var diff int
	for i := range 240 * 180 {
		for k := range 3 {
			diff += max(int(got[3*i+k])-int(want.Pix[4*i+k]), int(want.Pix[4*i+k])-int(got[3*i+k]))
		}
	}
	mean := float64(diff) / (240 * 180 * 3)
	t.Logf("against a whole decode: %.2f levels apart on average", mean)
	if mean > 2 {
		t.Errorf("the photo is %.2f levels from a whole decode cut to its box on average", mean)
	}
}

// Flipping through photos while one is decoded queues none: the one being
// decoded finishes, the ones flipped past are dropped, and the last one
// flipped to is decoded next, once.
func TestFlippingPhotosQueuesNoDecodes(t *testing.T) {
	c := loopCore(t, t.TempDir())
	its := addPhotos(t, c, testJPEG(t, 320, 240), 6)
	held := holdDecodes(c)
	frameNow(c, func() { c.sys.stack = append(c.sys.stack[:1], photoViewer(its[0])) })
	held.waitStarted(t)
	for _, it := range its[1:] {
		img := imageOf(t, frameNow(c, func() { c.sys.stack = append(c.sys.stack[:1], photoViewer(it)) }))
		if img == nil || img.Blur == nil {
			t.Fatalf("flipped to %s: %+v; want its stand-in", it.ID, img)
		}
	}
	close(held.gate)
	settlePhotos(c)
	if img := imageOf(t, frameNow(c, nil)); img == nil || img.RGB == "" {
		t.Errorf("the photo flipped to last: %+v", img)
	}
	got, want := held.decoded(), []string{c.media.path(its[0]), c.media.path(its[5])}
	if !slices.Equal(got, want) {
		t.Errorf("decoded %q; want the first and the last only, once each: %q", got, want)
	}
}

// A snapshot shows the photos of the screen decoded: the selftest's
// pixel snapshot (GUI.Snap), the screenshot (devShotFrame) and the text
// snapshot taken right after a photo is opened wait for its decode, which
// the frame that opened it does not.
func TestSnapshotsWaitForThePhotosShown(t *testing.T) {
	c := snapCore(t)
	var its []*mediaItem
	for i := range 3 {
		it, err := c.media.add(testJPEG(t, 320, 240), fmt.Sprintf("p%d", i), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		its = append(its, it)
	}
	addedThumbsMade(t, c.media)
	c.booted = time.Now().Add(-bootDuration)
	g := snapPaint(t, c, t.TempDir())
	frames := os.Getenv("PHONE_FAKE_FRAMES")
	show := func(it *mediaItem) { c.sys.stack = append(c.sys.stack[:1], photoViewer(it)) }
	type frameDoc struct {
		Body []struct {
			Kind  string
			Image *FrameImage
		}
	}
	picture := func(raw []byte) *FrameImage {
		var f frameDoc
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		for _, n := range f.Body {
			if n.Kind == ui.KindImage {
				return n.Image
			}
		}
		return nil
	}

	held := holdDecodes(c)
	go held.letAfterStart()
	show(its[0])
	if err := g.Snap("photo"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(frames)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	if img := picture(lines[len(lines)-1]); img == nil || img.RGB == "" {
		t.Errorf("the pixel snapshot's frame: %+v; want the photo", img)
	}

	settlePhotos(c)
	held = holdDecodes(c)
	go held.letAfterStart()
	show(its[1])
	s, err := c.devShotFrame()
	if err != nil {
		t.Fatal(err)
	}
	s.close()
	c.dev.shooting = false
	if img := picture(s.frame); img == nil || img.RGB == "" {
		t.Errorf("the screenshot's frame: %+v; want the photo", img)
	}

	settlePhotos(c)
	held = holdDecodes(c)
	show(its[2])
	body := func(ans string) string { return ans[strings.IndexByte(ans, '\n')+1:] }
	standIn := body(c.Capture().ANSIMasked())
	held.waitStarted(t)
	go func() { time.Sleep(20 * time.Millisecond); close(held.gate) }()
	dir := t.TempDir()
	if err := (&Runner{C: c, SnapDir: dir}).snapshot("photo"); err != nil {
		t.Fatal(err)
	}
	ans, err := os.ReadFile(filepath.Join(dir, "photo.ans"))
	if err != nil {
		t.Fatal(err)
	}
	if got := body(string(ans)); got == standIn || got != body(c.Capture().ANSIMasked()) {
		t.Errorf("the text snapshot is not of the photo decoded:\n%s", ans)
	}
}

// sofAt is jpg with its frame header made a marker's (0xc0 baseline,
// 0xc2 progressive) of w × h.
func sofAt(t *testing.T, jpg []byte, marker byte, w, h int) []byte {
	t.Helper()
	i := bytes.Index(jpg, []byte{0xff, 0xc0})
	if i < 0 {
		t.Fatal("no baseline frame header")
	}
	out := bytes.Clone(jpg)
	out[i+1] = marker
	binary.BigEndian.PutUint16(out[i+5:], uint16(h))
	binary.BigEndian.PutUint16(out[i+7:], uint16(w))
	return out
}

// An album photo's header is checked before its pixels are allocated: a
// baseline JPEG up to 8192 a side (a 48- or 50-megapixel camera's), which
// is decoded reduced, a progressive one, a PNG, a GIF, a WebP or a BMP up
// to 4096, decoded whole; nothing else.
func TestAlbumDecodeChecksTheHeaderFirst(t *testing.T) {
	jpg := testJPEG(t, 64, 48)
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"a baseline JPEG 8193 wide", sofAt(t, jpg, 0xc0, 8193, 100)},
		{"a baseline JPEG of 30000 × 30000", sofAt(t, jpg, 0xc0, 30000, 30000)},
		{"a progressive JPEG 4097 wide", sofAt(t, jpg, 0xc2, 4097, 3000)},
		{"a PNG 4097 wide", pngHeader(4097, 10)},
		{"a PNG of 100000 × 100000", pngHeader(100000, 100000)},
		{"a GIF 4097 wide", []byte("GIF89a\x01\x10\x0a\x00\x00\x00\x00;")},
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, _, _, err := decodeAlbum(bytes.NewReader(tc.raw), 240, 240)
		runtime.ReadMemStats(&after)
		if !errors.Is(err, errAlbumPhoto) {
			t.Errorf("%s: %v", tc.name, err)
		}
		if n := after.TotalAlloc - before.TotalAlloc; n > 1<<20 {
			t.Errorf("%s: %d KB allocated before it was refused", tc.name, n>>10)
		}
	}
	big := photoJPEG(t, 4640, 3480)
	img, cfg, format, err := decodeAlbum(bytes.NewReader(big), 240, 180)
	if err != nil || format != "jpeg" || cfg.Width != 4640 || cfg.Height != 3480 || img.Bounds() != image.Rect(0, 0, 580, 435) {
		t.Errorf("4640 × 3480 for 240 × 180: %s %+v %v, %v; want it decoded at an eighth", format, cfg, img.Bounds(), err)
	}
}

// BenchmarkPhotoDecodeReduced is the decoder's goroutine's work on a
// photo opened (photoDecoder.make: decoded, cut to its 240 × 180 box)
// decoded whole, as the loop did, and reduced by its DCT.
func BenchmarkPhotoDecodeReduced(b *testing.B) {
	for _, size := range []image.Point{{1600, 1200}, {4000, 3000}, {4640, 3480}} {
		raw := photoJPEG(b, size.X, size.Y)
		b.Run(fmt.Sprintf("whole/%dx%d", size.X, size.Y), func(b *testing.B) {
			b.ReportMetric(float64(len(raw))/1e6, "MB/photo")
			for b.Loop() {
				img, err := jpeg.Decode(bytes.NewReader(raw))
				if err != nil {
					b.Fatal(err)
				}
				_ = scaleCrop(img, 240, 180)
			}
		})
		b.Run(fmt.Sprintf("reduced/%dx%d", size.X, size.Y), func(b *testing.B) {
			for b.Loop() {
				img, _, _, err := decodeAlbum(bytes.NewReader(raw), 240, 180)
				if err != nil {
					b.Fatal(err)
				}
				_ = scaleCrop(img, 240, 180)
			}
		})
	}
}
