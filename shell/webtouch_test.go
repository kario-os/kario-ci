package shell

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"
)

// webTouchRig is webTapRig's page whose phone-webview gives a page a
// finger's drag as a touchscreen's where the page takes it (its ready says
// touch); the test plays it, websandbox_test.go has a real one.
func webTouchRig(t *testing.T) (*webTapRig, *syncBuffer) {
	t.Helper()
	r := newWebTapRig(t, "touch")
	logged := &syncBuffer{}
	r.do(func() { r.c.log = log.New(logged, "", 0) })
	go r.wv.proc.read(r.c)
	r.says(`{"t":"ready","touch":true}`)
	return r, logged
}

// probed is the probe msgs start with, for a finger come down at x, y of
// the page's surface: the finger's number, and the messages after it.
func (r *webTapRig) probed(msgs []string, x, y int) (int, []string) {
	r.t.Helper()
	var m struct {
		T             string
		View, N, X, Y int
	}
	if len(msgs) == 0 || json.Unmarshal([]byte(msgs[0]), &m) != nil || m.T != "probe" || m.View != 1 || m.X != x || m.Y != y || m.N <= 0 {
		r.t.Fatalf("the Shell sent the web process %q for a finger come down at %d,%d of the page, want first what the page takes there (probe)", msgs, x, y)
	}
	return m.N, msgs[1:]
}

// downOn is a finger coming down at x, y on the page, whose probe the page
// answers it takes takes; at sx, sy of the page's surface.
func (r *webTapRig) downOn(x, y float64, sx, sy int, takes string) {
	r.t.Helper()
	hit := r.page()
	r.sayAt("down", x, y, &hit, 0)
	n, rest := r.probed(r.toWeb(), sx, sy)
	if len(rest) > 0 {
		r.t.Fatalf("a finger come down: the Shell sent the web process %q after the probe", rest)
	}
	r.says(fmt.Sprintf(`{"t":"probed","view":1,"n":%d,"takes":%q}`, n, takes))
}

func webTouchMsg(phase string, x, y int) string {
	return fmt.Sprintf(`{"phase":%q,"t":"touch","view":1,"x":%d,"y":%d}`, phase, x, y)
}

// logs fails the test where the Shell's log has no line.
func logs(t *testing.T, logged *syncBuffer, line string) {
	t.Helper()
	if !strings.Contains(logged.String(), line+"\n") {
		t.Errorf("the Shell's log has no %q:\n%s", line, logged.String())
	}
}

// A finger dragged up on a page that takes drags up and down where it came
// down (a map: its touch-action, its touch listeners there) is the page's
// own, as a touchscreen's: down where it came down, each move, up where it
// lifted, in the page's surface's pixels; the page does not scroll and the
// body does not move. A map zoomed on the scroll a drag was (its wheel
// events) and got no touch or pointer event of a finger. Sideways, which
// that page does not take there, the drag is → as before.
func TestWebTouchDragIsThePagesOwn(t *testing.T) {
	if !alone(t) {
		return
	}
	r, logged := webTouchRig(t)
	r.downOn(120, 300, 513, 1165, "y")
	for i := 1; i <= 10; i++ {
		r.sayAt("move", 120, 300-10*float64(i), nil, float64(50*i))
	}
	r.sayAt("up", 120, 200, nil, 600)
	want := []string{webTouchMsg("down", 513, 1165)}
	for i := 1; i <= 10; i++ {
		want = append(want, webTouchMsg("move", 513, 1165-45*i))
	}
	want = append(want, webTouchMsg("up", 513, 715))
	r.sent("a drag 100 px up on a page that takes drags up and down", want...)
	r.bodyStill("a drag the page takes")
	logs(t, logged, "touch: drag +0 × -100 px in 600 ms from the body: the web page "+r.wv.key+
		"'s own, as a touchscreen's (it takes drags up and down there), moves sent: 10")

	r.downOn(140, 200, 603, 715, "y")
	for i := 1; i <= 8; i++ {
		r.sayAt("move", 140-10*float64(i), 201, nil, float64(40*i))
	}
	r.sayAt("up", 60, 201, nil, 400)
	r.sent("a drag to the left on that page", `{"key":"right","t":"key","view":1}`)
}

// A page that takes sideways drags there (a slider, a carousel) has them,
// and no ← →; up and down it scrolls as before.
func TestWebTouchSideways(t *testing.T) {
	if !alone(t) {
		return
	}
	r, _ := webTouchRig(t)
	r.downOn(140, 200, 603, 715, "x")
	for i := 1; i <= 8; i++ {
		r.sayAt("move", 140-10*float64(i), 200, nil, float64(40*i))
	}
	r.sayAt("up", 60, 200, nil, 400)
	want := []string{webTouchMsg("down", 603, 715)}
	for i := 1; i <= 8; i++ {
		want = append(want, webTouchMsg("move", 603-45*i, 715))
	}
	want = append(want, webTouchMsg("up", 243, 715))
	r.sent("a drag to the left on a page that takes sideways drags", want...)

	r.downOn(120, 300, 513, 1165, "x")
	for i := 1; i <= 10; i++ {
		r.sayAt("move", 120, 300-10*float64(i), nil, float64(50*i))
	}
	r.sayAt("up", 120, 200, nil, 600)
	want = nil
	for i := 1; i <= 10; i++ {
		want = append(want, fmt.Sprintf(`{"dx":0,"dy":45,"t":"scroll","view":1,"x":513,"y":%d}`, 1165-45*i))
	}
	want = append(want, `{"dx":0,"dy":0,"end":true,"t":"scroll","view":1,"x":513,"y":715}`)
	r.sent("a drag up on that page", want...)
}

