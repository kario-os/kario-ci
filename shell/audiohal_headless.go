package shell

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/subproc"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The audio HAL's bridge (halhost/src/audiobridge.c,
// docs/24-sku-framework.md §8.10.4) on the emulator: phone-hal-audio, to
// which phone-audiod takes a cellular call's route (--hal-call), in front
// of the fake audio HAL phone-hal-fake-audio registers on the HAL host's
// binder. The fake logs the route it holds after each call that changes
// it (halhost/src/halfakeaudio.c), which the step reads.
const (
	halAudioUnit     = "phone-hal-audio.service"
	halAudioFakeUnit = "phone-hal-fake-audio.service"
	fakeAudioRoute   = "phone-hal-fake-audio: route: "
	halAudioTakeOver = "phone-hal-audio: take-over: "
	halAudioModuleUp = "phone-hal-audio: android.hardware.audio.core.IModule/default up"
)

// halAudioPath, halAudioKill and halAudiodCmd: tests point them elsewhere.
var (
	halAudioPath = "/run/phone/hal-audio.sock"
	halAudioKill = syscall.Kill
	// halAudiodCmd is the step's own phone-audiod in run directory dir:
	// its calls to the bridge, no sound card (the Shell's own audiod plays
	// the call's sound).
	halAudiodCmd = func(c *Core, dir string) *exec.Cmd {
		return exec.Command(filepath.Join(filepath.Dir(c.devProgram()), "phone-audiod"),
			"--run-dir", dir, "--sink", "null", "--hal-call", halAudioPath)
	}
)

// halAudioPorts are the fake audio HAL's ports (halhost/src/fakeaudio.c)
// a call on each output plays to and records from.
var halAudioPorts = map[string][2]string{
	"earpiece": {"Earpiece", "Built-In Mic"},
	"speaker":  {"Speaker", "Built-In Mic"},
	"wired":    {"Wired Headset", "Wired Headset Mic"},
}

// halAudioOff says why there is no bridge with the fake audio HAL behind
// it to test, "" when there is one.
func (r *Runner) halAudioOff() string {
	if _, err := os.Stat(halAudioPath); err != nil {
		return "no phone-hal-audio: " + err.Error()
	}
	if _, err := unitPID(halAudioFakeUnit); err != nil {
		return err.Error()
	}
	cmd := halAudiodCmd(r.C, r.C.cfg.RunDir)
	if cmd.Err != nil {
		return cmd.Err.Error()
	}
	if _, err := os.Stat(cmd.Path); err != nil {
		return "no phone-audiod: " + err.Error()
	}
	return ""
}

// audioHal is the phone-audiod audio-hal start started, until the case's
// end: done closes once it has exited, err then says how.
type audioHal struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
	dir  string // its run directory
	log  string // its output
}

func (a *audioHal) gone() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

// connects is how often it said it reached the bridge (programs/audiod's
// halBack).
func (a *audioHal) connects() int {
	raw, _ := os.ReadFile(a.log)
	return strings.Count(string(raw), "phone-audiod: phone-hal-audio on "+halAudioPath+": connected")
}

// said is the end of its output.
func (a *audioHal) said() string {
	raw, _ := os.ReadFile(a.log)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	return strings.Join(lines[max(0, len(lines)-5):], " | ")
}

// halRoute is a route the fake audio HAL logs: "module in call, telephony
// in call, Telephony Rx -> Speaker, Built-In Mic -> Telephony Tx, 4
// configs, mic muted, voice volume 0.40" (fakeaudio_route).
type halRoute struct {
	module, telephony string
	patches           []string
	configs           int
	muted             bool
	volume            float64 // -1: never set
}

func parseHALRoute(line string) (halRoute, error) {
	bad := fmt.Errorf("not a route: %q", line)
	parts := strings.Split(line, ", ")
	n := len(parts)
	if n < 6 {
		return halRoute{}, bad
	}
	var h halRoute
	var ok bool
	if h.module, ok = strings.CutPrefix(parts[0], "module "); !ok {
		return halRoute{}, bad
	}
	if h.telephony, ok = strings.CutPrefix(parts[1], "telephony "); !ok {
		return halRoute{}, bad
	}
	vol, ok := strings.CutPrefix(parts[n-1], "voice volume ")
	if !ok {
		return halRoute{}, bad
	}
	h.volume = -1
	if vol != "unset" {
		v, err := strconv.ParseFloat(vol, 64)
		if err != nil {
			return halRoute{}, bad
		}
		h.volume = v
	}
	switch parts[n-2] {
	case "mic muted":
		h.muted = true
	case "mic unmuted":
	default:
		return halRoute{}, bad
	}
	cfg, ok := strings.CutSuffix(parts[n-3], " configs")
	c, err := strconv.Atoi(cfg)
	if !ok || err != nil {
		return halRoute{}, bad
	}
	h.configs = c
	mid := parts[2 : n-3]
	if len(mid) == 1 && mid[0] == "no patch" {
		return h, nil
	}
	for _, p := range mid {
		if !strings.Contains(p, " -> ") {
			return halRoute{}, bad
		}
		h.patches = append(h.patches, p)
	}
	return h, nil
}

