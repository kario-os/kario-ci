package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// fakeAudioWorld plays phone-hal-audio with the fake audio HAL behind it
// and the step's phone-audiod in front: the bridge's state, the HAL's and
// the bridge's journals, systemd restarting either, the audiod's route and
// volume methods.
type fakeAudioWorld struct {
	t           *testing.T
	mu          sync.Mutex
	hal, bridge int // their processes
	inCall      bool
	output      string
	muted       bool
	volume      float64 // -1: never set
	// What goes wrong: the audiod never reaches the bridge, the bridge's
	// module is down, the bridge does not set the call on the HAL's next
	// process, its own next process takes nothing over, the audiod does
	// not reach that one.
	noConnect, down, noReset, noTakeOver, noBack bool
	clock                                        func() time.Duration
	journal                                      map[string][][]byte
	asked                                        []string
	log                                          string // the step's audiod's output, which the world adds to
	audiod                                       *exec.Cmd
}

func newFakeAudioWorld(t *testing.T) *fakeAudioWorld {
	return &fakeAudioWorld{t: t, hal: 300, bridge: 400, output: "earpiece", volume: -1, journal: map[string][][]byte{}}
}

// logLine: mu held.
func (w *fakeAudioWorld) logLine(unit string, pid int, msg string) {
	raw, _ := json.Marshal(map[string]string{
		"__MONOTONIC_TIMESTAMP": strconv.FormatInt(int64(w.clock()/time.Microsecond), 10),
		"_PID":                  strconv.Itoa(pid),
		"MESSAGE":               msg,
	})
	w.journal[unit] = append(w.journal[unit], raw)
}

// logRoute logs the route the HAL holds, as halfakeaudio.c does after each
// change; mu held.
func (w *fakeAudioWorld) logRoute() {
	route := "module normal, telephony normal, no patch, 0 configs"
	if w.inCall {
		ports := halAudioPorts[w.output]
		route = "module in call, telephony in call, Telephony Rx -> " + ports[0] + ", " + ports[1] + " -> Telephony Tx, 4 configs"
	}
	if w.muted {
		route += ", mic muted"
	} else {
		route += ", mic unmuted"
	}
	if w.volume < 0 {
		route += ", voice volume unset"
	} else {
		route += fmt.Sprintf(", voice volume %.2f", w.volume)
	}
	w.logLine(halAudioFakeUnit, w.hal, fakeAudioRoute+route)
}

// set changes the call as telephonyd's events have the audiod change it.
func (w *fakeAudioWorld) set(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f()
	w.logRoute()
}

func (w *fakeAudioWorld) kill(pid int, sig syscall.Signal) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if sig != syscall.SIGKILL {
		return fmt.Errorf("killed %d with %v", pid, sig)
	}
	switch pid {
	case w.hal:
		w.hal++
		w.logLine(halAudioUnit, w.bridge, halAudioModuleUp[:len(halAudioModuleUp)-len("up")]+"down")
		w.logLine(halAudioFakeUnit, w.hal, fakeAudioRoute+"module normal, telephony normal, no patch, 0 configs, mic unmuted, voice volume unset")
		go func() {
			time.Sleep(30 * time.Millisecond)
			w.mu.Lock()
			defer w.mu.Unlock()
			w.logLine(halAudioUnit, w.bridge, halAudioModuleUp)
			if !w.noReset {
				w.logRoute()
			}
		}()
	case w.bridge:
		w.bridge++
		go func() {
			time.Sleep(30 * time.Millisecond)
			w.mu.Lock()
			defer w.mu.Unlock()
			if !w.noTakeOver {
				w.logLine(halAudioUnit, w.bridge, halAudioTakeOver+"kept patch 1 from Telephony Rx to Speaker; "+
					"kept patch 2 from Built-In Mic to Telephony Tx")
			}
			if !w.noBack {
				f, err := os.OpenFile(w.log, os.O_WRONLY|os.O_APPEND, 0)
				if err == nil {
					fmt.Fprintf(f, "phone-audiod: phone-hal-audio on %s: connected\n", halAudioPath)
					f.Close()
				}
				w.logRoute()
			}
		}()
	default:
		return fmt.Errorf("killed %d, the HAL is %d and the bridge %d", pid, w.hal, w.bridge)
	}
	return nil
}

