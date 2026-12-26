package chargercmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/hal/vibrator"
	"github.com/kario-os/kario/shell"
	"github.com/kario-os/kario/ui"
)

// The data locked screen (--data-locked, phone-datalocked.service): on a
// board whose user data is encrypted phone-datakeys held the Shell back, a
// directory it uses not being as the list has it, or failed, and nothing
// else would light the panel (43-phone-partitions.md §11.6). It says that
// the data is locked, why (the first problem phone-datakeys wrote in the
// file it left for the Shell's unit; where it failed, which leaves no
// held directory, that the data key program failed and how, in systemd's
// words) and what to do, and restarts the phone or powers it
// off on the keys as rescue mode's screen takes them: ↑ ↓ (the volume
// keys too) move, OK or the power key chooses; emergency calls go out
// from it (sos.go). Of the state directory it reads only what charger
// mode reads (shell.Standby: the Shell's settings.json, the defaults
// where it is locked).
//
// With --data-moving (phone-datamoving.service) the same screen says
// instead how far phone-datakeys' move of the user data into encryption
// is, before the Shell starts (§11.9): N of M folders, from the file
// phone-datakeys keeps (datacrypt.MovingFile), read again at each tick;
// no choices, a key only lights it.

// lockedScreenTime: the screen goes off this long after the last key;
// a key lights it again, and does nothing else.
const lockedScreenTime = time.Minute

// lockedActs are the screen's choices, in the order shown; the first is
// focused at the start, so that a press of the power key restarts.
var lockedActs = []string{actReboot, actPoweroff, actSOS}

// heldWhy is the first problem phone-datakeys wrote in the file it left
// for a unit it held back (datacrypt.Hold: "<directory>: <problem>"), ""
// where there is none to read.
func heldWhy(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(string(raw), "\n")
	return strings.TrimSpace(first), nil
}

// keysUnit is phone-datakeys' unit.
const keysUnit = "phone-datakeys.service"

// keysFailed: phone-datakeys did not end a start at this boot, for it
// leaves the directory of held, the file it leaves for a unit it holds
// back, at the end of every one that succeeds (datacrypt.HeldDir).
func keysFailed(held string) bool {
	_, err := os.Stat(filepath.Dir(held))
	return errors.Is(err, fs.ErrNotExist)
}

// showUnit is unit's properties as systemctl show gives them (a test's in
// its place).
var showUnit = func(unit string, props ...string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "show", "--property="+strings.Join(props, ","), unit).Output()
	if err != nil {
		return nil, fmt.Errorf("systemctl show %s: %w", unit, err)
	}
	got := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			got[k] = v
		}
	}
	return got, nil
}

// failedHow is how a unit failed in systemd's words: its result, and how
// its main process ended (ExecMainCode, siginfo's CLD_EXITED with its exit
// status, CLD_KILLED or CLD_DUMPED with the signal); "not started" where
// none ran (a unit it requires failed), "" where systemd says nothing.
func failedHow(p map[string]string) string {
	result := p["Result"]
	status, _ := strconv.Atoi(p["ExecMainStatus"])
	signal := unix.SignalName(syscall.Signal(status))
	if signal == "" {
		signal = "signal " + p["ExecMainStatus"]
	}
	switch code := p["ExecMainCode"]; {
	case code == "1":
		return result + ", status " + p["ExecMainStatus"]
	case code == "2", code == "3":
		return result + ", " + signal
	case result == "success":
		return "not started"
	}
	return result
}

// keysFailedHow is phone-datakeys' unit's failedHow, "" where systemd did
// not answer (said).
func keysFailedHow(say func(string, ...any)) string {
	p, err := showUnit(keysUnit, "Result", "ExecMainCode", "ExecMainStatus")
	if err != nil {
		say("%v", err)
		return ""
	}
	return failedHow(p)
}

