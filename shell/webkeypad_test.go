package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// A web page's text fields and the on-screen keypad on a phone like the
// OnePlus 6T (report 018 §7.1): the test plays the page's phone-webview,
// saying what nav.js says of the page's focus, and reads what the Shell
// sends the page. websandbox_test.go has nav.js itself in a real one.

var webFieldPage = ui.Screen{ID: "page", Title: "Page", Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: "https://example.com/"}}}

// webFieldRig is keypadRig (the 6T without a keyboard) with webFieldPage
// on top; web is phone-webview's end of the page's control socket, node
// the web node's place in the body.
type webFieldRig struct {
	*touchRig
	wv   *webView
	web  *net.UnixConn
	node int
}

func newWebFieldRig(t *testing.T) *webFieldRig {
	t.Helper()
	return webFieldRigOn(t, keypadRig(t))
}

// webFieldRigOn is newWebFieldRig on rig (keypadRigOn's, of another SKU).
func webFieldRigOn(t *testing.T, rig *touchRig) *webFieldRig {
	t.Helper()
	return webFieldRigWith(t, rig, webFieldPage)
}

// webFieldRigWith is webFieldRigOn with screen on top, whose last node is
// the web node.
func webFieldRigWith(t *testing.T, rig *touchRig, screen ui.Screen) *webFieldRig {
	t.Helper()
	r := &webFieldRig{touchRig: rig, node: len(screen.Body) - 1}
	shell, web := webPair(t)
	r.web = web
	_ = r.c.onLoop(func() error {
		r.c.webprocs[r.a.M.ID] = &webProc{app: r.a, cmd: &exec.Cmd{}, ctl: shell}
		return nil
	})
	r.push(screen)
	_ = r.c.onLoop(func() error {
		v := r.a.top()
		r.wv = r.c.webviews[webKey(r.a, v, &v.S.Body[r.node])]
		return nil
	})
	if r.wv == nil {
		t.Fatal("the page has no web view")
	}
	r.sent()
	return r
}

// state is phone-webview's state of the page (s's fields as nav.js
// reported them), and a frame drawn after it.
func (r *webFieldRig) state(s webMsg) {
	r.t.Helper()
	s.T, s.View = "state", r.wv.id
	_ = r.c.onLoop(func() error { r.c.webMessage(r.wv.proc, s, nil); return nil })
	r.drawn()
}

// sent is what the Shell sent the page since the last call: each message
// without its view, as JSON with its keys in order.
func (r *webFieldRig) sent() []string {
	r.t.Helper()
	var out []string
	buf := make([]byte, 1<<16)
	for {
		_ = r.web.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		n, err := r.web.Read(buf)
		if err != nil {
			return out
		}
		var m map[string]any
		if err := json.Unmarshal(buf[:n], &m); err != nil {
			r.t.Fatalf("the Shell sent %q: %v", buf[:n], err)
		}
		delete(m, "view")
		b, _ := json.Marshal(m)
		out = append(out, string(b))
	}
}

// typed is the texts the Shell set in the page's field since the last
// call, and the number it gave each ("<nil>" for none).
func (r *webFieldRig) typed() (texts, seqs []string) {
	r.t.Helper()
	for _, s := range r.sent() {
		var m map[string]any
		if json.Unmarshal([]byte(s), &m) == nil && m["t"] == "value" {
			texts, seqs = append(texts, fmt.Sprint(m["value"])), append(seqs, fmt.Sprint(m["seq"]))
		}
	}
	return texts, seqs
}

// said is phone-webview's state of the page as it sends it, in JSON.
func (r *webFieldRig) said(raw string) {
	r.t.Helper()
	var m webMsg
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		r.t.Fatal(err)
	}
	r.state(m)
}

