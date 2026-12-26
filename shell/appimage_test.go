package shell

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

var (
	pictureTop    = color.RGBA{R: 220, G: 40, B: 40, A: 255}
	pictureBottom = color.RGBA{R: 40, G: 40, B: 220, A: 255}
)

// pictureImage is a w × h picture, red over blue.
func pictureImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := pictureTop
			if y >= h/2 {
				c = pictureBottom
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func picturePNG(w, h int) []byte {
	var b bytes.Buffer
	_ = png.Encode(&b, pictureImage(w, h))
	return b.Bytes()
}

// The same 12 × 8, red over blue, as WebP (Pillow 13).
const (
	pictureWebPLossless = "UklGRi4AAABXRUJQVlA4TCEAAAAvC8ABAA8wKEehPRP3/EcLFLKNAJ3B+dP+EBH9nwDx4QMA"
	pictureWebPLossy    = "UklGRloAAABXRUJQVlA4IE4AAABwAwCdASoMAAgAAMASJagCdLoBJgP4B+AF3/3YB/AAYFN71AAA/vkOb+5Se/9WrTFW//yEhDcb//e6f/vdP/9tIgeOf/1pEDxz85NAAAA="
)

func memPicture(t *testing.T, data []byte) *os.File {
	t.Helper()
	f, err := sdk.MemFile("picture", data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// pictureCore is a Core (no renderer) with com.test.a and com.test.b; a
// is in front on page main.
func pictureCore(t *testing.T) (*Core, *App, *App) {
	t.Helper()
	apps := t.TempDir()
	for _, id := range []string{"a", "b"} {
		_ = os.MkdirAll(filepath.Join(apps, id), 0o755)
		_ = os.WriteFile(filepath.Join(apps, id, "manifest.json"), []byte(`{"id": "com.test.`+id+`", "name": "`+id+`", "exec": "true"}`), 0o644)
	}
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: t.TempDir(), StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	c.booted = time.Now().Add(-bootDuration)
	a, b := c.appByID("com.test.a"), c.appByID("com.test.b")
	for _, x := range []*App{a, b} {
		x.running, x.ready = true, true
		x.stack = []*View{newView(ui.Screen{ID: "main", Title: x.M.Name})}
	}
	c.fg = a
	return c, a, b
}

// putPicture is image.put from a, with file f, run to its answer.
func putPicture(t *testing.T, c *Core, a *App, args ui.ImagePutArgs, f *os.File) *answer {
	t.Helper()
	var r answer
	a.reqFile = f
	c.putImage(a, req(ui.CapImagePut, args), r.reply)
	awaitAnswer(t, c, &r)
	return &r
}

// awaitAnswer runs what is posted to the loop until r is answered.
func awaitAnswer(t *testing.T, c *Core, r *answer) {
	t.Helper()
	end := time.After(30 * time.Second)
	for r.n == 0 {
		select {
		case fn := <-c.ev:
			fn()
		case <-end:
			t.Fatal("no answer")
		}
	}
}

// picturePage puts page main on a with text, the picture id (and thumb)
// in an image node, and in a bubble.
func picturePage(a *App, id string, thumb *ui.Thumb) {
	a.stack[0] = newView(ui.Screen{ID: "main", Title: a.M.Name, Body: []ui.Node{
		{Kind: ui.KindText, Text: "Above"},
		{Kind: ui.KindImage, ID: "pic", Src: ui.ImagePrefix + id, Thumb: thumb},
		{Kind: ui.KindItem, ID: "msg", Style: ui.StyleBubbleIn, Title: "A photo", Src: ui.ImagePrefix + id, Thumb: thumb},
	}})
}

func frameBody(t *testing.T, c *Core) []FrameNode {
	t.Helper()
	d, _ := DeviceByID("bar-t9")
	return c.Frame(d).Body
}

// rgbAt is the pixel at (x, y) of a frame image's pixels (rgb, or blur's).
func rgbAt(t *testing.T, f *FrameImage, x, y int) color.RGBA {
	t.Helper()
	w, raw := f.W, f.RGB
	if f.Blur != nil {
		w, raw = f.Blur.W, f.Blur.RGB
	}
	pix, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(pix) < 3*(y*w+x)+3 {
		t.Fatalf("pixels of %+v: %v", f, err)
	}
	i := 3 * (y*w + x)
	return color.RGBA{R: pix[i], G: pix[i+1], B: pix[i+2], A: 255}
}

func nearRGB(a, b color.RGBA, d int) bool {
	abs := func(v int) int { return max(v, -v) }
	return abs(int(a.R)-int(b.R)) <= d && abs(int(a.G)-int(b.G)) <= d && abs(int(a.B)-int(b.B)) <= d
}

// A picture the app hands over in a memfd shows where its page names it,
// in the frame and on the text screen; until then the node's thumbnail
// stands in, at the picture's ratio, in the frame that carries the
// node's text.
func TestAppPictureFromMemfd(t *testing.T) {
	c, a, _ := pictureCore(t)
	thumb := sdk.Thumb(pictureImage(120, 80))
	picturePage(a, "pic", thumb)
	body := frameBody(t, c)
	img := body[1].Image
	if body[0].Text != "Above" || img == nil || img.Blur == nil || img.RGB != "" || img.W*80 != img.H*120 {
		t.Fatalf("before the picture: %+v", img)
	}
	if top, bottom := rgbAt(t, img, img.Blur.W/2, 1), rgbAt(t, img, img.Blur.W/2, img.Blur.H-2); top.R < top.B || bottom.B < bottom.R {
		t.Fatalf("the thumbnail is not red over blue: %v over %v", top, bottom)
	}
	if b := body[2].Image; b == nil || b.Blur == nil || b.W*80 != b.H*120 {
		t.Fatalf("the bubble before the picture: %+v", b)
	}

	r := putPicture(t, c, a, ui.ImagePutArgs{ID: "pic"}, memPicture(t, picturePNG(120, 80)))
	if info, _ := r.data.(ui.ImageInfo); r.err != nil || info != (ui.ImageInfo{ID: "pic", W: 120, H: 80, Mime: "image/png"}) {
		t.Fatalf("%+v %v", r.data, r.err)
	}
	body = frameBody(t, c)
	img = body[1].Image
	if img == nil || img.Blur != nil || img.W != 120 || img.H != 80 {
		t.Fatalf("the picture: %+v", img)
	}
	if !nearRGB(rgbAt(t, img, 60, 2), pictureTop, 2) || !nearRGB(rgbAt(t, img, 60, 77), pictureBottom, 2) {
		t.Fatalf("not the picture: %v over %v", rgbAt(t, img, 60, 2), rgbAt(t, img, 60, 77))
	}
	if b := body[2].Image; b == nil || b.Blur != nil || b.W*80 != b.H*120 {
		t.Fatalf("the bubble's picture: %+v", b)
	}
	screen := c.Render().ANSI()
	for _, col := range []color.RGBA{pictureTop, pictureBottom} {
		if !strings.Contains(screen, fmt.Sprintf("%d;%d;%dm", col.R, col.G, col.B)) {
			t.Fatalf("the text screen has no %v", col)
		}
	}
}

// What image.put refuses, with a reason: a picture larger than the album
// takes, in bytes or pixels, a damaged one, other kinds of file and of
// picture, a descriptor that is not a regular file, a request with both
// or neither of a file and data, a bad name. JPEG, PNG and WebP (lossless
// and lossy, in a file or inline) are taken.
func TestAppPictureRefused(t *testing.T) {
	c, a, _ := pictureCore(t)
	var gifRaw bytes.Buffer
	_ = gif.Encode(&gifRaw, pictureImage(4, 4), nil)
	whole := picturePNG(40, 30)
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer wr.Close()
	big := strings.Repeat("A", base64.StdEncoding.EncodedLen(maxPhotoBytes)+4)
	for _, tc := range []struct {
		name string
		args ui.ImagePutArgs
		file *os.File
		want string
	}{
		{"bytes", ui.ImagePutArgs{ID: "x"}, memPicture(t, make([]byte, maxPhotoBytes+1)), fmt.Sprintf("picture too large: %d bytes, 8 MB at most", maxPhotoBytes+1)},
		{"inline bytes", ui.ImagePutArgs{ID: "x", Data: big}, nil, "picture too large: "},
		{"pixels", ui.ImagePutArgs{ID: "x"}, memPicture(t, picturePNG(maxPhotoSide+1, 2)), fmt.Sprintf("picture too large: %d×2 pixels, %d at most on a side", maxPhotoSide+1, maxPhotoSide)},
		{"damaged", ui.ImagePutArgs{ID: "x"}, memPicture(t, whole[:len(whole)/2]), "picture damaged: "},
		{"damaged JPEG", ui.ImagePutArgs{ID: "x", Data: base64.StdEncoding.EncodeToString(testJPEG(t, 64, 48)[:300])}, nil, "picture damaged: "},
		{"no picture", ui.ImagePutArgs{ID: "x"}, memPicture(t, []byte("hello, not a picture")), "not a JPEG, PNG or WebP picture"},
		{"GIF", ui.ImagePutArgs{ID: "x"}, memPicture(t, gifRaw.Bytes()), "not a JPEG, PNG or WebP picture"},
		{"pipe", ui.ImagePutArgs{ID: "x"}, rd, "the file is not a regular file"},
		{"both", ui.ImagePutArgs{ID: "x", Data: base64.StdEncoding.EncodeToString(whole)}, memPicture(t, whole), "both a file and data"},
		{"neither", ui.ImagePutArgs{ID: "x"}, nil, "no picture: "},
		{"name", ui.ImagePutArgs{ID: "a/b"}, memPicture(t, whole), `id "a/b"`},
		{"long name", ui.ImagePutArgs{ID: strings.Repeat("n", ui.ImageIDMax+1)}, memPicture(t, whole), "id "},
		{"not base64", ui.ImagePutArgs{ID: "x", Data: "!!"}, nil, "data is not base64"},
	} {
		r := putPicture(t, c, a, tc.args, tc.file)
		if r.err == nil || !strings.HasPrefix(r.err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, r.err, tc.want)
		}
	}
	if len(a.images.byID) != 0 || a.images.bytes != 0 {
		t.Fatalf("kept %d pictures, %d bytes", len(a.images.byID), a.images.bytes)
	}
	for _, tc := range []struct {
		id, mime string
		args     ui.ImagePutArgs
		file     *os.File
		w, h     int
	}{
		{"jpeg", "image/jpeg", ui.ImagePutArgs{ID: "jpeg"}, memPicture(t, testJPEG(t, 640, 480)), 640, 480},
		{"png", "image/png", ui.ImagePutArgs{ID: "png", Data: base64.StdEncoding.EncodeToString(whole)}, nil, 40, 30},
		{"webp", "image/webp", ui.ImagePutArgs{ID: "webp", Data: pictureWebPLossless}, nil, 12, 8},
		{"lossy.webp", "image/webp", ui.ImagePutArgs{ID: "lossy.webp"}, memPicture(t, mustBase64(t, pictureWebPLossy)), 12, 8},
	} {
		r := putPicture(t, c, a, tc.args, tc.file)
		if info, _ := r.data.(ui.ImageInfo); r.err != nil || info != (ui.ImageInfo{ID: tc.id, W: tc.w, H: tc.h, Mime: tc.mime}) {
			t.Errorf("%s: %+v %v", tc.id, r.data, r.err)
		}
	}
	p := a.images.byID["webp"]
	if p == nil || !nearRGB(color.RGBA{R: p.rgb[0], G: p.rgb[1], B: p.rgb[2], A: 255}, pictureTop, 2) {
		t.Fatalf("the WebP's pixels: %+v", p)
	}
	if p := a.images.byID["jpeg"]; p.kw != ui.ImageSide || p.kh != 180 {
		t.Fatalf("a 640×480 picture kept at %d×%d", p.kw, p.kh)
	}
}

func mustBase64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An app keeps at most ui.ImagesMax pictures and ui.ImageBytesMax of
// their pixels: the one past either is refused, saying which; putting a
// name again replaces its picture, and letting one go makes room.
func TestAppPictureLimits(t *testing.T) {
	c, a, _ := pictureCore(t)
	small := picturePNG(2, 2)
	for i := 0; i < ui.ImagesMax; i++ {
		if r := putPicture(t, c, a, ui.ImagePutArgs{ID: fmt.Sprint("p", i)}, memPicture(t, small)); r.err != nil {
			t.Fatalf("picture %d: %v", i, r.err)
		}
	}
	r := putPicture(t, c, a, ui.ImagePutArgs{ID: "one-more"}, memPicture(t, small))
	if want := fmt.Sprintf("too many pictures: %d at most", ui.ImagesMax); r.err == nil || !strings.HasPrefix(r.err.Error(), want) {
		t.Fatalf("picture %d: %v", ui.ImagesMax+1, r.err)
	}
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "p0"}, memPicture(t, picturePNG(4, 4))); r.err != nil || a.images.byID["p0"].kw != 4 {
		t.Fatalf("putting p0 again: %v", r.err)
	}
	var d answer
	c.dropImage(a, req(ui.CapImageDrop, ui.ImageDropArgs{ID: "p1"}), d.reply)
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "one-more"}, memPicture(t, small)); d.err != nil || r.err != nil {
		t.Fatalf("after a drop: %v %v", d.err, r.err)
	}

	c, a, _ = pictureCore(t)
	full := picturePNG(ui.ImageSide, ui.ImageSide)
	fit := ui.ImageBytesMax / (imagePixelBytes * ui.ImageSide * ui.ImageSide)
	for i := 0; i < fit; i++ {
		if r := putPicture(t, c, a, ui.ImagePutArgs{ID: fmt.Sprint("p", i)}, memPicture(t, full)); r.err != nil {
			t.Fatalf("picture %d of %d: %v", i, fit, r.err)
		}
	}
	r = putPicture(t, c, a, ui.ImagePutArgs{ID: "one-more"}, memPicture(t, full))
	if r.err == nil || !strings.HasPrefix(r.err.Error(), "the pictures would take") || a.images.bytes > ui.ImageBytesMax {
		t.Fatalf("past %d KB: %v (%d bytes kept)", ui.ImageBytesMax>>10, r.err, a.images.bytes)
	}
}

