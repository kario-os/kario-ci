package shell

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// agentTest is the Shell with BlueZ's pairing agent on a radio without a
// bus: the agent's who is the test's (peer, asked), and a pairing the
// user cancels is noted in cancelled.
type agentTest struct {
	*switchTest
	r           *bluezRadio
	a           *btAgent
	peer, asked bool
	cancelled   chan dbus.ObjectPath
}

// kbd is the keyboard the user asked to pair with.
const (
	kbd     = dbus.ObjectPath("/org/bluez/hci0/dev_02_4B_41_52_49_09")
	kbdAddr = "02:4B:41:52:49:09"
)

func newAgentTest(t *testing.T) *agentTest {
	st := newSwitchTest(t)
	c := st.c
	c.ime = &imeClient{keypad: ime.QWERTY}
	c.cfg.W, c.cfg.H = 40, 24
	at := &agentTest{switchTest: st, asked: true, cancelled: make(chan dbus.ObjectPath, 4)}
	at.r = &bluezRadio{confirm: c.confirmPairing, show: c.showPairCode, hide: c.hidePairCode, ask: c.askPairCode, logf: c.log.Printf}
	at.a = &btAgent{r: at.r, who: func(dbus.ObjectPath) (bool, bool, string) { return at.peer, at.asked, "K380" },
		cancel: func(dev dbus.ObjectPath) { at.cancelled <- dev }}
	return at
}

// passkeyScreen waits for the code to type to be up.
func (at *agentTest) passkeyScreen() *pairCodeOverlay {
	at.t.Helper()
	var o *pairCodeOverlay
	at.pump("the code to type", func() bool { o = at.c.pairCodeUp(); return o != nil })
	return o
}

// settled runs what was posted to the loop so far.
func (at *agentTest) settled() {
	at.t.Helper()
	done := false
	at.c.Post(func() { done = true })
	at.pump("the loop", func() bool { return done })
}

// textScreen is the screen as the text renderer draws it.
func (at *agentTest) textScreen(o overlay) string {
	can := cv.New(40, 24, cv.Style{})
	o.render(at.c, can)
	return can.Plain()
}

