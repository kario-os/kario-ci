// phone-charger is charger mode's screen (28-battery.md §10): the
// bootloader started the phone because a charger was plugged in while it
// was off (androidboot.mode=charger), and phone-charger-generator booted
// phone-charger.target instead of the system. It starts the renderer and
// shows that the phone is off, the battery's level, whether it charges,
// the charger and the charge current on a screen of its own (a renderer
// without one: the standby screen); the screen goes off after a few
// seconds and a press of the power key lights it again; holding the key
// starts the system (a reboot, which the bootloader takes as a normal
// start), or on a battery too low for that, once it has charged enough;
// a charger unplugged for a few seconds powers the phone off. With the
// screen off the phone suspends where the Shell would. With --data-locked
// it shows instead that the user data is locked and why (locked.go: the
// file's first line, or with no directory for it phone-datakeys' failure), and
// places emergency calls through phone-telephonyd's socket in --run-dir
// (sos.go), their speaker, volume and tones through phone-audiod's
// (callctl.go), and answers the calls ringing in meanwhile (callback.go);
// with --data-moving, how far the move of the user data into encryption
// at boot is (locked.go).
//
//	phone-charger [--sku sku.json] [--renderer path] [--state-dir dir] [--run-dir dir] [--status file] [--data-locked file | --data-moving file] [--dry-run]
package chargercmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kario-os/kario/hal/backlight"
	"github.com/kario-os/kario/hal/pm"
	"github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/hal/vibrator"
	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/shell"
	"github.com/kario-os/kario/svc"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	exe, _ := os.Executable()
	os.Exit(run(os.Args[1:], os.Stderr, filepath.Dir(filepath.Dir(exe))))
}

// slowPoll: with the screen off the supplies are read this often besides
// their uevents (a uevent the socket dropped is not missed for long).
// readyWait: how long the renderer has to say it is ready.
const (
	slowPoll  = 30 * time.Second
	readyWait = 10 * time.Second
)

