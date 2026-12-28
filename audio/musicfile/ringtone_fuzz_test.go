package musicfile

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kario-os/kario/media/testmedia"
)

// A ringtone whose repeats have EAS read it over and over without its
// length growing (a long run of characters it skips, repeated 32767
// times) is refused: phone-midi -l would take as long.
func TestRingtoneWork(t *testing.T) {
	b := imy("MELODY:(r5" + strings.Repeat("x", 1<<20) + "@32767)")
	if _, _, err := readIMelody(b); err != errRingWork {
		t.Errorf("%v, want the bound on the work", err)
	}
	if i, err := probeBytes(t, "skips.imy", b); err == nil {
		t.Errorf("%+v", i)
	}
}

func checkRing(t *testing.T, s smf, ok bool, err error) {
	if err == nil && ok && (s.ms < 0 || s.ms > easMaxMS || !utf8.ValidString(s.title)) {
		t.Fatalf("%d ms, title %q", s.ms, s.title)
	}
}

func FuzzRTTTL(f *testing.F) {
	f.Add(testmedia.RTTTLTone())
	f.Add([]byte("Loop:d=4,o=5,b=120,l=2,s=s:c.,8c#6,b5,p,b,o6,sc,32h7."))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, ok, err := readRTTTL(b)
		checkRing(t, s, ok, err)
	})
}

func FuzzIMelody(f *testing.F) {
	f.Add(testmedia.IMelodyTone())
	f.Add(imy("BEAT:120", "STYLE:S2", "VOLUME:V+", "MELODY:(c3.#d2:&e1;@2)*5r4ledonbackofffvibeon*3b2ba"))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, ok, err := readIMelody(b)
		checkRing(t, s, ok, err)
	})
}

func FuzzOTA(f *testing.F) {
	f.Add(testmedia.OTATone())
	f.Add(otaFile([]int{1, 3, 2, 4, 'A', 8, 'b', 8, 3, 8}, otaPattern(2, 3), otaTempo80, otaQuarterA, []int{5, 3, 9, 4},
		otaPattern(0, 0), []int{0, 3, 1, 2, 15, 4, 1, 8}, []int{2, 3, 3, 2}))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, ok, err := readOTA(b)
		checkRing(t, s, ok, err)
	})
}

func FuzzXMF(f *testing.F) {
	f.Add(testmedia.PackedXMFTone())
	f.Add(testmedia.XMF(testmedia.XMFNode{Meta: []byte("MThd"), Items: []testmedia.XMFNode{
		{Data: testmedia.MIDITone()}, {Items: []testmedia.XMFNode{{Data: []byte("RIFF\x04\x00\x00\x00DLS ")}}},
	}}))
	f.Fuzz(func(t *testing.T, b []byte) {
		s, _, err := readXMF(b)
		if err == nil && (s.ms < 0 || s.ms > maxMIDIMS) {
			t.Fatalf("%d ms", s.ms)
		}
	})
}
