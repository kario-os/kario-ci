package shell

import (
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// takes has the Shell's loop take the power key presses made at made plus
// each of at, in order, after holding the loop up stall[i] before the i-th.
func takes(c *Core, made time.Time, at []time.Duration, stall map[int]time.Duration) {
	for i, d := range at {
		time.Sleep(stall[i])
		c.Press(Key{Name: KeyPower, At: made.Add(d)})
	}
}

// apart is n presses gap apart, from 0.
func apart(n int, gap time.Duration) []time.Duration {
	var at []time.Duration
	for i := range n {
		at = append(at, time.Duration(i)*gap)
	}
	return at
}

// heldUp: how long the loop is held up between two presses, longer than
// doublePress.
const heldUp = doublePress + 150*time.Millisecond

// The SOS's presses count by when they were made (Key.At), not by when the
// Shell's loop takes them: five made 150 ms apart start it though the loop
// takes them late and unevenly (held up between two of them for longer
// than doublePress: a slow frame, a collection, a busy CPU), five made
// 500 ms apart do not though it takes them together (a loop catching up).
// Before, the Shell timed each press by when its loop took it: a loop held
// up in the middle split the burst (no SOS after five presses in the QEMU
// selftest r151 and r152, on a host at load 90 to 140), and presses made
// apart counted as one.
func TestSOSCountsWhenThePressesWereMade(t *testing.T) {
	for _, x := range []struct {
		name  string
		at    []time.Duration
		stall map[int]time.Duration
		want  string
	}{
		{"made 150 ms apart, the loop held up before the third", apart(5, 150*time.Millisecond), map[int]time.Duration{2: heldUp}, "countdown"},
		{"made 150 ms apart, the loop held up before the second and the fifth", apart(5, 150*time.Millisecond), map[int]time.Duration{1: heldUp, 4: heldUp}, "countdown"},
		{"made 500 ms apart, taken together", apart(5, 500*time.Millisecond), nil, "none"},
	} {
		c := powerCore(t)
		takes(c, time.Now().Add(-3*time.Second), x.at, x.stall)
		if got := c.sosStage(); got != x.want {
			t.Errorf("%s: the SOS is at %q, want %q", x.name, got, x.want)
		}
	}
}

// cardsWithin runs what the loop got until the quick view is open, for at
// most d; whether it opened.
func cardsWithin(c *Core, d time.Duration) bool {
	for end := time.Now().Add(d); ; {
		if m, ok := overlayOf[*menuOverlay](c); ok && m.title == tr.T("Cards") {
			return true
		}
		left := time.Until(end)
		if left <= 0 {
			return false
		}
		select {
		case f := <-c.ev:
			f()
		case <-time.After(min(left, 20*time.Millisecond)):
		}
	}
}

// The double press, made 150 ms apart and taken more than doublePress
// apart, opens the quick view; made 500 ms apart and taken together, it
// does not, and the screen ends as two presses leave it (off, then on).
// A third press made after the quick view was due but taken before it
// opened closes it, as it would have: the screen stays on. Before, the
// first opened nothing, the second opened the view, and the third turned
// the screen off.
func TestDoublePressCountsWhenThePressesWereMade(t *testing.T) {
	c := powerCore(t)
	takes(c, time.Now().Add(-2*time.Second), apart(2, 150*time.Millisecond), map[int]time.Duration{1: heldUp})
	if !cardsWithin(c, 5*time.Second) || c.ScreenOff() {
		t.Errorf("made 150 ms apart, taken %s apart: quick view %v, screen off %v", heldUp, cardsWithin(c, 0), c.ScreenOff())
	}

	c = powerCore(t)
	takes(c, time.Now().Add(-2*time.Second), apart(2, 500*time.Millisecond), nil)
	if cardsWithin(c, doublePress+200*time.Millisecond) || c.ScreenOff() {
		t.Errorf("made 500 ms apart, taken together: quick view %v, screen off %v", cardsWithin(c, 0), c.ScreenOff())
	}

	c = powerCore(t)
	takes(c, time.Now().Add(-2*time.Second), []time.Duration{0, 150 * time.Millisecond, 650 * time.Millisecond}, nil)
	if cardsWithin(c, doublePress+200*time.Millisecond) || c.ScreenOff() || c.nfc.cardsDue != 0 {
		t.Errorf("a third press made after the quick view was due: quick view %v, screen off %v, due %d", cardsWithin(c, 0), c.ScreenOff(), c.nfc.cardsDue)
	}
}

// The end key where it is the power key: its double press, made 150 ms
// apart and taken more than doublePress apart, opens the quick view; made
// 500 ms apart and taken together, it does not.
func TestEndKeyDoublePressCountsWhenThePressesWereMade(t *testing.T) {
	for _, x := range []struct {
		name  string
		gap   time.Duration
		stall time.Duration
		want  bool
		wait  time.Duration
	}{
		{"made 150 ms apart, taken " + heldUp.String() + " apart", 150 * time.Millisecond, heldUp, true, 5 * time.Second},
		{"made 500 ms apart, taken together", 500 * time.Millisecond, 0, false, 300 * time.Millisecond},
	} {
		c := powerCore(t)
		made := time.Now().Add(-2 * time.Second)
		c.Key(Key{Name: KeyF4, At: made})
		time.Sleep(x.stall)
		c.Key(Key{Name: KeyF4, At: made.Add(x.gap)})
		if got := cardsWithin(c, x.wait); got != x.want {
			t.Errorf("%s: the quick view opened %v, want %v", x.name, got, x.want)
		}
	}
}

// powerLine is the renderer's short press of the power key let go at at,
// which it says (at, CLOCK_MONOTONIC microseconds) as phone-paint does;
// with a zero at, as a renderer that does not say it (phone-gui, an older
// phone-paint).
func powerLine(at time.Time) string {
	if at.IsZero() {
		return `{"t":"key","key":"power","text":"","ms":80}`
	}
	return fmt.Sprintf(`{"t":"key","key":"power","text":"","ms":80,"at":%d}`, monoMicros(at))
}

// fromRenderer has the Shell read the renderer's lines as on the phone,
// and returns what its reader posted to the loop, not run yet.
func fromRenderer(c *Core, lines ...string) []func() {
	if c.gui == nil {
		c.gui = &GUI{c: c}
	}
	c.gui.done = make(chan struct{})
	c.gui.read(strings.NewReader(strings.Join(lines, "\n")+"\n"), c.frameVersions())
	var posted []func()
	for len(c.ev) > 0 {
		posted = append(posted, <-c.ev)
	}
	return posted
}

// The renderer says when each power key press was let go (at): the SOS
// counts by it, five let go 150 ms apart starting it though the loop takes
// the third long after the second, five 500 ms apart not though it takes
// them together. Without at, or with one that is no time on this clock,
// a press is timed by when the Shell read it, off the loop: five read
// together start the SOS however the loop takes them.
func TestSOSFromTheRendererCountsWhenThePressesWereMade(t *testing.T) {
	made := time.Now().Add(-3 * time.Second)
	every := func(gap time.Duration) func(int) string {
		return func(i int) string { return powerLine(made.Add(time.Duration(i) * gap)) }
	}
	for _, x := range []struct {
		name  string
		line  func(i int) string
		stall bool
		want  string
	}{
		{"let go 150 ms apart, the loop held up", every(150 * time.Millisecond), true, "countdown"},
		{"let go 500 ms apart, taken together", every(500 * time.Millisecond), false, "none"},
		{"not said, the loop held up", func(int) string { return powerLine(time.Time{}) }, true, "countdown"},
		{"said 500 ms apart on another clock, the loop held up", func(i int) string {
			return fmt.Sprintf(`{"t":"key","key":"power","text":"","ms":80,"at":%d}`, 1000+500000*i)
		}, true, "countdown"},
		{"said 500 ms apart in seconds, the loop held up", func(i int) string {
			return fmt.Sprintf(`{"t":"key","key":"power","text":"","ms":80,"at":%g}`, float64(monoMicros(made))/1e6+0.5*float64(i))
		}, true, "countdown"},
	} {
		c := menuCore(t)
		var lines []string
		for i := range 5 {
			lines = append(lines, x.line(i))
		}
		posted := fromRenderer(c, lines...)
		if len(posted) != 5 {
			t.Fatalf("%s: %d of 5 presses posted", x.name, len(posted))
		}
		for i, f := range posted {
			if x.stall && i == 2 {
				time.Sleep(heldUp)
			}
			f()
		}
		if got := c.sosStage(); got != x.want {
			t.Errorf("%s: the SOS is at %q, want %q", x.name, got, x.want)
		}
	}
}

// The selftest's key power 5 makes its presses keyGap apart, however long
// the runner takes between them: the loop held up after the first (a slow
// frame on a busy host) does not split the SOS's burst. Before, each press
// was timed by when the loop took it, and the QEMU selftest's SOS cases
// (r151, r152) saw no SOS.
func TestKeyStepPowerBurstWithTheLoopHeldUp(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	r := &Runner{C: c, Out: &strings.Builder{}}
	c.Post(func() { time.Sleep(heldUp) })
	if err := r.step("key", "power 5"); err != nil {
		t.Fatal(err)
	}
	if got := c.sosStage(); got != "countdown" {
		t.Fatalf("after key power 5 with the loop held up %s: the SOS is at %q", heldUp, got)
	}
}

// powerEventAt is a KEY_POWER event the kernel stamped at on
// CLOCK_MONOTONIC (its struct timeval).
func powerEventAt(v int32, at time.Time) []byte {
	ev := powerEvent(v)
	us := uint64(monoMicros(at))
	if strconv.IntSize == 64 {
		binary.NativeEndian.PutUint64(ev, us/1e6)
		binary.NativeEndian.PutUint64(ev[8:], us%1e6)
	} else {
		binary.NativeEndian.PutUint32(ev, uint32(us/1e6))
		binary.NativeEndian.PutUint32(ev[4:], uint32(us%1e6))
	}
	return ev
}

// stampedPowerButton is a power button pressed at made (each press let go
// then, down 60 ms before), whose events the step reads late: each
// press's written late[i] after the one before's (a guest or a runner
// held up). The node is a FIFO held open for writing, as livePowerButton's.
func stampedPowerButton(t *testing.T, made []time.Time, late []time.Duration) {
	t.Helper()
	node := buttonDevice(t)
	if err := syscall.Mkfifo(node, 0o600); err != nil {
		t.Skip("no FIFO:", err)
	}
	f, err := os.OpenFile(node, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	go func() {
		time.Sleep(100 * time.Millisecond)
		for i, at := range made {
			time.Sleep(late[i])
			if _, err := f.Write(append(powerEventAt(1, at.Add(-60*time.Millisecond)), powerEventAt(0, at)...)); err != nil {
				return
			}
		}
	}()
}

// The selftest's real power button (QEMU's, button-burst): each press goes
// to the Shell with the kernel's time of its release. Five let go 150 ms
// apart start the SOS though the step reads the third long after the
// second; five 500 ms apart do not though it reads them together. Before,
// a press was timed by when the loop took it.
func TestButtonBurstCountsWhenThePressesWereMade(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, x := range []struct {
		name string
		gap  time.Duration
		late []time.Duration
		want string
	}{
		{"let go 150 ms apart, the third read late", 150 * time.Millisecond, []time.Duration{0, 0, heldUp, 0, 0}, "countdown"},
		{"let go 500 ms apart, read together", 500 * time.Millisecond, make([]time.Duration, 5), "none"},
	} {
		c := snapCore(t)
		r := &Runner{C: c, Out: &strings.Builder{}}
		made := time.Now().Add(-3 * time.Second)
		var at []time.Time
		for i := range 5 {
			at = append(at, made.Add(time.Duration(i)*x.gap))
		}
		stampedPowerButton(t, at, x.late)
		if err := r.step("button-burst", "power 5 150 5000"); err != nil {
			t.Fatalf("%s: %v", x.name, err)
		}
		if got := c.sosStage(); got != x.want {
			t.Errorf("%s: the SOS is at %q, want %q", x.name, got, x.want)
		}
	}
}

// quickViewOpened is the Shell's line as the quick view opens.
const quickViewOpened = "power key: a double press: the quick card view"

// The Shell held up right after a double press, before it takes the third
// press of a burst (five made 150 ms apart), opens no quick view in the
// middle of the burst: neither when the presses after it are read from the
// renderer once the view's timer has fired and taken after it (the loop
// held up, and the renderer or the reader too), nor when they are read
// only after the loop ran the late timer (the whole Shell held up: no CPU,
// memory being reclaimed). The SOS starts at the fifth as ever. Held up
// with no third press, the double press opens the view all the same.
// Before, the view opened whenever the timer's turn on the loop came
// before the third press's (the third then closed it).
func TestAStallAfterTheDoublePressOpensNoQuickView(t *testing.T) {
	for _, x := range []struct {
		name       string
		after      int
		timerFirst bool
		sos        string
		opens      bool
	}{
		{"read once the timer fired, taken after it", 3, false, "countdown", false},
		{"read after the loop ran the timer", 3, true, "countdown", false},
		{"no third press", 0, true, "none", true},
	} {
		c := menuCore(t)
		logged := &syncBuffer{}
		c.log = log.New(logged, "", 0)
		made := time.Now().Add(-150 * time.Millisecond)
		for _, f := range fromRenderer(c, powerLine(made), powerLine(made.Add(150*time.Millisecond))) {
			f()
		}
		time.Sleep(doublePress + 200*time.Millisecond)
		if x.timerFirst {
			for len(c.ev) > 0 {
				(<-c.ev)()
			}
		}
		var lines []string
		for i := range x.after {
			lines = append(lines, powerLine(made.Add(time.Duration(i+2)*150*time.Millisecond)))
		}
		if len(lines) > 0 {
			for _, f := range fromRenderer(c, lines...) {
				f()
			}
		}
		if got := cardsWithin(c, time.Second); got != x.opens || c.sosStage() != x.sos {
			t.Errorf("%s: the quick view open %v, the SOS at %q; want %v, %q", x.name, got, c.sosStage(), x.opens, x.sos)
		}
		if got := strings.Contains(logged.String(), quickViewOpened); got != x.opens {
			t.Errorf("%s: the quick view opened %v, want %v:\n%s", x.name, got, x.opens, logged.String())
		}
	}
}

// key power 5 with the runner held up between the second press and the
// third for longer than doublePress (a frame drawn slowly on a busy host,
// the selftest's process stopped), taking what came meanwhile before the
// third press: the quick view waits for the presses the step has still to
// give and does not open in the middle of the burst; the SOS starts.
// Before, the view's timer ran in the pump after the second press and
// opened it.
func TestKeyStepOpensNoQuickViewBetweenItsPresses(t *testing.T) {
	if !alone(t) {
		return
	}
	logged := screenLogTo(t)
	c := snapCore(t)
	c.nfc.up = true
	r := &Runner{C: c, Out: &strings.Builder{}}
	stalled := false
	var stall func()
	stall = func() {
		if c.nfc.cardsDue == 0 {
			time.AfterFunc(time.Millisecond, func() { c.Post(stall) })
			return
		}
		stalled = true
		time.Sleep(heldUp)
		for len(c.ev) > 0 {
			(<-c.ev)()
		}
	}
	c.Post(stall)
	if err := r.step("key", "power 5"); err != nil {
		t.Fatal(err)
	}
	r.pump(doublePress)
	if !stalled {
		t.Fatal("no double press to hold the runner up after")
	}
	if got := c.sosStage(); got != "countdown" {
		t.Errorf("after key power 5 held up after the second press: the SOS is at %q", got)
	}
	if strings.Contains(logged.String(), quickViewOpened) {
		t.Errorf("the quick view opened in the middle of key power 5:\n%s", logged.String())
	}
}

// button-burst's five presses, the third read long after the second: the
// quick view waits for the presses the step has still to give, as for key
// power N, and does not open between the second and the third. Before, it
// did.
func TestButtonBurstOpensNoQuickViewBetweenItsPresses(t *testing.T) {
	if !alone(t) {
		return
	}
	logged := screenLogTo(t)
	c := snapCore(t)
	c.nfc.up = true
	r := &Runner{C: c, Out: &strings.Builder{}}
	made := time.Now().Add(-3 * time.Second)
	var at []time.Time
	for i := range 5 {
		at = append(at, made.Add(time.Duration(i)*150*time.Millisecond))
	}
	stampedPowerButton(t, at, []time.Duration{0, 0, heldUp, 0, 0})
	if err := r.step("button-burst", "power 5 150 5000"); err != nil {
		t.Fatal(err)
	}
	r.pump(doublePress)
	if got := c.sosStage(); got != "countdown" {
		t.Errorf("the SOS is at %q", got)
	}
	if strings.Contains(logged.String(), quickViewOpened) {
		t.Errorf("the quick view opened in the middle of button-burst:\n%s", logged.String())
	}
}

// The end key's lines from the renderer say when each press was made (at,
// which phone-paint sends on every key): where the end key is the power
// key, its double press counts by them, two made 150 ms apart opening the
// quick view though the loop takes the second long after the first, two
// made 500 ms apart not though the Shell reads them together.
func TestEndKeyFromTheRendererCountsWhenThePressesWereMade(t *testing.T) {
	made := time.Now().Add(-2 * time.Second)
	line := func(d time.Duration) string {
		return fmt.Sprintf(`{"t":"key","key":"f4","text":"","at":%d}`, monoMicros(made.Add(d)))
	}
	for _, x := range []struct {
		name  string
		gap   time.Duration
		stall time.Duration
		want  bool
		wait  time.Duration
	}{
		{"made 150 ms apart, taken " + heldUp.String() + " apart", 150 * time.Millisecond, heldUp, true, 5 * time.Second},
		{"made 500 ms apart, read together", 500 * time.Millisecond, 0, false, 300 * time.Millisecond},
	} {
		c := powerCore(t)
		posted := fromRenderer(c, line(0), line(x.gap))
		if len(posted) != 2 {
			t.Fatalf("%s: %d of 2 presses posted", x.name, len(posted))
		}
		posted[0]()
		time.Sleep(x.stall)
		posted[1]()
		if got := cardsWithin(c, x.wait); got != x.want {
			t.Errorf("%s: the quick view opened %v, want %v", x.name, got, x.want)
		}
	}
}
