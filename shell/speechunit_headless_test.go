package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeUnitAudiod plays phone-audiod.service for speech-unit: systemd's
// view of the unit (kept off by its condition until the drop-in lifts it
// and a request on its socket starts it), the audiod behind the socket
// (speech.state, speech.say with its voice's stream, state), its process's
// /proc files and its journal.
type fakeUnitAudiod struct {
	t   *testing.T
	mu  sync.Mutex
	hub *wire.Hub
	pid int
	// running: the unit runs; lifted: the last daemon-reload found the
	// drop-in lifting its condition.
	running, lifted bool
	// What audiod says: its engine, its answer to a line, the sound in a
	// line's voice, its sink's failure; uid is its process's.
	engine, sayErr, sinkErr string
	heard                   int
	uid                     string
	// The CPU ticks of its process and of the children it waited for.
	own, children int
	asked         []string
	streams       int
}

func newFakeUnitAudiod(t *testing.T) *fakeUnitAudiod {
	f := &fakeUnitAudiod{t: t, pid: 812, engine: "pico", heard: 4410, uid: "64998", own: 100, children: 7}
	dir := t.TempDir()
	oldSock, oldDropIn, oldWait, oldCtl, oldJournal, oldProc := audiodUnitSock, audiodDropIn, speechUnitWait, systemctl, unitJournal, procRoot
	t.Cleanup(func() {
		audiodUnitSock, audiodDropIn, speechUnitWait, systemctl, unitJournal, procRoot = oldSock, oldDropIn, oldWait, oldCtl, oldJournal, oldProc
	})
	audiodUnitSock = filepath.Join(dir, svc.AudiodSock)
	audiodDropIn = filepath.Join(dir, "systemd", audiodUnit+".d", "50-kario-selftest.conf")
	speechUnitWait, systemctl, procRoot = 500, f.systemctl, filepath.Join(dir, "proc")
	unitJournal = func(unit string) ([]byte, error) {
		if unit != audiodUnit {
			return nil, errors.New("no unit " + unit)
		}
		var b []byte
		for _, msg := range []string{"phone-audiod: decoders: ffmpeg (hi-fi): none", "phone-audiod: speech: SVOX Pico, voices en-GB en-US es-ES"} {
			raw, _ := json.Marshal(map[string]string{"__MONOTONIC_TIMESTAMP": "1000", "_PID": strconv.Itoa(f.pid), "MESSAGE": msg})
			b = append(append(b, raw...), '\n')
		}
		return b, nil
	}
	hub, err := wire.ServeHub(audiodUnitSock, f.handle)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.hub = hub
	f.mu.Unlock()
	return f
}

