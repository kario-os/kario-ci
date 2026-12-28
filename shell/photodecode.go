package shell

import (
	"encoding/base64"
	"image"
	"maps"
	"math"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
)

// Photos in frames (photoImage). A photo not in the cache was decoded on
// the loop as the frame that showed it was made: 47 ms for a 1600 × 1200
// one on the host, a quarter of a second for 12 megapixels, about 2.5
// times that on the 6T, and nothing else ran meanwhile, no key, no
// frame, for every photo opened and every one flipped to
// (37-motion.md §9). It is decoded off the loop instead, on a goroutine
// of the decoder's own, while the frame shows its stored thumbnail
// blurred in its place (the picture's size, so nothing moves when it
// comes); a frame is made when it is ready and takes it. The decoder
// keeps waiting only the photos the last frame asked for, so flipping
// through photos makes no queue of decodes: the newest shown is made
// next, the one being made finished, those flipped past dropped. The
// photos shown go before the ones beside them (the pictures a drag
// brings in, FrameSide). A snapshot waits for the photos its frame shows
// (settle).

// photoSide: a frame draws a photo in a box of at most photoSide a side
// (photoBox), the text screen in less.
const photoSide = 240

// photoMade bounds the photos made that no frame has taken: past a few,
// the frames that asked for them have gone.
const photoMade = 8

// photoJob is a photo to draw w × h, turned by turn quarter turns (the
// size of its picture in the frame), under key in the cache: its file,
// the library's photos that are no picture, and its own sides. ahead:
// beside the one shown. lone: made a surface, the lone copy of a photo a
// page shows alone (lonephoto.go). fw × fh: decoded at least this large,
// not turned (a lone copy's size: the copy and this picture come from one
// decode).
type photoJob struct {
	key, path  string
	fails      *photoFails
	pw, ph     int
	w, h, turn int
	ahead      bool
	lone       bool
	fw, fh     int
}

// photoDecoder decodes the photos frames ask for on a goroutine of its
// own, one at a time; wake is called when one is made.
type photoDecoder struct {
	mu      sync.Mutex
	wait    []photoJob // asked for, not being made; the newest last
	making  string     // the key of the one being made
	shown   bool       // and a frame shows it (not ahead)
	running bool
	made    map[string]*FrameImage // made, not taken by a frame yet
	asked   map[string]bool        // keys asked for since the last frame
	// last is the photo the goroutine made last, fitted into photoSide
	// square: another size of it (the text screen's, another turn) is cut
	// from it, not decoded again.
	last struct {
		path string
		st   os.FileInfo
		img  *image.RGBA
	}
	// decode is photoFails.decode; a test's stand-in.
	decode func(j photoJob, w, h int) (image.Image, error)
	// lones: the lone copies made, kept while frames ask for them, of
	// loneBytes; shownNow, besideNow: those asked for since the last
	// frame, shown or beside; shownLast: those the last frame showed.
	// lean: memory was short while a frame showed one, so none is made
	// beside until a frame shows none. fresh: one was made, or could not
	// be, since the last frame. failed: those that could not be made,
	// while frames ask for them.
	lones                          map[string]*media.Surface
	loneBytes                      int
	shownNow, besideNow, shownLast map[string]bool
	lean, fresh                    bool
	failed                         map[string]bool
}

// get is the photo made for j, which the frame takes; nil while it is
// not made, and then it is made unless it is being made.
func (p *photoDecoder) get(j photoJob, wake func()) *FrameImage {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ask(j.key)
	if f := p.made[j.key]; f != nil {
		delete(p.made, j.key)
		return f
	}
	p.want(j, wake)
	return nil
}

// lone is the lone copy made for j, kept while frames ask for it: nil
// while it is not made, and then it is made unless it is being made. Not
// ok where it could not be made, or would be beside while memory is short
// (lean): j's picture is then drawn as any.
func (p *photoDecoder) lone(j photoJob, wake func()) (*media.Surface, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ask(j.key)
	asked := &p.besideNow
	if !j.ahead {
		asked = &p.shownNow
	}
	if *asked == nil {
		*asked = map[string]bool{}
	}
	(*asked)[j.key] = true
	if p.failed[j.key] || j.ahead && p.lean {
		return nil, false
	}
	if s := p.lones[j.key]; s != nil {
		return s, true
	}
	p.want(j, wake)
	return nil, true
}

// kept: lone copy key is made.
func (p *photoDecoder) kept(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lones[key] != nil
}

