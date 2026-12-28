package mediad

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// picture.decode: a HEIC or AVIF photo of the Shell's album (one no Go
// decoder reads) decoded by ffmpeg in the decoders' sandbox, as a video's
// still is (readVideo: one of probing, probeLimit, stillOutput), from the
// coded stream package decoder cut out of it (PictureInput); a PNG or,
// for the share sheet, a JPEG in a memfd.
func (s *server) decodePicture(params json.RawMessage, files []*os.File) (any, error) {
	for _, f := range files[min(1, len(files)):] {
		f.Close()
	}
	if len(files) == 0 {
		return nil, errors.New("no picture")
	}
	f := files[0]
	defer f.Close()
	var a svc.PictureArgs
	_ = json.Unmarshal(params, &a)
	im, stream, err := decoder.PictureInput(f)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	raw, err := readVideo(stream, stillOutput, "ffmpeg", decoder.PictureArgs(im, a.W, a.H, a.JPEG)...)
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errNoDecoder
	}
	if err != nil || len(raw) == 0 {
		return nil, fmt.Errorf("no picture from the %s photo: %w", im.Codec, err)
	}
	fd, err := unix.MemfdCreate("picture", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	out := os.NewFile(uintptr(fd), "picture")
	if _, err := out.Write(raw); err != nil {
		out.Close()
		return nil, err
	}
	_, _ = out.Seek(0, 0)
	info := svc.PictureInfo{}
	info.W, info.H = im.Orient.Size(im.W, im.H)
	info.DecodedW, info.DecodedH = decoder.PictureSize(im, a.W, a.H)
	return wire.Files{Result: info, Files: []*os.File{out}}, nil
}
