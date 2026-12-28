package shell

import (
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// dragPage is a finger coming down at x, y0 on the web page and dragged
// to y1 in 10 steps 50 ms apart, then held still for 100 ms and lifted: it
// lets go at rest.
func (r *webTapRig) dragPage(x, y0, y1 float64) {
	r.t.Helper()
	hit := r.page()
	r.sayAt("down", x, y0, &hit, 0)
	for i := 1; i <= 10; i++ {
		r.sayAt("move", x, y0+(y1-y0)*float64(i)/10, nil, float64(50*i))
	}
	r.sayAt("up", x, y1, nil, 600)
}

// flick is a finger coming down at x, y0 on the web page and dragged to
// y1 in 10 steps 5 ms apart, lifted 5 ms later.
func (r *webTapRig) flick(x, y0, y1 float64) {
	r.t.Helper()
	hit := r.page()
	r.sayAt("down", x, y0, &hit, 0)
	for i := 1; i <= 10; i++ {
		r.sayAt("move", x, y0+(y1-y0)*float64(i)/10, nil, float64(5*i))
	}
	r.sayAt("up", x, y1, nil, 55)
}

// webScrollMsg is a scroll message the Shell sent the web process.
type webScrollMsg struct {
	T          string
	View, X, Y int
	DX, DY     int
	End        bool
}

// scrolls is msgs, every one a scroll message of view 1, and how far down
// they scrolled the page altogether.
func scrolls(t *testing.T, msgs []string) ([]webScrollMsg, int) {
	t.Helper()
	var out []webScrollMsg
	sum := 0
	for _, raw := range msgs {
		var m webScrollMsg
		if err := json.Unmarshal([]byte(raw), &m); err != nil || m.T != "scroll" || m.View != 1 || m.DX != 0 {
			t.Fatalf("the Shell sent the web process %s, not a scroll of view 1 up or down", raw)
		}
		out = append(out, m)
		sum += m.DY
	}
	return out, sum
}

// bodyStill fails the test where the body under the web page moved.
func (r *webTapRig) bodyStill(what string) {
	r.t.Helper()
	var dragged bool
	var off float64
	r.do(func() { v := r.c.current().top(); dragged, off = v.dragged, v.dragOff })
	if f := r.frame(); dragged || f.Scroll.Offset != nil {
		r.t.Fatalf("%s moved the body under the web page to %v", what, off)
	}
}

// A finger dragged up or down on a web page scrolls the page as far as it
// went, in the page's surface's pixels (4.5 to a logical pixel on the
// OnePlus 6T), each step as it moves, the wheel on the place of the page
// under the finger; let go at rest, the drag ends there. The body under
// the page does not move: report 018 §7.1, where a drag moved the body, 5
// pixels taller than the page, and the page not at all. The frame offers
// the renderer no drag of the body there.
func TestWebScrollFollowsTheFinger(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebTapRig(t, "touch", "drag")
	var logged syncBuffer
	r.do(func() { r.c.log = log.New(&logged, "", 0) })
	r.dragPage(120, 300, 200)
	var want []string
	for i := 1; i <= 10; i++ {
		want = append(want, fmt.Sprintf(`{"dx":0,"dy":45,"t":"scroll","view":1,"x":513,"y":%d}`, 1165-45*i))
	}
	want = append(want, `{"dx":0,"dy":0,"end":true,"t":"scroll","view":1,"x":513,"y":715}`)
	r.sent("a drag 100 px up", want...)
	r.bodyStill("a drag up")
	if line := "touch: drag +0 × -100 px in 600 ms from the body on the web page " + r.wv.key + ": scrolled the page by 450 px\n"; !strings.Contains(logged.String(), line) {
		t.Errorf("the Shell's log has no %q:\n%s", strings.TrimSuffix(line, "\n"), logged.String())
	}

	r.dragPage(120, 200, 250)
	got, sum := scrolls(t, r.toWeb())
	if n := len(got); sum != -225 || n == 0 || !got[n-1].End || got[n-1].X != 513 || got[n-1].Y != 940 {
		t.Fatalf("a drag 50 px down: %+v, %d px down the page altogether", got, sum)
	}
	r.bodyStill("a drag down")
	if line := "on the web page " + r.wv.key + ": scrolled the page by -225 px\n"; !strings.Contains(logged.String(), line) {
		t.Errorf("the Shell's log has no %q:\n%s", strings.TrimSuffix(line, "\n"), logged.String())
	}
	if n := strings.Count(logged.String(), "scrolled the page by"); n != 2 {
		t.Errorf("the Shell logged %d lines of 2 drags:\n%s", n, logged.String())
	}

	r.do(func() { r.c.booted = time.Now().Add(-bootDuration); r.c.SetTouchSKU(true) })
	if d := r.frame().Drag; d != nil && d.Scroll {
		t.Fatalf("a touch phone's frame of a web page offers the renderer its body: %+v", d)
	}
	r.push(dragDetail)
	if d := r.frame().Drag; d == nil || !d.Scroll {
		t.Fatalf("a touch phone's frame of a page with no web page: %+v", d)
	}
}

// Let go still moving, the page goes on at the finger's speed, slowing
// down as the renderer's lists do (paint/src/gesture.rs) until it stops by
// itself, the wheel where the finger lifted: here 100 px dragged at 2000
// px/s, then 2000 px/s for 325 ms, all in the surface's pixels.
func TestWebScrollFlings(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebTapRig(t, "touch")
	var logged syncBuffer
	r.do(func() { r.c.log = log.New(&logged, "", 0) })
	r.flick(120, 400, 300)
	var msgs []string
	for end := time.Now().Add(raceScale * 10 * time.Second); time.Now().Before(end); {
		if msgs = append(msgs, r.toWeb()...); len(msgs) > 0 && strings.Contains(msgs[len(msgs)-1], `"end":true`) {
			break
		}
	}
	got, sum := scrolls(t, msgs)
	if len(got) < 12 || !got[len(got)-1].End {
		t.Fatalf("a flick of 100 px at 2000 px/s: %+v", got)
	}
	for i, m := range got[10:] {
		if last := i == len(got)-11; m.X != 513 || m.Y != 1165 || m.End != last || !last && m.DY <= 0 {
			t.Fatalf("the fling's step %d: %+v, want one down the page with the wheel where the finger lifted", i, m)
		}
	}
	const dragged, flung = 450, 2000 * 0.325 * 4.5
	if s := float64(sum); s < dragged+flung*0.99 || s > dragged+flung {
		t.Errorf("flung %d px down the page altogether, want %d dragged and up to %.0f flung", sum, dragged, flung)
	}
	m := regexp.MustCompile(`on the web page ` + regexp.QuoteMeta(r.wv.key) + `: scrolled the page by (\d+) px, flung at 2000 px/s\n`).FindStringSubmatch(logged.String())
	if m == nil || m[1] != strconv.Itoa(sum) {
		t.Errorf("the Shell's log does not say the page went %d px, flung at 2000 px/s:\n%s", sum, logged.String())
	}
	r.bodyStill("a flick")
}

// A finger coming down stops a page flung where it is, and lifted is no
// tap of the page, as on a list the renderer flings.
func TestWebScrollFlingCaught(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebTapRig(t, "touch")
	var logged syncBuffer
	r.do(func() { r.c.log = log.New(&logged, "", 0) })
	r.flick(120, 400, 300)
	r.tap(120, 200, r.page())
	got, _ := scrolls(t, r.toWeb())
	if n := len(got); n < 11 || !got[n-1].End || got[n-1].DY != 0 || slices.ContainsFunc(got[:n-1], func(m webScrollMsg) bool { return m.End }) {
		t.Fatalf("a flick, then a tap: %+v, want its fling ended where it was", got)
	}
	if !strings.Contains(logged.String(), " px/s; stopped by a finger\n") {
		t.Errorf("the Shell's log does not say a finger stopped the fling:\n%s", logged.String())
	}
	time.Sleep(100 * time.Millisecond)
	r.sent("after the fling caught")
}

// A drag beside the page's picture, on a page that shows no frame of its
// own yet or whose web process ended does nothing: neither the page nor
// the body moves.
func TestWebScrollOnlyOnThePicture(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebTapRig(t, "touch")
	var logged syncBuffer
	r.do(func() { r.c.log = log.New(&logged, "", 0) })
	r.laidOut(260, []float64{0}, 262)
	r.dragPage(30, 200, 100)
	r.sent("a drag beside the page's picture")
	r.bodyStill("a drag beside the page's picture")

	r.laidOut(webTapArea, []float64{0}, webTapArea+2)
	r.do(func() { r.wv.frames = 0 })
	r.dragPage(120, 300, 200)
	r.sent("a drag on a page still opening")
	r.do(func() { r.wv.frames, r.wv.crashed = 1, true })
	r.dragPage(120, 300, 200)
	r.sent("a drag on a page whose web process ended")
	r.bodyStill("a drag on a page with no picture")
	if n := strings.Count(logged.String(), ": nothing (not on a web page's picture)\n"); n != 3 {
		t.Errorf("the Shell logged %d drags off the page's picture, want 3:\n%s", n, logged.String())
	}
}
