package shell

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"strings"
	"sync"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/media/thumbhash"
	"github.com/kario-os/kario/ui"
	_ "golang.org/x/image/webp"
)

// An app's own pictures (image.put, 22-developer-api.md §4.6): a photo a
// chat received, a shop's product picture. The app hands over the bytes,
// in a file it opened (a memfd) or inline; the system decodes them once,
// off the loop and within what a handed-over picture may be
// (maxPhotoBytes, maxPhotoSide), and keeps the picture shrunk to what a frame shows,
// under the app's own name for it: "image:<name>" on the app's pages. The
// system never opens a path for an app. A node's ui.Thumb (a ThumbHash)
// shows blurred in the picture's place until then.

// imagePixelBytes is what a picture costs of an app's ui.ImageBytesMax a
// pixel kept: its RGB and the base64 of it a frame carries. A pixel of a
// lone copy costs lonePixelBytes: its RGB in shared memory, which the
// renderer maps, and nothing in the frames.
const (
	imagePixelBytes = 7
	lonePixelBytes  = 3
)

// loneShare is the most of the body's height phone-paint gives an image
// node's picture (paint.rs picture, a node without fill).
const loneShare = 0.72

// pictureSurface prefixes the surface of an app's lone copy:
// "picture:<app>/<id>".
const pictureSurface = "picture:"

// imageTable is one run of an app's pictures (the loop's).
type imageTable struct {
	byID  map[string]*appImage
	bytes int
}

type appImage struct {
	id, screen, mime string
	// shown: screen has been on the app's stack since the picture came.
	shown bool
	// w × h is the picture's own size; rgb is it fitted into ui.ImageSide
	// square (never made larger), kw × kh.
	w, h, kw, kh int
	rgb          []byte
	// frame: it at the size the last frame drew it.
	frame *FrameImage
	// lone: the picture fitted into the panel pixels a page showing it
	// alone draws it in (lonePlace), more than rgb has; for a picture put
	// for such a page while the renderer takes surfaces and the app's
	// pictures have room for it, else nil.
	lone *media.Surface
	// raw: the picture's bytes, for one put for a page whose only image
	// node shows it beside more, kept (where they are no more than its
	// lone copy would be and there is room) until an edit leaves the page
	// showing it alone: its lone copy is made from them then (loneLater).
	// A picture put without room otherwise takes theirs (dropRaw).
	raw []byte
}

func (p *appImage) cost() int {
	n := imagePixelBytes*p.kw*p.kh + len(p.raw)
	if p.lone != nil {
		n += lonePixelBytes * p.lone.W * p.lone.H
	}
	return n
}

// letLoneGo closes the lone copy and lets the bytes kept for one go: the
// picture is drawn from rgb alone.
func (p *appImage) letLoneGo() {
	if p.lone != nil {
		p.lone.Close()
		p.lone = nil
	}
	p.raw = nil
}

// room: one more picture id of cost fits what the app may keep (an id it
// has is replaced).
func (t *imageTable) room(id string, cost int) error {
	n, bytes := len(t.byID), t.bytes
	if old := t.byID[id]; old != nil {
		n, bytes = n-1, bytes-old.cost()
	}
	if n >= ui.ImagesMax {
		return fmt.Errorf("too many pictures: %d at most; let some go first (%s)", ui.ImagesMax, ui.CapImageDrop)
	}
	if bytes+cost > ui.ImageBytesMax {
		return fmt.Errorf("the pictures would take %d KB, %d KB at most; let some go first (%s)", (bytes+cost)>>10, ui.ImageBytesMax>>10, ui.CapImageDrop)
	}
	return nil
}

func (t *imageTable) keep(p *appImage) error {
	if err := t.room(p.id, p.cost()); err != nil {
		return err
	}
	t.drop(p.id)
	if t.byID == nil {
		t.byID = map[string]*appImage{}
	}
	t.byID[p.id] = p
	t.bytes += p.cost()
	return nil
}

func (t *imageTable) drop(id string) bool {
	p := t.byID[id]
	if p == nil {
		return false
	}
	delete(t.byID, id)
	t.bytes -= p.cost()
	p.letLoneGo()
	return true
}

func (t *imageTable) clear() {
	for _, p := range t.byID {
		p.letLoneGo()
	}
	t.byID, t.bytes = nil, 0
}

// dropLone lets go of the lone copies, which their pictures' rgb stands
// in for, and of the bytes kept for them; the bytes freed.
func (t *imageTable) dropLone() int {
	freed := 0
	for _, p := range t.byID {
		if p.lone != nil || p.raw != nil {
			n := p.cost()
			p.letLoneGo()
			freed += n - p.cost()
		}
	}
	t.bytes -= freed
	return freed
}

