package audiod

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/hifi"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
	"github.com/kario-os/kario/wire/rpcfuzz"
)

// FuzzRPC is what the Shell writes on audiod.sock: tones, demo tracks,
// files and music tracks, the apps' own rings, their control, volumes,
// routes, outputs and speech, on the null sink without its clock. Its
// lines name their method (rpcfuzz.Named). An input may start with a line
// of audiod's flags (audiodFlags); without one audiod runs as the
// selftest's does, with stand-in outputs, recordings of a set length and
// a speech engine speech.sim makes stuck or failing. A file outside the
// fuzz directory is refused before audiod sees it: the Shell names only
// the apps' and the user's files.
func FuzzRPC(f *testing.F) {
	dir := filepath.Dir(wav(f, 44100, 4410))
	for _, in := range rpcSeeds(dir) {
		f.Add([]byte(in))
	}
	f.Fuzz(func(t *testing.T, data []byte) { fuzzRPC(t, dir, data) })
}

// rpcSeeds are FuzzRPC's seeds; dir holds the file they play.
func rpcSeeds(dir string) []string {
	call := rpcfuzz.Name
	song := filepath.Join(dir, "a.wav")
	dac := simArgs{Op: "plug", ID: "usb:dac", Kind: route.USB, Name: "DAC", HWVolume: true}
	say := func(text string, interrupt bool) map[string]any {
		return map[string]any{"text": text, "lang": "en", "interrupt": interrupt}
	}
	seeds := [][]string{{
		rpcfuzz.Line(1, svc.AudioPlay, playArgs{App: "system", Name: "ring", Category: audio.Ring, Source: "tone:ringtone"}),
		rpcfuzz.Line(2, svc.AudioPlay, playArgs{App: "com.phone.music", Name: "dawn", Category: audio.Media, Source: "demo:dawn"}),
		rpcfuzz.Line(3, svc.AudioPlay, playArgs{App: "system", Name: "notify", Category: audio.Notify, Source: "tone:notify"}),
		rpcfuzz.Line(4, svc.AudioState, nil),
		rpcfuzz.Line(5, svc.AudioControl, controlArgs{ID: "s1", Op: ui.OpPause}),
		rpcfuzz.Line(6, svc.AudioControl, controlArgs{ID: "s1", Op: ui.OpResume}),
		rpcfuzz.Line(7, svc.AudioControl, controlArgs{ID: "s2", Op: ui.OpStop}),
	}, {
		call(svc.AudioPlay, playArgs{App: "com.phone.music", Name: "a", Category: audio.Media,
			Track: &hifi.Spec{Path: song, Media: "music:a.wav", Label: "WAV 16/44.1", GainDB: -3, Peak: 0.9},
			Next:  &hifi.Spec{Path: song, Media: "music:b.wav"}, StartMS: 20, DSD: hifi.DSDDoP}),
		call(svc.AudioControl, controlArgs{ID: "s1", Op: ui.OpSeek, AtMS: 50}),
		call(svc.AudioControl, controlArgs{ID: "s1", Op: ui.OpQueue, Next: &hifi.Spec{Path: song}}),
		call(svc.AudioControl, controlArgs{ID: "s1", Op: ui.OpOptions, DSD: hifi.DSDPCM}),
		call(svc.AudioPlay, playArgs{App: "com.example.app", Name: "clip", Category: audio.Media, Source: "file:" + song}),
		call(svc.AudioState, nil),
	}, {
		call(svc.AudioOpen, map[string]string{"app": "com.example.game", "name": "fx", "category": audio.Media, "dir": svc.AudioDirPlay}),
		call(svc.AudioOpen, map[string]string{"app": "com.example.recorder", "name": "memo", "dir": svc.AudioDirRecord}),
		call(svc.AudioControl, controlArgs{ID: "r1", Op: ui.OpStop}),
		call(svc.AudioVolume, map[string]any{"category": audio.Media, "level": 0.5}),
		call(svc.AudioRoute, map[string]string{"route": ui.RouteSpeaker}),
		call(svc.AudioChannels, map[string]any{"mono": true, "balance": -0.25}),
	}, {
		call(svc.SpeechSay, say("Battery low", false)),
		call(svc.SpeechSay, say("Next", false)),
		call(svc.SpeechState, nil),
		call(svc.SpeechSay, say("Call", true)),
		call(svc.SpeechStop, nil),
	}, {
		call(svc.AudioOutputSim, dac),
		call(svc.AudioOutputSim, simArgs{Op: "plug", ID: route.Wired, Kind: route.Wired, Mic: true}),
		call(svc.AudioOutputs, nil),
		call(svc.AudioOutputPick, map[string]string{"id": dac.ID}),
		call(svc.AudioVolume, map[string]any{"category": audio.Media, "level": 0.3, "output": dac.ID}),
		call(svc.AudioPlay, playArgs{App: "com.phone.music", Name: "dawn", Category: audio.Media, Source: "demo:dawn"}),
		call(svc.AudioOutputSim, simArgs{Op: "unplug", ID: dac.ID}),
		call(svc.AudioOutputPick, map[string]string{"id": ""}),
	}, {
		call(svc.AudioMicTake, map[string]int{"ms": 100}),
		call(svc.AudioOpen, map[string]string{"app": "com.example.recorder", "name": "memo", "dir": svc.AudioDirRecord}),
		call(svc.AudioOutputSim, simArgs{Op: "plug", ID: "bt:buds", Kind: route.Bluetooth, Name: "Buds", Mic: true}),
		call(svc.AudioOutputPick, map[string]string{"id": "bt:buds"}),
		call(svc.AudioControl, controlArgs{ID: "r1", Op: ui.OpStop}),
		call(svc.AudioOutputSim, simArgs{Op: "unplug", ID: route.Speaker}),
		call(svc.AudioMicTake, map[string]int{"ms": -1}),
	}, {
		`{"id":1,"method":"volume","params":{"category":"media","level":1e308}}`,
		`{"id":2,"method":"channels","params":{"mono":false,"balance":-1e308}}`,
		`{"id":3,"method":"play","params":{"source":"tone:"}}`,
		`{"id":4,"method":"control","params":{"id":"s1","op":"seek","at_ms":-9223372036854775808}}`,
		`{"id":5,"method":"open","params":{"dir":"sideways"}}`,
	}, {
		call(svc.SpeechSim, map[string]string{"fault": tts.FaultStuck}),
		call(svc.SpeechSay, say("Battery low", true)),
		call(svc.SpeechSay, say("Next", false)),
		call(svc.SpeechState, nil),
		call(svc.SpeechSim, map[string]string{"fault": tts.FaultFail}),
		call(svc.SpeechSay, say("Call", true)),
		call(svc.SpeechState, nil),
		call(svc.SpeechSim, map[string]string{}),
		call(svc.SpeechSay, say("Wi-Fi", true)),
		call(svc.SpeechStop, nil),
	}, {
		// Still holding a line at the end: the say and the stop answer
		// ErrStuck after tts.EngineWait.
		call(svc.SpeechSim, map[string]string{"fault": tts.FaultStuck}),
		call(svc.SpeechSay, say("Bluetooth", true)),
		call(svc.SpeechStop, nil),
		call(svc.SpeechState, nil),
	}, {
		call(svc.SpeechSim, map[string]string{"engine": enginePico}),
		call(svc.SpeechSay, say("Wi-Fi is on.", false)),
		call(svc.SpeechSim, map[string]string{"fault": tts.FaultStuck, "engine": engineSimulated}),
		call(svc.SpeechSay, say("Bluetooth", true)),
		call(svc.SpeechSim, map[string]string{"fault": tts.FaultStuck, "engine": enginePico}),
		call(svc.SpeechState, nil),
		call(svc.SpeechSim, map[string]string{"engine": "espeak"}),
		call(svc.SpeechSim, map[string]string{"fault": "hoarse"}),
	}, {
		"--sim-speech=false",
		call(svc.SpeechSim, map[string]string{"fault": tts.FaultStuck}),
		call(svc.SpeechSay, say("Battery low", true)),
		call(svc.SpeechState, nil),
		call(svc.SpeechStop, nil),
	}, {
		// A phone's audiod: no stand-ins at all.
		"--sim-outputs=false --sim-mic=false --sim-speech=false",
		call(svc.AudioOutputSim, dac),
		call(svc.AudioMicTake, map[string]int{"ms": 100}),
		call(svc.SpeechSim, map[string]string{"fault": tts.FaultFail}),
		call(svc.AudioOutputs, nil),
		call(svc.SpeechSay, say("Call", true)),
	}}
	out := make([]string, len(seeds))
	for i, lines := range seeds {
		out[i] = strings.Join(lines, "\n") + "\n"
	}
	return out
}