func (w *fakeAudioWorld) systemctl(args ...string) ([]byte, []byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	pid := map[string]int{halAudioFakeUnit: w.hal, halAudioUnit: w.bridge}[args[len(args)-1]]
	if pid == 0 {
		return nil, []byte("no such unit"), errors.New("exit status 5")
	}
	return fmt.Appendf(nil, "LoadState=loaded\nActiveState=active\nMainPID=%d\n", pid), nil, nil
}

func (w *fakeAudioWorld) requests() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.asked, "|")
}

// serve answers on a socket: the bridge's state, or the audiod's methods.
func (w *fakeAudioWorld) serve(ln net.Listener, audiod bool) {
	for {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			conn := wire.New(nc)
			defer nc.Close()
			for {
				var m wire.RPC
				if conn.Recv(&m) != nil {
					return
				}
				ok := wire.RPC{ID: m.ID, OK: true}
				w.mu.Lock()
				switch {
				case m.Method == "state" && !audiod:
					ok.Result, _ = json.Marshal(map[string]any{"name": "android.hardware.audio.core.IModule/default", "up": !w.down,
						"arrivals": 1, "deaths": 0})
				case m.Method == svc.AudioState && audiod:
					ok.Result = json.RawMessage("{}")
				case m.Method == svc.AudioRoute && audiod:
					var p struct{ Route string }
					json.Unmarshal(m.Params, &p)
					w.asked = append(w.asked, "route "+p.Route)
					w.output = p.Route
					w.logRoute()
				case m.Method == svc.AudioVolume && audiod:
					var p struct {
						Category, Output string
						Level            float64
					}
					json.Unmarshal(m.Params, &p)
					w.asked = append(w.asked, fmt.Sprintf("volume %s %s %.2f", p.Category, p.Output, p.Level))
					if p.Output == w.output {
						w.volume = p.Level
						w.logRoute()
					}
				default:
					ok = wire.RPC{ID: m.ID, Err: "unknown method " + m.Method}
				}
				w.mu.Unlock()
				conn.Send(ok)
			}
		}()
	}
}

// startFakeAudioWorld points r's steps at w until the test ends.
func startFakeAudioWorld(t *testing.T, w *fakeAudioWorld, r *Runner) {
	t.Helper()
	dir, err := os.MkdirTemp("", "audiohal-")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "hal-audio.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	adir := filepath.Join(r.C.cfg.RunDir, "audiohal")
	if err := os.MkdirAll(adir, 0o700); err != nil {
		t.Fatal(err)
	}
	aln, err := net.Listen("unix", filepath.Join(adir, svc.AudiodSock))
	if err != nil {
		t.Fatal(err)
	}
	// Set before the fake serves, as startFakeSensors does.
	w.log = filepath.Join(r.C.cfg.RunDir, "audiohal-audiod.log")
	t0 := time.Now()
	w.clock = func() time.Duration { return time.Hour + time.Since(t0) }
	go w.serve(ln, false)
	go w.serve(aln, true)
	oldPath, oldKill, oldCmd, oldCtl, oldMono, oldJournal, oldPoll := halAudioPath, halAudioKill, halAudiodCmd, systemctl, monoNow,
		unitJournal, unitPoll
	t.Cleanup(func() {
		halAudioPath, halAudioKill, halAudiodCmd, systemctl, monoNow, unitJournal, unitPoll = oldPath, oldKill, oldCmd, oldCtl, oldMono,
			oldJournal, oldPoll
		ln.Close()
		aln.Close()
		os.RemoveAll(dir)
	})
	halAudioPath, halAudioKill, systemctl, monoNow, unitPoll = path, w.kill, w.systemctl, w.clock, 40*time.Millisecond
	halAudiodCmd = func(c *Core, dir string) *exec.Cmd {
		said := "phone-audiod: phone-hal-audio on " + path + ": connected"
		if w.noConnect {
			said = "phone-audiod: calls: through the audio HAL"
		}
		cmd := exec.Command("sh", "-c", "echo '"+said+"'; exec sleep 60")
		w.mu.Lock()
		w.audiod = cmd
		w.mu.Unlock()
		return cmd
	}
	unitJournal = func(unit string) ([]byte, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		var b []byte
		for _, l := range w.journal[unit] {
			b = append(append(b, l...), '\n')
		}
		return b, nil
	}
	w.mu.Lock()
	w.logRoute()
	w.mu.Unlock()
}

