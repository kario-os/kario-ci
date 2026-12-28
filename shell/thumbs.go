package shell

import (
	"cmp"
	"fmt"
	"image"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/kario-os/kario/media"
)

// Photo thumbnails in frames. A grid may name thousands of photos; only
// tiles within thumbRows rows of the focused one carry pixels, so a frame
// costs a screenful whatever the library holds. A renderer that takes
// surfaces gets each thumbnail in shared memory of the shell's, cut to the
// grid's cell, and the frame names it; the renderer drops those a frame no
// longer names. Others get the pixels inline, smaller.
//
// The surfaces are made off the loop (thumbLoader): decoding the rows a
// key brings into view took the frame of that key 50 ms on a PC, and the
// phone's cores are slower (report 008 §1.5). Until its surface is ready
// a tile goes without pixels, and the frame after it comes has them. The
// loader keeps the surfaces it made up to its budget, the least recently
// shown going first, so a grid gone back to shows whole in its first
// frame; it makes the aheadRows rows past those shown too, the way the
// focus last moved, while they fit, the battery saver is not in force and
// the phone is not warm (saver.go, thermal.go: a row the focus comes to
// then fills in a frame later). The
// screen going off and low memory
// close all but the ones the frame shows (docs/19-core-apps.md §2.1).

const (
	thumbRows   = 4  // rows either side of the focused one that get pixels
	aheadRows   = 4  // rows past those made before the focus comes to them
	inlineThumb = 96 // the side of inline thumbnails
	// thumbCache is the bytes of surfaces kept, the shown ones included:
	// a frame's 27 cells of 240 px with a screenful ahead, or about 100
	// cells of 160 px. PHONE_THUMB_CACHE_KB sets another.
	thumbCache = 8 << 20
	// thumbWrites: thumbnails moved over or made again wait this many
	// deep for the writer before the loader writes them itself.
	thumbWrites = 8
	// storeColumns: the fewest columns of the photo grids (Gallery's, the
	// picker's upright), whose cells thumbnails are stored for.
	storeColumns = 3
)

// thumbBudget is the loader's budget in bytes.
func thumbBudget() int {
	if kb, err := strconv.Atoi(os.Getenv("PHONE_THUMB_CACHE_KB")); err == nil && kb >= 0 {
		return kb << 10
	}
	return thumbCache
}

// thumbJob is a thumbnail surface to make: its key, the stored thumbnail,
// the photo it is made again from when missing or narrower than minW (""
// for a video), the library's photos that are no picture and the
// thumbnails of photos just added, waited for, the cell's side and the
// side a thumbnail made again is stored at. ahead: no frame shows it yet.
type thumbJob struct {
	key, thumb, photo string
	fails             *photoFails
	added             *addedThumbs
	minW, side, store int
	ahead             bool
}

// thumbEntry is a surface the loader keeps. held: the last frame or the
// one being made names it, or it was made for a frame and none has taken
// it yet (fresh); a held surface is not closed.
type thumbEntry struct {
	surf        *media.Surface
	used, made  uint64 // the loader's clock when a frame last named it, when it was made
	held, fresh bool
}

func surfBytes(s *media.Surface) int { return 3 * s.W * s.H }

// thumbLoader makes thumbnail surfaces one at a time on a goroutine of its
// own, the shown ones first, and keeps them; wake is called after each a
// frame asked for. Thumbnails it moved over or made again are written on a
// goroutine of their own, so a slow disk does not hold the next one up.
type thumbLoader struct {
	mu      sync.Mutex
	budget  int        // bytes of surfaces kept
	queue   []thumbJob // shown ones first
	asked   map[string]bool
	making  string // the key being made
	shown   bool   // and a frame asked for it
	again   bool   // and it was asked for while being made
	running bool
	kept    map[string]*thumbEntry
	bytes   int
	clock   uint64
	fresh   int
	writes  []*thumbWrite
	writing bool
}

// get is the surface kept for key, held until a frame does not name it.
func (l *thumbLoader) get(key string) *media.Surface {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.kept[key]
	if e == nil {
		return nil
	}
	l.clock++
	e.used, e.held = l.clock, true
	if e.fresh {
		e.fresh = false
		l.fresh--
	}
	return e.surf
}

// want queues j for the frame being made unless it is kept, queued or
// being made; a frame showing one that was ahead makes it a shown one. A
// kept one counts as just shown: rows ahead are not the first closed. One
// asked for while being made that comes out without a surface is made
// again: its thumbnail may have been stored after it was looked for (a
// video's still, which the loop stores).
func (l *thumbLoader) want(j thumbJob, wake func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.asked == nil {
		l.asked = map[string]bool{}
	}
	l.asked[j.key] = true
	if e := l.kept[j.key]; e != nil {
		l.clock++
		e.used = l.clock
		return
	}
	if l.making == j.key {
		l.shown = l.shown || !j.ahead
		l.again = true
		return
	}
	if i := slices.IndexFunc(l.queue, func(q thumbJob) bool { return q.key == j.key }); i >= 0 {
		l.queue[i].ahead = l.queue[i].ahead && j.ahead
		return
	}
	l.queue = append(l.queue, j)
	if !l.running {
		l.running = true
		go l.run(wake)
	}
}