// lockedWriter is the log, written by the charger and the renderer's
// error output alike.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func run(args []string, w io.Writer, prefix string) int {
	logw := &lockedWriter{w: w}
	say := func(f string, a ...any) { fmt.Fprintf(logw, "phone-charger: "+f+"\n", a...) }
	fs := flag.NewFlagSet("phone-charger", flag.ContinueOnError)
	fs.SetOutput(logw)
	skuFile := fs.String("sku", filepath.Join(prefix, "share", "phone", "sku.json"), "the board's sku.json")
	rendererPath := fs.String("renderer", filepath.Join(prefix, shell.DefaultRenderer), "the renderer")
	stateDir := fs.String("state-dir", "/var/lib/phone", "the Shell's state (settings.json: language, clock, theme; --data-locked: call and ring volumes, silent mode)")
	runDir := fs.String("run-dir", "/run/phone", "where phone-telephonyd's and phone-audiod's sockets are (--data-locked: emergency calls)")
	statusFile := fs.String("status", "/run/phone/charger", "where the state is written at each change")
	locked := fs.String("data-locked", "", "show that the user data is locked, the reason this file says "+
		"(phone-datakeys' for the Shell's unit; its directory missing, phone-datakeys failed), instead of charger mode's screen")
	moving := fs.String("data-moving", "", "show how far the move of the user data into encryption is, as phone-datakeys "+
		"keeps it in this file, instead of charger mode's screen")
	dry := fs.Bool("dry-run", false, "log the reboot or power-off instead of doing it")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || *locked != "" && *moving != "" {
		return 2
	}
	sku, err := shell.LoadSKUFile(*skuFile)
	if err != nil {
		say("%v", err)
		return 1
	}
	dev, ok := sku.SKUDevice()
	if !ok {
		say("%s describes no screen", *skuFile)
		return 1
	}
	looks := shell.LoadStandby(*stateDir, sku)
	env := append(os.Environ(), "PHONE_LANG="+looks.Lang())
	r, err := startRenderer(*rendererPath, dev, env, logw)
	if err != nil {
		say("renderer: %v", err)
		return 1
	}
	defer r.stop()
	if !r.has("power") {
		say("the renderer (%s) cannot turn the panel off: the screen stays on", r.name)
	}
	var bl backlight.Backlight
	if os.Geteuid() == 0 {
		bl = backlight.Panel(sku.Backlight)
	}
	out := &output{r: r, bl: bl, level: looks.Brightness(), say: say}
	act := func(what string) error {
		if *dry {
			say("dry run: would %s", what)
			return nil
		}
		return exec.Command("systemctl", what).Run()
	}
	if *locked != "" || *moving != "" {
		var why string
		failed := *locked != "" && keysFailed(*locked)
		switch {
		case failed:
			why = keysFailedHow(say)
		case *locked != "":
			if why, err = heldWhy(*locked); err != nil {
				say("%v", err)
			}
		}
		tel := newTelephony(filepath.Join(*runDir, svc.TelephonydSock))
		snd := newAudiod(filepath.Join(*runDir, svc.AudiodSock), tel.events)
		d := &dataLocked{looks: looks, lang: looks.Lang(), screen: out, act: act, log: say, why: why, failed: failed, phone: tel,
			sound: snd, fn: sku.Fn, vols: looks.CallVolumes(), silent: looks.Silent(), ringVol: looks.RingVolume(), moving: *moving}
		if m := vibrator.Open(); m != nil && os.Geteuid() == 0 && *locked != "" {
			d.motor = m
			say("vibration motor %s", m.Name())
		}
		out.ready()
		sup, battery := power.Read()
		d.begin(time.Now(), sup, battery)
		go tel.follow()
		if *locked != "" {
			go snd.follow()
		}
		l := &lockedLoop{d: d, out: out, msgs: r.msgs, tel: tel.events, say: say, status: func() { writeLockedStatus(*statusFile, d, out) },
			probes: make(chan struct{})}
		l.status()
		sdwatch.Watch(l.probe)
		code := l.run()
		if !snd.settle(audiodSettle) {
			say("phone-audiod: the screen's last requests not answered in %s: left", audiodSettle)
		}
		return code
	}

	if !r.has("charger") {
		say("the renderer (%s) does not draw charger mode's screen: showing the standby screen", r.name)
	}
	r.send(map[string]any{"t": "keys", "power_long": holdToStart.Milliseconds(), "power_down": true})
	supplies := make(chan struct{}, 1)
	poll := slowPoll
	if err := power.Watch(func() {
		select {
		case supplies <- struct{}{}:
		default:
		}
	}); err != nil {
		poll = time.Second
		say("no power supply uevents (%v): reading them every %s", err, poll)
	}
	c := &charger{looks: looks, screen: out, own: r.has("charger"), log: say, act: act}
	sl := &dozer{say: say}
	if sys, err := shell.OpenSleep(sku); err != nil {
		sl.off = err.Error()
		say("sleep: off (%v)", err)
	} else {
		sl.sys = sys
		wake := "the power key, the RTC every " + refresh.String()
		if chargers := pm.ChargersWake(); len(chargers) > 0 {
			wake += " and the chargers " + strings.Join(chargers, " ")
		}
		say("sleep: %s %s after the screen goes off; woken by %s", sys.Mode(), sleepAfter, wake)
	}
	out.ready()
	sup, battery := power.Read()
	g, _ := power.ReadGauge()
	c.begin(time.Now(), sup, battery, g)
	l := &loop{c: c, out: out, sl: sl, msgs: r.msgs, supplies: supplies, poll: poll, say: say,
		status: func() { writeStatus(*statusFile, c, out, sl) }, probes: make(chan struct{})}
	l.status()
	sdwatch.Watch(l.probe)
	return l.run()
}

// loop is charger mode's draw/charge loop: a turn for each of the
// renderer's messages, the supplies' uevents and the ticks, each turn
// written to the status file and, the screen off, perhaps a suspend.
type loop struct {
	c        *charger
	out      *output
	sl       *dozer
	msgs     <-chan msg
	supplies <-chan struct{}
	poll     time.Duration
	say      func(string, ...any)
	status   func()
	// probes: systemd's watchdog's (probe).
	probes chan struct{}
}

// run turns until the renderer exits. Between turns it takes the
// watchdog's probes, which put off no tick.
func (l *loop) run() int {
	var tick <-chan time.Time
	for {
		if tick == nil {
			every := l.poll
			switch {
			case l.c.holding() || l.out.settling():
				every = holdStep
			case l.c.busy() || l.out.err != nil || !l.sl.awake():
				every = time.Second
			}
			tick = time.After(every)
		}
		select {
		case <-l.probes:
			continue
		case m, ok := <-l.msgs:
			if !ok {
				l.say("the renderer exited")
				return 1
			}
			l.handle(m)
		case <-l.supplies:
			l.reread()
		case <-tick:
			l.reread()
			l.c.tick(time.Now())
			l.out.retry()
		}
		tick = nil
		l.status()
		if l.sl.due(l.c, l.out, time.Now()) {
			if !l.sl.sleep(l.c, l.out, l.drain) {
				l.say("the renderer exited")
				return 1
			}
			l.reread()
			l.status()
		}
	}
}