// nav.js says a focus move up to three times (its ring, the field's
// focusin, the last control's focusout), each two frames on. One the page
// made before it took the Shell's first letter, coming after the Shell set
// it, does not empty the field under the second letter (the selftest's
// web form case once lost the first of two). The page's word counts again
// once it is of the Shell's last text: the page emptying the field itself
// (a chat page that sent it) is followed; and a phone-webview that does
// not number the texts is followed as before.
func TestWebFieldStateOlderThanTheText(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebFieldRig(t)
	const field = `"url":"https://example.com/","title":"Example","focus":"Code","edit":"number"`
	r.said(`{` + field + `,"value":"","value_seq":0}`)
	r.sent()
	r.keys("4")
	r.said(`{` + field + `,"value":"","value_seq":0}`)
	r.keys("2")
	texts, seqs := r.typed()
	if want := []string{"4", "42"}; !slices.Equal(texts, want) {
		t.Fatalf("4, the page's state from before it took the 4, then 2: the Shell set the field to %q, want %q", texts, want)
	}
	if want := []string{"1", "2"}; !slices.Equal(seqs, want) {
		t.Errorf("the Shell numbered its texts %q, want %q", seqs, want)
	}
	if got := r.value("web"); got != "42" {
		t.Errorf("the Shell's copy of the field is %q", got)
	}

	r.said(`{` + field + `,"value":"42","value_seq":2}`)
	r.said(`{` + field + `,"value":"","value_seq":2}`)
	r.keys("7")
	if texts, seqs := r.typed(); !slices.Equal(texts, []string{"7"}) || !slices.Equal(seqs, []string{"3"}) {
		t.Errorf("the page emptied the field after taking the Shell's last text, then 7: the Shell set %q numbered %q, want 7 numbered 3", texts, seqs)
	}

	r.said(`{` + field + `,"value":"5"}`)
	r.keys("1")
	if texts, _ := r.typed(); !slices.Equal(texts, []string{"51"}) {
		t.Errorf("a phone-webview that does not number the texts said 5, then 1: the Shell set %q, want 51", texts)
	}
}

// The page's own change to its field's text (value_own: a chat's box
// emptied once its message went) is the Shell's copy where no text of the
// Shell's is on its way, and is logged so, without the text; one made
// while the Shell's next text was on its way loses to it, logged too. A
// page changing its field every frame gets 16 lines of it in a view, and
// one saying so.
func TestWebFieldOwnChange(t *testing.T) {
	const most = 16
	s := newLinkShell(t)
	var logged bytes.Buffer
	s.c.log = log.New(&logged, "", 0)
	state := func(value string, taken uint32, own bool) {
		said := map[string]any{"t": "state", "view": s.wv.id, "url": linkShop, "title": "Shop", "focus": "Message", "edit": "text",
			"value": value, "value_seq": taken}
		if own {
			said["value_own"] = true
		}
		b, _ := json.Marshal(said)
		var m webMsg
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		s.c.webMessage(s.wv.proc, m, nil)
	}
	state("hi there", 0, false)
	s.wv.values = 1
	s.wv.value = "hi there"
	state("", 1, true)
	if s.wv.value != "" {
		t.Fatalf("the page emptied its field itself, having taken the Shell's text: the Shell's copy is %q", s.wv.value)
	}
	s.wv.values = 2
	s.wv.value = "n"
	state("hi", 1, true)
	if s.wv.value != "n" {
		t.Fatalf("the page changed its field itself before it took the Shell's next text: the Shell's copy is %q, want n", s.wv.value)
	}
	key := "web view " + s.wv.key + ": "
	if got, want := logged.String(), key+"a text field (\"text\") has the page's focus\n"+
		key+"the page changed its text field's text itself; the Shell follows\n"+
		key+"the page changed its text field's text itself while the Shell's text 2 was on its way, which wins\n"; got != want {
		t.Fatalf("logged:\n%s\nwant:\n%s", got, want)
	}
	for i := range 4 * most {
		state(fmt.Sprint(i), 2, true)
	}
	lines := strings.Split(strings.TrimSuffix(logged.String(), "\n"), "\n")
	if len(lines) != 1+most+1 || !strings.HasSuffix(lines[most+1], ": 16 of the page's own changes to its text field logged, no more") {
		t.Errorf("a page changing its field every frame logged %d lines, the last %q", len(lines), lines[len(lines)-1])
	}
	if strings.Contains(logged.String(), "there") || strings.Contains(logged.String(), "Message") {
		t.Errorf("the log has the field's label or text:\n%s", logged.String())
	}
}