// dataLocked is the data locked screen's state; its methods are the
// events, the caller brings the time.
type dataLocked struct {
	looks  looks
	lang   string
	screen screen
	// act starts a way out (actReboot, actPoweroff); an error leaves the
	// screen as it was, so that the next press tries again.
	act func(what string) error
	log func(format string, a ...any)
	// why is heldWhy's ("" none); failed: phone-datakeys failed, why its
	// failedHow.
	why    string
	failed bool
	// moving: --data-moving's file ("" the data locked screen); progress:
	// what it said last.
	moving   string
	progress datacrypt.Progress
	// focus: the choice focused (lockedActs' index); -1, none, the top of
	// the page in view (a small screen shows the choices below the text).
	focus   int
	on      bool
	offAt   time.Time
	leaving string
	// sup, battery: the status bar's (power.Read).
	sup     power.Supply
	battery bool

	// Emergency calls (sos.go). page: the page shown (pageLocked,
	// pageSOS, pageCall); tel: telephonyd's status, nil while it is not
	// connected; call: the call placed from here (its ID "" until the dial
	// is answered), nil none; ending: its hang-up asked; note: what the
	// last try came to, shown until the next key; calls: telephonyd's
	// calls by ID as it last said them.
	phone  dialer
	page   string
	tel    *telStatus
	call   *ui.TelCall
	ending bool
	note   string
	calls  map[string]ui.TelCall

	// The call's controls and sound (callctl.go). fn: the keyboard's Fn
	// layer (the SKU's); speaker: the call's sound asked onto the speaker;
	// ringback, voice: the local ringback tone, the far end's voice asked
	// for; outs: phone-audiod's outputs, nil while it is not connected;
	// vols: the call volume on each output, by its key, the Shell's
	// settings' at the start; volLogged: the outputs a volume key found no
	// call volume on, said in the log.
	sound     sounder
	fn        map[string]string
	speaker   bool
	ringback  bool
	voice     bool
	outs      *outputsView
	vols      map[string]float64
	volLogged map[string]bool

	// Calls ringing in (callback.go). rangOver, overFocus: the page and
	// focus a call rang over, shown again once it is over; answering: its
	// answer asked; ringing: the ring wanted; ringTone: the ringtone asked
	// of phone-audiod; silent: the Shell's silent mode setting, switchPos:
	// the sound switch's position as the renderer reported it ("" none);
	// ringVol: the Shell's ring volume; motor: the vibration motor, nil
	// none; pulsed: its last pulse; motorFailed: its failure said.
	rangOver    string
	overFocus   int
	answering   bool
	ringing     bool
	ringTone    bool
	silent      bool
	switchPos   string
	ringVol     float64
	motor       vibrator.Motor
	pulsed      time.Time
	motorFailed bool
}

// begin: the renderer is up with the panel on.
func (d *dataLocked) begin(now time.Time, sup power.Supply, battery bool) {
	d.sup, d.battery = sup, battery
	switch {
	case d.moving != "":
		d.readProgress(true)
	case d.failed && d.why == "":
		d.log("data locked: %s failed; systemd did not say how", keysUnit)
	case d.failed:
		d.log("data locked: %s failed: %s", keysUnit, d.why)
	case d.why == "":
		d.log("data locked; the reason was not recorded")
	default:
		d.log("data locked: %s", d.why)
	}
	d.light(now)
}

// readProgress reads --data-moving's file again, saying in the log how far
// the move is where that changed; an error keeps what it said last, said
// at the start alone.
func (d *dataLocked) readProgress(start bool) {
	p, err := datacrypt.ReadMoving(d.moving)
	switch {
	case err != nil && start:
		d.log("data moving into encryption: %v", err)
	case err == nil && (p != d.progress || start):
		d.progress = p
		d.log("data moving into encryption: %d of %d folders", p.Moved, p.Of)
	}
}

// key: a key the renderer reported, by its name in the protocol's key
// message ("power" the power key's, a short press or held alike).
func (d *dataLocked) key(now time.Time, name string) {
	switch {
	case d.leaving != "":
		return
	case !d.on, d.moving != "":
		d.light(now)
		return
	}
	d.note = ""
	switch d.page {
	case pageSOS:
		d.sosKey(name)
		d.light(now)
		return
	case pageCall:
		d.callKey(name)
		d.light(now)
		return
	case pageRing:
		d.ringKey(name)
		d.light(now)
		return
	}
	switch name {
	case "up", "volup":
		d.focus = max(d.focus-1, -1)
	case "down", "voldown":
		d.focus = min(d.focus+1, len(lockedActs)-1)
	case "call":
		d.openSOS()
	case "enter", "power":
		switch {
		case d.focus < 0:
		case lockedActs[d.focus] == actSOS:
			d.openSOS()
		default:
			d.leave(now, lockedActs[d.focus])
			return
		}
	}
	d.light(now)
}

