package shell

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// webHintsUp: the page shows its link hints (nav.js).
const webHintsUp = `{"t":"state","view":1,"url":"http://127.0.0.1:8791/web-test/map/","title":"Map","can_back":true,"hints":true}`

// On a keyboard, l on a web page that no shortcut of the app's takes asks
// the page for its link hints. From then the characters typed are the
// page's, an app's shortcut among them, and Back and Backspace its Escape
// (they end the hints, they do not go back); the arrows go to it as ever.
// Once the page says the hints ended, r is the app's again and Back goes
// back. A character typed before the page said, which it labels nothing
// with, comes back for the app; so it does when the page took no hints. A
// held l is no hint key. Before, l on a page did nothing.
func TestWebHintsKey(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	r.says(webKeysFree)
	r.press(LongRunes("l"))
	r.sent("l held")
	r.press(Runes("l"))
	r.sent("l", `{"key":"hints","t":"key","view":1}`)
	r.says(webHintsUp)
	for _, ch := range []string{"a", "r", "5"} {
		r.press(Runes(ch))
		r.sent(ch+" with the hints up", `{"key":"text","t":"key","text":"`+ch+`","view":1}`)
	}
	r.noAction()
	r.press(Named(KeyBackspace))
	r.sent("Backspace with the hints up", `{"key":"escape","t":"key","view":1}`)
	r.press(Named(KeyEsc))
	r.sent("Back with the hints up", `{"key":"escape","t":"key","view":1}`)
	r.press(Named(KeyDown))
	r.sent("↓ with the hints up", `{"key":"down","t":"key","view":1}`)
	r.says(webKeysFree)
	r.press(Runes("r"))
	r.action("web reload")
	r.sent("r once the hints ended")
	r.press(Named(KeyEsc))
	r.sent("Back once the hints ended", `{"t":"back","view":1}`)

	r.press(Runes("l"))
	r.sent("l again", `{"key":"hints","t":"key","view":1}`)
	r.press(Runes("r"))
	r.sent("r before the page said", `{"key":"text","t":"key","text":"r","view":1}`)
	r.says(`{"t":"unused","view":1,"text":"r"}`)
	r.action("web reload")
	r.says(`{"t":"hints","view":1,"n":-1}`)
	r.press(Runes("r"))
	r.action("web reload")
	r.sent("r once the page took no hints")
}

// The app's own l is its shortcut: the hints are not its, and the Options
// menu offers them without the key.
func TestWebHintsAppKey(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	r.says(webKeysFree)
	_ = r.c.onLoop(func() error {
		v := r.a.top()
		v.S.Actions = append(v.S.Actions, ui.Action{ID: "list", Label: "List", Key: "l"})
		return nil
	})
	r.press(Runes("l"))
	r.action("web list")
	r.sent("the app's l")
	if e, ok := webHintEntryOf(r); !ok || e.key != "" {
		t.Fatalf("the Options menu's entry for the hints: %+v %v, want one without a key", e, ok)
	}
}

// webHintEntryOf is the Options menu's entry for the hints, the menu left
// open.
func webHintEntryOf(r *webTapRig) (menuEntry, bool) {
	return webHintEntryNamed(r, tr.T("Label the links"))
}

func webHintEntryNamed(r *webTapRig, label string) (menuEntry, bool) {
	var e menuEntry
	var ok bool
	_ = r.c.onLoop(func() error {
		r.c.openMenu(r.a, r.a.top(), false)
		for _, x := range r.c.overlays[len(r.c.overlays)-1].(*menuOverlay).entries {
			if x.label == label {
				e, ok = x, true
			}
		}
		return nil
	})
	return e, ok
}