// halRouteWant is what audio-hal route asks of the fake's route: no call,
// or the call on output, its mic muted or not, its voice volume (-1: any).
type halRouteWant struct {
	idle   bool
	output string
	muted  bool
	volume float64
}

func (w halRouteWant) String() string {
	if w.idle {
		return "idle"
	}
	s := w.output
	if w.muted {
		s += " muted"
	}
	if w.volume >= 0 {
		s += fmt.Sprintf(" %.2f", w.volume)
	}
	return s
}

// matches: no call is both modes normal and nothing patched or
// configured; a call is both modes in call, the telephony ports patched to
// the output's (in either order), the mic muted as asked.
func (w halRouteWant) matches(h halRoute) bool {
	if w.idle {
		return h.module == "normal" && h.telephony == "normal" && len(h.patches) == 0 && h.configs == 0
	}
	ports := halAudioPorts[w.output]
	want := []string{"Telephony Rx -> " + ports[0], ports[1] + " -> Telephony Tx"}
	slices.Sort(want)
	return h.module == "in call" && h.telephony == "in call" && slices.Equal(slices.Sorted(slices.Values(h.patches)), want) &&
		h.muted == w.muted && (w.volume < 0 || math.Abs(h.volume-w.volume) < 0.005)
}

// parseRouteWant takes route's words: idle | <output> [muted] [<volume>],
// then [ms]; a volume has a decimal point (0.40), a wait none.
func parseRouteWant(f []string) (halRouteWant, int, error) {
	ms := 15000
	if n := len(f); n > 1 {
		if v, err := strconv.Atoi(f[n-1]); err == nil {
			if v <= 0 {
				return halRouteWant{}, 0, errors.New(audioHalUsage)
			}
			f, ms = f[:n-1], v
		}
	}
	w := halRouteWant{volume: -1}
	if len(f) == 1 && f[0] == "idle" {
		w.idle = true
		return w, ms, nil
	}
	if len(f) == 0 {
		return halRouteWant{}, 0, errors.New(audioHalUsage)
	}
	if _, ok := halAudioPorts[f[0]]; !ok {
		return halRouteWant{}, 0, errors.New(audioHalUsage)
	}
	w.output, f = f[0], f[1:]
	if len(f) > 0 && f[0] == "muted" {
		w.muted, f = true, f[1:]
	}
	if len(f) > 0 {
		v, err := strconv.ParseFloat(f[0], 64)
		if err != nil || !strings.Contains(f[0], ".") || v < 0 || v > 1 {
			return halRouteWant{}, 0, errors.New(audioHalUsage)
		}
		w.volume, f = v, f[1:]
	}
	if len(f) > 0 {
		return halRouteWant{}, 0, errors.New(audioHalUsage)
	}
	return w, ms, nil
}

const audioHalUsage = "usage: audio-hal start [ms] | route idle|<output> [muted] [<volume>] [ms] | speaker on|off | " +
	"volume <output> <level> | kill-hal [ms] | restart-bridge [ms]"