// tick: time passed, the power supplies read again; the screen times out
// (not during a call, nor while one rings in), the clock and the battery
// move on, the motor pulses for a call ringing in vibrate mode.
func (d *dataLocked) tick(now time.Time, sup power.Supply, battery bool) {
	d.sup, d.battery = sup, battery
	if d.moving != "" {
		d.readProgress(false)
	}
	d.pulse(now)
	switch {
	case d.on && d.leaving == "" && d.page != pageCall && d.page != pageRing && !now.Before(d.offAt):
		d.on = false
		d.screen.Screen(false)
	case d.on:
		d.draw(now)
	}
}

func (d *dataLocked) light(now time.Time) {
	d.offAt = now.Add(lockedScreenTime)
	d.draw(now)
	if !d.on {
		d.on = true
		d.screen.Screen(true)
	}
}

func (d *dataLocked) leave(now time.Time, what string) {
	d.leaving = what
	d.light(now)
	d.log("%s", what)
	if err := d.act(what); err != nil {
		d.log("%s: %v", what, err)
		d.leaving = ""
		d.draw(now)
	}
}

// focused names the choice focused ("" none): an act, a number, a row of
// the call page.
func (d *dataLocked) focused() string {
	switch {
	case d.focus < 0:
		return ""
	case d.page == pageSOS:
		return d.numbers()[min(d.focus, len(d.numbers())-1)]
	case d.page == pageCall:
		rows := d.callRows()
		return rows[min(d.focus, len(rows)-1)]
	case d.page == pageRing:
		return ringRows[min(d.focus, len(ringRows)-1)]
	}
	return lockedActs[d.focus]
}

func (d *dataLocked) draw(now time.Time) { d.screen.Frame(d.frame(now)) }

// frame is the page as the Shell would send one: a title, text, the
// choices as rows; the renderer keeps the focused one in view.
func (d *dataLocked) frame(now time.Time) shell.Frame {
	f := shell.Frame{T: "frame", Screen: "datalocked", Title: tr.T("Data locked"), Focus: -1, Scroll: shell.FrameScroll{Frac: -1},
		Body: []shell.FrameNode{}, Theme: d.looks.Theme(), Contrast: d.looks.Contrast(), Lang: d.lang}
	f.Status.Time = d.looks.Clock(now)
	if d.battery && !d.sup.NotReady {
		f.Status.Battery, f.Status.Charging = d.sup.Level, d.sup.Charging
	} else {
		f.Status.BatteryUnknown = true
	}
	text := func(s, style string) {
		f.Body = append(f.Body, shell.FrameNode{Kind: ui.KindText, Text: s, Style: style, Sel: -1})
	}
	if d.moving != "" {
		f.Screen, f.Title = "datamoving", tr.T("Encrypting the data")
		if p := d.progress; p.Of > 0 {
			text(tr.T("Moving your data into encryption: %d of %d folders", p.Moved, p.Of), "")
		} else {
			text(tr.T("Moving your data into encryption…"), "")
		}
		text(tr.T("The phone starts once it is done; this start takes longer. Nothing is erased, and if the phone switches off it goes on at the next start."), ui.StyleDim)
		return f
	}
	switch d.leaving {
	case actReboot:
		text(tr.T("Restarting…"), "")
		return f
	case actPoweroff:
		text(tr.T("Powering off…"), "")
		return f
	}
	switch {
	case d.page == pageSOS:
		f.Title = tr.T("Emergency call")
		d.sosPage(&f, text)
		return f
	case d.page == pageCall && d.call != nil:
		f.Title = callTitle(d.call)
		d.callPage(&f, text, now)
		return f
	case d.page == pageRing && d.call != nil:
		f.Title = tr.T("Incoming call")
		d.ringPage(&f, text)
		return f
	}
	if d.note != "" {
		text(d.note, ui.StyleAccent)
	}
	text(tr.T("The phone's data is locked, so the phone cannot start."), "")
	switch {
	case d.failed && d.why == "":
		text(tr.T("Reason: the data key program failed"), ui.StyleDim)
	case d.failed:
		text(tr.T("Reason: the data key program failed (%s)", d.why), ui.StyleDim)
	case d.why == "":
		text(tr.T("Reason: not recorded"), ui.StyleDim)
	default:
		text(tr.T("Reason: %s", d.why), ui.StyleDim)
	}
	if d.failed {
		// A program that failed says nothing of the keys: erasing the data would not mend it.
		text(tr.T("Restart the phone. If this keeps happening, take the phone to service."), "")
	} else {
		text(tr.T("Restart the phone. If its data is still locked, erase it in rescue mode: hold volume down and the power key while the phone starts, then choose “Erase all data”. This deletes everything on the phone."), "")
	}
	for i, a := range lockedActs {
		n := shell.FrameNode{ID: a, Kind: ui.KindItem, Title: lockedLabel(a), Sel: -1, Focused: i == d.focus}
		if n.Focused {
			f.Focus, f.Soft[1] = len(f.Body), n.Title
		}
		f.Body = append(f.Body, n)
	}
	return f
}

