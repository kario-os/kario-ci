package sdk

import (
	"encoding/base64"
	"encoding/json"
	"image"
	"io"
	"log"
	"os"
	"slices"

	"github.com/kario-os/kario/media/thumbhash"
	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// An app's own pictures (22-developer-api.md §4.6): the system decodes and
// shows one the app hands it; an image node names it with ImageSrc, and
// shows the node's Thumb until it is there.

// MemFile is data in a sealed memfd: a file to hand the system that
// neither side can change once it is made. It is at its start: the
// receiver shares the file's offset.
func MemFile(name string, data []byte) (*os.File, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	_, err = f.Write(data)
	if err == nil {
		_, err = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_SHRINK|unix.F_SEAL_GROW|unix.F_SEAL_WRITE|unix.F_SEAL_SEAL)
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// PutImage hands the system a picture the app has, JPEG, PNG or WebP
// bytes as they came, under id (in a sealed memfd, image.put); done gets
// its size once the system has decoded it, on the dispatch goroutine as
// with Go, or why it would not. With screen it goes when that page leaves
// the stack; DropImage lets it go sooner. done may be nil. Until it goes,
// a new Shell (MsgResync) gets it again from the same memfd (keptImage);
// done does not run for that.
func (a *App) PutImage(id string, data []byte, screen string, done func(ui.ImageInfo, error)) {
	var info ui.ImageInfo
	answer := func(err error) {
		if done != nil {
			done(info, err)
		}
	}
	f, err := MemFile("kario-image", data)
	if err != nil {
		go a.Post(func() { answer(err) })
		return
	}
	defer f.Close()
	a.GoFiles(ui.CapImagePut, ui.ImagePutArgs{ID: id, Screen: screen}, []*os.File{f}, &info, answer)
}

// DropImage lets the picture put as id go.
func (a *App) DropImage(id string) { a.Go(ui.CapImageDrop, ui.ImageDropArgs{ID: id}, nil, nil) }

// keptImage is a picture put in a sealed file that has not gone, for a
// new Shell, which knows none of the pictures put before (MsgResync): a
// descriptor of that file of the SDK's own (the same memfd, no copy of
// its bytes in the heap), its ID and page. The memfd's pages stay in the
// app's memory while it is kept: an app keeps at most ui.ImagesMax of
// them, the Shell's own limit on an app's pictures, of at most
// ui.ImageBytesMax together, what the Shell keeps of them.
type keptImage struct {
	id, screen string
	f          *os.File
	size       int64
	// shown: screen has been on the stack since the put; the picture goes
	// when it has left it, as the Shell's does.
	shown bool
	// req: the request putting it, until its answer (0 after); again: one
	// the SDK sent a new Shell.
	req   int
	again bool
}

// imageCall notes what request req, image.put or image.drop with args
// raw and files, does to the pictures kept for a new Shell, under mu. A
// put of a picture the SDK cannot give again (in data, or in a file that
// could change) lets go of what was kept for its ID as a drop does.
func (a *App) imageCall(capName string, raw json.RawMessage, req int, files []*os.File) {
	var args struct {
		ID     string `json:"id"`
		Screen string `json:"screen"`
	}
	if json.Unmarshal(raw, &args) != nil {
		return
	}
	a.keepImages(func(k *keptImage) bool { return k.id != args.ID })
	if capName != ui.CapImagePut || len(files) != 1 || !sealed(files[0]) {
		return
	}
	// Larger, the Shell refuses it too (8 MB a picture at most).
	st, err := files[0].Stat()
	if err != nil || st.Size() > ui.ImageBytesMax {
		return
	}
	f, err := dupFile(files[0])
	if err != nil {
		log.Printf("%s %q not kept for a new Shell: %v", ui.CapImagePut, args.ID, err)
		return
	}
	for len(a.images) >= ui.ImagesMax || keptBytes(a.images)+st.Size() > ui.ImageBytesMax {
		old := a.images[0]
		log.Printf("%s: %d pictures of %d KB kept for a new Shell at most; %q is let go", ui.CapImagePut, ui.ImagesMax, ui.ImageBytesMax>>10, old.id)
		a.keepImages(func(k *keptImage) bool { return k != old })
	}
	a.images = append(a.images, &keptImage{id: args.ID, screen: args.Screen, f: f, size: st.Size(), shown: args.Screen != "" && a.holds(args.Screen), req: req})
}

func keptBytes(images []*keptImage) int64 {
	var n int64
	for _, k := range images {
		n += k.size
	}
	return n
}

// imageAnswered takes the Shell's answer m to a request: a picture it
// refused is not kept, and a refusal of one given again is logged; under
// mu.
func (a *App) imageAnswered(m ui.Msg) {
	i := slices.IndexFunc(a.images, func(k *keptImage) bool { return k.req != 0 && k.req == m.Req })
	if i < 0 {
		return
	}
	k := a.images[i]
	k.req = 0
	if !m.OK {
		if k.again {
			log.Printf("%s %q again for a new Shell: %s", ui.CapImagePut, k.id, m.Err)
		}
		a.keepImages(func(o *keptImage) bool { return o != k })
	}
}

// imagesFollow lets go of the pictures put for a page that has left the
// stack since it was on it, as the Shell does; under mu.
func (a *App) imagesFollow() {
	a.keepImages(func(k *keptImage) bool {
		switch {
		case k.screen == "":
		case a.holds(k.screen):
			k.shown = true
		case k.shown:
			return false
		}
		return true
	})
}

// keepImages keeps the pictures kept for a new Shell that keep says and
// closes the rest, under mu.
func (a *App) keepImages(keep func(*keptImage) bool) {
	a.images = slices.DeleteFunc(a.images, func(k *keptImage) bool {
		if keep(k) {
			return false
		}
		k.f.Close()
		return true
	})
}

// putAgain gives a new Shell the picture k, after the page stack: the
// answer goes to w, the waiter of the app's put the Shell before never
// answered, if any. false: k is not sent, having gone meanwhile, or the
// sending failed (logged).
func (a *App) putAgain(k *keptImage, w *waiter) bool {
	raw, _ := json.Marshal(ui.ImagePutArgs{ID: k.id, Screen: k.screen})
	a.mu.Lock()
	if a.gone || !slices.Contains(a.images, k) {
		a.mu.Unlock()
		return false
	}
	// A descriptor of its own: k's may be closed while this one goes (a
	// drop from another goroutine).
	f, err := dupFile(k.f)
	id := 0
	if err == nil {
		a.next++
		id = a.next
		k.req, k.again = id, true
		if w != nil {
			a.pending[id] = *w
		}
	}
	a.mu.Unlock()
	if err == nil {
		err = a.sendFiles(ui.Msg{T: ui.MsgReq, Req: id, Cap: ui.CapImagePut, Args: raw, FDs: 1}, []*os.File{f})
		f.Close()
	}
	if err != nil {
		log.Printf("%s %q again for a new Shell: %v", ui.CapImagePut, k.id, err)
		a.mu.Lock()
		delete(a.pending, id)
		a.keepImages(func(o *keptImage) bool { return o != k })
		a.mu.Unlock()
		return false
	}
	return true
}

// sealed: nothing can change f's bytes, sealed as MemFile seals them.
func sealed(f *os.File) bool {
	want := unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_WRITE
	seals, err := unix.FcntlInt(f.Fd(), unix.F_GET_SEALS, 0)
	return err == nil && seals&want == want
}

// dupFile is another descriptor of f's open file (its offset shared).
func dupFile(f *os.File) (*os.File, error) {
	fd, err := unix.FcntlInt(f.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.Name()), nil
}

// ImageSrc is the src of an image node showing the picture put as id.
func ImageSrc(id string) string { return ui.ImagePrefix + id }

// Thumb is img's inline thumbnail for an image node (ui.Node's Thumb): its
// ThumbHash and its size. It takes a moment for a camera's photo: make it
// once, off the dispatch goroutine, and keep it with the picture.
func Thumb(img image.Image) *ui.Thumb {
	b := img.Bounds()
	return &ui.Thumb{Hash: base64.StdEncoding.EncodeToString(thumbhash.Encode(img)), W: b.Dx(), H: b.Dy()}
}