// frame: a frame was made that names want's surfaces. Those stay held,
// the rest may be closed; jobs it did not ask for are not made (rows
// scrolled past), and the shown ones go before the ones ahead.
func (l *thumbLoader) frame(want map[string]bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.clock++
	for k, e := range l.kept {
		e.held = want[k]
		if e.held {
			e.used = l.clock
		} else if e.fresh {
			e.fresh = false
			l.fresh--
		}
	}
	var ahead []thumbJob
	shown := l.queue[:0]
	for _, j := range l.queue {
		switch {
		case !l.asked[j.key]:
		case j.ahead:
			ahead = append(ahead, j)
		default:
			shown = append(shown, j)
		}
	}
	l.queue = append(shown, ahead...)
	clear(l.asked)
	l.trim(l.budget)
}

// trim closes the least recently shown surfaces not held (of those
// shown together, the oldest) until the kept ones fit budget, or none but
// the held ones are left.
func (l *thumbLoader) trim(budget int) {
	for l.bytes > budget {
		var oldest *thumbEntry
		var key string
		for k, e := range l.kept {
			if !e.held && (oldest == nil || cmp.Or(cmp.Compare(e.used, oldest.used), cmp.Compare(e.made, oldest.made)) < 0) {
				oldest, key = e, k
			}
		}
		if oldest == nil {
			return
		}
		oldest.surf.Close()
		l.bytes -= surfBytes(oldest.surf)
		delete(l.kept, key)
	}
}

// drop closes every surface the frame does not show and forgets the
// jobs ahead (the screen went off, memory is low); the bytes it freed.
func (l *thumbLoader) drop() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queue = slices.DeleteFunc(l.queue, func(j thumbJob) bool { return j.ahead })
	before := l.bytes
	l.trim(0)
	return before - l.bytes
}

// heldBytes is the bytes of the held surfaces.
func (l *thumbLoader) heldBytes() int {
	n := 0
	for _, e := range l.kept {
		if e.held {
			n += surfBytes(e.surf)
		}
	}
	return n
}

func (l *thumbLoader) run(wake func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for len(l.queue) > 0 {
		j := l.queue[0]
		l.queue = l.queue[1:]
		// One ahead that would close another the frame may show is not made.
		if j.ahead && l.heldBytes()+3*j.side*j.side > l.budget {
			continue
		}
		l.making, l.shown, l.again = j.key, !j.ahead, false
		l.mu.Unlock()
		var surf *media.Surface
		j.added.wait(j.photo)
		f, w := findThumb(j.thumb, j.photo, j.fails, j.minW, j.store)
		if f != nil {
			surf, _ = frameSurface(scaleCropRGB(f, j.side, j.side))
		}
		l.mu.Lock()
		shown := l.shown
		if surf == nil && l.again {
			j.ahead = !shown
			l.queue = slices.Insert(l.queue, 0, j)
		}
		l.making, l.shown, l.again = "", false, false
		if surf != nil {
			l.keep(j.key, surf, shown)
		}
		if w != nil {
			l.store(w)
		}
		if surf != nil && shown {
			l.mu.Unlock()
			wake()
			l.mu.Lock()
		}
	}
	l.running = false
}

func (l *thumbLoader) keep(key string, surf *media.Surface, shown bool) {
	if l.kept[key] != nil {
		surf.Close()
		return
	}
	if l.kept == nil {
		l.kept = map[string]*thumbEntry{}
	}
	l.clock++
	l.kept[key] = &thumbEntry{surf: surf, used: l.clock, made: l.clock, held: shown, fresh: shown}
	l.bytes += surfBytes(surf)
	if shown {
		l.fresh++
	}
	l.trim(l.budget)
}

// store has w written by the writer, or here when thumbWrites wait.
func (l *thumbLoader) store(w *thumbWrite) {
	if len(l.writes) >= thumbWrites {
		l.mu.Unlock()
		w.do()
		l.mu.Lock()
		return
	}
	l.writes = append(l.writes, w)
	if !l.writing {
		l.writing = true
		go l.write()
	}
}

func (l *thumbLoader) write() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for len(l.writes) > 0 {
		w := l.writes[0]
		l.writes = l.writes[1:]
		l.mu.Unlock()
		w.do()
		l.mu.Lock()
	}
	l.writing = false
}

// flush waits up to d for the thumbnails being written; whether they
// were.
func (l *thumbLoader) flush(d time.Duration) bool {
	for end := time.Now().Add(d); ; time.Sleep(2 * time.Millisecond) {
		l.mu.Lock()
		busy := l.writing || l.running
		l.mu.Unlock()
		if !busy {
			return true
		}
		if !time.Now().Before(end) {
			return false
		}
	}
}

// snapSettle bounds a snapshot's wait for the thumbnails its frame asked
// for.
const snapSettle = 10 * time.Second