func lockedLabel(act string) string {
	switch act {
	case actPoweroff:
		return tr.T("Power off")
	case actSOS:
		return tr.T("Emergency")
	}
	return tr.T("Restart")
}

// lockedLoop is the data locked screen's loop: a turn for each of the
// renderer's messages, telephonyd's events and each tick, each written to
// the status file.
type lockedLoop struct {
	d      *dataLocked
	out    *output
	msgs   <-chan msg
	tel    <-chan func(d *dataLocked, now time.Time)
	say    func(string, ...any)
	status func()
	// probes: systemd's watchdog's (probe).
	probes chan struct{}
}

// run turns until the renderer exits; between turns it takes the
// watchdog's probes, which put off no tick.
func (l *lockedLoop) run() int {
	var tick <-chan time.Time
	for {
		if tick == nil {
			every := slowPoll
			if l.d.on || l.out.err != nil || l.out.settling() {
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
			switch {
			case m.T == "key" && !m.Down && !m.Retype:
				// A character key comes by its text; a held letter's retype
				// is its Fn character, which its press already counted for.
				l.d.key(time.Now(), cmp.Or(m.Key, m.Text))
			case m.T == "power" && m.On != nil:
				l.out.answered(*m.On, m.Err, m.Warn)
			case m.T == "sound_switch":
				l.d.soundSwitched(time.Now(), m.Position)
			}
		case ev := <-l.tel:
			ev(l.d, time.Now())
		case <-tick:
			sup, battery := power.Read()
			l.d.tick(time.Now(), sup, battery)
			l.out.retry()
		}
		tick = nil
		l.status()
	}
}

// probe waits for the turn in progress to end, for systemd's watchdog.
func (l *lockedLoop) probe() { l.probes <- struct{}{} }

// writeLockedStatus is the data locked screen's state, for a look from a
// shell over USB or serial and for the emulator's test.
func writeLockedStatus(path string, d *dataLocked, o *output) {
	if d.moving != "" {
		writeJSON(path, map[string]any{"look": "datamoving", "screen": onOff(d.on), "panel": onOff(o.panel),
			"moved": d.progress.Moved, "of": d.progress.Of})
		return
	}
	st := map[string]any{"look": "datalocked", "screen": onOff(d.on), "panel": onOff(o.panel), "why": d.why, "failed": d.failed,
		"focus": d.focused(), "leaving": d.leaving, "page": d.page, "tel": d.tel != nil, "numbers": d.numbers(), "note": d.note,
		"sound": d.soundMode()}
	if d.tel != nil {
		st["country"] = d.tel.EmergencyCountry
	}
	if d.call != nil {
		st["call"] = map[string]any{"id": d.call.ID, "number": d.call.Number, "dir": d.call.Dir, "state": d.call.State, "ending": d.ending,
			"answering": d.answering, "ringing": d.ringing, "muted": d.call.Muted, "speaker": d.speaker, "ringback": d.ringback, "voice": d.voice}
	}
	writeJSON(path, st)
}