// dropRaw lets go of the bytes kept for lone copies not made yet, which a
// picture put has the room of before them.
func (t *imageTable) dropRaw() {
	for _, p := range t.byID {
		if p.raw != nil {
			t.change(p, func() { p.raw = nil })
		}
	}
}

// change runs f, which changes what p (kept) costs, and counts it anew.
func (t *imageTable) change(p *appImage, f func()) {
	t.bytes -= p.cost()
	f()
	t.bytes += p.cost()
}

// imageIDOK: an image.put ID is 1 to ui.ImageIDMax letters, digits, "-",
// "_" and ".".
func imageIDOK(id string) bool {
	if id == "" || len(id) > ui.ImageIDMax {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// decodes runs the pictures' decoding off the loop, one at a time and in
// the order put: each may take a moment and tens of MB.
var decodes serial

// serial runs functions one after another on a goroutine of its own while
// it has any.
type serial struct {
	mu      sync.Mutex
	queue   []func()
	running bool
}

func (s *serial) run(f func()) {
	s.mu.Lock()
	s.queue = append(s.queue, f)
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	go func() {
		for {
			s.mu.Lock()
			if len(s.queue) == 0 {
				s.running = false
				s.mu.Unlock()
				return
			}
			f := s.queue[0]
			s.queue = s.queue[1:]
			s.mu.Unlock()
			f()
		}
	}()
}

func onStack(a *App, screen string) bool { return stackView(a, screen) != nil }

func stackView(a *App, screen string) *View {
	for _, v := range a.stack {
		if v.S.ID == screen {
			return v
		}
	}
	return nil
}

// showsAlone: the page's body is one image node, a picture shown alone (a
// photo viewer's page).
func showsAlone(s *ui.Screen) bool { return len(s.Body) == 1 && s.Body[0].Kind == ui.KindImage }

// showsBeside: the page's only image node shows the app's picture id,
// with more beside it (an edit may leave it alone).
func showsBeside(s *ui.Screen, id string) bool {
	n := 0
	for i := range s.Body {
		if s.Body[i].Kind != ui.KindImage {
			continue
		}
		if n++; n > 1 || s.Body[i].Src != ui.ImagePrefix+id {
			return false
		}
	}
	return n == 1 && len(s.Body) > 1
}

// pictureSurfaces: the renderer takes the lone copies of app pictures, as
// surfaces, and the panel is known.
func (c *Core) pictureSurfaces() bool {
	return c.renderer != nil && c.renderer.Has("shm") && c.screenDev.Width > 0 && c.screenDev.Height > 0
}

// lonePlace is the panel pixels phone-paint draws the picture of an image
// node that is a page's whole body in: the body's width, loneShare of its
// height (webSize's area).
func (c *Core) lonePlace() (int, int) {
	w, h, _ := c.webSize()
	return w, int(float64(h) * loneShare)
}

func (c *Core) putImage(a *App, m ui.Msg, reply func(any, error)) {
	f := a.reqFile
	a.reqFile = nil
	var args ui.ImagePutArgs
	err := json.Unmarshal(m.Args, &args)
	switch {
	case err != nil:
		err = fmt.Errorf("arguments: %v", err)
	case !imageIDOK(args.ID):
		err = fmt.Errorf("id %q: 1 to %d letters, digits, -, _ and .", args.ID, ui.ImageIDMax)
	case f != nil && args.Data != "":
		err = errors.New("both a file and data: send one")
	case f == nil && args.Data == "":
		err = errors.New("no picture: send a file with the request (fds 1) or data")
	case len(args.Data) > base64.StdEncoding.EncodedLen(maxPhotoBytes):
		err = pictureTooLarge(base64.StdEncoding.DecodedLen(len(args.Data)))
	default:
		err = a.images.room(args.ID, 0)
	}
	if err != nil {
		if f != nil {
			f.Close()
		}
		reply(nil, err)
		return
	}
	var page *View
	if args.Screen != "" {
		page = stackView(a, args.Screen)
	}
	conn, there, lw, lh, later := a.conn, page != nil, 0, 0, false
	if there && c.pictureSurfaces() {
		if alone := showsAlone(&page.S); alone || showsBeside(&page.S, args.ID) {
			lw, lh = c.lonePlace()
			later = !alone
		}
	}
	decodes.run(func() {
		raw, err := pictureBytes(f, args.Data)
		if f != nil {
			f.Close()
		}
		var p *appImage
		if err == nil {
			p, err = decodePicture(raw, lw, lh, later)
		}
		c.Post(func() {
			switch {
			case err != nil:
			case a.conn != conn:
				err = errors.New("the app ended")
			case there && !onStack(a, args.Screen):
				err = fmt.Errorf("its page %q has gone", args.Screen)
			default:
				p.id, p.screen, p.shown = args.ID, args.Screen, there
				if (p.lone != nil || p.raw != nil) && a.images.room(p.id, p.cost()) != nil {
					p.letLoneGo()
				}
				if a.images.room(p.id, p.cost()) != nil {
					a.images.dropRaw()
				}
				err = a.images.keep(p)
			}
			if err != nil {
				if p != nil {
					p.letLoneGo()
				}
				c.appLogf(a, "%s: %s %q refused: %v", a.M.ID, ui.CapImagePut, args.ID, err)
				reply(nil, err)
				return
			}
			c.loneLater(a, p)
			reply(ui.ImageInfo{ID: p.id, W: p.w, H: p.h, Mime: p.mime}, nil)
		})
	})
}

// loneLater makes picture p's lone copy, off the loop as at its put, from
// the bytes kept for it once its page shows it alone (edited down to it);
// it is drawn from its rgb until then, and without one where the app's
// pictures have no room for it by then.
func (c *Core) loneLater(a *App, p *appImage) {
	page := stackView(a, p.screen)
	if p.raw == nil || page == nil || !showsAlone(&page.S) || page.S.Body[0].Src != ui.ImagePrefix+p.id || !c.pictureSurfaces() {
		return
	}
	raw, conn := p.raw, a.conn
	a.images.change(p, func() { p.raw = nil })
	lw, lh := c.lonePlace()
	decodes.run(func() {
		q, err := decodePicture(raw, lw, lh, false)
		c.Post(func() {
			switch {
			case err != nil || q.lone == nil:
			case a.conn != conn || a.images.byID[p.id] != p || p.lone != nil ||
				a.images.room(p.id, p.cost()+lonePixelBytes*q.lone.W*q.lone.H) != nil:
				q.letLoneGo()
			default:
				a.images.change(p, func() { p.lone = q.lone })
			}
		})
	})
}

func (c *Core) dropImage(a *App, m ui.Msg, reply func(any, error)) {
	var args ui.ImageDropArgs
	if err := json.Unmarshal(m.Args, &args); err != nil {
		reply(nil, fmt.Errorf("arguments: %v", err))
		return
	}
	reply(map[string]bool{"dropped": a.images.drop(args.ID)}, nil)
}

// imagesFollow lets go of the pictures put for a page that has left the
// app's stack since it was on it, and makes the lone copies of those put
// for a page that now shows them alone (loneLater).
func (c *Core) imagesFollow(a *App) {
	for id, p := range a.images.byID {
		switch {
		case p.screen == "":
		case onStack(a, p.screen):
			p.shown = true
			c.loneLater(a, p)
		case p.shown:
			a.images.drop(id)
		}
	}
}

func pictureTooLarge(n int) error {
	return fmt.Errorf("picture too large: %d bytes, %d MB at most", n, maxPhotoBytes>>20)
}

// pictureBytes reads what image.put hands over: data, or the file through
// its descriptor, which must be a regular file (a memfd is one; a pipe or
// a socket could keep the reading waiting).
func pictureBytes(f *os.File, data string) ([]byte, error) {
	if f == nil {
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, errors.New("data is not base64")
		}
		return raw, nil
	}
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("the file: %v", err)
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("the file is not a regular file (a memfd, or one the app opened)")
	}
	if st.Size() > maxPhotoBytes {
		return nil, pictureTooLarge(int(st.Size()))
	}
	raw, err := io.ReadAll(io.NewSectionReader(f, 0, maxPhotoBytes+1))
	if err != nil {
		return nil, fmt.Errorf("the file: %v", err)
	}
	return raw, nil
}