// Regression: on a phone with a 9-key pad of its own (ref-t9, ref-flip),
// a letter tapped into a page's text field went in, once the multi-tap
// timeout ended it, after the Shell's own copy of the field's text, though
// the page had said another since: the box the page emptied once its
// message went had the message back before the letter. It goes in after
// the text the page last said the field holds, as a key's does.
func TestWebFieldMultiTapAfterThePagesText(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webFieldRigOn(t, keypadRigOn(t, SKU{Device: "bar-t9", Keypad: "t9"}))
	const field = `"url":"https://example.com/","title":"Chat","focus":"Message","edit":"text"`
	r.said(`{` + field + `,"value":"","value_seq":0}`)
	r.do(func() { r.c.SetIMEMode(string(ime.Lower)) })
	r.sent()
	r.do(func() {
		r.c.Key(Runes("2"))
		r.c.Key(Runes("3"))
	})
	if texts, _ := r.typed(); !slices.Equal(texts, []string{"a"}) {
		t.Fatalf("2, then 3 in abc: the Shell set %q, want a, d pending", texts)
	}
	r.said(`{` + field + `,"value":"a","value_seq":1}`)
	r.said(`{` + field + `,"value":"","value_seq":1,"value_own":true}`)
	time.Sleep(ime.MultiTapTimeout + 100*time.Millisecond)
	r.do(func() { r.c.imeTick() })
	if texts, _ := r.typed(); !slices.Equal(texts, []string{"d"}) {
		t.Errorf("a in the field, d pending, the page emptying the field itself: the timeout put in %q, want d alone", texts)
	}
}

// Regression: on a phone with a 9-key pad of its own, a symbol picked
// from the table (*) for a page's text field went into the Shell's copy
// of the field alone: the page never had it, and the next key put the
// page's text back over it. It goes in as typed, after the text the page
// last said the field holds.
func TestWebFieldSymbol(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webFieldRigOn(t, keypadRigOn(t, SKU{Device: "bar-t9", Keypad: "t9"}))
	r.said(`{"url":"https://example.com/","title":"Chat","focus":"Message","edit":"text","value":"hi","value_seq":0}`)
	r.sent()
	r.do(func() { r.c.Key(Runes("*")) })
	r.do(func() { r.c.Key(Named(KeyEnter)) })
	if texts, _ := r.typed(); !slices.Equal(texts, []string{"hi\uff0c"}) {
		t.Errorf("hi in the page's field, then * and OK on the symbol table's first: the Shell set %q, want hi\uff0c", texts)
	}
}