// A Bluetooth keyboard pairs by its user typing the code the phone shows
// (DisplayPasskey): a system screen over the pairing page names it and
// has the code, 6 digits with the zeros in front, large on a renderer
// that draws digits and a line of the dialog on one that does not. The
// digits typed there, as BlueZ says when it calls again (entered), are
// marked off on the same screen; none are while the keyboard has said
// nothing. BlueZ letting the agent go (Release) takes the screen away, as
// does the end of the pairing (Pair answered), after which a late call
// shows nothing; BlueZ's Cancel, of a request pending, does not. A
// legacy keyboard's PIN (DisplayPinCode) shows the same way. Screenshots
// mask the screen, the screen reader says the code, and it is not logged.
func TestBluetoothKeyboardPasskey(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	p := at.r.begin(kbdAddr)
	if err := at.a.DisplayPasskey(kbd, 48213, 0); err != nil {
		t.Fatal(err)
	}
	o := at.passkeyScreen()
	f := o.frame(c)
	if o.code != "048213" || f.Kind != "auth" || f.Title != tr.T("Bluetooth pairing") || f.Lines[0] != tr.T("“%s” pairs with a code typed on it.", "K380") ||
		f.Lines[len(f.Lines)-1] != "0 4 8 2 1 3" || f.Digits != "" || f.PIN != [2]int{} || c.secureScreen() != "a pairing code" {
		t.Fatalf("the screen: %+v, secure %q", f, c.secureScreen())
	}
	if s := at.textScreen(o); !strings.Contains(s, "0  4  8  2  1  3") || strings.Contains(s, "○") || !strings.Contains(s, tr.T("Esc cancels the pairing")) {
		t.Fatalf("the text screen before any digit typed:\n%s", s)
	}
	c.renderer = &RendererInfo{Features: []string{"digits"}}
	if f := o.frame(c); f.Digits != "048213" || len(f.Lines) != 2 || f.Footer[0] != tr.T("Back cancels the pairing") {
		t.Fatalf("on a renderer that draws digits: %+v", f)
	}
	if _, title, _, _ := c.readOverlay(o); !strings.Contains(title, "0 4 8 2 1 3") {
		t.Errorf("the screen reader says %q", title)
	}

	if err := at.a.DisplayPasskey(kbd, 48213, 2); err != nil {
		t.Fatal(err)
	}
	at.pump("two digits marked", func() bool { return o.entered == 2 })
	if c.pairCodeUp() != o || o.frame(c).PIN != [2]int{2, 6} || !strings.Contains(at.textScreen(o), "●  ●  ○  ○  ○  ○") {
		t.Fatalf("two typed: another screen, or %+v\n%s", o.frame(c), at.textScreen(o))
	}
	_ = at.a.DisplayPasskey(kbd, 48213, 1)
	at.pump("a digit erased", func() bool { return o.entered == 1 })

	if err := at.a.Cancel(); err != nil {
		t.Fatal(err)
	}
	at.settled()
	if c.pairCodeUp() != o {
		t.Fatal("BlueZ's Cancel, with no request pending, took the code to type away")
	}
	if err := at.a.Release(); err != nil {
		t.Fatal(err)
	}
	at.pump("the screen gone at BlueZ's Release", func() bool { return c.pairCodeUp() == nil })

	_ = at.a.DisplayPinCode(kbd, "730529")
	if o := at.passkeyScreen(); o.code != "730529" || o.counts {
		t.Fatalf("a legacy keyboard's PIN: %q, counts %v", o.code, o.counts)
	}
	p.end()
	at.pump("the screen gone with the pairing", func() bool { return c.pairCodeUp() == nil })
	if err := at.a.DisplayPasskey(kbd, 48213, 3); err != nil {
		t.Fatal(err)
	}
	at.settled()
	if c.pairCodeUp() != nil {
		t.Fatal("a call after Pair answered put the screen up again")
	}
	at.r.finish(p)
	if err := at.a.DisplayPasskey(kbd, 48213, 0); err == nil {
		t.Error("a code shown with no pairing under way")
	}
	at.settled()
	if c.pairCodeUp() != nil {
		t.Fatal("a screen with no pairing under way")
	}
	if l := at.log.String(); strings.Contains(l, "48213") || strings.Contains(l, "730529") {
		t.Errorf("the code in the log:\n%s", l)
	}
}

// Back (Esc) on the code to type closes it and cancels the pairing
// (Device1's CancelPairing on that device); its Pair failing then is a
// cancel, which Settings does not show, where a failure otherwise says
// so and a device paired already is none.
func TestBluetoothKeyboardPasskeyBack(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	p := at.r.begin(kbdAddr)
	defer at.r.finish(p)
	_ = at.a.DisplayPasskey(kbd, 999999, 0)
	at.passkeyScreen()
	if err := pairErr(p, dbus.Error{Name: bluezName + ".Error.AuthenticationFailed"}); err == nil || ui.Cancelled(err) {
		t.Fatalf("a failure: %v", err)
	}
	c.key(Key{Name: KeyEsc})
	if c.pairCodeUp() != nil {
		t.Fatal("the screen stayed at Esc")
	}
	if dev := <-at.cancelled; dev != kbd {
		t.Fatalf("cancelled the pairing with %s", dev)
	}
	if err := pairErr(p, dbus.Error{Name: bluezName + ".Error.AuthenticationCanceled"}); !ui.Cancelled(err) {
		t.Errorf("Pair after Back: %v", err)
	}
	if err := pairErr(p, dbus.Error{Name: bluezName + ".Error.AlreadyExists"}); err != nil {
		t.Errorf("paired already: %v", err)
	}
}

// compareUp is the code to compare, wherever it is among the overlays.
func (at *agentTest) compareUp() *confirmOverlay {
	for _, o := range at.c.overlays {
		if q, ok := o.(*confirmOverlay); ok && q.secret {
			return q
		}
	}
	return nil
}

// compareScreen waits for the code to compare to be up, past its first
// overlayArmDelay, when it takes no answer.
func (at *agentTest) compareScreen() *confirmOverlay {
	at.t.Helper()
	var o *confirmOverlay
	at.pump("the code to compare", func() bool { o = at.compareUp(); return o != nil })
	at.c.overlayShown[o] = time.Now().Add(-overlayArmDelay)
	return o
}