// pictureTypes are what image.put takes.
var pictureTypes = map[string]string{"jpeg": "image/jpeg", "png": "image/png", "webp": "image/webp"}

// decodePicture checks raw against what the album takes before decoding
// it, then keeps it shrunk; with a lone place lw × lh, also fitted into
// that in shared memory where that is more pixels (and a surface takes
// them), and shrunk from there. later: the place is a page's that shows
// it beside more, and raw is kept for that copy instead where it is no
// more bytes.
func decodePicture(raw []byte, lw, lh int, later bool) (*appImage, error) {
	if len(raw) > maxPhotoBytes {
		return nil, pictureTooLarge(len(raw))
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	switch {
	case errors.Is(err, image.ErrFormat) || err == nil && pictureTypes[format] == "":
		return nil, errors.New("not a JPEG, PNG or WebP picture")
	case err != nil:
		return nil, fmt.Errorf("picture damaged: %v", err)
	case cfg.Width <= 0 || cfg.Height <= 0:
		return nil, errors.New("picture damaged: no pixels")
	case cfg.Width > maxPhotoSide || cfg.Height > maxPhotoSide:
		return nil, fmt.Errorf("picture too large: %d×%d pixels, %d at most on a side", cfg.Width, cfg.Height, maxPhotoSide)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("picture damaged: %v", err)
	}
	fit := func(s float64) (int, int) {
		return max(1, int(math.Round(float64(cfg.Width)*s))), max(1, int(math.Round(float64(cfg.Height)*s)))
	}
	kw, kh := fit(min(1, float64(ui.ImageSide)/float64(max(cfg.Width, cfg.Height))))
	p := &appImage{mime: pictureTypes[format], w: cfg.Width, h: cfg.Height, kw: kw, kh: kh}
	if lw > 0 && lh > 0 {
		switch bw, bh := fit(min(1, float64(lw)/float64(cfg.Width), float64(lh)/float64(cfg.Height))); {
		case bw*bh <= kw*kh:
		case later:
			if len(raw) <= lonePixelBytes*bw*bh {
				p.raw = bytes.Clone(raw)
			}
		default:
			big := rgbFrame(scaleCrop(img, bw, bh))
			if surf, err := frameSurface(big); err == nil {
				p.lone, p.rgb = surf, scaleCropRGB(big, kw, kh).Pix
				return p, nil
			}
		}
	}
	p.rgb = rgbFrame(scaleCrop(img, kw, kh)).Pix
	return p, nil
}

// appPicture is the picture src names among those of the app on screen.
func (c *Core) appPicture(src string) *appImage {
	id, ok := strings.CutPrefix(src, ui.ImagePrefix)
	if a := c.current(); ok && a != nil {
		return a.images.byID[id]
	}
	return nil
}

// loneFrame is the lone copy of the picture image node n shows, for the
// renderer to map, where n is the whole body of page v (an album photo's
// stands in until it is made: lonePhoto); not ok elsewhere, and for a
// picture without one (drawn as any other).
func (c *Core) loneFrame(v *View, n *ui.Node) (*FrameImage, bool) {
	if !showsAlone(&v.S) || n != &v.S.Body[0] || !c.pictureSurfaces() {
		return nil, false
	}
	if strings.HasPrefix(n.Src, ui.MediaPrefix) {
		return c.lonePhoto(n.Src, n.Thumb, n.Rows, n.Turn, n.Secure, false)
	}
	p := c.appPicture(n.Src)
	if p == nil || p.lone == nil {
		return nil, false
	}
	key := pictureSurface + c.current().M.ID + "/" + p.id
	c.frameSurfs[key] = true
	return &FrameImage{W: p.lone.W, H: p.lone.H, Surface: key, Seq: p.lone.Seq(), Secure: n.Secure}, true
}

// pictureFile hands the renderer a lone copy's shared memory, an app
// picture's or a photo's.
func (c *Core) pictureFile(id string) (*os.File, int, int, bool) {
	if f, w, h, ok := c.photoFile(id); ok {
		return f, w, h, true
	}
	rest, ok := strings.CutPrefix(id, pictureSurface)
	app, pic, _ := strings.Cut(rest, "/")
	if a := c.appByID(app); ok && a != nil {
		if p := a.images.byID[pic]; p != nil && p.lone != nil {
			return p.lone.File(), p.lone.W, p.lone.H, true
		}
	}
	return nil, 0, 0, false
}

// dropLonePictures lets go of the lone copies of the apps not in front;
// the bytes freed.
func (c *Core) dropLonePictures() int {
	freed := 0
	for _, a := range c.apps {
		if a != c.current() {
			freed += a.images.dropLone()
		}
	}
	return freed
}

// fitPicture is the size a w × h picture is drawn at in maxW × maxH: as
// large as fits at its own ratio, but no larger than it is kept
// (ui.ImageSide square); the renderer scales it to its place.
func fitPicture(w, h, maxW, maxH int) (int, int) {
	s := min(float64(maxW)/float64(w), float64(maxH)/float64(h), 1, float64(ui.ImageSide)/float64(max(w, h)))
	return max(1, int(float64(w)*s)), max(1, int(float64(h)*s))
}

func (p *appImage) pixels(w, h int) []byte {
	return scaleCropRGB(&media.Frame{W: p.kw, H: p.kh, Pix: p.rgb}, min(w, p.kw), min(h, p.kh)).Pix
}

// frameAt is the picture fitted into maxW × maxH for a frame.
func (p *appImage) frameAt(maxW, maxH int, secure bool) *FrameImage {
	w, h := fitPicture(p.w, p.h, maxW, maxH)
	w, h = min(w, p.kw), min(h, p.kh)
	if f := p.frame; f == nil || f.W != w || f.H != h {
		p.frame = encodeRGB(w, h, p.pixels(w, h), false, false)
	}
	return &FrameImage{W: w, H: h, RGB: p.frame.RGB, Secure: secure}
}

// thumbBlurSide is the long side of the pixels a thumbnail goes to the
// renderer in, which it draws blurred to fill the picture's place: about
// the detail a ThumbHash has, 2 to 3 KB in the frame.
const thumbBlurSide = 32

// thumbs: drawings of thumbnails by hash and size; what a hash draws never
// changes, so every Core shares them. Emptied when it holds maxThumbs.
var thumbs = struct {
	sync.Mutex
	m map[string][]byte
}{m: map[string][]byte{}}

const maxThumbs = 512

// thumbRGB is t drawn w × h, and the ratio of the picture it stands for
// (its W and H, else the hash's own); nil for a hash that is not one.
func thumbRGB(t *ui.Thumb, w, h int) (rgb []byte, rw, rh int) {
	key := fmt.Sprintf("%s@%dx%d", t.Hash, w, h)
	thumbs.Lock()
	defer thumbs.Unlock()
	raw, err := base64.StdEncoding.DecodeString(t.Hash)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(t.Hash)
	}
	var hash *thumbhash.Hash
	if err == nil {
		hash, err = thumbhash.Parse(raw)
	}
	if err != nil {
		return nil, 0, 0
	}
	rw, rh = t.W, t.H
	if rw <= 0 || rh <= 0 {
		rw, rh = 1000, int(math.Round(1000/hash.Ratio()))
	}
	if w <= 0 {
		return nil, rw, rh
	}
	if rgb = thumbs.m[key]; rgb == nil {
		if len(thumbs.m) >= maxThumbs {
			clear(thumbs.m)
		}
		rgb = hash.RGB(w, h)
		thumbs.m[key] = rgb
	}
	return rgb, rw, rh
}

