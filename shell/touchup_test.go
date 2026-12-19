package shell

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

// heldRenderer is a touchRig's renderer that answers the Shell's asks
// ("alive") as phone-paint does, from its frame loop and after all it
// read before them, but only once the test lets it go: until then the
// loop is held up (a long frame, a GPU stall, a loaded QEMU).
type heldRenderer struct {
	r    *touchRig
	mu   sync.Mutex
	asks []int64
	free bool
}

func (r *touchRig) heldUp() *heldRenderer {
	h := &heldRenderer{r: r}
	_ = r.c.onLoop(func() error { r.c.gui.enc = json.NewEncoder(h); return nil })
	return h
}

// Write takes a line the Shell sent the renderer.
func (h *heldRenderer) Write(p []byte) (int, error) {
	var m struct {
		T string `json:"t"`
		N int64  `json:"n"`
	}
	if json.Unmarshal(p, &m) == nil && m.T == "alive" {
		h.mu.Lock()
		h.asks = append(h.asks, m.N)
		free := h.free
		h.mu.Unlock()
		if free {
			go h.answer()
		}
	}
	return len(p), nil
}

// asked is how many asks the Shell has sent.
func (h *heldRenderer) asked() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.asks)
}

// letGo: the loop goes on, answering the asks waiting and those to come.
func (h *heldRenderer) letGo() {
	h.mu.Lock()
	h.free = true
	h.mu.Unlock()
	h.answer()
}

func (h *heldRenderer) answer() {
	h.mu.Lock()
	asks := h.asks
	h.asks = nil
	h.mu.Unlock()
	for _, n := range asks {
		_, _ = fmt.Fprintf(h.r.out, `{"t":"alive","n":%d}`+"\n", n)
	}
}

// sayAt is say with the report's time in the gesture (ms after the
// finger's down), as phone-paint stamps its touchscreen's reports.
func (r *touchRig) sayAt(phase string, x, y float64, hit *TouchHit, ms float64) {
	r.t.Helper()
	m := map[string]any{"t": "touch", "phase": phase, "x": x, "y": y, "ms": ms}
	if hit != nil {
		m["hit"] = hit
	}
	b, _ := json.Marshal(m)
	if _, err := r.out.Write(append(b, '\n')); err != nil {
		r.t.Fatal(err)
	}
}

// sayDown is a finger's down as phone-paint says one it got round to
// late: its time in the gesture (ms 0) and its age, how long before the
// line the finger came down (ms, by the touchscreen's clock).
func (r *touchRig) sayDown(x, y float64, hit *TouchHit, age float64) {
	r.t.Helper()
	b, _ := json.Marshal(map[string]any{"t": "touch", "phase": "down", "x": x, "y": y, "hit": hit, "ms": 0, "age": age})
	if _, err := r.out.Write(append(b, '\n')); err != nil {
		r.t.Fatal(err)
	}
}

// options: Options is open (on the loop).
func (r *touchRig) options() bool {
	m, ok := overlayOf[*menuOverlay](r.c)
	return ok && m.title == tr.T("Options")
}

func (r *touchRig) optionsOpen() bool {
	var open bool
	_ = r.c.onLoop(func() error { open = r.options(); return nil })
	return open
}

// A tap is a tap however late the renderer took its lift: the lift says
// when the finger lifted (ms after its down, by the touchscreen's clock),
// and the long press waits for the renderer's answer to an ask, which
// comes after the lift it took before. A lift 100 ms after the down,
// taken a second after it, was a long press (Options): the Shell's timer
// went first, and the tap's time was when the Shell read each line.
func TestTouchTapTakenLateIsATap(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch", "alive")
	h := r.heldUp()
	hit := r.row(2)
	r.sayAt("down", 120, 90, &hit, 0)
	time.Sleep(time.Second)
	r.sayAt("up", 120, 90, nil, 100)
	h.letGo()
	r.action("c open")
	r.idle()
	if r.optionsOpen() {
		t.Fatal("the tap opened Options")
	}
}