// A text field the page focuses (the keys' ring or the page's own script:
// phone-webview says the same of both) brings up the keypad of its kind,
// and the keypad's keys type into it: the text, through the input method,
// goes to the page as the field's value; OK puts a word in, then sends the
// form, at once where no word is composed (an empty search field, an
// e-mail address: its letters go in as typed). A page that focuses
// nothing, or a link, leaves the keypad away and the input method on the
// phone's own keys, as does a field that lost the page's focus or a page
// gone on to another.
func TestSoftKeypadWebField(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebFieldRig(t)
	const page = "https://example.com/"
	none := func(when string) {
		t.Helper()
		layout := r.layout()
		var keys ime.Keypad
		_ = r.c.onLoop(func() error { keys = r.c.ime.Keypad(); return nil })
		if layout != "" || r.keypad() != nil || keys != ime.T9Pad {
			t.Errorf("%s: the keypad is %q, the input method has the %s keys", when, layout, keys)
		}
	}
	r.state(webMsg{URL: page, Loading: true})
	none("the page loading")
	r.state(webMsg{URL: page, Title: "Example"})
	none("the page loaded, nothing focused")
	r.state(webMsg{URL: page, Title: "Example", Focus: "More information"})
	none("a link focused")

	for _, c := range []struct{ edit, layout string }{
		{"text", keypadQwerty}, {"search", keypadQwerty}, {"email", keypadEmail}, {"url", keypadURL},
		{"password", keypadPassword}, {"tel", keypadPhone}, {"number", keypadDigits},
	} {
		r.state(webMsg{URL: page, Title: "Example", Focus: "Field", Edit: c.edit})
		if got := r.layout(); got != c.layout || r.keypad() == nil {
			t.Errorf("a field of kind %s: the keypad is %q, want %q", c.edit, got, c.layout)
		}
	}

	r.state(webMsg{URL: page, Title: "Example", Focus: "Code", Edit: "number"})
	r.sent()
	r.keys("4", "2")
	if got, want := r.sent(), []string{`{"seq":1,"t":"value","value":"4"}`, `{"seq":2,"t":"value","value":"42"}`}; !slices.Equal(got, want) {
		t.Errorf("4 and 2 on the keypad sent the page %q, want %q", got, want)
	}

	r.state(webMsg{URL: page, Title: "Example", Focus: "E-mail", Edit: "email"})
	r.keys("m", "e", "@", "k", "a", "r", "i", "o", ".", "c", "n")
	mail := regexp.MustCompile(`^\{"seq":\d+,"t":"value","value":"me@kario.cn"\}$`)
	if got := r.sent(); len(got) == 0 || !mail.MatchString(got[len(got)-1]) || slices.Contains(got, `{"t":"submit"}`) {
		t.Errorf("an e-mail address sent the page %q, want its value me@kario.cn last and no form sent", got)
	}
	if got := r.value("web"); got != "me@kario.cn" {
		t.Errorf("the Shell's copy of the field is %q", got)
	}
	r.key(KeyEnter, false)
	if got := r.sent(); !slices.Equal(got, []string{`{"t":"submit"}`}) {
		t.Errorf("OK sent the page %q, want the form sent", got)
	}

	r.state(webMsg{URL: page, Title: "Example", Focus: "Search", Edit: "search"})
	r.key(KeyEnter, false)
	if got := r.sent(); !slices.Equal(got, []string{`{"t":"submit"}`}) {
		t.Errorf("OK in an empty search field sent the page %q, want the form sent", got)
	}
	r.state(webMsg{URL: page, Title: "Example", Focus: "Search"})
	none("the field lost the page's focus")
	r.state(webMsg{URL: page, Title: "Example", Focus: "Search", Edit: "search"})
	if got := r.layout(); got != keypadQwerty {
		t.Fatalf("the field focused again: the keypad is %q", got)
	}
	r.state(webMsg{URL: page + "search?q=kario", Loading: true})
	none("the page gone on to the next")
}

// Regression: on a keyboard phone in English, ↓ in a page's text field (a
// <textarea> is one to the Shell too) paged the candidates of the word
// being typed, and the page's focus stayed on a sign-up form's name. The
// word goes to the page as typed, then ↓ moves the page's focus.
func TestKeyboardDownInAWebField(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webFieldRigOn(t, keypadRigOn(t, SKU{Device: "bar-qwerty", Keypad: "qwerty"}))
	r.state(webMsg{URL: "https://example.com/", Title: "Sign up", Focus: "Name", Edit: "text"})
	_ = r.c.onLoop(func() error {
		r.c.SetKeypad("qwerty")
		r.c.SetIMEMode("en")
		return nil
	})
	if got := r.layout(); got != "" {
		t.Fatalf("a keyboard phone shows the keypad %q", got)
	}
	r.sent()
	_ = r.c.onLoop(func() error {
		r.c.Key(Runes("alic"))
		r.c.Key(Named(KeyDown))
		return nil
	})
	got := r.sent()
	word := regexp.MustCompile(`^\{"seq":\d+,"t":"value","value":"alic"\}$`)
	if len(got) != 2 || !word.MatchString(got[0]) || got[1] != `{"key":"down","t":"key"}` {
		t.Errorf("alic, then \u2193 in the page's name field sent the page %q, want the value alic, then \u2193", got)
	}
}