// L (Shift and l) asks the page for the hints that only bring the focus
// to what a label is on; the characters and Back are the page's while
// they show, as l's, and the text screen says what a label does. The
// Options menu has them after Label the links, with L; an app's own L
// wins and leaves the entry without the key; a 9-key pad's menu has
// neither. Before, L on a page did nothing and the menu had no entry.
func TestWebHintsFocusKey(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	_ = r.c.onLoop(func() error { r.c.booted = time.Now().Add(-bootDuration); return nil })
	r.says(webKeysFree)
	r.press(LongRunes("L"))
	r.sent("L held")
	r.press(Runes("L"))
	r.sent("L", `{"focus":true,"key":"hints","t":"key","view":1}`)
	r.says(webHintsUp)
	r.press(Runes("r"))
	r.sent("r with the hints up", `{"key":"text","t":"key","text":"r","view":1}`)
	r.noAction()
	var s string
	_ = r.c.onLoop(func() error { s = r.c.Render().Plain(); return nil })
	if hint := strings.Split(tr.T("Type a label to move the focus there · Back hide the labels"), " · ")[0]; !strings.Contains(s, hint) {
		t.Fatalf("with the hints that bring the focus up the screen does not say %q:\n%s", hint, s)
	}
	r.press(Named(KeyEsc))
	r.sent("Back with the hints up", `{"key":"escape","t":"key","view":1}`)
	r.says(webKeysFree)
	r.press(Runes("l"))
	r.sent("l after them", `{"key":"hints","t":"key","view":1}`)
	r.says(webHintsUp)
	_ = r.c.onLoop(func() error { s = r.c.Render().Plain(); return nil })
	if hint := strings.Split(tr.T("Type a label to open it · Back hide the labels"), " · ")[0]; !strings.Contains(s, hint) {
		t.Fatalf("l's hints up: the screen does not say %q:\n%s", hint, s)
	}
	r.says(webKeysFree)

	open, focus := tr.T("Label the links"), tr.T("Label the links to move the focus")
	e, ok := webHintEntryNamed(r, focus)
	if !ok || e.key != "L" || e.group != tr.T("System") {
		t.Fatalf("the Options menu's entry for the hints that bring the focus: %+v %v, want one in System with L", e, ok)
	}
	var order []string
	_ = r.c.onLoop(func() error {
		for _, x := range r.c.overlays[len(r.c.overlays)-1].(*menuOverlay).entries {
			if x.label == open || x.label == focus {
				order = append(order, x.label)
			}
		}
		return nil
	})
	if len(order) != 2 || order[0] != open {
		t.Fatalf("the menu's hint entries: %q, want %q then %q", order, open, focus)
	}
	r.press(Runes("L"))
	r.sent("L in the menu", `{"focus":true,"key":"hints","t":"key","view":1}`)
	until(t, r.c, "the menu closed", func() bool { return len(r.c.overlays) == 0 })
	r.says(webKeysFree)

	_ = r.c.onLoop(func() error {
		v := r.a.top()
		v.S.Actions = append(v.S.Actions, ui.Action{ID: "list", Label: "List", Key: "L"})
		return nil
	})
	r.press(Runes("L"))
	r.action("web list")
	r.sent("the app's L")
	shut := func() {
		_ = r.c.onLoop(func() error { r.c.overlays[len(r.c.overlays)-1].(*menuOverlay).key(r.c, Key{Name: KeyEsc}); return nil })
	}
	if e, ok := webHintEntryNamed(r, focus); !ok || e.key != "" {
		t.Fatalf("the app has L: the menu's entry %+v %v, want one without a key", e, ok)
	}
	shut()
	if e, ok := webHintEntryOf(r); !ok || e.key != "l" {
		t.Fatalf("the app has L: Label the links %+v %v, want it with l", e, ok)
	}
	shut()
	_ = r.c.onLoop(func() error { r.c.SetKeypad("t9"); return nil })
	if e, ok := webHintEntryNamed(r, focus); ok {
		t.Fatalf("on a 9-key pad the menu has %+v", e)
	}
}