// file is lone copy key's shared memory.
func (p *photoDecoder) file(key string) (*os.File, int, int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s := p.lones[key]; s != nil {
		return s.File(), s.W, s.H, true
	}
	return nil, 0, 0, false
}

// dropBeside closes the lone copies the last frame did not show (those
// beside, for a drag) and makes none beside until the copies have gone:
// memory is short. The bytes freed.
func (p *photoDecoder) dropBeside() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lean = true
	p.wait = slices.DeleteFunc(p.wait, func(j photoJob) bool { return j.lone && j.ahead })
	before := p.loneBytes
	p.closeLones(func(k string) bool { return !p.shownLast[k] })
	return before - p.loneBytes
}

// closeLones closes the lone copies whose key is gone.
func (p *photoDecoder) closeLones(gone func(key string) bool) {
	for k, s := range p.lones {
		if gone(k) {
			s.Close()
			p.loneBytes -= surfBytes(s)
			delete(p.lones, k)
		}
	}
}

// ask notes key asked for by the frame being made.
func (p *photoDecoder) ask(key string) {
	if p.asked == nil || len(p.asked) >= 4*photoMade {
		p.asked = map[string]bool{}
	}
	p.asked[key] = true
}

// want has j made unless it is being made or waits; one shown is no
// longer one beside.
func (p *photoDecoder) want(j photoJob, wake func()) {
	if p.making == j.key {
		p.shown = p.shown || !j.ahead
		return
	}
	for i := range p.wait {
		if p.wait[i].key == j.key {
			p.wait[i].ahead = p.wait[i].ahead && j.ahead
			return
		}
	}
	if len(p.wait) >= photoMade {
		p.wait = slices.Delete(p.wait, 0, 1)
	}
	p.wait = append(p.wait, j)
	if !p.running {
		p.running = true
		go p.run(wake)
	}
}

// frame: a frame was made. A photo it did not ask for (a page left, a
// photo flipped past) is not made, nor kept if it was; a lone copy it
// did not ask for is closed (the viewer left, the photo flipped past and
// not beside).
func (p *photoDecoder) frame() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wait = slices.DeleteFunc(p.wait, func(j photoJob) bool { return !p.asked[j.key] })
	for k := range p.made {
		if !p.asked[k] {
			delete(p.made, k)
		}
	}
	clear(p.asked)
	gone := func(k string) bool { return !p.shownNow[k] && !p.besideNow[k] }
	p.closeLones(gone)
	maps.DeleteFunc(p.failed, func(k string, _ bool) bool { return gone(k) })
	if len(p.shownNow) == 0 {
		p.lean = false
	}
	p.fresh = false
	p.shownLast, p.shownNow = p.shownNow, p.shownLast
	clear(p.shownNow)
	clear(p.besideNow)
}

// run makes the photos waiting, the newest shown one first, then the
// newest beside one.
func (p *photoDecoder) run(wake func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for len(p.wait) > 0 {
		i := len(p.wait) - 1
		for k := i; k >= 0; k-- {
			if !p.wait[k].ahead {
				i = k
				break
			}
		}
		j := p.wait[i]
		p.wait = slices.Delete(p.wait, i, i+1)
		// A copy beside past what an app's pictures may take is drawn as
		// any picture beside.
		if j.lone && j.ahead && p.loneBytes+3*j.w*j.h > ui.ImageBytesMax {
			p.fail(j.key)
			continue
		}
		p.making, p.shown = j.key, !j.ahead
		p.mu.Unlock()
		f, s := p.make(j)
		p.mu.Lock()
		p.making, p.shown = "", false
		switch {
		case s != nil && p.lones[j.key] == nil:
			if p.lones == nil {
				p.lones = map[string]*media.Surface{}
			}
			p.lones[j.key] = s
			p.loneBytes += surfBytes(s)
			p.fresh = true
		case s != nil:
			s.Close()
			continue
		case j.lone:
			p.fail(j.key)
		case f == nil:
			continue
		default:
			if p.made == nil || len(p.made) >= photoMade {
				p.made = map[string]*FrameImage{}
			}
			p.made[j.key] = f
		}
		p.mu.Unlock()
		wake()
		p.mu.Lock()
	}
	p.running = false
}

// fail notes lone copy key as one that could not be made.
func (p *photoDecoder) fail(key string) {
	if p.failed == nil {
		p.failed = map[string]bool{}
	}
	p.failed[key], p.fresh = true, true
}

