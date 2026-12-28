package shell

import (
	"errors"
	"image"
	"io"
	"os"
	"time"

	"github.com/kario-os/kario/svc"
)

// HEIC and AVIF photos (an iPhone's, a new Android phone's, a web page's)
// are decoded by phone-mediad in the decoders' sandbox (picture.decode,
// media/decoder's PictureArgs), never in the Shell: the album reads their
// container for the sides and turn (media/imgfmt) and gets the picture
// back upright, reduced to what is drawn of it, as a PNG.

// mediadPicture is the library's HEIC or AVIF photo f decoded by
// phone-mediad, no smaller than w × h (photoFails.remote).
func (c *Core) mediadPicture(f *os.File, w, h int) (image.Image, error) {
	var info svc.PictureInfo
	files, err := c.broker.callService(svc.Mediad, svc.MediaPictureDecode, svc.PictureArgs{W: w, H: h}, []*os.File{f}, &info)
	defer closeFiles(files)
	if err != nil {
		return nil, err
	}
	if len(files) != 1 {
		return nil, errors.New("phone-mediad sent no picture")
	}
	return readDecoded(files[0])
}

// maxShareJPEG bounds the JPEG copy of a photo shared (up to
// decoder.MaxPictureSide a side, a camera's at its best quality).
const maxShareJPEG = maxAlbumBytes

// pictureJPEG is the HEIC or AVIF photo at path as a JPEG, whole.
func (c *Core) pictureJPEG(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	files, err := c.broker.callService(svc.Mediad, svc.MediaPictureDecode, svc.PictureArgs{JPEG: true}, []*os.File{f}, nil)
	defer closeFiles(files)
	if err != nil {
		return nil, err
	}
	if len(files) != 1 {
		return nil, errors.New("phone-mediad sent no picture")
	}
	raw, err := io.ReadAll(io.LimitReader(files[0], maxShareJPEG+1))
	if err == nil && len(raw) > maxShareJPEG {
		err = errors.New("the JPEG copy is too large")
	}
	return raw, err
}

// sharedAsJPEG: a photo other phones may not open (HEIC, AVIF), which the
// share sheet hands over as a JPEG copy.
func sharedAsJPEG(it *mediaItem) bool { return it.Ext == "heic" || it.Ext == "avif" }

// jpegCopy is the JPEG copy of the photo id the share sheet made before.
func (m *mediaStore) jpegCopy(id string) *mediaItem {
	for _, it := range m.items {
		if it.From == id && it.Ext == "jpg" {
			return it
		}
	}
	return nil
}

// shareJPEG hands done the JPEG copy of the HEIC or AVIF photo it: the one
// made before, or one phone-mediad makes now off the loop and the library
// keeps beside the photo (From). Where it cannot be made, done gets the
// photo itself, as before HEIC and AVIF had copies.
func (c *Core) shareJPEG(it *mediaItem, done func(*mediaItem)) {
	if cp := c.media.jpegCopy(it.ID); cp != nil {
		done(cp)
		return
	}
	path := c.media.path(it)
	go func() {
		raw, err := c.pictureJPEG(path)
		c.Post(func() {
			var cp *mediaItem
			if err == nil {
				cp, err = c.media.add(raw, it.Name, time.Unix(it.At, 0))
			}
			if err != nil {
				c.log.Printf("share: no JPEG copy of %s, sharing it as it is: %v", it.ID, err)
				done(it)
				return
			}
			cp.From = it.ID
			c.media.save()
			c.log.Printf("share: %s as its JPEG copy %s", it.ID, cp.ID)
			done(cp)
		})
	}()
}