// The labels are as big as the Shell's text: with Large text on, the hint
// keys tell the page its zoom (ui.LargeTextZooms), by which nav.js draws
// them bigger; at the normal size they say none. Before, the labels were
// one size whatever the Shell's text.
func TestWebHintsLargeText(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	r.says(webKeysFree)
	for _, c := range []struct {
		step  int
		key   string
		wants string
	}{
		{0, "l", `{"key":"hints","t":"key","view":1}`},
		{1, "l", `{"key":"hints","t":"key","view":1,"zoom":1.2}`},
		{2, "l", `{"key":"hints","t":"key","view":1,"zoom":1.4}`},
		{2, "L", `{"focus":true,"key":"hints","t":"key","view":1,"zoom":1.4}`},
	} {
		_ = r.c.onLoop(func() error { return r.c.setLargeText(float64(c.step)) })
		r.press(Runes(c.key))
		r.sent(fmt.Sprintf("%s with Large text's step %d", c.key, c.step), c.wants)
		r.says(`{"t":"hints","view":1,"n":-1}`)
		r.says(webKeysFree)
	}
}

// The Options menu of a web page on a keyboard has Label the links (l),
// after the app's own entries: l there, or OK on it, asks the page for
// its hints. A 9-key pad's has none (it cannot type the labels), nor a
// page whose text field has the keys.
func TestWebHintsMenu(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	r.says(webKeysFree)
	e, ok := webHintEntryOf(r)
	if !ok || e.key != "l" || e.group != tr.T("System") {
		t.Fatalf("the Options menu's entry for the hints: %+v %v, want one in System with l", e, ok)
	}
	var after bool
	_ = r.c.onLoop(func() error {
		es := r.c.overlays[len(r.c.overlays)-1].(*menuOverlay).entries
		after = es[0].label == "Reload"
		return nil
	})
	if !after {
		t.Fatal("the app's Reload is not the menu's first entry")
	}
	r.press(Runes("l"))
	r.sent("l in the menu", `{"key":"hints","t":"key","view":1}`)
	until(t, r.c, "the menu closed", func() bool { return len(r.c.overlays) == 0 })
	r.says(webKeysFree)

	r.says(`{"t":"state","view":1,"url":"http://127.0.0.1:8791/web-test/map/","title":"Map","focus":"Search","edit":"search"}`)
	if e, ok := webHintEntryOf(r); ok {
		t.Fatalf("a text field of the page has the keys: the menu has %+v", e)
	}
	_ = r.c.onLoop(func() error { r.c.overlays[len(r.c.overlays)-1].(*menuOverlay).key(r.c, Key{Name: KeyEsc}); return nil })
	r.says(webKeysFree)
	_ = r.c.onLoop(func() error { r.c.SetKeypad("t9"); return nil })
	if e, ok := webHintEntryOf(r); ok {
		t.Fatalf("on a 9-key pad the menu has %+v", e)
	}
}

// The text screen says how to use the labels while the page shows them;
// a page with nothing on the screen to label says so.
func TestWebHintsScreen(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	_ = r.c.onLoop(func() error { r.c.booted = time.Now().Add(-bootDuration); return nil })
	screen := func() string {
		var s string
		_ = r.c.onLoop(func() error { s = r.c.Render().Plain(); return nil })
		return s
	}
	hint := strings.Split(tr.T("Type a label to open it · Back hide the labels"), " · ")[0]
	r.says(webKeysFree)
	r.press(Runes("l"))
	r.sent("l", `{"key":"hints","t":"key","view":1}`)
	r.says(webHintsUp)
	if s := screen(); !strings.Contains(s, hint) {
		t.Fatalf("with the hints up the screen does not say %q:\n%s", hint, s)
	}
	r.says(webKeysFree)
	if s := screen(); strings.Contains(s, hint) {
		t.Fatalf("the hints ended, but the screen says %q:\n%s", hint, s)
	}
	r.press(Runes("l"))
	r.sent("l again", `{"key":"hints","t":"key","view":1}`)
	r.says(`{"t":"hints","view":1,"n":0}`)
	var toast string
	_ = r.c.onLoop(func() error {
		if r.c.toast != nil {
			toast = r.c.toast.body
		}
		return nil
	})
	if want := tr.T("No links, buttons or fields on the screen"); toast != want {
		t.Fatalf("nothing to label: the toast says %q, want %q", toast, want)
	}
	if s := screen(); strings.Contains(s, hint) {
		t.Fatalf("no hints, but the screen says %q:\n%s", hint, s)
	}
}