// audioHalStep is the step audio-hal:
//
//	audio-hal start [ms]           start a phone-audiod of the step's own, its calls to phone-hal-audio (--hal-call), its
//	                               telephonyd the Shell's; wait until it serves, has reached the bridge, and the bridge
//	                               has the fake's module up
//	audio-hal route idle | <output> [muted] [<volume>] [ms]   the fake audio HAL's last route is no call, or the call on
//	                               that output (earpiece, speaker, wired), the mic muted or not, at that voice volume
//	audio-hal speaker on|off       the step's audiod routes the call to the speaker or the earpiece (its route method)
//	audio-hal volume <output> <level>   the step's audiod sets the call volume of that output (its volume method)
//	audio-hal kill-hal [ms]        SIGKILL the fake audio HAL; systemd's next process comes up at the bridge
//	audio-hal restart-bridge [ms]  SIGKILL phone-hal-audio; systemd's next process takes over what the HAL holds, and
//	                               the step's audiod reaches it again and the call is set anew
func (r *Runner) audioHalStep(arg string) error {
	f := strings.Fields(arg)
	if len(f) == 0 {
		return errors.New(audioHalUsage)
	}
	verb, rest := f[0], f[1:]
	switch verb {
	case "start", "kill-hal", "restart-bridge":
		ms := 15000
		if len(rest) > 1 {
			return errors.New(audioHalUsage)
		}
		if len(rest) == 1 {
			n, err := strconv.Atoi(rest[0])
			if err != nil || n <= 0 {
				return errors.New(audioHalUsage)
			}
			ms = n
		}
		switch verb {
		case "start":
			return r.audioHalStart(ms)
		case "kill-hal":
			return r.audioHalKillHAL(ms)
		}
		return r.audioHalRestartBridge(ms)
	case "route":
		w, ms, err := parseRouteWant(rest)
		if err != nil {
			return err
		}
		return r.audioHalRoute(w, ms)
	case "speaker":
		if len(rest) == 1 && (rest[0] == "on" || rest[0] == "off") {
			return r.audioHalSpeaker(rest[0] == "on")
		}
	case "volume":
		if len(rest) != 2 {
			break
		}
		v, err := strconv.ParseFloat(rest[1], 64)
		if _, ok := halAudioPorts[rest[0]]; ok && err == nil && v >= 0 && v <= 1 {
			return r.audioHalVolume(rest[0], v)
		}
	}
	return errors.New(audioHalUsage)
}

// halAudioCall makes one call on a service's socket, answered within 2 s
// (times the run's scale).
func (r *Runner) halAudioCall(sock, method string, params, out any) error {
	c, err := wire.Dial(sock)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.CallTimeout(method, params, out, time.Duration(2000*max(1, r.Scale))*time.Millisecond)
}

// audioHalStart starts the step's phone-audiod in a run directory of its
// own beside the Shell's, which reaches the Shell's telephonyd through a
// link: it follows the Shell's calls as the phone's audiod does.
func (r *Runner) audioHalStart(ms int) error {
	if r.audioHal != nil {
		return errors.New("audio-hal start: started already")
	}
	run := r.C.cfg.RunDir
	dir := filepath.Join(run, "audiohal")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("audio-hal start: %w", err)
	}
	tel := filepath.Join(dir, svc.TelephonydSock)
	_ = os.Remove(tel)
	if err := os.Symlink(filepath.Join(run, svc.TelephonydSock), tel); err != nil {
		return fmt.Errorf("audio-hal start: %w", err)
	}
	logPath := filepath.Join(run, "audiohal-audiod.log")
	out, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("audio-hal start: %w", err)
	}
	cmd := halAudiodCmd(r.C, dir)
	cmd.Stdout, cmd.Stderr = out, out
	// systemd's variables are the Shell's unit's, of no use to another
	// process.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "NOTIFY_SOCKET=") || strings.HasPrefix(kv, "WATCHDOG_") || strings.HasPrefix(kv, "LISTEN_")
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	err = subproc.Start(cmd)
	out.Close()
	if err != nil {
		return fmt.Errorf("audio-hal start: %w", err)
	}
	a := &audioHal{cmd: cmd, done: make(chan struct{}), dir: dir, log: logPath}
	go func() {
		a.err = cmd.Wait()
		close(a.done)
	}()
	r.audioHal = a
	var last error = errors.New("no answer")
	if _, ok := r.waitFor(pollEvery(100*time.Millisecond, func() bool {
		if a.gone() {
			return true
		}
		if a.connects() == 0 {
			last = errors.New("it has not reached phone-hal-audio")
			return false
		}
		last = r.halAudioCall(filepath.Join(dir, svc.AudiodSock), svc.AudioState, nil, nil)
		return last == nil
	}), ms); !ok || a.gone() {
		if a.gone() {
			last = fmt.Errorf("it ended: %v", a.err)
		}
		return fmt.Errorf("audio-hal start: phone-audiod (process %d): %v; it said: %s", cmd.Process.Pid, last, a.said())
	}
	var st struct {
		Up               bool
		Arrivals, Deaths int
	}
	if _, ok := r.waitFor(pollEvery(unitPoll/4, func() bool {
		last = r.halAudioCall(halAudioPath, "state", nil, &st)
		return last == nil && st.Up
	}), ms); !ok {
		if last == nil {
			last = errors.New("the fake's module is not up")
		}
		return fmt.Errorf("audio-hal start: phone-hal-audio on %s: %v", halAudioPath, last)
	}
	fmt.Fprintf(r.Out, "PHONE-AUDIO-HAL start: phone-audiod (process %d) on %s, its calls to phone-hal-audio on %s, "+
		"whose module is up (%d arrivals, %d deaths)\n", cmd.Process.Pid, dir, halAudioPath, st.Arrivals, st.Deaths)
	return nil
}

