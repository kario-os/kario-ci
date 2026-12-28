package audiod

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/hifi"
	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/media/decoder/decodertest"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// A ringtone that is a MIDI file plays it over and over (loop): at the
// track's end phone-midi runs again from its start, through the launcher
// as every decoder; without loop the stream ends there. The stand-in
// synthesizer gives a tenth of a second of silence. Before 2026-12-21
// audiod neither played MIDI nor looped.
func TestPlayLoop(t *testing.T) {
	for _, loop := range []bool{true, false} {
		t.Run(map[bool]string{true: "loop", false: "once"}[loop], func(t *testing.T) {
			launcher, launches := decodertest.Recorder(t)
			synth := filepath.Join(t.TempDir(), "phone-midi")
			if err := os.WriteFile(synth, []byte("#!/bin/sh\nhead -c 35280 /dev/zero\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			oldC, oldM := hifi.Decoders, hifi.MIDI
			hifi.Decoders, hifi.MIDI = decoder.Config{Launcher: launcher}, synth
			t.Cleanup(func() { hifi.Decoders, hifi.MIDI = oldC, oldM })
			clip := filepath.Join(t.TempDir(), "tone.mid")
			if err := os.WriteFile(clip, testmedia.MIDITone(), 0o644); err != nil {
				t.Fatal(err)
			}
			d := &daemon{m: audio.NewMixer(), rec: &recordings{}}
			params, _ := json.Marshal(playArgs{App: "system", Name: "ringtone", Category: audio.Ring,
				Track: &hifi.Spec{Path: clip, Media: "music:tone.mid", Label: "MIDI"}, Loop: loop})
			res, err := d.handle(svc.AudioPlay, params)
			if err != nil {
				t.Fatal(err)
			}
			st := res.(audio.Stream)
			t.Cleanup(func() { _, _ = d.m.Control(st.ID, ui.OpStop) })
			if st.Category != audio.Ring || st.Format != "MIDI" {
				t.Fatalf("the stream %+v", st)
			}
			playing := func() bool {
				i := slices.IndexFunc(d.m.State(), func(s audio.Stream) bool { return s.ID == st.ID })
				return i >= 0 && d.m.State()[i].State == ui.PlayPlaying
			}
			out := make([]int16, audio.Frame*audio.Channels)
			var runs []decodertest.Launch
			for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
				d.m.Mix(out)
				runs = decodertest.Launches(t, launches)
				if len(runs) >= 2 || !playing() {
					break
				}
			}
			if loop {
				if len(runs) < 2 || !playing() {
					t.Fatalf("%d runs of phone-midi, playing %v; want it run again", len(runs), playing())
				}
				for i, r := range runs[:2] {
					if len(r.Args) == 0 || r.Args[0] != synth || !follows(r.Args, "-s", "0") {
						t.Errorf("run %d: %q", i, r.Args)
					}
				}
				return
			}
			if len(runs) != 1 || playing() {
				t.Fatalf("%d runs of phone-midi, playing %v; want one, and the end", len(runs), playing())
			}
		})
	}
}
