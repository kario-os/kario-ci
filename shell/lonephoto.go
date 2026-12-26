package shell

import (
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/kario-os/kario/ui"
)

// Album photos a page shows alone (its body one image node naming a
// "media:" photo: Gallery's viewer, the most common picture shown on the
// phone) are drawn, like an app's picture shown alone (appimage.go), from
// a copy fitted into the panel pixels of their place (lonePlace, never
// enlarged), which the photo decoder makes off the loop from the one
// decode it makes of the photo and keeps in shared memory the renderer
// maps, 3 bytes a pixel and nothing in the frames. The photos beside it
// (a drag's, FrameSide) get such copies too while the three fit what an
// app's pictures may take (ui.ImageBytesMax); elsewhere they are drawn at
// photoSide while they move, and the one a drag brings in gets its copy
// once it is the one shown. A copy goes with the first frame that does
// not show it (the viewer left, the photo flipped past and not beside);
// those beside go when memory is short. The text screen and renderers
// without surfaces draw photos at photoSide as before.

// photoSurface prefixes the surface of a photo's lone copy:
// "photo:<photo>@<w>x<h>", then "/<turn>" for one turned.
const photoSurface = "photo:"

// lonePhotoJob is the job of the lone copy of photo it turned by turn on
// a page showing it alone, with rows the node's (ahead: beside the one
// shown); not ok where the copy would have no more pixels than its
// picture at photoSide.
func (c *Core) lonePhotoJob(it *mediaItem, rows, turn int, ahead bool) (photoJob, bool) {
	iw, ih := it.W, it.H
	if turn%2 == 1 {
		iw, ih = ih, iw
	}
	if iw <= 0 || ih <= 0 {
		return photoJob{}, false
	}
	lw, lh := c.lonePlace()
	s := min(1, float64(lw)/float64(iw), float64(lh)/float64(ih))
	w, h := max(1, int(math.Round(float64(iw)*s))), max(1, int(math.Round(float64(ih)*s)))
	bw, bh := photoBox(rows)
	k := min(float64(bw)/float64(iw), float64(bh)/float64(ih))
	if w*h <= max(1, int(float64(iw)*k))*max(1, int(float64(ih)*k)) {
		return photoJob{}, false
	}
	key := fmt.Sprintf("%s%s@%dx%d", photoSurface, it.ID, w, h)
	if turn != 0 {
		key += fmt.Sprintf("/%d", turn)
	}
	fw, fh := w, h
	if turn%2 == 1 {
		fw, fh = h, w
	}
	return photoJob{key: key, path: c.media.path(it), fails: &c.media.fails, pw: it.W, ph: it.H, w: w, h: h, turn: turn, ahead: ahead,
		lone: true, fw: fw, fh: fh}, true
}

// lonePhoto is album photo src, turned by turn, drawn from its lone copy
// where a page shows it alone (rows: the node's; ahead: beside the one
// shown). Until the copy is made: its picture at photoSide where one was
// made, else its stored thumbnail blurred, else thumb, else (beside) its
// size alone. Not ok where it gets no copy (lonePhotoJob, or the copy
// could not be made): it is then drawn as any picture.
func (c *Core) lonePhoto(src string, thumb *ui.Thumb, rows, turn int, secure, ahead bool) (*FrameImage, bool) {
	it := c.media.get(src)
	if it == nil || it.video() || !c.mediaAllowed(c.current(), it) {
		return nil, false
	}
	turn = (turn%4 + 4) % 4
	j, ok := c.lonePhotoJob(it, rows, turn, ahead)
	if !ok {
		return nil, false
	}
	s, ok := c.photos.lone(j, c.postFrame)
	switch {
	case !ok:
		return nil, false
	case s != nil:
		c.frameSurfs[j.key] = true
		return &FrameImage{W: s.W, H: s.H, Surface: j.key, Seq: s.Seq(), Secure: secure}, true
	}
	bw, bh := photoBox(rows)
	key := fmt.Sprintf("%s@%dx%d", it.ID, bw, bh)
	if turn != 0 {
		key += fmt.Sprintf("/%d", turn)
	}
	if f := c.media.cache[key]; f != nil {
		return &FrameImage{W: f.W, H: f.H, RGB: f.RGB, Secure: secure}, true
	}
	if f := c.photoStandIn(it, j.w, j.h, turn, secure); f != nil {
		return f, true
	}
	if thumb != nil {
		if f := frameThumb(thumb, j.w, j.h, secure); f != nil {
			return f, true
		}
	}
	if ahead {
		return &FrameImage{W: j.w, H: j.h, Secure: secure}, true
	}
	return nil, true
}

// lonePhotoDecode is the size, not turned, photo it is decoded at for its
// other pictures (the text screen's) while the page on top shows it alone,
// turned by turn, and its lone copy is not made: the copy's, so that one
// decode makes both whichever is made first. 0, 0 elsewhere.
func (c *Core) lonePhotoDecode(it *mediaItem, src string, turn int) (int, int) {
	v := c.current().top()
	if v == nil || !showsAlone(&v.S) || v.S.Body[0].Src != src || (v.S.Body[0].Turn%4+4)%4 != turn || !c.pictureSurfaces() {
		return 0, 0
	}
	j, ok := c.lonePhotoJob(it, v.S.Body[0].Rows, turn, false)
	if !ok || c.photos.kept(j.key) {
		return 0, 0
	}
	return j.fw, j.fh
}

// lonesBeside: the pictures beside node n of page v are drawn from lone
// copies: v shows n alone, and the copies of the photo shown and of the
// two beside it, each as large as the place, fit what an app's pictures
// may take.
func (c *Core) lonesBeside(v *View, n *ui.Node) bool {
	if !showsAlone(&v.S) || n != &v.S.Body[0] || !c.pictureSurfaces() {
		return false
	}
	lw, lh := c.lonePlace()
	return 3*lonePixelBytes*lw*lh <= ui.ImageBytesMax
}

// photoFile hands the renderer a photo's lone copy.
func (c *Core) photoFile(id string) (*os.File, int, int, bool) {
	if !strings.HasPrefix(id, photoSurface) {
		return nil, 0, 0, false
	}
	return c.photos.file(id)
}