// An app's picture shows on its own pages only: another app naming it
// gets its own picture of that name or none (its thumbnail, if it has
// one). One let go, or put for a page that has since left the stack, or
// of an app that ended, shows no more.
func TestAppPictureOwnAndGone(t *testing.T) {
	c, a, b := pictureCore(t)
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "pic"}, memPicture(t, picturePNG(120, 80))); r.err != nil {
		t.Fatal(r.err)
	}
	picturePage(b, "pic", nil)
	c.fg = b
	if img := frameBody(t, c)[1].Image; img != nil {
		t.Fatalf("another app's picture shows: %+v", img)
	}
	if strings.Contains(c.Render().ANSI(), fmt.Sprintf("%d;%d;%dm", pictureTop.R, pictureTop.G, pictureTop.B)) {
		t.Fatal("the text screen shows another app's picture")
	}
	thumb := sdk.Thumb(pictureImage(120, 80))
	picturePage(b, "pic", thumb)
	if img := frameBody(t, c)[1].Image; img == nil || img.Blur == nil {
		t.Fatalf("another app's picture instead of the thumbnail: %+v", img)
	}

	c.fg = a
	picturePage(a, "pic", thumb)
	var d answer
	c.dropImage(a, req(ui.CapImageDrop, ui.ImageDropArgs{ID: "pic"}), d.reply)
	if m, _ := d.data.(map[string]bool); d.err != nil || !m["dropped"] {
		t.Fatalf("drop: %+v %v", d.data, d.err)
	}
	if img := frameBody(t, c)[1].Image; img == nil || img.Blur == nil {
		t.Fatalf("a picture let go still shows: %+v", img)
	}
	c.dropImage(a, req(ui.CapImageDrop, ui.ImageDropArgs{ID: "pic"}), d.reply)
	if m, _ := d.data.(map[string]bool); d.err != nil || m["dropped"] {
		t.Fatalf("dropped twice: %+v %v", d.data, d.err)
	}

	// Put for page detail before it is pushed: kept while it is on the
	// stack, gone once it is popped (by the app, or by Back).
	for _, back := range []bool{false, true} {
		if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "d", Screen: "detail"}, memPicture(t, picturePNG(8, 8))); r.err != nil {
			t.Fatal(r.err)
		}
		c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: "detail"}})
		c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: "more"}})
		c.appMsg(a, ui.Msg{T: ui.MsgPop})
		if a.images.byID["d"] == nil {
			t.Fatal("gone while its page is on the stack")
		}
		if back {
			c.Key(Named(KeyEsc))
		} else {
			c.appMsg(a, ui.Msg{T: ui.MsgPop})
		}
		if a.images.byID["d"] != nil || onStack(a, "detail") {
			t.Fatalf("still there after its page went (back %v)", back)
		}
	}
	// One put for a page on the stack that leaves before it is decoded.
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: "detail"}})
	var late answer
	a.reqFile = memPicture(t, picturePNG(8, 8))
	c.putImage(a, req(ui.CapImagePut, ui.ImagePutArgs{ID: "late", Screen: "detail"}), late.reply)
	c.appMsg(a, ui.Msg{T: ui.MsgPop})
	awaitAnswer(t, c, &late)
	if late.err == nil || !strings.Contains(late.err.Error(), `"detail" has gone`) || a.images.byID["late"] != nil {
		t.Fatalf("put for a page that went: %v", late.err)
	}

	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "pic"}, memPicture(t, picturePNG(120, 80))); r.err != nil {
		t.Fatal(r.err)
	}
	c.appExited(a, nil)
	if len(a.images.byID) != 0 || a.images.bytes != 0 {
		t.Fatalf("an ended app keeps %d pictures", len(a.images.byID))
	}
}