// pictured: the page shows its first frame, as large as the 6T's pages,
// laid out by the renderer above the keypad as TestWebTapOnlyOnThePicture
// has it, so that a finger's tap on it is a tap there (tapPage).
func (r *webFieldRig) pictured() {
	r.t.Helper()
	surface := webMemfd(r.t, webSurfaceBytes(1026, 1892), 1026, 1892, true)
	r.do(func() { r.wv.file, r.wv.frames, r.wv.w, r.wv.h = surface, 1, 1026, 1892 })
	r.laidOut(260, []float64{0}, 262)
}

// tapPage is a finger's tap on the pictured page, at 513, 430 of it.
func (r *webFieldRig) tapPage() {
	r.t.Helper()
	r.drawn()
	r.tap(120.1, 100.1, r.row(0))
	r.idle()
}

func (r *webFieldRig) composing() (on bool) {
	r.do(func() { on = r.c.ime.Composing() })
	return on
}

// webValue matches the Shell setting the page's field to text.
func webValue(text string) *regexp.Regexp {
	return regexp.MustCompile(`^\{"seq":\d+,"t":"value","value":"` + regexp.QuoteMeta(text) + `"\}$`)
}

// Regression (wt-keyboarddownword's open item): on the 6T a tap on the
// page while a word was being composed in its text field went to the page
// alone; the page moved its focus to the field or control tapped, and the
// word, never given to the page, was dropped with the field it was for.
// The word goes to the page first, as a tap elsewhere in the Shell puts it
// in (commitIME: what OK takes, the highlighted candidate; for pinyin the
// first, for English the letters as typed, the bar's first), after the
// text the page last said its field holds; then the tap. So too where the
// tap gives a control of the page's own the keys (a map).
func TestWebTapPutsTheWordInFirst(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebFieldRig(t)
	r.pictured()
	const page, nihao, tapped = "https://example.com/", "\u4f60\u597d", `{"t":"tap","x":513,"y":430}`
	r.state(webMsg{URL: page, Title: "Sign up", Focus: "Name", Edit: "text"})
	r.sent()
	r.keys("n", "i", "h", "a", "o")
	if cands := r.candidates(); len(cands) == 0 || cands[0] != nihao {
		t.Fatalf("nihao: the candidates are %q", cands)
	}
	r.tapPage()
	if got := r.sent(); len(got) != 2 || !webValue(nihao).MatchString(got[0]) || got[1] != tapped {
		t.Errorf("nihao, then a tap on the page sent it %q, want the value %q, then the tap", got, nihao)
	}

	r.state(webMsg{URL: page, Title: "Sign up", Focus: "City", Edit: "text"})
	if r.composing() {
		t.Fatal("the page's focus on the field tapped: still composing")
	}
	r.do(func() { r.c.SetIMEMode("en") })
	r.keys("a", "l", "i", "c")
	r.said(`{"url":"` + page + `","title":"Sign up","focus":"City","edit":"text","value":"Hi ","value_seq":1}`)
	r.tapPage()
	if got := r.sent(); len(got) != 2 || !webValue("Hi alic").MatchString(got[0]) || got[1] != tapped {
		t.Errorf("alic in English, the page's script having put Hi in the field meanwhile, then a tap on the page's map: sent %q, want the value \"Hi alic\", then the tap", got)
	}
	r.state(webMsg{URL: page, Title: "Sign up", Focus: "Map", Keys: true})
	r.do(func() { r.c.Key(Named(KeyLeft)) })
	if got := r.sent(); !slices.Equal(got, []string{`{"key":"left","t":"key"}`}) || r.composing() || r.layout() != "" {
		t.Errorf("the map taking the keys, then \u2190: sent the page %q (composing: %v, keypad %q), want \u2190 alone", got, r.composing(), r.layout())
	}
}