// proc writes its process's stat and status; mu held.
func (f *fakeUnitAudiod) proc() {
	dir := filepath.Join(procRoot, strconv.Itoa(f.pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	stat := fmt.Sprintf("%d (phone-audiod) S 1 %d %d 0 -1 4194560 900 0 0 0 %d 0 %d 0 20 0 9 0 300 0 0\n", f.pid, f.pid, f.pid, f.own, f.children)
	status := fmt.Sprintf("Name:\tphone-audiod\nUid:\t%s\t%s\t%s\t%s\nNoNewPrivs:\t1\nSeccomp:\t2\nSeccomp_filters:\t7\n", f.uid, f.uid, f.uid, f.uid)
	for name, s := range map[string]string{"stat": stat, "status": status} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fakeUnitAudiod) systemctl(args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case len(args) == 4 && args[0] == "show" && args[3] == audiodUnit:
		if !f.running {
			return []byte("LoadState=loaded\nActiveState=inactive\nSubState=dead\nResult=success\nMainPID=0\nConditionResult=no\n"), nil, nil
		}
		return fmt.Appendf(nil, "LoadState=loaded\nActiveState=active\nSubState=running\nResult=success\nMainPID=%d\nConditionResult=yes\n", f.pid), nil, nil
	case len(args) == 1 && args[0] == "daemon-reload":
		raw, err := os.ReadFile(audiodDropIn)
		f.lifted = err == nil && string(raw) == audiodLift
	case len(args) == 2 && args[0] == "stop" && args[1] == audiodUnit:
		f.running = false
	default:
		return nil, []byte("not this"), errors.New("exit status 1")
	}
	f.asked = append(f.asked, strings.Join(args, " "))
	return nil, nil, nil
}

// handle is audiod's: a request on the socket starts the unit where its
// condition lets it.
func (f *fakeUnitAudiod) handle(method string, params json.RawMessage) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.running && !f.lifted {
		return nil, errors.New("the unit's condition keeps it off")
	}
	if !f.running {
		f.running = true
		f.proc()
	}
	switch method {
	case svc.SpeechState:
		return tts.State{Engine: f.engine, Simulated: f.engine == "simulated"}, nil
	case svc.AudioState:
		return map[string]string{"sink": "alsa:plughw:0,0", "sink_error": f.sinkErr}, nil
	case svc.SpeechSay:
		var a struct {
			Text, Lang string
			Interrupt  bool
		}
		if err := json.Unmarshal(params, &a); err != nil || !a.Interrupt {
			return nil, fmt.Errorf("speech.say %s: not the screen reader's line", params)
		}
		if f.sayErr != "" {
			return nil, errors.New(f.sayErr)
		}
		f.children += 42
		f.own += 9
		f.proc()
		f.streams++
		s := audio.Stream{ID: fmt.Sprintf("%d.r1", f.streams), App: "system", Name: "speech", Category: audio.Notify, State: ui.PlayPlaying}
		hub, heard := f.hub, f.heard
		go func() {
			hub.Broadcast(map[string]any{"event": svc.AudioEventStream, "stream": s})
			time.Sleep(20 * time.Millisecond)
			s.State, s.PosMS, s.LenMS, s.HeardMS = ui.PlayEnded, 5040, 5040, heard
			hub.Broadcast(map[string]any{"event": svc.AudioEventStream, "stream": s})
		}()
		return tts.State{Engine: f.engine, Speaking: true, Said: []tts.Utterance{{Text: a.Text, Lang: a.Lang, Interrupt: true}}}, nil
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

func (f *fakeUnitAudiod) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func (f *fakeUnitAudiod) state() (running, lifted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running, f.lifted
}

const speechUnitCase = "== unit\nspeech-unit en Hello, this is Kario.\nspeech-unit es Hola, esto es Kario.\n"

func speechUnitRun(t *testing.T, f *fakeUnitAudiod) (*Runner, string) {
	t.Helper()
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(speechUnitCase)
	return r, out.String()
}

// In a selftest's boot the unit's condition keeps it off: the step lifts
// that condition alone, its requests start the unit through its socket,
// the voice of each line ends having played sound, and the CPU of the
// helper (audiod's waited-for children) and of audiod over each line is
// told; the case's end stops the unit and takes the drop-in away.
func TestSpeechUnitStep(t *testing.T) {
	f := newFakeUnitAudiod(t)
	r, out := speechUnitRun(t, f)
	if got := caseLine(r.Cases); got != "unit PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out)
	}
	if want := []string{"daemon-reload", "stop " + audiodUnit, "daemon-reload"}; !slices.Equal(f.requests(), want) {
		t.Errorf("systemctl asked %q, want %q", f.requests(), want)
	}
	if _, err := os.Stat(audiodDropIn); !os.IsNotExist(err) {
		t.Errorf("the drop-in is still there: %v", err)
	}
	if running, lifted := f.state(); running || lifted {
		t.Errorf("after the case the unit runs %v, its condition lifted %v", running, lifted)
	}
	for _, want := range []string{
		"PHONE-SPEECH-UNIT phone-audiod.service: process 812, uid 64998 (no name), NoNewPrivs 1, Seccomp 2 (7 filters); started through its socket, its condition lifted by " + audiodDropIn + "; its speech engine pico\n",
		`PHONE-SPEECH-UNIT en "Hello, this is Kario." (line 1 of this audiod): pico; speech.say answered in `,
		" ms; the voice 5040 ms long, 4410 ms of it sound (stream 1.r1); CPU over the line: phone-tts-pico 420 ms, phone-audiod 90 ms; sink alsa:plughw:0,0\n",
		`  its log: "phone-audiod: speech: SVOX Pico, voices en-GB en-US es-ES"` + "\n",
		`PHONE-SPEECH-UNIT es "Hola, esto es Kario." (line 2 of this audiod): pico;`,
		"(stream 2.r1); CPU over the line: phone-tts-pico 420 ms, phone-audiod 90 ms; sink alsa:plughw:0,0\n",
		"  speech-unit: phone-audiod.service put back at the end of the case: <nil>\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if n := strings.Count(out, "its log: "); n != 1 {
		t.Errorf("audiod's speech line printed %d times:\n%s", n, out)
	}
}

// A unit that runs already (a phone's boot) is used as it is: no drop-in,
// no reload, and it runs on after the case.
func TestSpeechUnitRunning(t *testing.T) {
	f := newFakeUnitAudiod(t)
	f.mu.Lock()
	f.running = true
	f.sinkErr = "aplay plughw:0,0 S16_LE 48000 2: Device or resource busy"
	f.proc()
	f.mu.Unlock()
	r, out := speechUnitRun(t, f)
	if got := caseLine(r.Cases); got != "unit PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out)
	}
	if got := f.requests(); len(got) != 0 {
		t.Errorf("systemctl asked %q of a unit that ran", got)
	}
	if _, err := os.Stat(audiodDropIn); !os.IsNotExist(err) {
		t.Errorf("a drop-in was made: %v", err)
	}
	for _, want := range []string{"; running already; its speech engine pico\n",
		"; sink alsa:plughw:0,0, failing: aplay plughw:0,0 S16_LE 48000 2: Device or resource busy\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if running, _ := f.state(); !running {
		t.Error("the unit that ran was stopped")
	}
}