// lonePage is a photo viewer's page view.<id>: its body one image node
// showing the picture put as id.
func lonePage(id string) *ui.Screen {
	return &ui.Screen{ID: "view." + id, Title: "Photo", Body: []ui.Node{{Kind: ui.KindImage, Src: ui.ImagePrefix + id, Rows: 14, Label: "A photo"}}}
}

// onPanel gives c a renderer that takes surfaces, on the panel of device
// id (DeviceByID).
func onPanel(t *testing.T, c *Core, id string) {
	t.Helper()
	d, ok := DeviceByID(id)
	if !ok {
		t.Fatalf("no device %q", id)
	}
	c.renderer, c.screenDev = &RendererInfo{Features: []string{"shm"}}, d
}

// A picture put for a page that shows it alone (its body one image node:
// a photo viewer's) is kept at the panel pixels of its place there, as
// phone-paint lays the page out on each form factor and on the OnePlus
// 6T's panel as its SKU draws it, and the frame names it in shared memory;
// elsewhere (a page with more on it) it is drawn at ui.ImageSide as
// before, the text screen too. Put for a page with more on it, for no
// page, or with a renderer that takes no surfaces, a picture is kept at
// ui.ImageSide in the frame's pixels as before. Before, every picture was.
func TestLonePictureKeepsItsPlace(t *testing.T) {
	pic := picturePNG(1600, 1000)
	for _, tc := range []struct {
		dev  string
		w, h int
	}{
		{"bar-t9", 456, 285},
		{"bar-qwerty", 405, 253},
		{"communicator", 286, 179},
		{"bar-t9:1080x2180@4.5", 1026, 641},
	} {
		c, a, _ := pictureCore(t)
		onPanel(t, c, tc.dev)
		c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: lonePage("big")})
		if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "big", Screen: "view.big"}, memPicture(t, pic)); r.err != nil {
			t.Fatalf("%s: %v", tc.dev, r.err)
		}
		img := frameBody(t, c)[0].Image
		if want := "picture:com.test.a/big"; img == nil || img.Surface != want || img.Seq == 0 || img.RGB != "" || img.W != tc.w || img.H != tc.h {
			t.Fatalf("%s: the picture shown alone is %+v, want %d×%d in surface %s", tc.dev, img, tc.w, tc.h, want)
		}
	}

	c, a, _ := pictureCore(t)
	onPanel(t, c, "bar-t9")
	inline := func(what string, img *FrameImage) {
		t.Helper()
		if img == nil || img.Surface != "" || img.RGB == "" || img.W != ui.ImageSide || img.H != 150 {
			t.Fatalf("%s: %+v, want %d×150 in the frame", what, img, ui.ImageSide)
		}
	}
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: lonePage("big")})
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "big", Screen: "view.big"}, memPicture(t, pic)); r.err != nil {
		t.Fatal(r.err)
	}
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: "list", Body: []ui.Node{
		{Kind: ui.KindText, Text: "Above"}, {Kind: ui.KindImage, Src: ui.ImagePrefix + "big", Rows: 8}, {Kind: ui.KindImage, Src: ui.ImagePrefix + "inlist"}}}})
	inline("the picture kept alone, in a page with more", frameBody(t, c)[1].Image)
	screen := c.Render().ANSI()
	for _, col := range []color.RGBA{pictureTop, pictureBottom} {
		if !strings.Contains(screen, fmt.Sprintf("%d;%d;%dm", col.R, col.G, col.B)) {
			t.Fatalf("the text screen has no %v", col)
		}
	}
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "inlist", Screen: "list"}, memPicture(t, pic)); r.err != nil {
		t.Fatal(r.err)
	}
	inline("a picture put for a page with more", frameBody(t, c)[2].Image)
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "free"}, memPicture(t, pic)); r.err != nil {
		t.Fatal(r.err)
	}
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: lonePage("free")})
	inline("a picture put for no page", frameBody(t, c)[0].Image)
	c.renderer = &RendererInfo{Features: []string{"patch"}}
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: lonePage("plain")})
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "plain", Screen: "view.plain"}, memPicture(t, pic)); r.err != nil {
		t.Fatal(r.err)
	}
	inline("a renderer without surfaces", frameBody(t, c)[0].Image)
}

