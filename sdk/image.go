package sdk

import (
	"encoding/base64"
	"image"
	"io"
	"os"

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
// the stack; DropImage lets it go sooner. done may be nil.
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

// ImageSrc is the src of an image node showing the picture put as id.
func ImageSrc(id string) string { return ui.ImagePrefix + id }

// Thumb is img's inline thumbnail for an image node (ui.Node's Thumb): its
// ThumbHash and its size. It takes a moment for a camera's photo: make it
// once, off the dispatch goroutine, and keep it with the picture.
func Thumb(img image.Image) *ui.Thumb {
	b := img.Bounds()
	return &ui.Thumb{Hash: base64.StdEncoding.EncodeToString(thumbhash.Encode(img)), W: b.Dx(), H: b.Dy()}
}
