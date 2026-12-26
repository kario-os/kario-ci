package hifi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/media/testmedia"
)

// easLength is phone-midi's length of path (EAS_ParseMetaData's, -l);
// crashed when EAS died of a signal.
func easLength(path string) (ms int64, crashed bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, MIDI, "-l")
	cmd.ExtraFiles = []*os.File{f}
	out, err := cmd.Output()
	if err != nil {
		var x *exec.ExitError
		return 0, errors.As(err, &x) && !x.Exited(), err
	}
	ms, err = strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return ms, false, err
}

// bits packs (value, width) pairs, the highest bit first.
func bits(vw ...int) []byte {
	var b []byte
	n := 0
	for i := 0; i+1 < len(vw); i += 2 {
		for j := vw[i+1] - 1; j >= 0; j-- {
			if n%8 == 0 {
				b = append(b, 0)
			}
			if vw[i]>>j&1 != 0 {
				b[len(b)-1] |= 0x80 >> (n % 8)
			}
			n++
		}
	}
	return b
}

func imy(lines ...string) []byte {
	return []byte("BEGIN:IMELODY\r\nVERSION:1.2\r\nFORMAT:CLASS1.0\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:IMELODY\r\n")
}

// ringSeeds are files of each format's corners, and where in each a
// mutation goes: the XMF files' tree, not the SMF in them.
func ringSeeds() (seeds [][]byte, upto []int) {
	add := func(b []byte, n int) {
		seeds, upto = append(seeds, b), append(upto, n)
	}
	for _, s := range []string{
		string(testmedia.RTTTLTone()),
		"Loop:d=4,o=5,b=120,l=2,s=s:c,p",
		"Forever : d=4, o=5, b=120, l=15 :\r\nc, p\r\n",
		":d=4,o=5,b=120:c.,8c#6,b5,a",
		"Fast:d=32,o=7,b=900,s=c:32c,32d.,h,p,o4,c,b25,a,sn,e#",
		"Slow:d=1,o=4,b=25,l=14:1a.,p.,2g#7",
		"B:d=4,o=5,b=120:c,b",
	} {
		add([]byte(s), len(s))
	}
	for _, b := range [][]byte{
		testmedia.IMelodyTone(),
		imy("BEAT:120", "MELODY:(c3@2)"),
		imy("BEAT:120", "MELODY:(c3@0)"),
		imy("NAME:Long", "MELODY: "+strings.Repeat("c3", 40)),
		imy("BEAT:200", "STYLE:S2", "VOLUME:V10", "MELODY:*5c2.#d3:&e4;ledonr2(b3ba1@1)backoffvibeon*2a5"),
		imy("BEAT:25", "STYLE:S0", "MELODY:(r0@3)(c1.d1:@2)V+V-"),
	} {
		add(b, len(b))
	}
	tempo, quarter := []int{4, 3, 10, 5}, []int{1, 3, 10, 4, 2, 3, 0, 2}
	pattern := func(loops, n int) []int { return []int{0, 3, 0, 2, loops, 4, n, 8} }
	head := []int{2, 8, 0x25 << 1, 8, 0x1d, 7}
	for _, f := range [][]int{
		slices.Concat(head, []int{2, 3, 1, 8}, pattern(2, 2), tempo, quarter),
		slices.Concat(head, []int{1, 3, 2, 4, 'A', 8, 'b', 8, 2, 8}, pattern(0, 2), tempo, quarter, pattern(0, 0)),
		slices.Concat([]int{3, 8, 0x25 << 1, 8, 0x22 << 1, 8, 0x1d, 7, 1, 3, 2, 4, 0, 8, 'H', 8, 0, 8, 0xe9, 8, 1, 8}, pattern(0, 2), tempo, quarter),
		slices.Concat(head, []int{2, 3, 3, 8}, pattern(1, 4), tempo, quarter, []int{3, 3, 2, 2, 5, 3, 9, 4},
			[]int{0, 3, 1, 2, 15, 4, 2, 8}, []int{2, 3, 3, 2}, []int{1, 3, 0, 4, 0, 3, 1, 2}, pattern(0, 0)),
	} {
		b := bits(f...)
		add(b, len(b))
	}
	ota := testmedia.OTATone()
	add(ota, len(ota))
	packed := testmedia.PackedXMFTone()
	add(packed, bytes.Index(packed, []byte{0x78, 0x9c}))
	for _, x := range []testmedia.XMFNode{
		{Data: testmedia.MIDITone()},
		{Meta: []byte("MThd"), Items: []testmedia.XMFNode{
			{Meta: []byte("MThd but no header"), Data: []byte("not an SMF")},
			{Items: []testmedia.XMFNode{{Data: testmedia.MIDITone()}}},
		}},
	} {
		b := testmedia.XMF(x)
		add(b, bytes.LastIndex(b, []byte("MThd\x00")))
	}
	return seeds, upto
}

// mutate changes one to three bytes of b's first upto, or cuts it short.
func mutate(r *rand.Rand, b []byte, upto int) []byte {
	const chars = "0123456789abcdefghp.,:#()@*&;rRVvlbsoS=\r\n \x00\xff"
	m := slices.Clone(b)
	for range 1 + r.IntN(3) {
		if upto <= 0 || len(m) == 0 {
			break
		}
		i := r.IntN(min(upto, len(m)))
		switch r.IntN(5) {
		case 0:
			m[i] = byte(r.IntN(256))
		case 1:
			m[i] ^= 1 << r.IntN(8)
		case 2:
			m[i] = chars[r.IntN(len(chars))]
		case 3:
			m = slices.Insert(m, i, chars[r.IntN(len(chars))])
		case 4:
			m = m[:i]
		}
	}
	return m
}

// The music library's length of a ringtone or Mobile XMF file is the one
// phone-midi gives (EAS_ParseMetaData's, which bounds what the player
// plays), and it refuses what EAS refuses: on files of each format's
// corners and on mutations of them.
func TestRingtoneLengths(t *testing.T) {
	useMIDI(t)
	seeds, upto := ringSeeds()
	r := rand.New(rand.NewPCG(2026, 1221))
	files := slices.Clone(seeds)
	for i, s := range seeds {
		for range 25 {
			files = append(files, mutate(r, s, upto[i]))
		}
	}
	dir := t.TempDir()
	var same, refused, crashed int
	for n, b := range files {
		path := filepath.Join(dir, fmt.Sprintf("%d.mid", n))
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		info, perr := musicfile.Probe(path)
		ms, died, eerr := easLength(path)
		switch {
		case died:
			crashed++
			t.Logf("EAS died on %q (the probe: %+v, %v)", b, info, perr)
		case perr == nil && eerr == nil:
			if info.Frames != ms*44100/1000 {
				t.Errorf("%q: %d frames, EAS says %d ms", b, info.Frames, ms)
			}
			same++
		case perr != nil && eerr != nil:
			refused++
		case perr != nil && strings.Contains(perr.Error(), "too long to read"):
		default:
			t.Errorf("%q: the probe %+v, %v; EAS %d ms, %v", b, info, perr, ms, eerr)
		}
		if n < len(seeds) && (perr != nil || eerr != nil) && !bytes.HasPrefix(b, []byte("B:")) {
			t.Errorf("seed %q: the probe %v, EAS %v", b, perr, eerr)
		}
	}
	t.Logf("%d files: %d of the same length, %d refused by both, %d EAS died on", len(files), same, refused, crashed)
}