// sdkLoneApp (test.sdklone) shows a photo viewer's page and puts its
// picture for it through the Go SDK, saying in its title how that went.
func sdkLoneApp() int {
	app, err := sdk.New()
	if err != nil {
		return 2
	}
	page := func(title string) ui.Screen {
		return ui.Screen{ID: "photo", Title: title, Body: []ui.Node{{Kind: ui.KindImage, ID: "pic", Src: sdk.ImageSrc("pic")}}}
	}
	app.OnStart = func(string) {
		app.Reset(page("putting"))
		app.PutImage("pic", picturePNG(600, 375), "photo", func(info ui.ImageInfo, err error) {
			if err != nil {
				app.Update(page("put: " + sdk.Reason(err)))
				return
			}
			app.Update(page(fmt.Sprintf("put %dx%d", info.W, info.H)))
		})
	}
	_ = app.Run()
	return 0
}

// A Go app that changes nothing gets its photo viewer's picture kept at
// its place's pixels on bar-t9 (456 of the body's width), over its real
// socket; its end lets go of the shared memory.
func TestLonePictureOverTheSocket(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{"test.sdklone": ""})
	onPanel(t, r.c, "bar-t9")
	a := r.launch("test.sdklone")
	if !r.until(30*time.Second, func() bool { return title(a) == "put 600x375" }) {
		t.Fatalf("title %q", title(a))
	}
	r.c.fg = a
	img := frameBody(t, r.c)[0].Image
	if img == nil || img.Surface != "picture:test.sdklone/pic" || img.W != 456 || img.H != 285 {
		t.Fatalf("the picture shown alone: %+v", img)
	}
	held := namedMemfds(t, "phone-surface")
	r.c.kill(a)
	if !r.ended(a, 10*time.Second) {
		t.Fatal("the app did not end")
	}
	if n := namedMemfds(t, "phone-surface"); held == 0 || n != held-1 {
		t.Fatalf("the Shell held %d surfaces with the app, %d after its end", held, n)
	}
}