// The case as selftest.script has it, the Shell's call answered, muted
// and hung up by the world in between.
func TestAudioHalSteps(t *testing.T) {
	w := newFakeAudioWorld(t)
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	startFakeAudioWorld(t, w, r)
	step := func(arg string) {
		t.Helper()
		if err := r.audioHalStep(arg); err != nil {
			t.Fatalf("audio-hal %s: %v\n%s", arg, err, out.String())
		}
	}
	step("start 3000")
	step("route idle 3000")
	w.set(func() { w.inCall = true })
	step("route earpiece 3000")
	step("speaker on")
	step("route speaker 3000")
	w.set(func() { w.muted = true })
	step("route speaker muted 3000")
	step("volume speaker 0.4")
	step("route speaker muted 0.40 3000")
	step("kill-hal 3000")
	step("route speaker muted 0.40 3000")
	step("restart-bridge 3000")
	step("route speaker muted 0.40 3000")
	w.set(func() { w.inCall = false })
	step("route idle 3000")
	r.audioHalEnd()
	for _, want := range []string{
		"PHONE-AUDIO-HAL start: phone-audiod (process ",
		"its calls to phone-hal-audio on " + halAudioPath + ", whose module is up (1 arrivals, 0 deaths)",
		"PHONE-AUDIO-HAL route idle: the fake audio HAL (process 300): module normal, telephony normal, no patch, 0 configs, " +
			"mic unmuted, voice volume unset",
		"PHONE-AUDIO-HAL route earpiece: the fake audio HAL (process 300): module in call, telephony in call, " +
			"Telephony Rx -> Earpiece, Built-In Mic -> Telephony Tx, 4 configs, mic unmuted, voice volume unset",
		"PHONE-AUDIO-HAL speaker on: the step's phone-audiod routes the call to the speaker",
		"PHONE-AUDIO-HAL volume speaker 0.40: the step's phone-audiod sets the call volume there",
		"PHONE-AUDIO-HAL route speaker muted 0.40: the fake audio HAL (process 300): module in call, telephony in call, " +
			"Telephony Rx -> Speaker, Built-In Mic -> Telephony Tx, 4 configs, mic muted, voice volume 0.40",
		"PHONE-AUDIO-HAL kill-hal: process 300 → 301, its module up at the bridge ",
		"PHONE-AUDIO-HAL route speaker muted 0.40: the fake audio HAL (process 301): ",
		"PHONE-AUDIO-HAL restart-bridge: process 400 → 401, take-over: kept patch 1 from Telephony Rx to Speaker; " +
			"kept patch 2 from Built-In Mic to Telephony Tx; phone-audiod reached it again; the fake audio HAL ",
		"PHONE-AUDIO-HAL route idle: the fake audio HAL (process 301): module normal",
		"  audio-hal: phone-audiod (process ",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	if got, want := w.requests(), "route speaker|volume call speaker 0.40"; got != want {
		t.Errorf("the step's audiod was asked %q, want %q", got, want)
	}
	if w.audiod.ProcessState == nil {
		t.Error("the step's audiod still runs")
	}
	if r.audioHal != nil {
		t.Error("audio-hal start's audiod outlived the case")
	}
	// The link to the Shell's telephonyd, which its audiod follows.
	if l, err := os.Readlink(filepath.Join(r.C.cfg.RunDir, "audiohal", svc.TelephonydSock)); err != nil ||
		l != filepath.Join(r.C.cfg.RunDir, svc.TelephonydSock) {
		t.Errorf("the step's audiod's telephonyd: %q %v", l, err)
	}
}

// The case's end stops the step's audiod, the case passed or not.
func TestAudioHalCaseEndStopsAudiod(t *testing.T) {
	for _, steps := range []string{"audio-hal start 3000\naudio-hal route idle 3000\n", "audio-hal start 3000\naudio-hal route speaker 100\n"} {
		w := newFakeAudioWorld(t)
		var out strings.Builder
		r := &Runner{C: snapCore(t), Out: &out}
		startFakeAudioWorld(t, w, r)
		r.Run("== audio\nrequire-hal-audio\n" + steps)
		want := "audio PASS"
		if strings.Contains(steps, "speaker") {
			want = "audio FAIL"
		}
		if got := caseLine(r.Cases); got != want {
			t.Errorf("got %s, want %s: %s\n%s", got, want, r.Cases[0].Message, out.String())
		}
		if w.audiod == nil || w.audiod.ProcessState == nil || r.audioHal != nil {
			t.Errorf("%s: the step's audiod outlived the case\n%s", want, out.String())
		}
	}
}

func TestAudioHalFails(t *testing.T) {
	inCall := func(output string, muted bool, volume float64) func(*fakeAudioWorld) {
		return func(w *fakeAudioWorld) {
			w.set(func() { w.inCall, w.output, w.muted, w.volume = true, output, muted, volume })
		}
	}
	for _, c := range []struct {
		name  string
		bend  func(*fakeAudioWorld)
		steps string
		want  string
	}{
		{"another output", inCall("earpiece", false, -1), "audio-hal route speaker 300",
			`audio-hal route speaker: the fake audio HAL (process 300) holds "module in call, telephony in call, ` +
				`Telephony Rx -> Earpiece, Built-In Mic -> Telephony Tx, 4 configs, mic unmuted, voice volume unset"`},
		{"not muted", inCall("speaker", false, -1), "audio-hal route speaker muted 300",
			`audio-hal route speaker muted: the fake audio HAL (process 300) holds "module in call, telephony in call, ` +
				`Telephony Rx -> Speaker, Built-In Mic -> Telephony Tx, 4 configs, mic unmuted, voice volume unset"`},
		{"another volume", inCall("speaker", false, 0.6), "audio-hal route speaker 0.40 300",
			`audio-hal route speaker 0.40: the fake audio HAL (process 300) holds "module in call, telephony in call, ` +
				`Telephony Rx -> Speaker, Built-In Mic -> Telephony Tx, 4 configs, mic unmuted, voice volume 0.60"`},
		{"still in call", inCall("earpiece", false, -1), "audio-hal route idle 300",
			`audio-hal route idle: the fake audio HAL (process 300) holds "module in call`},
		{"no call", nil, "audio-hal route earpiece 300",
			`audio-hal route earpiece: the fake audio HAL (process 300) holds "module normal, telephony normal, no patch`},
		{"the HAL's next process left as it came", func(w *fakeAudioWorld) { inCall("speaker", false, -1)(w); w.noReset = true },
			"audio-hal start 300\naudio-hal kill-hal 300\naudio-hal route speaker 300",
			`audio-hal route speaker: the fake audio HAL (process 301) holds "module normal, telephony normal, no patch, 0 configs, ` +
				`mic unmuted, voice volume unset"`},
		{"nothing taken over", func(w *fakeAudioWorld) { inCall("speaker", false, -1)(w); w.noTakeOver = true },
			"audio-hal start 300\naudio-hal restart-bridge 300",
			`audio-hal restart-bridge: process 401 took nothing over: no line "phone-hal-audio: take-over: " in phone-hal-audio.service's journal`},
		{"the audiod not back", func(w *fakeAudioWorld) { inCall("speaker", false, -1)(w); w.noBack = true },
			"audio-hal start 300\naudio-hal restart-bridge 300", "audio-hal restart-bridge: phone-audiod did not reach process 401; it said: "},
		{"the audiod never at the bridge", func(w *fakeAudioWorld) { w.noConnect = true }, "audio-hal start 300",
			"it has not reached phone-hal-audio; it said: phone-audiod: calls: through the audio HAL"},
		{"the module down", func(w *fakeAudioWorld) { w.down = true }, "audio-hal start 300", ": the fake's module is not up"},
		{"started twice", nil, "audio-hal start 300\naudio-hal start 300", "audio-hal start: started already"},
		{"speaker first", nil, "audio-hal speaker on", "audio-hal speaker on: no audio-hal start before it"},
		{"volume first", nil, "audio-hal volume speaker 0.4", "audio-hal volume speaker: no audio-hal start before it"},
		{"restart first", nil, "audio-hal restart-bridge 300", "audio-hal restart-bridge: no audio-hal start before it"},
		{"no verb", nil, "audio-hal", "usage: audio-hal"},
		{"no route", nil, "audio-hal route", "usage: audio-hal"},
		{"no such output", nil, "audio-hal route loud", "usage: audio-hal"},
		{"a volume over 1", nil, "audio-hal route speaker 1.5", "usage: audio-hal"},
		{"muted after the volume", nil, "audio-hal route speaker 0.40 muted", "usage: audio-hal"},
		{"idle and more", nil, "audio-hal route idle muted", "usage: audio-hal"},
		{"speaker what", nil, "audio-hal speaker loud", "usage: audio-hal"},
		{"volume of nothing", nil, "audio-hal volume speaker", "usage: audio-hal"},
		{"volume of no output", nil, "audio-hal volume ear 0.5", "usage: audio-hal"},
		{"kill when", nil, "audio-hal kill-hal now", "usage: audio-hal"},
	} {
		w := newFakeAudioWorld(t)
		var out strings.Builder
		r := &Runner{C: snapCore(t), Out: &out}
		startFakeAudioWorld(t, w, r)
		if c.bend != nil {
			c.bend(w)
		}
		r.Run("== audio\n" + c.steps + "\n")
		if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "audio FAIL" || !strings.Contains(m, c.want) {
			t.Errorf("%s: got %s: %q, want %q\n%s", c.name, got, m, c.want, out.String())
		}
	}
}

func TestAudioHalSkipsWithoutBridge(t *testing.T) {
	old := halAudioPath
	t.Cleanup(func() { halAudioPath = old })
	halAudioPath = filepath.Join(t.TempDir(), "none.sock")
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== audio\nrequire-hal-audio\naudio-hal start\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "audio SKIP" || !strings.Contains(m, "needs hal-audio: no phone-hal-audio") {
		t.Fatalf("got %s: %s\n%s", got, m, out.String())
	}
}

// The route lines the fake audio HAL logs, as halhost/test/audiohal_test.c
// pins them, are what the step reads: no call, the call on the speaker
// and on the headset muted at 0.40, no call again; a line cut to fit is
// none.
func TestHALRouteLineIsTheFakes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "halhost", "test", "audiohal_test.c"))
	if err != nil {
		t.Fatal(err)
	}
	body := regexp.MustCompile(`(?s)static void test_route_line\(void\)\n\{\n(.*?)\n\}\n`).FindSubmatch(raw)
	if body == nil {
		t.Fatal("no test_route_line in audiohal_test.c")
	}
	var lines []string
	for _, m := range regexp.MustCompile(`CHECK_STR\(line,((?:\s*"[^"]*")+)\);`).FindAllSubmatch(body[1], -1) {
		var s strings.Builder
		for _, lit := range regexp.MustCompile(`"([^"]*)"`).FindAllSubmatch(m[1], -1) {
			s.Write(lit[1])
		}
		lines = append(lines, s.String())
	}
	wants := []halRouteWant{{idle: true, volume: -1}, {output: "speaker", muted: true, volume: 0.4},
		{output: "wired", muted: true, volume: 0.4}, {idle: true, volume: -1}}
	if len(lines) != len(wants)+1 {
		t.Fatalf("test_route_line pins %d lines: %q", len(lines), lines)
	}
	for i, w := range wants {
		h, err := parseHALRoute(lines[i])
		if err != nil || !w.matches(h) {
			t.Errorf("%q: %+v %v, not %s", lines[i], h, err, w)
		}
		for j, other := range wants {
			if other.String() != w.String() && other.matches(h) {
				t.Errorf("%q matches %s too (want %d)", lines[i], other, j)
			}
		}
	}
	if h, err := parseHALRoute(lines[len(wants)]); err == nil {
		t.Errorf("%q read as %+v", lines[len(wants)], h)
	}
}