// The keypad's keys and a tap on a candidate are no taps on the page: the
// word goes on composing under the keys, and the candidate tapped goes in
// alone. A drag that only scrolls the page moves no focus (nav.js), so the
// word stays composing there too, to go on with after it.
func TestWebKeypadAndDragKeepTheWord(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebFieldRig(t)
	r.pictured()
	r.state(webMsg{URL: "https://example.com/", Title: "Reply", Focus: "Message", Edit: "text"})
	r.sent()
	r.keys("n", "i")
	if got := r.sent(); len(got) > 0 || !r.composing() {
		t.Fatalf("n and i on the keypad sent the page %q (composing: %v), want nothing", got, r.composing())
	}
	hit := r.row(0)
	r.drawn()
	r.sayAt("down", 120, 150, &hit, 0)
	for i := 1; i <= 10; i++ {
		r.sayAt("move", 120, 150-5*float64(i), nil, float64(50*i))
	}
	r.sayAt("up", 120, 100, nil, 600)
	r.idle()
	got := r.sent()
	for _, m := range got {
		if !strings.Contains(m, `"t":"scroll"`) {
			t.Fatalf("a drag up the page while ni was composing sent it %q, want it scrolled alone", got)
		}
	}
	if len(got) == 0 || !r.composing() {
		t.Fatalf("a drag up the page while ni was composing sent it %q (composing: %v), want it scrolled and the word composing", got, r.composing())
	}
	r.keys("h", "a", "o")
	cands := r.candidates()
	if len(cands) < 2 {
		t.Fatalf("nihao after the drag: the candidates are %q", cands)
	}
	var row int
	r.do(func() { row = len(r.c.ime.Rows()) - 1 })
	second := 1
	r.drawn()
	r.tap(120, 600, TouchHit{Area: "ime", Row: row, Item: &second})
	r.idle()
	if got := r.sent(); len(got) != 1 || !webValue(cands[1]).MatchString(got[0]) {
		t.Errorf("a tap on the second candidate sent the page %q, want the value %q alone", got, cands[1])
	}
}

// fingerOn is a finger coming down at x, y on the pictured page, whose
// phone-webview gives a page a finger's drag as a touchscreen's (its ready
// said touch): the Shell asks the page what it takes there and nothing
// else. The probe's number.
func (r *webFieldRig) fingerOn(x, y float64) int {
	r.t.Helper()
	r.do(func() { r.wv.proc.touch = true })
	hit := r.row(r.node)
	r.drawn()
	r.sayAt("down", x, y, &hit, 0)
	r.idle()
	got := r.sent()
	var m struct {
		T string
		N int
	}
	if len(got) != 1 || json.Unmarshal([]byte(got[0]), &m) != nil || m.T != "probe" || m.N <= 0 {
		r.t.Fatalf("a finger come down on the page sent it %q, want what the page takes there asked alone (probe)", got)
	}
	return m.N
}

// takes is the page's answer to probe n: it takes the axes takes there.
func (r *webFieldRig) takes(n int, takes string) {
	r.do(func() { r.c.webMessage(r.wv.proc, webMsg{T: "probed", View: r.wv.id, N: n, Takes: takes}, nil) })
}

// dragUp is the finger of probe n dragged 100 px up from x, y and lifted,
// the page answering it takes takes there before the finger moves, or
// (late) only after it went past the slop.
func (r *webFieldRig) dragUp(n int, x, y float64, takes string, late bool) {
	r.t.Helper()
	if !late {
		r.takes(n, takes)
	}
	for i := 1; i <= 10; i++ {
		r.sayAt("move", x, y-10*float64(i), nil, float64(50*i))
		if late && i == 4 {
			r.idle()
			r.takes(n, takes)
		}
	}
	r.sayAt("up", x, y-100, nil, 600)
	r.idle()
}

