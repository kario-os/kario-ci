package mms

import (
	"bytes"
	"time"
)

// AMRMagic begins an AMR-NB file (RFC 4867 §5), the form a voice note
// takes in a message (TypeAMR, OMA MMS CONF's speech).
const AMRMagic = "#!AMR\n"

// amrSize is the bytes of a frame of each frame type, its header with it.
var amrSize = [16]int{13, 14, 16, 18, 20, 21, 27, 32, 6, 1, 1, 1, 1, 1, 1, 1}

// AMRLength is the sound in b, an AMR-NB file of one channel: 20 ms a
// frame; false where b is not one, or holds no frame.
func AMRLength(b []byte) (time.Duration, bool) {
	rest, ok := bytes.CutPrefix(b, []byte(AMRMagic))
	frames := 0
	for ok && len(rest) > 0 {
		h := rest[0]
		if h&0x83 != 0 || len(rest) < amrSize[h>>3&15] {
			return 0, false
		}
		rest = rest[amrSize[h>>3&15]:]
		frames++
	}
	return time.Duration(frames) * 20 * time.Millisecond, ok && frames > 0
}