// compare has the agent ask the user to compare the code with the
// keyboard's; BlueZ's answer comes on the channel, its error's name ("":
// yes).
func (at *agentTest) compare() (*confirmOverlay, chan string) {
	at.t.Helper()
	res := make(chan string, 1)
	go func() {
		if err := at.a.RequestConfirmation(kbd, 48213); err != nil {
			res <- err.Name
			return
		}
		res <- ""
	}()
	return at.compareScreen(), res
}

func (at *agentTest) told(res chan string) string {
	at.t.Helper()
	var s string
	at.pump("the agent's answer", func() bool {
		select {
		case s = <-res:
			return true
		default:
			return false
		}
	})
	return s
}

var authFailed = dbus.Error{Name: bluezName + ".Error.AuthenticationFailed"}

// BlueZ's Cancel (the other device gave up or timed out) takes the code
// to compare away, unanswered: BlueZ is told Canceled, an Enter after it
// confirms nothing and cancels no pairing, and the pairing's failure is
// a cancel, which Settings does not show. It takes that question only:
// the code to type of another pairing and another system question stay.
func TestBluetoothCancelCompare(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	c.fg = at.app
	p := at.r.begin(kbdAddr)
	defer at.r.finish(p)
	o, res := at.compare()
	if !strings.Contains(o.text, "048213") || !o.trust || c.secureScreen() != "a pairing code" {
		t.Fatalf("the code to compare: %+v", o)
	}
	if err := at.a.Cancel(); err != nil {
		t.Fatal(err)
	}
	at.pump("the code to compare gone at BlueZ's Cancel", func() bool { return at.compareUp() == nil })
	c.key(Key{Name: KeyEnter})
	if got := at.told(res); got != bluezName+".Error.Canceled" {
		t.Fatalf("BlueZ told %q", got)
	}
	select {
	case dev := <-at.cancelled:
		t.Fatalf("cancelled the pairing with %s", dev)
	default:
	}
	if err := pairErr(p, authFailed); !ui.Cancelled(err) || p.back.Load() {
		t.Fatalf("Pair failing after BlueZ's Cancel: %v, the user's cancel %v", err, p.back.Load())
	}

	other := &confirmOverlay{text: "Delete the photo?", onYes: func() {}}
	c.pushOverlay(other)
	typing := make(chan struct{})
	defer close(typing)
	c.showPairCode("Kario keyboard", "730529", 0, typing, func() {})
	typed := at.passkeyScreen()
	_, res = at.compare()
	_ = at.a.Cancel()
	at.pump("the code to compare gone", func() bool { return at.compareUp() == nil })
	at.told(res)
	at.settled()
	if !slices.Contains(c.overlays, overlay(other)) || c.pairCodeUp() != typed {
		t.Fatalf("BlueZ's Cancel took more away: %v", c.overlays)
	}
}

