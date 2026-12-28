package hifi

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/amr"
	"github.com/kario-os/kario/audio/amr/amrtest"
	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/media/decoder/decodertest"
)

// TestRecordedAMR: a voice note recorded from the microphone's 48 kHz
// (audio/amr, phone-amrenc) plays back through FFmpeg as the device plays
// MMS sound (openLossy) at its length and its tone, which a speech codec
// keeps as TestPhoneFormats' AMR clips. Before 2026-12-21 nothing recorded
// AMR.
func TestRecordedAMR(t *testing.T) {
	amrtest.Use(t)
	dec := decoder.Config{}
	if os.Geteuid() == 0 {
		dec = decoder.Config{Launcher: decodertest.Launcher(t)}
	}
	useDecoders(t, dec, "")
	const hz = 700
	b, err := amr.Encode(context.Background(), dec, amrtest.Tone(audio.Rate, hz, 2*time.Second), audio.Rate)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "voice.amr")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := musicfile.Probe(path)
	if err != nil || info.Codec != musicfile.AMRNB || info.Rate != amr.Rate || info.Channels != 1 {
		t.Fatalf("probed %+v %v", info, err)
	}
	p, err := openPCM(path, info)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	f := p.Format()
	var all []int32
	buf := make([]int32, 4096*f.Channels)
	for {
		n, err := p.Read(buf)
		all = append(all, buf[:n]...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	frames := len(all) / f.Channels
	if sec := float64(frames) / float64(f.Rate); sec < 1.95 || sec > 2.1 {
		t.Fatalf("%.2f s decoded at %d Hz", sec, f.Rate)
	}
	mid := make([]float64, f.Rate)
	from := frames/2 - f.Rate/2
	for i := range mid {
		mid[i] = float64(all[(from+i)*f.Channels]) / (1 << 31)
	}
	if s := toneShare(mid, f.Rate, hz); s < 0.5 {
		t.Fatalf("%.2f of the sound is the %d Hz tone", s, hz)
	}
}