// A new Shell (a restart: it has the app's connection and none of its
// pages or pictures) gets the Go app's picture again from the SDK, the app
// doing nothing, after the photo viewer's page: kept at its place's
// pixels again. Before, it stayed a thumbnail until the app put it again.
func TestAppPictureAfterARestart(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{"test.sdklone": ""})
	onPanel(t, r.c, "bar-t9")
	a := r.launch("test.sdklone")
	if !r.until(30*time.Second, func() bool { return title(a) == "put 600x375" }) {
		t.Fatalf("title %q", title(a))
	}
	a.images.clear()
	a.stack = nil
	a.send(ui.Msg{T: ui.MsgResync})
	if !r.until(30*time.Second, func() bool { p := a.images.byID["pic"]; return p != nil && p.lone != nil }) {
		t.Fatalf("after the restart: page %q, %d pictures, none shown alone", title(a), len(a.images.byID))
	}
	r.c.fg = a
	img := frameBody(t, r.c)[0].Image
	if title(a) != "put 600x375" || img == nil || img.Surface != "picture:test.sdklone/pic" || img.W != 456 || img.H != 285 {
		t.Fatalf("after the restart: page %q, the picture %+v", title(a), img)
	}
	held := namedMemfds(t, "phone-surface")
	r.c.kill(a)
	if !r.ended(a, 10*time.Second) {
		t.Fatal("the app did not end")
	}
	if n := namedMemfds(t, "phone-surface"); held == 0 || n != held-1 {
		t.Fatalf("the Shell held %d surfaces with the app, %d after its end", held, n)
	}
}

// tsLonePictureApp shows a photo viewer's page and puts the picture its
// deep link holds (hex) for it, saying in its title how that went.
const tsLonePictureApp = `import { cache, call, on, reset, update } from "kario";
const hex = (s) => Uint8Array.from(s.match(/../g) ?? [], (h) => parseInt(h, 16));
const page = (title) => ({ id: "photo", title, body: [{ kind: "image", id: "pic", src: "image:pic" }] });
on("start", async (arg) => {
  reset(page("putting"));
  await cache.put("pic", hex(arg));
  const pic = await cache.get("pic");
  let title;
  try {
    const r = await call("image.put", { id: "pic", screen: "photo" }, { files: [pic] });
    title = "put " + r.w + "x" + r.h;
  } catch (e) {
    title = "put: " + e.message;
  }
  pic.close();
  update(page(title));
});
`

// A TypeScript app's photo viewer (on kario-jsrt) gets its picture kept
// at its place's pixels on bar-t9 as a Go app's.
func TestTSLonePicture(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, d := launchTSLone(t)
	var img *FrameImage
	_ = c.onLoop(func() error {
		c.fg = a
		if body := c.Frame(d).Body; len(body) > 0 {
			img = body[0].Image
		}
		return nil
	})
	if img == nil || img.Surface != "picture:test.tslone/pic" || img.W != 456 || img.H != 285 {
		t.Fatalf("the picture shown alone: %+v", img)
	}
}