// fakeAudioLast is the fake audio HAL's process and the last route it
// logged (none: an empty msg).
func fakeAudioLast() (int, journalEntry, error) {
	var last journalEntry
	pid, err := unitPID(halAudioFakeUnit)
	if err != nil {
		return 0, last, err
	}
	out, err := unitJournal(halAudioFakeUnit)
	if err != nil {
		return pid, last, fmt.Errorf("%s: journalctl: %w", halAudioFakeUnit, err)
	}
	for _, e := range journalLines(out) {
		if e.pid == pid && strings.HasPrefix(e.msg, fakeAudioRoute) {
			last = e
		}
	}
	return pid, last, nil
}

// audioHalRoute waits until the fake audio HAL's process now has last
// logged the route asked for.
func (r *Runner) audioHalRoute(w halRouteWant, ms int) error {
	var pid int
	var last journalEntry
	var err error
	if _, ok := r.waitFor(pollEvery(unitPoll/4, func() bool {
		if pid, last, err = fakeAudioLast(); err != nil || last.msg == "" {
			return false
		}
		var h halRoute
		if h, err = parseHALRoute(strings.TrimPrefix(last.msg, fakeAudioRoute)); err != nil {
			return false
		}
		return w.matches(h)
	}), ms); !ok {
		switch {
		case err != nil:
			return fmt.Errorf("audio-hal route %s: %w", w, err)
		case last.msg == "":
			return fmt.Errorf("audio-hal route %s: the fake audio HAL (process %d) logged no route", w, pid)
		}
		return fmt.Errorf("audio-hal route %s: the fake audio HAL (process %d) holds %q", w, pid, strings.TrimPrefix(last.msg, fakeAudioRoute))
	}
	fmt.Fprintf(r.Out, "PHONE-AUDIO-HAL route %s: the fake audio HAL (process %d): %s\n", w, pid, strings.TrimPrefix(last.msg, fakeAudioRoute))
	return nil
}

// audiodCall makes one call on the step's phone-audiod.
func (r *Runner) audiodCall(method string, params any) error {
	a := r.audioHal
	if a == nil {
		return errors.New("no audio-hal start before it")
	}
	return r.halAudioCall(filepath.Join(a.dir, svc.AudiodSock), method, params, nil)
}

// audioHalSpeaker routes the call as the phone app's speaker key has the
// Shell's audiod route it.
func (r *Runner) audioHalSpeaker(on bool) error {
	route, word := ui.RouteEarpiece, "off"
	if on {
		route, word = ui.RouteSpeaker, "on"
	}
	if err := r.audiodCall(svc.AudioRoute, map[string]string{"route": route}); err != nil {
		return fmt.Errorf("audio-hal speaker %s: %w", word, err)
	}
	fmt.Fprintf(r.Out, "PHONE-AUDIO-HAL speaker %s: the step's phone-audiod routes the call to the %s\n", word, route)
	return nil
}

// audioHalVolume sets an output's call volume as the volume keys in a call
// have the Shell's audiod set it.
func (r *Runner) audioHalVolume(output string, level float64) error {
	if err := r.audiodCall(svc.AudioVolume, map[string]any{"category": audio.Call, "level": level, "output": output}); err != nil {
		return fmt.Errorf("audio-hal volume %s: %w", output, err)
	}
	fmt.Fprintf(r.Out, "PHONE-AUDIO-HAL volume %s %.2f: the step's phone-audiod sets the call volume there\n", output, level)
	return nil
}

// halAudioLine waits for a line of unit's journal holding text, logged at
// or after since (monotonic) by process pid (any: 0).
func (r *Runner) halAudioLine(unit, text string, since time.Duration, pid, ms int) (journalEntry, error) {
	var found journalEntry
	var jerr error
	if _, ok := r.waitFor(pollEvery(unitPoll/4, func() bool {
		var out []byte
		if out, jerr = unitJournal(unit); jerr != nil {
			return false
		}
		for _, e := range journalLines(out) {
			if e.at >= since && (pid == 0 || e.pid == pid) && strings.Contains(e.msg, text) {
				found = e
				return true
			}
		}
		return false
	}), ms); !ok {
		if jerr != nil {
			return found, fmt.Errorf("%s: journalctl: %w", unit, jerr)
		}
		return found, fmt.Errorf("no line %q in %s's journal", text, unit)
	}
	return found, nil
}