// Regression (wt-webtapcommit's open item): on the 6T a drag on a page
// that takes it as a touchscreen's (a map under its search field), while a
// word was being composed in the page's field, went to the page as touch
// events alone; a page whose script moves or drops its focus under the
// finger (the map blurring the field as it pans) had the word, never
// given to it, dropped with the field. As before a tap, the word goes to
// the page first, as OK would put it in, then the finger: whether the
// page said what it takes before the finger went past the slop or only
// after.
func TestWebTouchDragPutsTheWordInFirst(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebFieldRig(t)
	r.pictured()
	const page, nihao, down = "https://example.com/", "\u4f60\u597d", `{"phase":"down","t":"touch","x":513,"y":793}`
	for _, late := range []bool{false, true} {
		when := map[bool]string{false: "the page answering before the finger moved", true: "the page answering only past the slop"}[late]
		r.state(webMsg{URL: page, Title: "Map", Focus: "Search", Edit: "search"})
		r.sent()
		r.keys("n", "i", "h", "a", "o")
		if cands := r.candidates(); len(cands) == 0 || cands[0] != nihao {
			t.Fatalf("%s: nihao: the candidates are %q", when, cands)
		}
		r.dragUp(r.fingerOn(120.1, 150.1), 120.1, 150.1, "y", late)
		got := r.sent()
		if len(got) < 3 || !webValue(nihao).MatchString(got[0]) || got[1] != down || !strings.Contains(got[len(got)-1], `"phase":"up"`) {
			t.Errorf("%s: nihao, then a drag up the page, which takes it there, sent the page %q; want the value %q, then the finger: down, its moves, up", when, got, nihao)
		}
		for _, m := range got[min(2, len(got)):] {
			if !strings.Contains(m, `"t":"touch"`) {
				t.Errorf("%s: the drag the page takes sent it %s", when, m)
			}
		}
		if r.composing() {
			t.Errorf("%s: still composing after the drag the page took", when)
		}
		r.state(webMsg{URL: page, Title: "Map", Focus: "Map"})
	}
}

// A drag on a page that does not take it there, though its phone-webview
// gives touches (nothing under the finger takes a drag, or only sideways
// drags where this one goes up), scrolls the page and moves no focus: a
// phrase half typed stays composing, to go on with once the user has
// read back (no early commit of pinyin), whether the page answered before
// the finger moved or only past the slop.
func TestWebTouchScrollKeepsTheWord(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebFieldRig(t)
	r.pictured()
	r.state(webMsg{URL: "https://example.com/", Title: "Reply", Focus: "Message", Edit: "text"})
	r.sent()
	r.keys("n", "i")
	for _, c := range []struct {
		takes string
		late  bool
	}{{"", false}, {"x", true}} {
		r.dragUp(r.fingerOn(120.1, 150.1), 120.1, 150.1, c.takes, c.late)
		got := r.sent()
		for _, m := range got {
			if !strings.Contains(m, `"t":"scroll"`) {
				t.Fatalf("a drag up a page taking %q there (late: %v) while ni was composing sent it %q, want it scrolled alone", c.takes, c.late, got)
			}
		}
		if len(got) == 0 || !r.composing() {
			t.Fatalf("a drag up a page taking %q there (late: %v) while ni was composing sent it %q (composing: %v), want it scrolled and the word composing", c.takes, c.late, got, r.composing())
		}
	}
	r.keys("h", "a", "o")
	r.key(KeyEnter, false)
	if got := r.sent(); len(got) != 1 || !webValue("\u4f60\u597d").MatchString(got[0]) {
		t.Errorf("ni, the drags, hao, then OK sent the page %q, want the value \u4f60\u597d alone", got)
	}
}

// A word composed in one of the Shell's own fields beside a page stays
// composing under a drag the page takes: the page's script cannot move
// the Shell's focus.
func TestWebTouchDragLeavesTheShellsField(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webFieldRigWith(t, keypadRig(t), ui.Screen{ID: "beside", Title: "Beside", Body: []ui.Node{
		{Kind: ui.KindInput, ID: "q", Placeholder: "Search"},
		{Kind: ui.KindWeb, ID: "web", Src: "https://example.com/"},
	}})
	surface := webMemfd(t, webSurfaceBytes(1026, 1892), 1026, 1892, true)
	r.do(func() { r.wv.file, r.wv.frames, r.wv.w, r.wv.h = surface, 1, 1026, 1892 })
	r.laidOut(260, []float64{0, 40}, 262)
	if f := r.focus(); f != "q" {
		t.Fatalf("focus on %q, want the Shell's field", f)
	}
	r.keys("n", "i", "h", "a", "o")
	r.sent()
	r.dragUp(r.fingerOn(120.1, 190.1), 120.1, 190.1, "y", false)
	got := r.sent()
	if len(got) < 2 || !strings.Contains(got[0], `"phase":"down"`) || !strings.Contains(got[len(got)-1], `"phase":"up"`) {
		t.Errorf("a drag up the page, which takes it there, sent it %q, want the finger: down, its moves, up", got)
	}
	for _, m := range got {
		if !strings.Contains(m, `"t":"touch"`) {
			t.Errorf("the drag the page takes sent it %s", m)
		}
	}
	if !r.composing() || r.value("q") != "" {
		t.Errorf("nihao in the Shell's field, then a drag the page beside it takes: composing %v, the field holds %q; want nihao composing", r.composing(), r.value("q"))
	}
}