// A new Shell (a restart, as in TestAppPictureAfterARestart) gets a
// TypeScript app's picture again from kario-jsrt, the app doing nothing,
// after its photo viewer's page: kept at its place's pixels again. Before,
// it stayed a thumbnail until the app put it again.
func TestTSAppPictureAfterARestart(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, d := launchTSLone(t)
	_ = c.onLoop(func() error {
		a.images.clear()
		a.stack = nil
		a.send(ui.Msg{T: ui.MsgResync})
		return nil
	})
	var got string
	var img *FrameImage
	for end := time.Now().Add(raceScale * 30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		back := false
		_ = c.onLoop(func() error {
			p := a.images.byID["pic"]
			got, back = title(a), p != nil && p.lone != nil
			if back {
				c.fg = a
				if body := c.Frame(d).Body; len(body) > 0 {
					img = body[0].Image
				}
			}
			return nil
		})
		if back {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("after the restart: page %q, no picture shown alone", got)
		}
	}
	if got != "put 600x375" || img == nil || img.Surface != "picture:test.tslone/pic" || img.W != 456 || img.H != 285 {
		t.Fatalf("after the restart: page %q, the picture %+v", got, img)
	}
}

// launchTSLone starts tsLonePictureApp on kario-jsrt, its screen bar-t9's
// with a renderer that takes shared memory, and waits for its picture.
func launchTSLone(t *testing.T) (*Core, *App, Device) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the app runs without phone-sandbox, which root refuses")
	}
	root := t.TempDir()
	apps, bin := filepath.Join(root, "apps"), filepath.Join(root, "bin")
	for _, d := range []string{filepath.Join(apps, "tslone"), bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(jsrtBin(t), filepath.Join(bin, jsrt.Program)); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"manifest.json": `{"id":"test.tslone","name":"tslone","runtime":"js"}`, jsrt.DefaultMain: tsLonePictureApp} {
		if err := os.WriteFile(filepath.Join(apps, "tslone", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run, err := os.MkdirTemp("", "tslone-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: bin, RunDir: run, StateDir: filepath.Join(root, "state"), Log: testLog(t), FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, c)
	var a *App
	d, _ := DeviceByID("bar-t9")
	_ = c.onLoop(func() error {
		c.renderer, c.screenDev = &RendererInfo{Features: []string{"shm"}}, d
		a = c.appByID("test.tslone")
		c.Launch(a, hex.EncodeToString(picturePNG(600, 375)))
		return nil
	})
	for end := time.Now().Add(raceScale * 30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got := ""
		_ = c.onLoop(func() error { got = title(a); return nil })
		if got == "put 600x375" {
			break
		}
		if time.Now().After(end) {
			log, _ := os.ReadFile(filepath.Join(run, "test.tslone.log"))
			t.Fatalf("title %q; the app's log:\n%s", got, log)
		}
	}
	return c, a, d
}

// Decoding the largest picture image.put takes (a camera's 4096 × 3072
// JPEG) and shrinking it to what is kept: the time and memory one costs
// off the loop (45-6t-checklist.md §14.66 runs it on the phone).
func BenchmarkDecodePicture(b *testing.B) {
	img := image.NewYCbCr(image.Rect(0, 0, maxPhotoSide, 3072), image.YCbCrSubsampleRatio420)
	for i := range img.Y {
		img.Y[i] = uint8(i*7 + i/maxPhotoSide)
	}
	for i := range img.Cb {
		img.Cb[i], img.Cr[i] = uint8(i), uint8(i/3)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(buf.Len()))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := decodePicture(buf.Bytes(), 0, 0, false); err != nil {
			b.Fatal(err)
		}
	}
}

// sdkImagesApp (test.sdkimages) puts a picture through the Go SDK (a
// sealed memfd), then sends one image.put with two files, and says how
// both went in its title.
func sdkImagesApp() int {
	// The process the Shell started (TestFakeApp): its connection, not sdktest's.
	app, err := sdk.New()
	if err != nil {
		return 2
	}
	pic := picturePNG(120, 80)
	page := func(title string) ui.Screen {
		return ui.Screen{ID: "main", Title: title, Body: []ui.Node{
			{Kind: ui.KindText, Text: "Above"},
			{Kind: ui.KindImage, ID: "pic", Src: sdk.ImageSrc("pic"), Thumb: sdk.Thumb(pictureImage(120, 80))}}}
	}
	app.OnStart = func(string) {
		app.Reset(page("putting"))
		app.PutImage("pic", pic, "", func(info ui.ImageInfo, err error) {
			if err != nil {
				app.Update(page("put: " + sdk.Reason(err)))
				return
			}
			f1, _ := sdk.MemFile("one", pic)
			f2, _ := sdk.MemFile("two", pic)
			app.GoFiles(ui.CapImagePut, ui.ImagePutArgs{ID: "two"}, []*os.File{f1, f2}, nil, func(err error) {
				f1.Close()
				f2.Close()
				app.Update(page(fmt.Sprintf("put %dx%d; two files: %s", info.W, info.H, sdk.Reason(err))))
			})
		})
	}
	_ = app.Run()
	return 0
}

// Over the app's real socket: the Go SDK's memfd goes with its image.put
// and the picture shows; a request with two files gets neither, and the
// Shell keeps none of them; the app's end takes its pictures.
func TestAppPictureOverTheSocket(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{"test.sdkimages": ""})
	a := r.launch("test.sdkimages")
	want := "put 120x80; two files: no picture: send a file with the request (fds 1) or data"
	if !r.until(30*time.Second, func() bool { v := a.top(); return v != nil && v.S.Title == want }) {
		title := ""
		if v := a.top(); v != nil {
			title = v.S.Title
		}
		t.Fatalf("title %q, want %q", title, want)
	}
	r.c.fg = a
	img := frameBody(t, r.c)[1].Image
	if img == nil || img.Blur != nil || !nearRGB(rgbAt(t, img, 60, 2), pictureTop, 2) || !nearRGB(rgbAt(t, img, 60, 77), pictureBottom, 2) {
		t.Fatalf("the picture: %+v", img)
	}
	if len(a.images.byID) != 1 {
		t.Fatalf("%d pictures kept", len(a.images.byID))
	}
	// The app's own process holds its memfds (kario-image is PutImage's);
	// the Shell, none of them.
	if n := namedMemfds(t, "kario-image") + namedMemfds(t, "one") + namedMemfds(t, "two"); n > 0 {
		t.Errorf("the Shell holds %d descriptors of the app's files", n)
	}
	r.c.kill(a)
	if !r.ended(a, 10*time.Second) {
		t.Fatal("the app did not end")
	}
	if len(a.images.byID) != 0 {
		t.Fatalf("an ended app keeps %d pictures", len(a.images.byID))
	}
}

// tsPictureApp caches the picture its deep link holds (hex) and hands the
// system its own files with calls; its page's title says how each went.
const tsPictureApp = `import { cache, call, on, reset, update } from "kario";
const hex = (s) => Uint8Array.from(s.match(/../g) ?? [], (h) => parseInt(h, 16));
const page = (title) => ({ id: "main", title, body: [{ kind: "image", id: "pic", src: "image:pic" }] });
const attempt = async (name, cap, args, files) => {
  try {
    const r = await call(cap, args, { files });
    return name + " " + r.w + "x" + r.h;
  } catch (e) {
    return name + ": " + e.message;
  }
};
on("start", async (arg) => {
  reset(page("putting"));
  await cache.put("pic", hex(arg));
  await cache.put("text", Uint8Array.from("not a picture", (ch) => ch.charCodeAt(0)));
  const pic = await cache.get("pic");
  const text = await cache.get("text");
  const out = [
    await attempt("put", "image.put", { id: "pic" }, [pic]),
    await attempt("text", "image.put", { id: "text" }, [text]),
    await attempt("two", "image.put", { id: "two" }, [pic, text]),
    await attempt("video", "video.open", { size: 0 }, [text]),
  ];
  pic.close();
  text.close();
  update(page(out.join("; ")));
});
`

// A TypeScript app's own file (here a cached picture, on kario-jsrt) goes
// with image.put and video.open as a native app's does, under the same
// checks: the picture shows where its page names it, bytes that are not a
// picture and two files at once are refused as from any app, the video's
// file reaches the checks past "no file", and the Shell keeps no
// descriptor of them.
func TestTSAppPictureFromCache(t *testing.T) {
	if !alone(t) {
		return
	}
	if os.Geteuid() == 0 {
		t.Skip("the app runs without phone-sandbox, which root refuses")
	}
	root := t.TempDir()
	apps, bin := filepath.Join(root, "apps"), filepath.Join(root, "bin")
	for _, d := range []string{filepath.Join(apps, "tspic"), bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(jsrtBin(t), filepath.Join(bin, jsrt.Program)); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"manifest.json": `{"id":"test.tspic","name":"tspic","runtime":"js"}`, jsrt.DefaultMain: tsPictureApp} {
		if err := os.WriteFile(filepath.Join(apps, "tspic", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run, err := os.MkdirTemp("", "tspic-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, AppBinDir: bin, RunDir: run, StateDir: filepath.Join(root, "state"), Log: testLog(t), FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	runLoop(t, c)
	var a *App
	_ = c.onLoop(func() error {
		a = c.appByID("test.tspic")
		c.Launch(a, hex.EncodeToString(picturePNG(120, 80)))
		return nil
	})
	want := fmt.Sprintf("put 120x80; text: not a JPEG, PNG or WebP picture; two: no picture: send a file with the request (fds 1) or data; "+
		"video: size is the video's length in bytes, at most %d", int64(ui.VideoMaxSize))
	for end := time.Now().Add(raceScale * 30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got := ""
		_ = c.onLoop(func() error { got = title(a); return nil })
		if got == want {
			break
		}
		if time.Now().After(end) {
			log, _ := os.ReadFile(filepath.Join(run, "test.tspic.log"))
			t.Fatalf("title %q, want %q; the app's log:\n%s", got, want, log)
		}
	}
	var img *FrameImage
	var kept int
	_ = c.onLoop(func() error {
		c.fg = a
		d, _ := DeviceByID("bar-t9")
		if body := c.Frame(d).Body; len(body) > 0 {
			img = body[0].Image
		}
		kept = len(a.images.byID)
		return nil
	})
	if img == nil || img.Blur != nil || !nearRGB(rgbAt(t, img, 60, 2), pictureTop, 2) || !nearRGB(rgbAt(t, img, 60, 77), pictureBottom, 2) {
		t.Fatalf("the picture: %+v", img)
	}
	if kept != 1 {
		t.Fatalf("%d pictures kept", kept)
	}
	cache, err := filepath.EvalSymlinks(filepath.Join(root, "state", "apps", "test.tspic", jsrt.CacheDir))
	if err != nil {
		t.Fatal(err)
	}
	if n := fdsUnder(cache); n > 0 {
		t.Errorf("the Shell holds %d descriptors of the app's cached files", n)
	}
}

// fdsUnder counts this process's descriptors open on files in dir.
func fdsUnder(dir string) int {
	ents, _ := os.ReadDir("/proc/self/fd")
	n := 0
	for _, e := range ents {
		if p, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); err == nil && strings.HasPrefix(p, dir+"/") {
			n++
		}
	}
	return n
}

// phone-paint draws the thumbnail in the picture's place, blurred, in the
// snapshot that shows the text, and the picture there once it is put.
func TestAppPicturePainted(t *testing.T) {
	paint := prebuilt.Paint(t)
	dev, _ := DeviceByID("bar-t9")
	c, g, snaps := paintCore(t, paint, dev)
	a := c.appByID("com.test.a")
	a.running, a.ready = true, true
	a.stack = []*View{newView(ui.Screen{ID: "main"})}
	c.fg = a
	shot := func(name string) image.Image {
		t.Helper()
		c.Render()
		if err := g.Snap(name); err != nil {
			t.Fatal(err)
		}
		img, err := readPNG(filepath.Join(snaps, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	// The snapshot's pixels that are red, blue, and between them (a
	// blur's purple), not counting the greys of the text and the theme.
	count := func(img image.Image) (red, blue, mixed int) {
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := img.At(x, y).RGBA()
				r, g, bl = r>>8, g>>8, bl>>8
				switch {
				case g > 90:
				case r > 120 && r > bl+60:
					red++
				case bl > 120 && bl > r+60:
					blue++
				case r > 80 && bl > 80:
					mixed++
				}
			}
		}
		return
	}
	thumb := sdk.Thumb(pictureImage(120, 80))
	a.stack[0] = newView(ui.Screen{ID: "main", Title: "Pictures", Body: []ui.Node{
		{Kind: ui.KindText, Text: "Above the picture"},
		{Kind: ui.KindImage, Src: ui.ImagePrefix + "pic", Thumb: thumb},
	}})
	red, blue, mixed := count(shot("thumb"))
	if red < 500 || blue < 500 || mixed < 200 {
		t.Fatalf("the thumbnail: %d red, %d blue, %d between", red, blue, mixed)
	}
	if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "pic"}, memPicture(t, picturePNG(120, 80))); r.err != nil {
		t.Fatal(r.err)
	}
	red2, blue2, mixed2 := count(shot("picture"))
	if red2 < 500 || blue2 < 500 || mixed2 > mixed/4 {
		t.Fatalf("the picture: %d red, %d blue, %d between (the thumbnail had %d)", red2, blue2, mixed2, mixed)
	}
}

// stripesPNG is a w × h picture of upright stripes n pixels wide, red and
// blue by turns.
func stripesPNG(w, h, n int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := pictureTop
			if x/n%2 == 1 {
				c = pictureBottom
			}
			img.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// On phone-paint (built here: make paint; skipped without it), a picture
// its page shows alone keeps its own pixels on each form factor: stripes
// as wide as the page's body is on the panel, a pixel each (three on
// communicator, whose body starts between two panel pixels), are on the
// screen as stripes, not the purple of their average. Before, the picture
// came at ui.ImageSide and was scaled up into its place, the stripes gone.
func TestLonePicturePainted(t *testing.T) {
	paint := prebuilt.Paint(t)
	const h = 120
	for _, tc := range []struct {
		dev     string
		w, wide int
	}{{"bar-t9", 456, 1}, {"bar-qwerty", 616, 1}, {"communicator", 780, 3}} {
		dev, _ := DeviceByID(tc.dev)
		c, g, snaps := paintCore(t, paint, dev)
		a := c.appByID("com.test.a")
		a.running, a.ready = true, true
		a.stack = []*View{newView(*lonePage("pic"))}
		c.fg = a
		if r := putPicture(t, c, a, ui.ImagePutArgs{ID: "pic", Screen: "view.pic"}, memPicture(t, stripesPNG(tc.w, h, tc.wide))); r.err != nil {
			t.Fatalf("%s: %v", tc.dev, r.err)
		}
		c.Render()
		if err := g.Snap("lone"); err != nil {
			t.Fatal(err)
		}
		img, err := readPNG(filepath.Join(snaps, "lone.png"))
		if err != nil {
			t.Fatal(err)
		}
		pure, mixed := 0, 0
		b := img.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := img.At(x, y).RGBA()
				px := color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(bl >> 8), A: 255}
				switch {
				case nearRGB(px, pictureTop, 12) || nearRGB(px, pictureBottom, 12):
					pure++
				case px.G < 70 && px.R > 60 && px.B > 60:
					mixed++
				}
			}
		}
		if pure+mixed < tc.w*h*9/10 || pure < tc.w*h/2 {
			t.Fatalf("%s: of the %d×%d stripes %d pixels are red or blue on the screen, %d between", tc.dev, tc.w, h, pure, mixed)
		}
		t.Logf("%s: of the %d×%d stripes %d pixels are red or blue on the screen, %d between", tc.dev, tc.w, h, pure, mixed)
	}
}