// halAudioRestarted SIGKILLs unit's process, as a crash would end it, and
// waits for systemd's next one.
func (r *Runner) halAudioRestarted(unit string, ms int) (old, pid int, mark time.Duration, err error) {
	if old, err = unitPID(unit); err != nil {
		return 0, 0, 0, err
	}
	mark = monoNow()
	if err = halAudioKill(old, syscall.SIGKILL); err != nil {
		return old, 0, mark, fmt.Errorf("%s (process %d): %w", unit, old, err)
	}
	if _, ok := r.waitFor(pollEvery(unitPoll/4, func() bool {
		pid, _ = unitPID(unit)
		return pid != 0 && pid != old
	}), ms); !ok {
		return old, 0, mark, fmt.Errorf("systemd did not start %s again after process %d", unit, old)
	}
	return old, pid, mark, nil
}

// audioHalKillHAL ends the fake audio HAL as a crash would; the bridge
// sees systemd's next process register its module, and sets the call on
// it in full (audio-hal route then).
func (r *Runner) audioHalKillHAL(ms int) error {
	old, pid, mark, err := r.halAudioRestarted(halAudioFakeUnit, ms)
	if err != nil {
		return fmt.Errorf("audio-hal kill-hal: %w", err)
	}
	e, err := r.halAudioLine(halAudioUnit, halAudioModuleUp, mark, 0, ms)
	if err != nil {
		return fmt.Errorf("audio-hal kill-hal: the bridge did not see process %d's module: %w", pid, err)
	}
	fmt.Fprintf(r.Out, "PHONE-AUDIO-HAL kill-hal: process %d → %d, its module up at the bridge %.1fs after the kill\n", old, pid,
		(e.at - mark).Seconds())
	return nil
}

// audioHalRestartBridge ends phone-hal-audio as a crash would, mid-call:
// systemd's next process reads what the HAL holds of the call and takes
// it over, the step's audiod reaches it again and sends it the call, which
// it sets on the HAL (audio-hal route then).
func (r *Runner) audioHalRestartBridge(ms int) error {
	a := r.audioHal
	if a == nil {
		return errors.New("audio-hal restart-bridge: no audio-hal start before it")
	}
	before := a.connects()
	old, pid, mark, err := r.halAudioRestarted(halAudioUnit, ms)
	if err != nil {
		return fmt.Errorf("audio-hal restart-bridge: %w", err)
	}
	took, err := r.halAudioLine(halAudioUnit, halAudioTakeOver, mark, pid, ms)
	if err != nil {
		return fmt.Errorf("audio-hal restart-bridge: process %d took nothing over: %w", pid, err)
	}
	if _, ok := r.waitFor(pollEvery(100*time.Millisecond, func() bool { return a.connects() > before || a.gone() }), ms); !ok || a.gone() {
		return fmt.Errorf("audio-hal restart-bridge: phone-audiod did not reach process %d; it said: %s", pid, a.said())
	}
	set, err := r.halAudioLine(halAudioFakeUnit, fakeAudioRoute, mark, 0, ms)
	if err != nil {
		return fmt.Errorf("audio-hal restart-bridge: process %d set nothing on the fake audio HAL: %w", pid, err)
	}
	fmt.Fprintf(r.Out, "PHONE-AUDIO-HAL restart-bridge: process %d → %d, %s; phone-audiod reached it again; "+
		"the fake audio HAL %.1fs after the kill: %s\n", old, pid, strings.TrimPrefix(took.msg, "phone-hal-audio: "),
		(set.at - mark).Seconds(), strings.TrimPrefix(set.msg, fakeAudioRoute))
	return nil
}

// audioHalEnd stops the step's phone-audiod at the case's end, so that no
// other case's calls go through it.
func (r *Runner) audioHalEnd() {
	a := r.audioHal
	if a == nil {
		return
	}
	r.audioHal = nil
	_ = a.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-a.done:
	case <-time.After(5 * time.Second):
		_ = a.cmd.Process.Kill()
		<-a.done
	}
	fmt.Fprintf(r.Out, "  audio-hal: phone-audiod (process %d) stopped at the end of the case: %v\n", a.cmd.Process.Pid, a.err)
}