// simFlags are audiod's flags for the selftest: --sim-outputs, --sim-mic,
// --sim-speech.
type simFlags struct{ outputs, mic, speech bool }

// audiodFlags: an input whose first line starts with '-' has audiod's flags
// on it, as its command line has them ("--sim-speech=false"), the requests
// after it; else audiod runs with all three, as the selftest's does.
func audiodFlags(data []byte) (simFlags, []byte) {
	f := simFlags{true, true, true}
	if len(data) == 0 || data[0] != '-' {
		return f, data
	}
	line, rest, _ := bytes.Cut(data, []byte{'\n'})
	fs := flag.NewFlagSet("phone-audiod", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&f.outputs, "sim-outputs", true, "")
	fs.BoolVar(&f.mic, "sim-mic", true, "")
	fs.BoolVar(&f.speech, "sim-speech", true, "")
	_ = fs.Parse(strings.Fields(string(line)))
	return f, rest
}

// fuzzSpeech is the speech service of an audiod with or without
// --sim-speech. With it, an engine that never goes wrong stands in for
// Pico, so that speech.sim switches engines without starting Pico's helper
// for each line.
func fuzzSpeech(sim bool) *speech {
	s := newSpeech(nil, sim)
	if sim {
		s.services[enginePico] = tts.New(tts.Simulated{})
	}
	return s
}