// A drag past the slop before the page said what it takes there waits for
// its answer, and catches up with the finger once it comes; lifted
// meanwhile, the finger lifts there then. Without an answer in
// webProbeWait (400 ms) the page takes nothing: the drag scrolls it from
// where the finger came down, and an answer after that changes nothing.
func TestWebTouchWaitsForThePage(t *testing.T) {
	if !alone(t) {
		return
	}
	r, logged := webTouchRig(t)
	hit := r.page()
	answer := func(takes string) int {
		r.t.Helper()
		r.sayAt("down", 120, 300, &hit, 0)
		n, _ := r.probed(r.toWeb(), 513, 1165)
		for i := 1; i <= 4; i++ {
			r.sayAt("move", 120, 300-10*float64(i), nil, float64(50*i))
		}
		r.idle()
		if takes != "-" {
			r.says(fmt.Sprintf(`{"t":"probed","view":1,"n":%d,"takes":%q}`, n, takes))
		}
		return n
	}

	answer("y")
	for i := 5; i <= 10; i++ {
		r.sayAt("move", 120, 300-10*float64(i), nil, float64(50*i))
	}
	r.sayAt("up", 120, 200, nil, 600)
	want := []string{webTouchMsg("down", 513, 1165)}
	for i := 4; i <= 10; i++ {
		want = append(want, webTouchMsg("move", 513, 1165-45*i))
	}
	want = append(want, webTouchMsg("up", 513, 715))
	r.sent("a drag up past the slop before the page said it takes it", want...)

	hit = r.page()
	r.sayAt("down", 120, 300, &hit, 0)
	n, _ := r.probed(r.toWeb(), 513, 1165)
	for i := 1; i <= 4; i++ {
		r.sayAt("move", 120, 300-10*float64(i), nil, float64(50*i))
	}
	r.sayAt("up", 120, 260, nil, 250)
	r.idle()
	r.says(fmt.Sprintf(`{"t":"probed","view":1,"n":%d,"takes":"y"}`, n))
	r.sent("a drag lifted before the page said it takes it",
		webTouchMsg("down", 513, 1165), webTouchMsg("move", 513, 985), webTouchMsg("up", 513, 985))
	logs(t, logged, "touch: drag +0 × -40 px in 250 ms from the body: the web page "+r.wv.key+
		"'s own, as a touchscreen's (it takes drags up and down there), moves sent: 1")

	n = answer("-")
	var got []string
	for end := time.Now().Add(5 * time.Second); len(got) == 0 && time.Now().Before(end); {
		got = r.toWeb()
	}
	if want := `{"dx":0,"dy":180,"t":"scroll","view":1,"x":513,"y":985}`; len(got) != 1 || got[0] != want {
		t.Fatalf("a page that does not say what it takes of a drag: the Shell sent the web process %q, want %q", got, want)
	}
	logs(t, logged, "touch: the web page "+r.wv.key+" did not say within 400ms what it takes of a drag: it takes none")
	r.says(fmt.Sprintf(`{"t":"probed","view":1,"n":%d,"takes":"y"}`, n))
	for i := 5; i <= 10; i++ {
		r.sayAt("move", 120, 300-10*float64(i), nil, float64(50*i))
	}
	r.sayAt("up", 120, 200, nil, 600)
	want = nil
	for i := 5; i <= 10; i++ {
		want = append(want, fmt.Sprintf(`{"dx":0,"dy":45,"t":"scroll","view":1,"x":513,"y":%d}`, 1165-45*i))
	}
	want = append(want, `{"dx":0,"dy":0,"end":true,"t":"scroll","view":1,"x":513,"y":715}`)
	r.sent("the rest of that drag, after the page's late answer", want...)
	r.bodyStill("the drags")
}

// A tap is still a click where it came down, and a swipe in from a side
// edge still Back, of which the page is not asked; a finger the
// touchscreen cancels is lifted on the page where it was.
func TestWebTouchTapEdgeCancel(t *testing.T) {
	if !alone(t) {
		return
	}
	r, logged := webTouchRig(t)
	r.tap(120.1, 200.1, r.page())
	if _, rest := r.probed(r.toWeb(), 513, 715); len(rest) != 1 || rest[0] != `{"t":"tap","view":1,"x":513,"y":715}` {
		t.Fatalf("a tap on a page whose phone-webview takes touches: then %q", rest)
	}

	r.downOn(120, 300, 513, 1165, "xy")
	r.sayAt("move", 120, 280, nil, 50)
	r.sayAt("cancel", 120, 280, nil, 60)
	r.sent("a drag the page takes, cancelled",
		webTouchMsg("down", 513, 1165), webTouchMsg("move", 513, 1075), webTouchMsg("cancel", 513, 1075))

	hit := r.page()
	r.sayAt("down", 10, 200, &hit, 0)
	for i := 1; i <= 8; i++ {
		r.sayAt("move", 10+10*float64(i), 200, nil, float64(30*i))
	}
	r.sayAt("up", 90, 200, nil, 250)
	r.idle()
	for _, m := range r.toWeb() {
		if strings.Contains(m, `"t":"probe"`) || strings.Contains(m, `"t":"touch"`) {
			t.Fatalf("a swipe in from the left edge: the Shell sent the web process %s", m)
		}
	}
	logs(t, logged, "touch: swipe +80 × +0 px in 250 ms from the body: Back")
}