// webHintsTold is webKeysRig's page, whose app's "web" events that say
// hinted go to hinted, by their link.
type webHintsTold struct {
	*webTapRig
	hinted chan string
}

func newWebHintsTold(t *testing.T) *webHintsTold {
	r := &webHintsTold{webTapRig: webKeysRig(t), hinted: make(chan string, 16)}
	events := func(m ui.Msg) {
		var s map[string]any
		if m.Event == ui.EventWeb && json.Unmarshal([]byte(m.Value), &s) == nil && s["hinted"] == true {
			link, _ := s["link"].(string)
			r.hinted <- link
		}
	}
	r.events.Store(&events)
	return r
}

func (r *webHintsTold) told(what, want string) {
	r.t.Helper()
	select {
	case got := <-r.hinted:
		if got != want {
			r.t.Fatalf("%s: the app was told a hint brought the focus to %q, want %q", what, got, want)
		}
	case <-time.After(5 * time.Second):
		r.t.Fatalf("%s: the app was not told a hint brought the focus to %q", what, want)
	}
}

func (r *webHintsTold) none(what string) {
	r.t.Helper()
	r.idle()
	select {
	case got := <-r.hinted:
		r.t.Fatalf("%s: the app was told a hint brought the focus to %q", what, got)
	case <-time.After(200 * time.Millisecond):
	}
}

// state is the page's state with the ring on focus and link, the hints up
// or not, and the fields more.
func (r *webHintsTold) state(focus, link string, hints bool, more ...string) {
	r.t.Helper()
	r.says(fmt.Sprintf(`{"t":"state","view":1,"url":"http://127.0.0.1:8791/web-test/map/","title":"Map","focus":%q,"link":%q,"can_back":true,"hints":%v%s}`,
		focus, link, hints, strings.Join(more, "")))
}

func (r *webHintsTold) ask(key string) {
	r.t.Helper()
	r.press(Runes(key))
	if key == "L" {
		r.sent(key, `{"focus":true,"key":"hints","t":"key","view":1}`)
	} else {
		r.sent(key, `{"key":"hints","t":"key","view":1}`)
	}
}

func (r *webHintsTold) typed(ch string) {
	r.t.Helper()
	r.press(Runes(ch))
	r.sent(ch+" with the hints up", `{"key":"text","t":"key","text":"`+ch+`","view":1}`)
}

func (r *webHintsTold) key(k, name string) {
	r.t.Helper()
	r.press(Named(k))
	r.sent(k, `{"key":"`+name+`","t":"key","view":1}`)
}

// webHintWaitFor has webHintWait d until the test ends.
func webHintWaitFor(t *testing.T, c *Core, d time.Duration) {
	var wait time.Duration
	_ = c.onLoop(func() error { wait, webHintWait = webHintWait, d; return nil })
	t.Cleanup(func() { _ = c.onLoop(func() error { webHintWait = wait; return nil }) })
}

const (
	webHintForm = "http://127.0.0.1:8791/web-test/form.html"
	webHintNext = "http://127.0.0.1:8791/web-test/next.html"
	webHintFar  = "http://127.0.0.1:8792/far/next"
)