// The step fails, and the case's end still stops the unit and takes the
// drop-in away, when the unit's audiod has no Pico, refuses the line (the
// helper could not run in the unit), plays no sound of it, or runs as root
// or unconfined.
func TestSpeechUnitFails(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(f *fakeUnitAudiod)
		want string
	}{
		{"no Pico", func(f *fakeUnitAudiod) { f.engine = "simulated" },
			`phone-audiod.service speaks with simulated, not SVOX Pico; its log: "phone-audiod: speech: SVOX Pico`},
		{"the helper refused", func(f *fakeUnitAudiod) { f.sayErr = "pico: phone-tts-pico: seccomp: Operation not permitted" },
			`phone-audiod.service did not take "Hello, this is Kario." in en: pico: phone-tts-pico: seccomp: Operation not permitted; its journal: phone-audiod: decoders:`},
		{"no sound", func(f *fakeUnitAudiod) { f.heard = 0 },
			`phone-audiod.service took "Hello, this is Kario." in en, but no voice of it ended having played sound`},
		{"root", func(f *fakeUnitAudiod) { f.uid = "0" }, "(process 812): not confined as its unit has it: uid 0 (root)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeUnitAudiod(t)
			c.set(f)
			r, out := speechUnitRun(t, f)
			if got := caseLine(r.Cases); got != "unit FAIL" || !strings.Contains(r.Cases[0].Message, c.want) {
				t.Errorf("got %s: %s; want %q\n%s", got, r.Cases[0].Message, c.want, out)
			}
			if want := []string{"daemon-reload", "stop " + audiodUnit, "daemon-reload"}; !slices.Equal(f.requests(), want) {
				t.Errorf("systemctl asked %q, want %q", f.requests(), want)
			}
			if _, err := os.Stat(audiodDropIn); !os.IsNotExist(err) {
				t.Errorf("the drop-in is still there: %v", err)
			}
		})
	}
}

// A unit its condition still keeps off: systemd holds the connection and
// starts nothing. The step says so once its wait is over, and the case's
// end puts the unit back all the same.
func TestSpeechUnitKeptOff(t *testing.T) {
	f := newFakeUnitAudiod(t)
	audiodUnitSock = filepath.Join(t.TempDir(), svc.AudiodSock)
	ln, err := net.Listen("unix", audiodUnitSock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	r, out := speechUnitRun(t, f)
	if got := caseLine(r.Cases); got != "unit FAIL" || !strings.Contains(r.Cases[0].Message, "phone-audiod.service did not answer on "+audiodUnitSock+" within 500ms") ||
		!strings.Contains(r.Cases[0].Message, "(inactive/dead, Result=success, ConditionResult=no)") {
		t.Errorf("got %s: %s\n%s", got, r.Cases[0].Message, out)
	}
	if want := []string{"daemon-reload", "stop " + audiodUnit, "daemon-reload"}; !slices.Equal(f.requests(), want) {
		t.Errorf("systemctl asked %q, want %q", f.requests(), want)
	}
}