// probe waits for the turn in progress to end (at once between turns),
// for systemd's watchdog: a turn held up (a supply's read in a driver that
// does not answer, frames the renderer no longer takes, a systemctl that
// does not return) holds it up. A suspend holds it up as well, while
// systemd's timeout, on the monotonic clock, stands still.
func (l *loop) probe() { l.probes <- struct{}{} }

func (l *loop) handle(m msg) {
	switch {
	case m.T == "key" && m.Key == "power" && m.Down:
		if m.Ms > 0 {
			l.say("power key: down (%d ms before the renderer read it)", m.Ms)
		} else {
			l.say("power key: down")
		}
		l.c.press(time.Now(), time.Duration(m.Ms)*time.Millisecond)
	case m.T == "key" && m.Key == "power":
		took := ""
		if m.Ms > 0 {
			took = fmt.Sprintf(" (%d ms)", m.Ms)
		}
		l.say("power key: %s%s", map[bool]string{true: "held", false: "pressed"}[m.Long], took)
		l.c.key(time.Now(), m.Long)
	case m.T == "power" && m.On != nil:
		l.out.answered(*m.On, m.Err, m.Warn)
	}
}

func (l *loop) reread() {
	sup, battery := power.Read()
	g, _ := power.ReadGauge()
	l.c.supply(time.Now(), sup, battery, g)
}

func (l *loop) drain() bool {
	for {
		select {
		case m, ok := <-l.msgs:
			if !ok {
				return false
			}
			l.handle(m)
		case <-l.supplies:
			l.reread()
		default:
			return true
		}
	}
}

// panelSettle: the panel comes on again this long after it went off to
// be turned off and on (the Shell's panelSettle: a DSI panel switched
// faster than its power sequence settles can stay dark).
const panelSettle = 250 * time.Millisecond

// output is the screen on the renderer: frames as they change, the panel
// turned one change at a time (the next once the renderer answered), the
// backlight off before the panel goes off and lit once it says it is on,
// as the Shell does it (shell/screen.go).
type output struct {
	r     *renderer
	bl    backlight.Backlight
	level int
	say   func(string, ...any)

	last  []byte
	want  bool
	panel bool
	// asking: a change was asked for (asked: on or off) and not answered;
	// err: why the last one failed (asked again at the next tick).
	asking, asked bool
	err           error
	// recycle: the panel came on with a warning (phone-paint: no page flip
	// completed, as a command-mode DSI panel that did not come up after a
	// suspend, shell/screen.go's panelAnswered) and goes off, to come on
	// again from onAt; recycled: once each time the screen lights.
	recycle, recycled bool
	onAt              time.Time
}

// ready: the renderer started with the panel on.
func (o *output) ready() {
	o.want, o.panel = true, true
	o.light()
}

func (o *output) Frame(f shell.Frame) {
	raw, err := json.Marshal(f)
	if err != nil || string(raw) == string(o.last) {
		return
	}
	o.last = raw
	o.r.sendRaw(raw)
}

func (o *output) Screen(on bool) {
	if on && !o.want {
		o.recycled = false
	}
	if !on {
		o.recycle = false
	}
	o.want = on
	o.sync()
}

func (o *output) sync() {
	want := o.want && !o.recycle
	if o.asking || want == o.panel || !o.r.has("power") || want && time.Now().Before(o.onAt) {
		return
	}
	if !want && o.bl != nil {
		_ = o.bl.Power(false)
	}
	o.asking, o.asked = true, want
	o.r.send(map[string]any{"t": "power", "on": want})
}

func (o *output) answered(on bool, why, warn string) {
	asked := o.asked
	o.asking, o.panel = false, on
	o.err = nil
	switch {
	case on && asked && o.want && warn != "" && !o.recycled:
		o.recycle, o.recycled = true, true
		o.say("panel: on, but %s; turning it off and on again", warn)
	case on != asked && why != "":
		o.err = errors.New(why)
		o.say("panel: could not turn it %s: %s", onOff(asked), why)
	}
	if !on && o.recycle {
		o.recycle, o.onAt = false, time.Now().Add(panelSettle)
	}
	if on && o.want && !o.recycle {
		o.light()
	}
	o.sync()
}

// settled: the panel is as the charger wants it, nothing asked and not
// answered (the backlight is off before a suspend).
func (o *output) settled() bool { return !o.asking && o.err == nil && o.panel == o.want }

// settling: the panel waits for onAt to come on again.
func (o *output) settling() bool {
	return o.want && !o.panel && !o.asking && time.Now().Before(o.onAt)
}

// retry asks once more for a change that failed, or that waited.
func (o *output) retry() {
	if o.err != nil && !o.asking {
		o.err = nil
	}
	o.sync()
}