// The code to compare goes, too, when the pairing ends while it is up
// (Pair's error came before BlueZ's Cancel: a cancel all the same) and
// when BlueZ lets the agent go (Release), which takes the code to type
// away as well; a device pairing of its own accord has its question
// taken away by Cancel. Answered yes by the user, it is BlueZ's yes,
// and a pairing failing then is a failure.
func TestBluetoothCompareEnds(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	p := at.r.begin(kbdAddr)
	_, res := at.compare()
	c.key(Key{Name: KeyEnter})
	if got := at.told(res); got != "" {
		t.Fatalf("yes: BlueZ told %q", got)
	}
	if err := pairErr(p, authFailed); err == nil || ui.Cancelled(err) {
		t.Fatalf("Pair failing after the user answered: %v", err)
	}
	at.r.finish(p)

	p = at.r.begin(kbdAddr)
	_, res = at.compare()
	if err := pairErr(p, authFailed); !ui.Cancelled(err) {
		t.Fatalf("Pair failing with the question up: %v", err)
	}
	at.r.finish(p)
	at.pump("the code to compare gone with the pairing", func() bool { return at.compareUp() == nil })
	at.told(res)
	if err := pairErr(p, authFailed); !ui.Cancelled(err) {
		t.Fatalf("Pair's error read after the question went: %v", err)
	}

	p = at.r.begin(kbdAddr)
	defer at.r.finish(p)
	c.showPairCode("K380", "730529", 0, p.ended, func() {})
	at.passkeyScreen()
	_, res = at.compare()
	if err := at.a.Release(); err != nil {
		t.Fatal(err)
	}
	at.pump("the screens gone at BlueZ's Release", func() bool { return at.compareUp() == nil && c.pairCodeUp() == nil })
	if got := at.told(res); got != bluezName+".Error.Canceled" || !ui.Cancelled(pairErr(p, authFailed)) {
		t.Fatalf("Release: BlueZ told %q, Pair failing %v", got, pairErr(p, authFailed))
	}

	at.asked = false
	_, res = at.compare()
	_ = at.a.Cancel()
	at.pump("a pairing not asked for: the code to compare gone", func() bool { return at.compareUp() == nil })
	if got := at.told(res); got != bluezName+".Error.Canceled" {
		t.Fatalf("a pairing not asked for: BlueZ told %q", got)
	}
}

// The user's no to the code to compare (Esc) is BlueZ's refusal and the
// user's cancel, as Back on the code to type is: Pair failing after it,
// with whichever error BlueZ gives, is a cancel, which Settings does not
// show, not "Pairing failed", and BlueZ is not asked to cancel a pairing
// it ends itself. The same device paired again is asked again and pairs at
// a yes. The code left unanswered until the phone's time is up is
// refused too, but the pairing failing then is a failure.
func TestBluetoothCompareNo(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	p := at.r.begin(kbdAddr)
	_, res := at.compare()
	c.key(Key{Name: KeyEsc})
	if got := at.told(res); got != bluezName+".Error.Rejected" || !p.back.Load() {
		t.Fatalf("no: BlueZ told %q, the user's cancel %v", got, p.back.Load())
	}
	_ = at.a.Cancel()
	for _, name := range []string{"AuthenticationRejected", "AuthenticationFailed", "AuthenticationCanceled"} {
		if err := pairErr(p, dbus.Error{Name: bluezName + ".Error." + name}); err == nil || err.Error() != ui.ErrCancelled {
			t.Fatalf("Pair failing with %s after the user's no: %v", name, err)
		}
	}
	select {
	case dev := <-at.cancelled:
		t.Fatalf("cancelled the pairing with %s", dev)
	default:
	}
	at.r.finish(p)
	at.settled()
	if at.compareUp() != nil {
		t.Fatal("the code to compare stayed after the user's no")
	}

	p = at.r.begin(kbdAddr)
	_, res = at.compare()
	c.key(Key{Name: KeyEnter})
	if got := at.told(res); got != "" || p.back.Load() {
		t.Fatalf("paired again: BlueZ told %q, the user's cancel %v", got, p.back.Load())
	}
	at.r.finish(p)

	defer func(w time.Duration) { pairConfirmWait = w }(pairConfirmWait)
	pairConfirmWait = 300 * time.Millisecond
	p = at.r.begin(kbdAddr)
	defer at.r.finish(p)
	res = make(chan string, 1)
	go func() {
		if err := at.a.RequestConfirmation(kbd, 48213); err != nil {
			res <- err.Name
			return
		}
		res <- ""
	}()
	if got := at.told(res); got != bluezName+".Error.Rejected" {
		t.Fatalf("no answer in time: BlueZ told %q", got)
	}
	at.settled()
	if err := pairErr(p, authFailed); at.compareUp() != nil || err == nil || ui.Cancelled(err) || p.back.Load() {
		t.Fatalf("no answer in time: the code up %v, Pair failing %v, the user's cancel %v", at.compareUp() != nil, err, p.back.Load())
	}
}

// pairs waits for the simulated pairing's end on paired.
func (at *agentTest) pairs(paired chan error) error {
	at.t.Helper()
	var err error
	at.pump("the pairing's end", func() bool {
		select {
		case err = <-paired:
			return true
		default:
			return false
		}
	})
	return err
}