// The hints that only bring the focus (L) tell the app when a label typed
// brought the ring to a link: the "web" event of the page's state that
// says so has the link and hinted, once, for a browser to open it in a
// new page. From a phone-webview whose states do not say which ends the
// hints with a label (its ready says no picks: one before picked), the
// Shell goes by the ring: a link in a frame, said in a later state
// (phone-webview takes the page's focus into the frame after the one that
// ends the hints), is told too. l's hints; Back, an arrow or a character
// no label goes on with ending L's, the ring left on its link; the arrows
// after them; a label on a button; and a link said only after webHintWait
// tell none. Before, no event said hinted.
func TestWebHintsFocusTellsTheApp(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebHintsTold(t)
	state, ask, typed, key, told, none := r.state, r.ask, r.typed, r.key, r.told, r.none
	const form, next, far = webHintForm, webHintNext, webHintFar

	state("Map", "", false)
	ask("L")
	state("Map", "", true)
	typed("a")
	state("Form and image", form, false)
	told("L's label on a link", form)
	state("Form and image", form, false)
	none("the same state said again")

	ask("l")
	state("Form and image", form, true)
	typed("s")
	state("Next", next, false)
	none("l's label on a link")

	ask("L")
	state("Next", next, true)
	key(KeyEsc, "escape")
	state("Next", next, false)
	none("Back ending L's hints on a link")

	ask("L")
	state("Next", next, true)
	typed("z")
	state("Next", next, false)
	none("a character no label of L's goes on with")

	ask("L")
	state("Next", next, true)
	key(KeyDown, "down")
	state("Next", next, false)
	key(KeyDown, "down")
	state("Form and image", form, false)
	none("↓ ending L's hints, and ↓ after them")

	ask("L")
	state("Form and image", form, true)
	typed("d")
	state("Send", "", false)
	none("L's label on a button")

	ask("L")
	state("Send", "", true)
	typed("f")
	state("", "", false)
	state("Far", far, false)
	told("L's label on a link in a frame", far)

	wait := webHintWait
	_ = r.c.onLoop(func() error { webHintWait = 50 * time.Millisecond; return nil })
	ask("L")
	state("Far", far, true)
	typed("d")
	state("Send", "", false)
	time.Sleep(100 * time.Millisecond)
	state("Next", next, false)
	none("a link said after webHintWait")
	_ = r.c.onLoop(func() error { webHintWait = wait; return nil })

	ask("L")
	state("Next", next, true)
	typed("a")
	state("Form and image", form, false)
	told("L's label on a link again", form)
	none("the last label")
}

// From a phone-webview whose state says which ends L's hints with a label
// typed (picked; its ready says picks), the app is told of the link that
// state has, and of no other: the label of the link the ring was on
// already tells it too, and a link in a frame, picked in a later state, is
// told however late. A character no label goes on with, the ring left on
// its link, tells nothing, nor does the ring coming to another link after
// it without picked (the page's own script), picked after another key,
// picked on a button, or picked after l's hints. Before, the label of the
// link the ring was on told nothing (the Shell went by the ring alone), a
// frame's link said after webHintWait neither, and the ring coming to
// another link after a wrong character told it.
func TestWebHintsPickedTellsTheApp(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebHintsTold(t)
	state, ask, typed, key, told, none := r.state, r.ask, r.typed, r.key, r.told, r.none
	const form, next, far, picked = webHintForm, webHintNext, webHintFar, `,"picked":true`
	state("Form and image", form, false)
	r.says(`{"t":"ready","touch":true,"point":true,"resize":true,"picks":true}`)
	r.sent("the ready of a web process up")

	ask("L")
	state("Form and image", form, true)
	typed("a")
	state("Form and image", form, false, picked)
	told("L's label on the link the ring was on", form)
	state("Form and image", form, false)
	none("the same state said again, without picked")

	ask("L")
	state("Form and image", form, true)
	typed("z")
	state("Form and image", form, false)
	none("a character no label of L's goes on with")
	state("Next", next, false)
	none("the ring on another link after it, without picked")

	ask("L")
	state("Next", next, true)
	typed("s")
	key(KeyDown, "down")
	state("Next", next, false, picked)
	none("picked after ↓")

	ask("L")
	state("Next", next, true)
	typed("d")
	state("Send", "", false, picked)
	none("L's label on a button")
	state("Form and image", form, false)
	none("the ring on a link after the button")

	ask("l")
	state("Form and image", form, true)
	typed("s")
	state("Next", next, false, picked)
	none("l's label on a link")

	webHintWaitFor(t, r.c, 50*time.Millisecond)
	ask("L")
	state("Next", next, true)
	typed("f")
	state("", "", false)
	time.Sleep(100 * time.Millisecond)
	state("Far", far, false, picked)
	told("L's label on a link in a frame, picked after webHintWait", far)

	ask("L")
	state("Far", far, true)
	typed("f")
	state("Far", far, false)
	state("Far", far, false, picked)
	told("L's label on the link in a frame the ring was on", far)
	none("the last label")
}
