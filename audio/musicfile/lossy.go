package musicfile

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"

	"github.com/kario-os/kario/audio/tags"
)

// The formats phones play that only FFmpeg decodes here (audio/hifi), all
// patented (11-platform-architecture.md §18.1): AAC in ADTS (.aac), AMR
// (.amr, .awb, an MMS's voice note), AC-3 and E-AC-3, and the same in MP4
// and 3GP (mp4.go). Their length comes from walking the frames: the
// files have no index.

// walk counts the frames from off to the file's end: parse reads one's
// first hdr bytes and says its length in bytes and its samples (a length
// under hdr ends the walk, as does a frame the file cuts).
func walk(f *os.File, off int64, hdr int, parse func([]byte) (size, samples int)) (frames, samples int64) {
	r := bufio.NewReaderSize(io.NewSectionReader(f, off, 1<<62), 64<<10)
	h := make([]byte, hdr)
	for {
		if _, err := io.ReadFull(r, h); err != nil {
			return
		}
		size, n := parse(h)
		if size < hdr {
			return
		}
		if _, err := r.Discard(size - hdr); err != nil {
			return
		}
		frames++
		samples += int64(n)
	}
}

var adtsRates = [16]int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

// adtsFrame is the length and samples of the ADTS frame whose header is h.
func adtsFrame(h []byte) (int, int) {
	if h[0] != 0xff || h[1]&0xf6 != 0xf0 || adtsRates[h[2]>>2&15] == 0 {
		return 0, 0
	}
	return int(h[3]&3)<<11 | int(h[4])<<3 | int(h[5])>>5, 1024 * (int(h[6]&3) + 1)
}

// probeADTS reads AAC in ADTS: the first frame's rate and channels (HE-AAC
// says its core's: half the rate it plays at), the length from the
// frames. ID3v2 may come first.
func probeADTS(f *os.File) (Info, error) {
	t, n, _ := tags.ReadID3v2(f)
	i := Info{Container: "ADTS", Codec: AAC, Tags: t}
	var h [7]byte
	if _, err := f.ReadAt(h[:], int64(n)); err != nil {
		return i, err
	}
	if size, _ := adtsFrame(h[:]); size < len(h) {
		return i, errors.New("not ADTS")
	}
	i.Rate = adtsRates[h[2]>>2&15]
	i.Channels = aacChannels(int(h[2]&1<<2 | h[3]>>6))
	_, i.Frames = walk(f, int64(n), len(h), adtsFrame)
	return i, nil
}

// aacChannels is a channel configuration's count; 0 (a program config
// element says) counted as stereo.
func aacChannels(config int) int {
	switch {
	case config == 0:
		return 2
	case config == 7:
		return 8
	case config > 7:
		return 2
	}
	return config
}

// The sizes of AMR's frames by frame type (RFC 4867 §5.3: storage
// format), header byte included; 20 ms each.
var (
	amrNBSize = [16]int{13, 14, 16, 18, 20, 21, 27, 32, 6, 1, 1, 1, 1, 1, 1, 1}
	amrWBSize = [16]int{18, 24, 33, 37, 41, 47, 51, 59, 61, 6, 1, 1, 1, 1, 1, 1}
)

// probeAMR reads an AMR-NB or AMR-WB file (RFC 4867's storage format,
// one channel).
func probeAMR(f *os.File) (Info, error) {
	var magic [9]byte
	n, _ := f.ReadAt(magic[:], 0)
	i := Info{Container: "AMR", Channels: 1}
	sizes, per, off := &amrNBSize, 160, int64(6)
	switch {
	case bytes.HasPrefix(magic[:n], []byte("#!AMR-WB\n")):
		i.Codec, i.Rate, sizes, per, off = AMRWB, 16000, &amrWBSize, 320, 9
	case bytes.HasPrefix(magic[:n], []byte("#!AMR\n")):
		i.Codec, i.Rate = AMRNB, 8000
	default:
		return i, errors.New("not an AMR file")
	}
	_, i.Frames = walk(f, off, 1, func(h []byte) (int, int) {
		if h[0]&0x83 != 0 {
			return 0, 0
		}
		return sizes[h[0]>>3&15], per
	})
	return i, nil
}

var (
	ac3Rates = [3]int{48000, 44100, 32000}
	// ac3Kbps is the bit rate of a frame size code's pair.
	ac3Kbps = [19]int{32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 448, 512, 576, 640}
	// ac3Chans is the main channels of an audio coding mode.
	ac3Chans  = [8]int{2, 1, 2, 3, 3, 4, 4, 5}
	eac3Rates = [3]int{24000, 22050, 16000}
	eac3Blks  = [4]int{1, 2, 3, 6}
)

// ac3Frame is the length, samples, rate and channels of the AC-3 or
// E-AC-3 frame whose header is h (ATSC A/52 §5.3, Annex E §2.3). Of an
// E-AC-3 stream only the first program's independent frames count as
// samples: the others carry more channels or programs of the same time.
func ac3Frame(h []byte) (size, samples, rate, channels int, enhanced bool) {
	if h[0] != 0x0b || h[1] != 0x77 {
		return
	}
	bsid := int(h[5] >> 3)
	var acmod, lfe int
	switch {
	case bsid <= 8:
		fscod, code := int(h[4]>>6), int(h[4]&63)
		if fscod == 3 || code >= 38 {
			return
		}
		rate, samples = ac3Rates[fscod], 1536
		kbps := ac3Kbps[code>>1]
		switch fscod {
		case 0:
			size = kbps * 4
		case 1:
			size = 2 * (kbps*320/147 + code&1)
		case 2:
			size = kbps * 6
		}
		// acmod, then the mix levels it has, then lfeon.
		bits := uint32(h[6])<<8 | uint32(h[7])
		acmod = int(bits >> 13)
		at := 13
		if acmod&1 != 0 && acmod != 1 {
			at -= 2
		}
		if acmod&4 != 0 {
			at -= 2
		}
		if acmod == 2 {
			at -= 2
		}
		lfe = int(bits >> (at - 1) & 1)
	case bsid >= 11 && bsid <= 16:
		enhanced = true
		size = (int(h[2]&7)<<8 | int(h[3]) + 1) * 2
		fscod := int(h[4] >> 6)
		blocks := 6
		if fscod == 3 {
			code := int(h[4] >> 4 & 3)
			if code == 3 {
				return 0, 0, 0, 0, false
			}
			rate = eac3Rates[code]
		} else {
			rate, blocks = ac3Rates[fscod], eac3Blks[h[4]>>4&3]
		}
		acmod, lfe = int(h[4]>>1&7), int(h[4]&1)
		if h[2]>>6 != 1 && h[2]>>3&7 == 0 {
			samples = blocks * 256
		}
	default:
		return
	}
	return size, samples, rate, ac3Chans[acmod] + lfe, enhanced
}

// probeAC3 reads a raw AC-3 or E-AC-3 stream.
func probeAC3(f *os.File) (Info, error) {
	var h [8]byte
	if _, err := f.ReadAt(h[:], 0); err != nil {
		return Info{}, err
	}
	size, _, rate, ch, enhanced := ac3Frame(h[:])
	if size < len(h) {
		return Info{}, errors.New("not AC-3")
	}
	i := Info{Container: "AC-3", Codec: AC3, Rate: rate, Channels: ch}
	if enhanced {
		i.Container, i.Codec = "E-AC-3", EAC3
	}
	_, i.Frames = walk(f, 0, len(h), func(h []byte) (int, int) {
		size, samples, _, _, _ := ac3Frame(h)
		return size, samples
	})
	return i, nil
}