// settle waits up to d for the thumbnails a frame asked for that are
// queued or being made; whether a frame made now would have more of them
// (a snapshot shows the screen as it settles). A thumbnail made after the
// last frame asked for it but before settle looked counts too: no frame
// has it yet. The ones ahead change no frame and are not waited for.
func (l *thumbLoader) settle(d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		l.mu.Lock()
		busy := l.shown || slices.ContainsFunc(l.queue, func(j thumbJob) bool { return !j.ahead })
		made := l.fresh > 0
		l.mu.Unlock()
		if !busy {
			return made
		}
	}
	return true
}

// thumbShown: tile k of a grid of cols columns whose focus is tile sel
// (-1: none, the grid's top) is near enough to carry pixels.
func thumbShown(k, sel, cols int) bool {
	cols = max(cols, 1)
	row, at := k/cols, max(sel, 0)/cols
	return row >= at-thumbRows && row <= at+thumbRows
}

// thumbSurfaces: the renderer takes thumbnails as surfaces.
func (c *Core) thumbSurfaces() bool {
	return c.renderer != nil && c.renderer.Has("shm") && c.screenDev.Width > 0
}

// cellSide is the side of a cell of a grid of cols columns.
func (c *Core) cellSide(cols int) int {
	return min(thumbSide, max(32, c.screenDev.Width/max(cols, 1)))
}

// thumbStore is the side thumbnails are stored at: a cell of the photo
// grids with the fewest columns, or thumbSide while the screen is not
// known or the picker has more columns (a landscape screen): a cell cut
// from a stored one smaller than 240 px has other pixels.
func (c *Core) thumbStore() int {
	if c.screenDev.Width <= 0 || c.menuColumns() != storeColumns {
		return thumbSide
	}
	return c.cellSide(storeColumns)
}

// thumbJob is the job of a photo's or a video's thumbnail for a grid of
// cols columns.
func (c *Core) thumbJob(it *mediaItem, cols int, ahead bool) thumbJob {
	side := c.cellSide(cols)
	return thumbJob{key: fmt.Sprintf("thumb:%s@%d", it.ID, side), thumb: c.media.thumb(it.ID), photo: c.media.thumbSource(it), fails: &c.media.fails,
		added: &c.media.added, minW: min(side, it.W), side: side, store: max(side, c.thumbStore()), ahead: ahead}
}

// thumbFrame is a photo's thumbnail for a grid of cols columns.
func (c *Core) thumbFrame(it *mediaItem, cols int) *FrameImage {
	c.askVideo(it)
	if !c.thumbSurfaces() {
		f := c.thumbPixels(it, inlineThumb)
		if f == nil {
			c.askStill(it)
		}
		return f
	}
	j := c.thumbJob(it, cols, false)
	c.frameSurfs[j.key] = true
	if c.thumbSurfs[j.key] == nil {
		surf := c.thumbs.get(j.key)
		if surf == nil {
			c.askStill(it)
			c.thumbs.want(j, c.postFrame)
			return nil
		}
		c.thumbSurfs[j.key] = surf
	}
	return &FrameImage{W: j.side, H: j.side, Surface: j.key, Seq: 1}
}

// thumbAhead is the grid whose focus aheadThumbs followed last.
type thumbAhead struct {
	grid     string
	row, dir int
}

// aheadThumbs asks for the thumbnails of the aheadRows rows past those
// shown in a grid (photos by tile, nil where a tile is none), the way its
// focus last moved: down in a grid just come to, and away from its first
// or last row.
func (c *Core) aheadThumbs(grid string, photos []*mediaItem, sel, cols int) {
	if !c.thumbSurfaces() || cols < 1 || c.saverOn() || c.thermalWarm() {
		return
	}
	g, row := &c.thumbGrid, max(sel, 0)/cols
	switch {
	case g.grid != grid || row == 0:
		g.grid, g.dir = grid, 1
	case row >= (len(photos)-1)/cols:
		g.dir = -1
	case row != g.row:
		g.dir = cmp.Compare(row, g.row)
	}
	g.row = row
	for r := range aheadRows {
		at := (row + g.dir*(thumbRows+1+r)) * cols
		for k := max(at, 0); k < min(at+cols, len(photos)); k++ {
			if photos[k] != nil {
				c.thumbs.want(c.thumbJob(photos[k], cols, true), c.postFrame)
			}
		}
	}
}

// dropThumbs lets go of the thumbnail surfaces the frame just made does
// not show; the loader keeps them while they fit.
func (c *Core) dropThumbs() {
	for k := range c.thumbSurfs {
		if !c.frameSurfs[k] {
			delete(c.thumbSurfs, k)
		}
	}
	c.thumbs.frame(c.frameSurfs)
}

func (c *Core) thumbFile(id string) (*os.File, int, int, bool) {
	if s := c.thumbSurfs[id]; s != nil {
		return s.File(), s.W, s.H, true
	}
	return nil, 0, 0, false
}

// rgbaSurface publishes a picture once in a new surface.
func rgbaSurface(img *image.RGBA) (*media.Surface, error) {
	return frameSurface(rgbFrame(img))
}