// make is j's picture, or its lone copy (j.lone); neither when its file
// is no picture or the copy no surface.
func (p *photoDecoder) make(j photoJob) (*FrameImage, *media.Surface) {
	sw, sh := j.w, j.h
	if j.turn%2 == 1 {
		sw, sh = j.h, j.w
	}
	// The photo fitted into photoSide square: kept (last) for its other
	// sizes, after a lone copy too.
	kw, kh := sw, sh
	if j.pw > 0 && j.ph > 0 {
		s := math.Min(float64(photoSide)/float64(j.pw), float64(photoSide)/float64(j.ph))
		kw, kh = max(1, int(float64(j.pw)*s)), max(1, int(float64(j.ph)*s))
	}
	st, _ := os.Stat(j.path)
	fit := p.last.img
	if l := p.last; l.path != j.path || st == nil || l.st == nil || !os.SameFile(st, l.st) || !st.ModTime().Equal(l.st.ModTime()) ||
		st.Size() != l.st.Size() || fit.Rect.Dx() < sw || fit.Rect.Dy() < sh {
		fw, fh := max(sw, kw, j.fw), max(sh, kh, j.fh)
		decode := p.decode
		if decode == nil {
			decode = func(j photoJob, w, h int) (image.Image, error) { return j.fails.decode(j.path, w, h) }
		}
		img, err := decode(j, fw, fh)
		if err != nil {
			p.last.path, p.last.img = "", nil
			return nil, nil
		}
		fit = scaleCrop(img, fw, fh)
		p.last.path, p.last.st, p.last.img = j.path, st, fit
	}
	small := turnRGBA(scaleCrop(fit, sw, sh), j.turn)
	if j.lone && fit.Rect.Dx() > kw && fit.Rect.Dy() > kh {
		p.last.img = scaleCrop(fit, kw, kh)
	}
	pix := make([]byte, j.w*j.h*3)
	for i := range j.w * j.h {
		copy(pix[3*i:3*i+3], small.Pix[4*i:4*i+3])
	}
	if j.lone {
		s, err := frameSurface(&media.Frame{W: j.w, H: j.h, Pix: pix})
		if err != nil {
			return nil, nil
		}
		return nil, s
	}
	return encodeRGB(j.w, j.h, pix, false, false), nil
}

// settle waits up to d for the photos frames show that are waiting or
// being made (not the ones beside them); whether a frame made now would
// take one made since the last.
func (p *photoDecoder) settle(d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		p.mu.Lock()
		busy := p.shown || slices.ContainsFunc(p.wait, func(j photoJob) bool { return !j.ahead })
		made := len(p.made) > 0 || p.fresh
		p.mu.Unlock()
		if !busy {
			return made
		}
	}
	return true
}

// photoStandIn is what a frame shows of a photo being decoded: its stored
// thumbnail, turned as the photo is, blurred into the w × h the photo
// takes (FrameImage's Blur); nil without one. The thumbnail is the
// photo's middle square, so it is drawn there, its edges drawn on to the
// photo's.
func (c *Core) photoStandIn(it *mediaItem, w, h, turn int, secure bool) *FrameImage {
	t, err := readThumb(c.media.thumb(it.ID))
	if err != nil {
		return nil
	}
	if turn != 0 {
		t = rgbFrame(turnRGBA(frameRGBA(t), turn))
	}
	bw, bh := thumbBlurSide, max(1, int(math.Round(thumbBlurSide*float64(h)/float64(w))))
	if h > w {
		bw, bh = max(1, int(math.Round(thumbBlurSide*float64(w)/float64(h)))), thumbBlurSide
	}
	side := min(bw, bh)
	sq := scaleCropRGB(t, side, side)
	ox, oy := (bw-side)/2, (bh-side)/2
	rgb := make([]byte, 3*bw*bh)
	for y := range bh {
		sy := min(max(y-oy, 0), side-1)
		for x := range bw {
			sx := min(max(x-ox, 0), side-1)
			copy(rgb[3*(y*bw+x):3*(y*bw+x)+3], sq.Pix[3*(sy*side+sx):])
		}
	}
	return &FrameImage{W: w, H: h, Secure: secure, Blur: &FrameBlur{W: bw, H: bh, RGB: base64.StdEncoding.EncodeToString(rgb)}}
}

// settleFrame waits up to d for the thumbnails and photos the frame asked
// for (a snapshot shows the screen settled); whether a frame made now
// would show more of them.
func (c *Core) settleFrame(d time.Duration) bool {
	photos := c.photos.settle(d)
	return c.thumbs.settle(d) || photos
}