// frameThumb is t where its picture goes in maxW × maxH: the picture's
// size there, with the thumbnail's pixels to draw blurred into it.
func frameThumb(t *ui.Thumb, maxW, maxH int, secure bool) *FrameImage {
	_, rw, rh := thumbRGB(t, 0, 0)
	if rw <= 0 || rh <= 0 {
		return nil
	}
	w, h := fitPicture(rw, rh, maxW, maxH)
	bw, bh := thumbBlurSide, max(1, int(math.Round(thumbBlurSide*float64(h)/float64(w))))
	if h > w {
		bw, bh = max(1, int(math.Round(thumbBlurSide*float64(w)/float64(h)))), thumbBlurSide
	}
	rgb, _, _ := thumbRGB(t, bw, bh)
	return &FrameImage{W: w, H: h, Secure: secure, Blur: &FrameBlur{W: bw, H: bh, RGB: base64.StdEncoding.EncodeToString(rgb)}}
}

// pictureCanvas is the text screen's drawing of an app's picture, or of
// a thumbnail standing in for it, in at most maxW columns and rows rows
// (two pixels a cell, as photos); nil when there is neither.
func (c *Core) pictureCanvas(src string, t *ui.Thumb, maxW, rows int, secure bool) *cv.Canvas {
	rows = max(2, rows)
	maxW = max(4, min(maxW, rows*3))
	var pix []byte
	var w, h int
	if p := c.appPicture(src); p != nil {
		w, h = fitPicture(p.w, p.h, maxW, 2*rows)
		w, h = min(w, p.kw), min(h, p.kh)
		pix = p.pixels(w, h)
	} else if t != nil {
		_, rw, rh := thumbRGB(t, 0, 0)
		if rw <= 0 || rh <= 0 {
			return nil
		}
		s := min(float64(maxW)/float64(rw), float64(2*rows)/float64(rh))
		w, h = max(1, int(float64(rw)*s)), max(1, int(float64(rh)*s))
		pix, _, _ = thumbRGB(t, w, h)
	}
	if pix == nil {
		return nil
	}
	b := cv.New(w, (h+1)/2, stBase)
	b.Pixels(0, 0, w, (h+1)/2, func(i, j int) cv.RGB {
		k := (min(j, h-1)*w + i) * 3
		return cv.RGB{R: pix[k], G: pix[k+1], B: pix[k+2]}
	}, secure)
	return b
}
