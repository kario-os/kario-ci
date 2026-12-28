package decoder

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/media/imgfmt"
)

// Pictures that no Go decoder reads, HEIC (HEVC) and AVIF (AV1), whoever
// asks (phone-mediad's picture.decode for the Shell's album): the file's
// container is read in Go (media/imgfmt) and only its coded tiles reach
// ffmpeg, as one plain HEVC or AV1 stream (its hevc and obu demuxers, not
// the MP4 one), which lays a grid's tiles out (the tile filter), crops it
// to the picture, turns it upright (irot, imir) and scales it.

// MaxPictureSide bounds a whole picture decoded (the share sheet's JPEG):
// a larger one is scaled to it.
const MaxPictureSide = 8192

// MaxPictureBytes bounds the HEIF file read: the album's own photos' bound.
const MaxPictureBytes = 32 << 20

// pictureThreads: a 12-megapixel HEIC is 48 tiles each coded alone, which
// FFmpeg's frame threads decode side by side.
const pictureThreads = 4

// PictureInput is the primary image of the HEIF or AVIF file f, and its
// coded stream in a memfd, read from its start, for the decoder's fd 3.
func PictureInput(f *os.File) (*imgfmt.Image, *os.File, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if st.Size() > MaxPictureBytes {
		return nil, nil, fmt.Errorf("picture too large: %d bytes", st.Size())
	}
	im, err := imgfmt.ParseHEIF(f, st.Size())
	if err != nil {
		return nil, nil, err
	}
	fd, err := unix.MemfdCreate("picture", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, nil, err
	}
	out := os.NewFile(uintptr(fd), "picture")
	w := bufio.NewWriterSize(out, 1<<20)
	if err = im.WriteStream(w, f, st.Size()); err == nil {
		err = w.Flush()
	}
	if err == nil {
		_, err = out.Seek(0, 0)
	}
	if err != nil {
		out.Close()
		return nil, nil, err
	}
	return im, out, nil
}

// PictureSize is the size im is decoded to: upright, no smaller than
// w × h where it is larger (0 × 0: whole), at most MaxPictureSide a side.
func PictureSize(im *imgfmt.Image, w, h int) (int, int) {
	ow, oh := im.Orient.Size(im.W, im.H)
	s := 1.0
	if w > 0 && h > 0 {
		s = min(1, max(float64(w)/float64(ow), float64(h)/float64(oh)))
	}
	s = min(s, float64(MaxPictureSide)/float64(max(ow, oh)))
	return max(1, int(math.Ceil(float64(ow)*s-1e-9))), max(1, int(math.Ceil(float64(oh)*s-1e-9)))
}

// PictureArgs are ffmpeg's arguments decoding im's stream, fd 3
// (PictureInput), to one picture of PictureSize on its standard output:
// PNG of 8-bit RGB, or a JPEG when jpeg.
func PictureArgs(im *imgfmt.Image, w, h int, jpeg bool) []string {
	var vf []string
	if im.Cols*im.Rows > 1 {
		vf = append(vf, fmt.Sprintf("tile=%dx%d", im.Cols, im.Rows), fmt.Sprintf("crop=%d:%d:0:0", im.W, im.H))
	}
	if im.Orient.Flip {
		vf = append(vf, "hflip")
	}
	switch im.Orient.Turn {
	case 1:
		vf = append(vf, "transpose=clock")
	case 2:
		vf = append(vf, "hflip", "vflip")
	case 3:
		vf = append(vf, "transpose=cclock")
	}
	pw, ph := PictureSize(im, w, h)
	vf = append(vf, fmt.Sprintf("scale=%d:%d", pw, ph))
	args := []string{"-nostdin", "-v", "error", "-threads", strconv.Itoa(pictureThreads), "-filter_threads", "1"}
	switch im.Codec {
	case imgfmt.HEVC:
		args = append(args, "-f", "hevc")
	case imgfmt.AV1:
		args = append(args, "-f", "obu", "-c:v", "libdav1d")
	}
	args = append(args, "-fd", "3", "-i", "fd:", "-frames:v", "1", "-vf", strings.Join(vf, ","), "-threads", "1")
	if jpeg {
		return append(args, "-q:v", "2", "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1")
	}
	return append(args, "-pix_fmt", "rgb24", "-f", "image2pipe", "-vcodec", "png", "pipe:1")
}