// The simulated device with a screen pairs as the agent has a real one
// pair: the user's no ends the pairing cancelled, the device listed
// unpaired, and a pairing of it after pairs at a yes; unanswered until
// the time is up, it fails.
func TestSimBluetoothCompareNo(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	c.fg = at.app
	b := &simBT{enabled: true, confirm: c.confirmPairing}
	b.addPeer("Car kit", true)
	_ = b.discover(true)
	addr := b.devices[0].Address
	paired := make(chan error, 1)
	go func() { paired <- b.pair(addr) }()
	at.compareScreen()
	c.key(Key{Name: KeyEsc})
	if err := at.pairs(paired); err == nil || err.Error() != ui.ErrCancelled {
		t.Fatalf("the user's no: %v", err)
	}
	if st, _ := b.state(); len(st.Devices) != 1 || st.Devices[0].Paired || at.compareUp() != nil {
		t.Fatalf("after the user's no: %+v, the code up %v", st.Devices, at.compareUp() != nil)
	}

	go func() { paired <- b.pair(addr) }()
	at.compareScreen()
	c.key(Key{Name: KeyEnter})
	if err := at.pairs(paired); err != nil {
		t.Fatal(err)
	}
	if st, _ := b.state(); !st.Devices[0].Paired {
		t.Fatalf("not paired at the yes: %+v", st.Devices[0])
	}

	_ = b.forget(addr)
	defer func(w time.Duration) { pairConfirmWait = w }(pairConfirmWait)
	pairConfirmWait = 300 * time.Millisecond
	go func() { paired <- b.pair(addr) }()
	if err := at.pairs(paired); err == nil || ui.Cancelled(err) {
		t.Fatalf("no answer in time: %v", err)
	}
	at.settled()
	if st, _ := b.state(); st.Devices[0].Paired || at.compareUp() != nil {
		t.Fatalf("after no answer in time: %+v, the code up %v", st.Devices[0], at.compareUp() != nil)
	}
}

// The simulated device with a screen (the selftest's bt-screen) pairs
// once the user confirms the code; when it gives up (bt-giveup) while
// the phone asks, the question goes and the pairing ends cancelled, not
// paired, with an Enter after it doing nothing.
func TestSimBluetoothGiveUp(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	c.fg = at.app
	b := &simBT{enabled: true, confirm: c.confirmPairing}
	b.addPeer("Car kit", true)
	_ = b.discover(true)
	addr := b.devices[0].Address
	paired := make(chan error, 1)
	go func() { paired <- b.pair(addr) }()
	if o := at.compareScreen(); !strings.Contains(o.text, "Car kit") {
		t.Fatalf("the code to compare: %q", o.text)
	}
	if err := b.giveUpPairing(); err != nil {
		t.Fatal(err)
	}
	at.pump("the code to compare gone", func() bool { return at.compareUp() == nil })
	c.key(Key{Name: KeyEnter})
	if err := at.pairs(paired); !ui.Cancelled(err) {
		t.Fatalf("given up: %v", err)
	}
	if st, _ := b.state(); st.Devices[0].Paired {
		t.Fatalf("paired though given up: %+v", st.Devices[0])
	}

	go func() { paired <- b.pair(addr) }()
	at.compareScreen()
	c.key(Key{Name: KeyEnter})
	if err := at.pairs(paired); err != nil {
		t.Fatal(err)
	}
	if st, _ := b.state(); !st.Devices[0].Paired {
		t.Fatalf("not paired: %+v", st.Devices[0])
	}
}

