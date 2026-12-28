package cfuzz

import (
	"bytes"
	"context"
	"encoding/binary"
	"os/exec"
	"testing"
	"time"
)

// ringInput is an input of fuzz_ring.c: how the memfd is sealed and the
// rest of the first byte, the size, the header (magic, version, capacity
// in frames, write and read positions, flags) and the operations.
func ringInput(how byte, size uint32, frames uint32, w, r uint64, ops ...[]byte) []byte {
	in := []byte{how}
	in = binary.LittleEndian.AppendUint32(in, size)
	h := make([]byte, 64)
	binary.LittleEndian.PutUint32(h[0:], 0x474e5250)
	binary.LittleEndian.PutUint32(h[4:], 1)
	binary.LittleEndian.PutUint32(h[12:], frames)
	binary.LittleEndian.PutUint64(h[16:], w)
	binary.LittleEndian.PutUint64(h[24:], r)
	return append(append(in, h...), bytes.Join(ops, nil)...)
}

func ringOp(op byte, arg uint64, n int) []byte {
	return binary.LittleEndian.AppendUint64([]byte{op}, arg)[:1+n]
}

// FuzzAudioRing is what the other side of an audio stream hands kario-jsrt
// and then writes into the shared ring (jsrt/src/audioring.c): a memfd
// sealed or not, of any size, a header of any content, and positions,
// flags and header bytes rewritten between the app's reads and writes, or
// all the while by a thread of its own. The ring is refused unless sealed
// and laid out as a ring; the app never reads or writes outside it, and
// what it reads and writes is the ring's (fuzz_ring.c).
func FuzzAudioRing(f *testing.F) {
	const sealed = 1 | 2 | 4 | 16 // against shrinking and growing, the header's size
	write, read := func(n uint64) []byte { return ringOp(0, n, 2) }, func(n uint64) []byte { return ringOp(1, n, 2) }
	buffered, finish := []byte{2}, []byte{3, 1}
	setW, setR := func(v uint64) []byte { return ringOp(4, v, 8) }, func(v uint64) []byte { return ringOp(5, v, 8) }
	poke := func(off byte, v uint32) []byte { return binary.LittleEndian.AppendUint32([]byte{7, off}, v) }
	f.Add(ringInput(sealed, 0, 4800, 0, 0, write(1000), read(300), buffered, write(5000), read(5000), finish))
	f.Add(ringInput(sealed|8, 0, 480, 0, 0, write(400), read(100), buffered, write(300), read(800), finish, write(1), read(1)))
	f.Add(ringInput(sealed, 0, 100, 0, 0, setW(1<<64-5), setR(0), write(50), read(50), buffered, setR(1<<64-1), setW(3), write(10), read(200)))
	f.Add(ringInput(sealed, 0, 64, 10, 1000, write(5), buffered, read(100), buffered))
	f.Add(ringInput(sealed, 0, 32, 0, 0, poke(12, 0xffffffff), poke(0, 0), write(40), read(40), poke(60, 1), buffered))
	f.Add(ringInput(sealed, 0, 1, 0, 0, write(3), read(3), write(1), write(1), buffered, read(2), setW(7), read(9)))
	f.Add(ringInput(sealed, 0, 48000*10, 0, 0, write(65535), read(65535), setW(1<<63), write(65535), buffered))
	f.Add(ringInput(1|4|16, 0, 4800, 0, 0, write(1)))        // not sealed against shrinking
	f.Add(ringInput(2|4|16, 0, 4800, 0, 0, write(1)))        // a memfd without sealing
	f.Add(ringInput(1|2, 64+2*4800+2, 4800, 0, 0, write(1))) // not the header's size
	f.Add(ringInput(sealed, 0, 48000*10+1, 0, 0, write(1)))  // larger than any ring
	f.Add(ringInput(1|2, 65, 4800, 0, 0, write(1)))          // smaller than any ring
	f.Fuzz(func(t *testing.T, data []byte) {
		bin := harness(t, "audio-ring")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin)
		var stderr bytes.Buffer
		cmd.Env = []string{"ASAN_OPTIONS=detect_leaks=1"}
		cmd.Stdin, cmd.Stderr = bytes.NewReader(data), &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		run(t, cmd, &stderr)
	})
}