// A finger held still is long-pressed once the renderer has answered the
// ask sent at the long press's time: no lift or move it took before is
// still on its way. A renderer whose touches say no time (an older
// phone-paint, phone-gui) is long-pressed at that time, as before, and
// asked nothing.
func TestTouchLongPressWaitsForTheRenderer(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch", "alive")
	h := r.heldUp()
	hit := r.row(2)
	r.sayAt("down", 120, 90, &hit, 0)
	until(t, r.c, "ask at the long press's time", func() bool { return h.asked() > 0 })
	time.Sleep(400 * time.Millisecond)
	if r.optionsOpen() {
		t.Fatal("long-pressed before the renderer answered")
	}
	h.letGo()
	until(t, r.c, "Options while held, the renderer having answered", r.options)
	r.sayAt("up", 120, 90, nil, 1200)
	r.noAction()
	if f := r.focus(); f != "c" {
		t.Fatalf("focus on %q, want c", f)
	}

	old := newTouchRig(t, "touch", "alive")
	oh := old.heldUp()
	hit = old.row(2)
	old.say("down", 120, 90, &hit)
	until(t, old.c, "Options while held, unasked", old.options)
	if n := oh.asked(); n != 0 {
		t.Fatalf("%d asks for a touch saying no time", n)
	}
	old.say("up", 120, 90, nil)
	old.noAction()
}

// A down the renderer got round to late says how long before the line
// the finger came down (age, by the touchscreen's clock), and the keys
// the finger presses are at that time: a tap whose down reached the
// Shell a second after the finger came down is no answer to a dialog
// that rose half a second after it came down, though the dialog showed
// by the time the down arrived. Dated by when the Shell read the down,
// the tap answered the dialog: Yes.
func TestTouchDownTakenLateIsNoAnswer(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch", "alive")
	h := r.heldUp()
	yes := make(chan bool, 4)
	o := &confirmOverlay{text: "Pay?", onYes: func() { yes <- true }}
	_ = r.c.onLoop(func() error {
		r.c.pushOverlay(o)
		r.c.overlayShown[o] = time.Now().Add(-500 * time.Millisecond)
		return nil
	})
	choice := TouchHit{Area: "overlay", Kind: "confirm", Choice: ip(0)}
	r.sayDown(60, 170, &choice, 1000)
	time.Sleep(100 * time.Millisecond)
	r.sayAt("up", 60, 170, nil, 100)
	r.idle()
	h.letGo()
	r.idle()
	if len(yes) != 0 {
		t.Fatal("the dialog that rose under the finger took its tap as an answer")
	}
	r.tap(60, 170, choice)
	select {
	case <-yes:
	case <-time.After(5 * time.Second):
		t.Fatal("a tap on the dialog once shown did not answer it")
	}
}

// A finger held whose down reached the Shell a second after it came
// down, by its age, is long-pressed at once, the long press's time
// having passed, as soon as the renderer answers the Shell's ask; not
// the long press's time (0.6 s) after the Shell read the down, as it was.
func TestTouchDownTakenLateIsLongPressedAtOnce(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newTouchRig(t, "touch", "alive")
	r.heldUp().letGo()
	var long time.Duration
	_ = r.c.onLoop(func() error { r.c.settings.A11y.LongPress = 0; long = r.c.touchLong(); return nil })
	hit := r.row(2)
	sent := time.Now()
	r.sayDown(120, 90, &hit, 1000)
	until(t, r.c, "Options while held", r.options)
	if d := time.Since(sent); d >= long {
		t.Fatalf("long-pressed %v after the down reached the Shell, not at once", d.Round(time.Millisecond))
	}
	r.sayAt("up", 120, 90, nil, 1200)
	r.noAction()
	if f := r.focus(); f != "c" {
		t.Fatalf("focus on %q, want c", f)
	}
}