// The simulated keyboard (the selftest's bt-keyboard) pairs as the agent
// has a real one pair: the code on the phone, the digits its user types
// marked, paired at Enter with the screen gone; Back on the phone cancels
// its pairing. Taken out of range (bt-gone), it is no longer listed, and
// a device added later does not get its address.
func TestSimBluetoothKeyboard(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	b := &simBT{enabled: true, show: c.showPairCode}
	b.addKeyboard("K380")
	_ = b.discover(true)
	addr := b.devices[0].Address
	paired := make(chan error, 1)
	go func() { paired <- b.pair(addr) }()
	o := at.passkeyScreen()
	if o.code != "482913" || o.name != "K380" {
		t.Fatalf("shown %q for %q", o.code, o.name)
	}
	if err := b.typeOnKeyboard(3); err != nil {
		t.Fatal(err)
	}
	at.pump("three digits marked", func() bool { return o.entered == 3 })
	if err := b.typeOnKeyboard(-1); err != nil {
		t.Fatal(err)
	}
	if err := <-paired; err != nil {
		t.Fatal(err)
	}
	at.pump("the screen gone once paired", func() bool { return c.pairCodeUp() == nil })
	if st, _ := b.state(); !st.Devices[0].Paired {
		t.Fatalf("not paired: %+v", st.Devices[0])
	}

	_ = b.forget(addr)
	go func() { paired <- b.pair(addr) }()
	at.passkeyScreen()
	c.key(Key{Name: KeyEsc})
	if err := <-paired; !ui.Cancelled(err) {
		t.Fatalf("Back on the phone: %v", err)
	}
	if st, _ := b.state(); st.Devices[0].Paired || c.pairCodeUp() != nil {
		t.Fatalf("after Back: %+v, screen %v", st.Devices[0], c.pairCodeUp())
	}
	if err := b.typeOnKeyboard(1); err == nil {
		t.Error("typed on a keyboard that is not pairing")
	}

	b.addPeer("Kario earbuds", false)
	if err := b.removePeer("K380"); err != nil {
		t.Fatal(err)
	}
	b.addPeer("Car kit", true)
	st, _ := b.state()
	if len(st.Devices) != 2 || st.Devices[0].Name != "Kario earbuds" || st.Devices[1].Address == st.Devices[0].Address || st.Devices[1].Address == addr || b.keyboards[addr] {
		t.Fatalf("the keyboard gone: %+v", st.Devices)
	}
	if err := b.removePeer("K380"); err == nil {
		t.Error("a device gone twice")
	}
}

// The selftest peer's own side is answered as before (shown nothing,
// a code refused), and a device the user did not ask to pair with is
// refused: no screen for it.
func TestBluetoothPasskeyOnlyAsked(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	p := at.r.begin(kbdAddr)
	defer at.r.finish(p)
	for _, tc := range []struct {
		name        string
		peer, asked bool
		display     bool // DisplayPasskey answered without an error
	}{{"the peer's side", true, false, true}, {"not asked", false, false, false}} {
		at.peer, at.asked = tc.peer, tc.asked
		if err := at.a.DisplayPasskey(kbd, 123456, 0); (err == nil) != tc.display {
			t.Errorf("%s: DisplayPasskey %v", tc.name, err)
		}
		if err := at.a.DisplayPinCode(kbd, "123456"); (err == nil) != tc.display {
			t.Errorf("%s: DisplayPinCode %v", tc.name, err)
		}
		if _, err := at.a.RequestPasskey(kbd); err == nil {
			t.Errorf("%s: a passkey given", tc.name)
		}
		if _, err := at.a.RequestPinCode(kbd); err == nil {
			t.Errorf("%s: a PIN given", tc.name)
		}
		at.settled()
		if len(c.overlays) != 0 {
			t.Errorf("%s: %T up", tc.name, c.overlays[0])
		}
	}
}

