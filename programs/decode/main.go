// phone-decode is what a service runs in a decoder's place where the
// image has the decoders' socket (package media/decoder, Config.Socket):
//
//	phone-decode <socket> <CPU seconds> <ffprobe|ffmpeg> [arg...]
//
// It hands its standard input, output and error and the descriptors its
// service gave it after them to the socket, whose root instance
// (phone-decoderstart) starts the decoder on them as the decoders' own
// user, and ends as the decoder ended (decoder.Relay).
package decode

import (
	"os"

	"github.com/kario-os/kario/media/decoder"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	os.Exit(decoder.Relay(os.Args[1:]))
}