func (o *output) light() {
	if o.bl == nil {
		return
	}
	if err := o.bl.Set(o.level); err != nil {
		o.say("backlight: %v", err)
	}
	_ = o.bl.Power(true)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// writeStatus is the state, for a look from a shell over USB or serial
// and for the emulator's test (yocto/qemu-charger.sh).
func writeStatus(path string, c *charger, o *output, d *dozer) {
	st := map[string]any{"screen": onOff(c.on), "panel": onOff(o.panel), "battery": c.battery, "level": c.sup.Level,
		"charging": c.sup.Charging, "line": c.line(), "leaving": c.leaving, "status": c.gauge.Status,
		"too_low": c.tooLow(), "pending": c.pending, "holding": c.holding(), "sleep": d.state(), "sleeps": d.sleeps, "awake": d.why}
	if c.gauge.HasCurrent {
		st["current_ua"] = c.gauge.Current
	}
	if c.own {
		st["look"], st["head"] = "charger", c.head()
	} else {
		st["look"] = "standby"
	}
	writeJSON(path, st)
}

// writeJSON writes st to path whole (a reader never sees half of it).
func writeJSON(path string, st map[string]any) {
	raw, _ := json.Marshal(st)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	tmp := path + ".tmp"
	if os.WriteFile(tmp, append(raw, '\n'), 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}

// msg is what the renderer says, of what the charger reads.
type msg struct {
	T        string   `json:"t"`
	Key      string   `json:"key,omitempty"`
	Text     string   `json:"text,omitempty"`
	Retype   bool     `json:"retype,omitempty"`
	Long     bool     `json:"long,omitempty"`
	Down     bool     `json:"down,omitempty"`
	Ms       int64    `json:"ms,omitempty"`
	On       *bool    `json:"on,omitempty"`
	Err      string   `json:"err,omitempty"`
	Warn     string   `json:"warn,omitempty"`
	Proto    string   `json:"proto,omitempty"`
	Position string   `json:"position,omitempty"`
	Features []string `json:"features,omitempty"`
	Renderer *struct {
		Name string `json:"name"`
	} `json:"renderer,omitempty"`
}

// renderer is the renderer process (23-renderer-protocol.md), spoken to
// as the Shell does, without the side socket (no shared memory surfaces).
type renderer struct {
	cmd      *exec.Cmd
	in       io.WriteCloser
	msgs     chan msg
	name     string
	features []string
}

func startRenderer(path string, dev shell.Device, env []string, logw io.Writer) (*renderer, error) {
	cmd := exec.Command(path)
	cmd.Env = env
	cmd.Stderr = logw
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	r := &renderer{cmd: cmd, in: in, msgs: make(chan msg, 16)}
	go func() {
		defer close(r.msgs)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() {
			var m msg
			if json.Unmarshal(sc.Bytes(), &m) == nil {
				r.msgs <- m
			}
		}
	}()
	r.send(map[string]any{"t": "hello", "device": dev, "proto": shell.RendererProto})
	timeout := time.After(readyWait)
	for {
		select {
		case m, ok := <-r.msgs:
			if !ok {
				_ = cmd.Wait()
				return nil, errors.New("it exited during start")
			}
			if m.T != "ready" {
				continue
			}
			if !sameMajor(m.Proto, shell.RendererProto) {
				r.stop()
				return nil, fmt.Errorf("it speaks %q, phone-charger %s", m.Proto, shell.RendererProto)
			}
			r.features, r.name = m.Features, path
			if m.Renderer != nil && m.Renderer.Name != "" {
				r.name = m.Renderer.Name
			}
			return r, nil
		case <-timeout:
			r.stop()
			return nil, errors.New("it did not become ready")
		}
	}
}

// sameMajor: two "phone.frame/<major>[.<minor>]" of one major.
func sameMajor(a, b string) bool {
	major := func(p string) string {
		v, ok := strings.CutPrefix(p, "phone.frame/")
		if !ok {
			return ""
		}
		v, _, _ = strings.Cut(v, ".")
		return v
	}
	return major(a) != "" && major(a) == major(b)
}

func (r *renderer) has(feature string) bool {
	for _, f := range r.features {
		if f == feature {
			return true
		}
	}
	return false
}

func (r *renderer) send(m map[string]any) {
	raw, _ := json.Marshal(m)
	r.sendRaw(raw)
}

func (r *renderer) sendRaw(raw []byte) {
	_, _ = r.in.Write(append(raw, '\n'))
}

func (r *renderer) stop() {
	_ = r.in.Close()
	_ = r.cmd.Process.Kill()
	_ = r.cmd.Wait()
}