// A device being paired that asks for its passkey (RequestPasskey) has
// it typed on the code screen: digits only, 6 at most, the number typed
// is the answer (the zeros in front count for nothing); on a keyboard
// with an Fn layer a letter key types its digit, on the 9-key pad # is
// no mode. One asking for a PIN (RequestPinCode, an old car kit) gets
// letters and digits as typed. Esc refuses and is the user's cancel; BlueZ's
// Cancel, or the pairing ending, takes the screen away and refuses. The
// codes are not logged.
func TestBluetoothRequestPasskey(t *testing.T) {
	at := newAgentTest(t)
	c := at.c
	p := at.r.begin(kbdAddr)
	defer at.r.finish(p)
	type answer struct {
		code string
		err  error
	}
	ask := func(pin bool) (*codeOverlay, chan answer) {
		t.Helper()
		res := make(chan answer, 1)
		go func() {
			if pin {
				s, err := at.a.RequestPinCode(kbd)
				res <- answer{s, errOf(err)}
				return
			}
			n, err := at.a.RequestPasskey(kbd)
			res <- answer{strconv.FormatUint(uint64(n), 10), errOf(err)}
		}()
		return at.codeScreen(), res
	}
	got := func(res chan answer) answer {
		t.Helper()
		var a answer
		at.pump("the agent's answer", func() bool {
			select {
			case a = <-res:
				return true
			default:
				return false
			}
		})
		return a
	}

	o, res := ask(false)
	f := o.frame(c)
	if f.Title != tr.T("Bluetooth pairing") || f.Lines[0] != tr.T("“%s” asks for a passkey to pair.", "K380") || f.PIN != [2]int{0, btPasskeyMax} ||
		f.Footer[1] != tr.T("The system draws this screen; the code goes to this pairing only, no app sees it.") || c.secureScreen() != "a PIN entry" {
		t.Fatalf("the passkey screen: %+v", f)
	}
	c.key(Runes("0a4"))
	if o.code != "04" || o.err != tr.T("Only digits") {
		t.Fatalf("typed %q, %q", o.code, o.err)
	}
	c.key(Runes("82139"))
	if o.code != "048213" {
		t.Fatalf("typed %q", o.code)
	}
	c.key(Key{Name: KeyEnter})
	if a := got(res); a.code != "48213" || a.err != nil {
		t.Fatalf("answered %+v", a)
	}

	c.SetFnLayer(testFnLayer)
	o, res = ask(false)
	if c.inputMode() != "123" {
		t.Errorf("with an Fn layer the status bar says %q", c.inputMode())
	}
	c.key(Runes("wer"))
	c.key(Key{Name: KeyEnter})
	if a := got(res); a.code != "123" || a.err != nil || o.err != "" {
		t.Fatalf("Fn digits: %+v, %q", a, o.err)
	}
	c.SetFnLayer(nil)
	c.ime = &imeClient{keypad: ime.T9Pad}
	_, res = ask(false)
	c.key(Runes("7#0*"))
	c.key(Key{Name: KeyRunes, Runes: []rune("1"), Long: true})
	c.key(Key{Name: KeyEnter})
	if a := got(res); a.code != "701" || a.err != nil {
		t.Fatalf("on the 9-key pad: %+v", a)
	}
	c.ime = &imeClient{keypad: ime.QWERTY}

	_, res = ask(false)
	c.key(Key{Name: KeyEsc})
	if a := got(res); a.err == nil || !p.back.Load() {
		t.Fatalf("Esc: %+v, the user's cancel %v", a, p.back.Load())
	}
	p.back.Store(false)

	o, res = ask(true)
	if f := o.frame(c); f.Lines[0] != tr.T("“%s” asks for a PIN to pair.", "K380") || f.PIN != [2]int{0, btCodeMax} {
		t.Fatalf("the PIN screen: %+v", f)
	}
	c.key(Runes("7Kq2"))
	c.key(Key{Name: KeyEnter})
	if a := got(res); a.code != "7Kq2" || a.err != nil {
		t.Fatalf("the PIN: %+v", a)
	}

	o, res = ask(true)
	_ = at.a.Cancel()
	at.pump("the code screen gone at BlueZ's Cancel", func() bool { return c.codeOnTop() != o })
	if a := got(res); a.err == nil || a.err.Error() != bluezName+".Error.Canceled" || p.back.Load() || !ui.Cancelled(pairErr(p, authFailed)) {
		t.Fatalf("cancelled by BlueZ: %+v, the user's cancel %v, Pair failing %v", a, p.back.Load(), pairErr(p, authFailed))
	}
	o, res = ask(false)
	p.end()
	at.pump("the code screen gone with the pairing", func() bool { return c.codeOnTop() != o })
	if a := got(res); a.err == nil {
		t.Fatalf("after the pairing: %+v", a)
	}
	if l := at.log.String(); strings.Contains(l, "48213") || strings.Contains(l, "7Kq2") {
		t.Errorf("a code in the log:\n%s", l)
	}
}

func errOf(err *dbus.Error) error {
	if err == nil {
		return nil
	}
	return errors.New(err.Name)
}
