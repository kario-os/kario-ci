package shell

import (
	"encoding/base64"
	"image"
	"math"
	"os"
	"slices"
	"sync"
	"time"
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
// beside the one shown.
type photoJob struct {
	key, path  string
	fails      *photoFails
	pw, ph     int
	w, h, turn int
	ahead      bool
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
}

// get is the photo made for j, which the frame takes; nil while it is
// not made, and then it is made unless it is being made.
func (p *photoDecoder) get(j photoJob, wake func()) *FrameImage {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.asked == nil || len(p.asked) >= 4*photoMade {
		p.asked = map[string]bool{}
	}
	p.asked[j.key] = true
	if f := p.made[j.key]; f != nil {
		delete(p.made, j.key)
		return f
	}
	if p.making == j.key {
		p.shown = p.shown || !j.ahead
		return nil
	}
	for i := range p.wait {
		if p.wait[i].key == j.key {
			p.wait[i].ahead = p.wait[i].ahead && j.ahead
			return nil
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
	return nil
}

// frame: a frame was made. A photo it did not ask for (a page left, a
// photo flipped past) is not made, nor kept if it was.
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
		p.making, p.shown = j.key, !j.ahead
		p.mu.Unlock()
		f := p.make(j)
		p.mu.Lock()
		p.making, p.shown = "", false
		if f == nil {
			continue
		}
		if p.made == nil || len(p.made) >= photoMade {
			p.made = map[string]*FrameImage{}
		}
		p.made[j.key] = f
		p.mu.Unlock()
		wake()
		p.mu.Lock()
	}
	p.running = false
}

// make is j's picture; nil when its file is no picture.
func (p *photoDecoder) make(j photoJob) *FrameImage {
	sw, sh := j.w, j.h
	if j.turn%2 == 1 {
		sw, sh = j.h, j.w
	}
	st, _ := os.Stat(j.path)
	fit := p.last.img
	if l := p.last; l.path != j.path || st == nil || l.st == nil || !os.SameFile(st, l.st) || !st.ModTime().Equal(l.st.ModTime()) ||
		st.Size() != l.st.Size() || fit.Rect.Dx() < sw || fit.Rect.Dy() < sh {
		fw, fh := sw, sh
		if j.pw > 0 && j.ph > 0 {
			s := math.Min(float64(photoSide)/float64(j.pw), float64(photoSide)/float64(j.ph))
			fw, fh = max(sw, int(float64(j.pw)*s)), max(sh, int(float64(j.ph)*s))
		}
		decode := p.decode
		if decode == nil {
			decode = func(j photoJob, w, h int) (image.Image, error) { return j.fails.decode(j.path, w, h) }
		}
		img, err := decode(j, fw, fh)
		if err != nil {
			p.last.path, p.last.img = "", nil
			return nil
		}
		fit = scaleCrop(img, fw, fh)
		p.last.path, p.last.st, p.last.img = j.path, st, fit
	}
	small := turnRGBA(scaleCrop(fit, sw, sh), j.turn)
	pix := make([]byte, j.w*j.h*3)
	for i := range j.w * j.h {
		copy(pix[3*i:3*i+3], small.Pix[4*i:4*i+3])
	}
	return encodeRGB(j.w, j.h, pix, false, false)
}

// settle waits up to d for the photos frames show that are waiting or
// being made (not the ones beside them); whether a frame made now would
// take one made since the last.
func (p *photoDecoder) settle(d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		p.mu.Lock()
		busy := p.shown || slices.ContainsFunc(p.wait, func(j photoJob) bool { return !j.ahead })
		made := len(p.made) > 0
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