// fuzzRPC is FuzzRPC's run of one input; dir holds the files it may name.
func fuzzRPC(t *testing.T, dir string, data []byte) {
	flags, data := audiodFlags(data)
	m := audio.NewMixer()
	out := &nullSink{}
	rec := &recordings{}
	play, outs := newPlayer(m, out, nil, rec), newOutputs(m, out, nil)
	play.outs, outs.sim = outs, flags.outputs
	d := &daemon{m: m, out: out, rec: rec, play: play, speech: fuzzSpeech(flags.speech), hub: &wire.Hub{}, outs: outs, simMic: flags.mic}
	h := func(method string, params json.RawMessage) (any, error) {
		var a struct {
			Source      string
			Track, Next *hifi.Spec
		}
		if (method == svc.AudioPlay || method == svc.AudioControl) && json.Unmarshal(params, &a) == nil {
			for _, p := range []string{strings.TrimPrefix(a.Source, "file:"), path(a.Track), path(a.Next)} {
				if p != "" && p != a.Source && !strings.HasPrefix(filepath.Clean(p), dir+string(filepath.Separator)) {
					return nil, errors.New("not in the fuzz directory")
				}
			}
		}
		return d.handle(method, params)
	}
	closeAll := func() {
		for _, s := range m.State() {
			_, _ = m.Control(s.ID, ui.OpStop)
		}
		for _, s := range rec.streams() {
			rec.stop(s.ID)
		}
		// While the engine holds a line, Stop answers ErrStuck and the line
		// stays held: the fault goes first.
		if d.speech.fault != nil {
			_ = d.speech.fault.Set("")
		}
		for _, s := range d.speech.services {
			_ = s.Stop()
		}
	}
	rpcfuzz.Run(t, rpcfuzz.Service{Named: true, Handler: h, Close: closeAll}, data)
}

func path(s *hifi.Spec) string {
	if s == nil {
		return ""
	}
	return s.Path
}

// Many inputs in a row leave no goroutine behind: a line the stuck engine
// holds is let go at an input's end, every speech service is stopped, and
// no timer of theirs starts anything later.
func TestRPCInputsLeaveNothing(t *testing.T) {
	dir := filepath.Dir(wav(t, 44100, 4410))
	rpcfuzz.Repeat(t, 3, rpcSeeds(dir), func(t *testing.T, data []byte) { fuzzRPC(t, dir, data) })
}

// Every method audiod's handler answers has a seed calling it, so that the
// fuzzer starts from each: a method added to the handler gets one here.
func TestRPCSeedsCallEveryMethod(t *testing.T) {
	called := map[string]bool{}
	for _, in := range rpcSeeds(t.TempDir()) {
		_, reqs := audiodFlags([]byte(in))
		for _, l := range strings.Split(strings.TrimSuffix(string(reqs), "\n"), "\n") {
			if strings.HasPrefix(l, "{") {
				var r wire.RPC
				_ = json.Unmarshal([]byte(l), &r)
				called[r.Method] = true
				continue
			}
			method, _, _ := strings.Cut(l, " ")
			called[method] = true
		}
	}
	for _, m := range handled(t) {
		if !called[m] {
			t.Errorf("no seed of FuzzRPC calls %s", m)
		}
	}
}

// handled is the methods daemon.handle answers: the cases of its switch,
// constants of svc read from its sources.
func handled(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	parse := func(name string) *ast.File {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	names, err := filepath.Glob(filepath.Join("..", "..", "svc", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		for _, d := range parse(name).Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.CONST {
				for _, s := range g.Specs {
					v := s.(*ast.ValueSpec)
					for i, n := range v.Names[:min(len(v.Names), len(v.Values))] {
						if lit, ok := v.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							values[n.Name], _ = strconv.Unquote(lit.Value)
						}
					}
				}
			}
		}
	}
	var out []string
	for _, d := range parse("main.go").Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name.Name != "handle" {
			continue
		}
		for _, st := range fn.Body.List {
			sw, ok := st.(*ast.SwitchStmt)
			if !ok {
				continue
			}
			for _, c := range sw.Body.List {
				for _, e := range c.(*ast.CaseClause).List {
					v, found := "", false
					if sel, ok := e.(*ast.SelectorExpr); ok {
						if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "svc" {
							v, found = values[sel.Sel.Name]
						}
					}
					if !found {
						t.Errorf("%s: a case of daemon.handle that is not a string constant of svc", fset.Position(e.Pos()))
						continue
					}
					out = append(out, v)
				}
			}
		}
	}
	if len(out) == 0 {
		t.Fatal("no cases found in main.go's daemon.handle")
	}
	return out
}