// The Shell's log says when a text field of the page has the focus, of
// what kind, and when none has: not the field's label or text. A page
// moving its focus in a loop gets 64 lines of it in a view, and one saying
// so.
func TestWebFieldLogged(t *testing.T) {
	const most = 64
	s := newLinkShell(t)
	var logged bytes.Buffer
	s.c.log = log.New(&logged, "", 0)
	state := func(edit string) {
		s.c.webMessage(s.wv.proc, webMsg{T: "state", View: s.wv.id, URL: linkShop, Title: "Shop", Focus: "Card number", Edit: edit, Value: "4111"}, nil)
	}
	state("tel")
	state("tel")
	state("")
	if got, want := logged.String(), "web view "+s.wv.key+": a text field (\"tel\") has the page's focus\nweb view "+s.wv.key+": no text field has the page's focus\n"; got != want {
		t.Fatalf("logged:\n%s\nwant:\n%s", got, want)
	}
	for i := range 2 * most {
		state(map[bool]string{true: "text"}[i%2 == 0])
	}
	lines := strings.Split(strings.TrimSuffix(logged.String(), "\n"), "\n")
	if len(lines) != most+1 || !strings.HasSuffix(lines[most], ": 64 changes of the page's text field logged, no more") {
		t.Errorf("a page moving its focus in a loop logged %d lines, the last %q", len(lines), lines[len(lines)-1])
	}
	if strings.Contains(logged.String(), "Card") || strings.Contains(logged.String(), "4111") {
		t.Errorf("the log has the field's label or text:\n%s", logged.String())
	}
}

// Back with the keypad up on a page's text field puts the keypad away, as
// in the Shell's own fields: the page stays where it is, the next Back goes
// back in it. A tap on the page brings the keypad back and is no OK there
// (OK would send the form); a field the page focuses next brings it too.
func TestSoftKeypadWebBack(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebFieldRig(t)
	field := webMsg{URL: "https://example.com/search", Title: "Search", CanBack: true, Focus: "Search", Edit: "search"}
	r.state(field)
	if got := r.layout(); got != keypadQwerty {
		t.Fatalf("under the search field the keypad is %q", got)
	}
	r.sent()
	back := func() {
		r.drawn()
		r.tap(120, 26, TouchHit{Area: "title"})
		r.idle()
	}
	back()
	if got := r.layout(); got != "" {
		t.Fatalf("after Back the keypad is %q", got)
	}
	if got := r.sent(); len(got) > 0 {
		t.Fatalf("Back with the keypad up sent the page %q", got)
	}
	if got := title(r.a); got != "Page" {
		t.Fatalf("Back with the keypad up left the page: on %q", got)
	}
	r.drawn()
	r.tap(120, 200, r.row(0))
	r.idle()
	if got := r.layout(); got != keypadQwerty {
		t.Fatalf("the page tapped, the keypad is %q", got)
	}
	if got := r.sent(); len(got) > 0 {
		t.Fatalf("the tap sent the page %q, where it only brings the keypad back", got)
	}
	back()
	field.Focus, field.Edit = "E-mail", "email"
	r.state(field)
	if got := r.layout(); got != keypadEmail {
		t.Fatalf("the page focused another field after Back: the keypad is %q", got)
	}
	back()
	back()
	if got := r.sent(); !slices.Equal(got, []string{`{"t":"back"}`}) {
		t.Fatalf("Back twice sent the page %q, want it back once", got)
	}
	if got := title(r.a); got != "Page" {
		t.Fatalf("the page went back in itself, yet the Shell's page is %q", got)
	}
}
