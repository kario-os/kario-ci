package shell

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// The page keys of every web node (14 §5), here on an app other than the
// browser (a help page, a store page, a mini-program's article): before,
// only the browser paged a web page with keys, by its digits' actions.

// webPagingRig is an app's help page, a web node alone, with actions on
// its screen, on a phone whose keypad is pad.
func webPagingRig(t *testing.T, pad ime.Keypad, actions ...ui.Action) *webTapRig {
	t.Helper()
	r := &webTapRig{touchRig: newTouchRig(t)}
	shell, web := webPair(t)
	r.web = web
	page := ui.Screen{ID: "help", Title: "Help", Actions: actions, Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: "https://help.example/"}}}
	p := &webProc{app: r.a, cmd: &exec.Cmd{}, ctl: shell}
	_ = r.c.onLoop(func() error {
		r.c.SetKeypad(string(pad))
		v := newView(page)
		r.a.stack = append(r.a.stack, v)
		r.c.webprocs[r.a.M.ID] = p
		key := webKey(r.a, v, &v.S.Body[0])
		r.wv = &webView{proc: p, id: 1, key: key, src: page.Body[0].Src, url: page.Body[0].Src, visible: true}
		r.wv.w, r.wv.h, r.wv.scale = r.c.webSize()
		r.c.webviews[key] = r.wv
		return nil
	})
	go p.read(r.c)
	r.drawn()
	r.toWeb()
	return r
}

const (
	webHelpLink    = `{"t":"state","view":1,"url":"https://help.example/","title":"Help","focus":"Contents"}`
	webHelpHeld    = `{"t":"state","view":1,"url":"https://help.example/","title":"Help","focus":"Map","keys":true}`
	webHelpListens = `{"t":"state","view":1,"url":"https://help.example/","title":"Help","listens":true}`
	webHelpHints   = `{"t":"state","view":1,"url":"https://help.example/","title":"Help","focus":"Contents","hints":true}`
	webHelpNumber  = `{"t":"state","view":1,"url":"https://help.example/","title":"Help","focus":"Code","edit":"number","value":"","value_seq":0}`
	webHelpText    = `{"t":"state","view":1,"url":"https://help.example/","title":"Help","focus":"Message","edit":"text","value":"","value_seq":0}`
)

func webScrollSent(to string) string {
	return `{"op":"scroll","t":"control","text":"` + to + `","value":0,"view":1}`
}

// webPageKeySent: the page key given to the page, as phone-webview names it.
func webPageKeySent(name string) string {
	return `{"key":"` + name + `","t":"key","view":1}`
}

// noScroll: the Shell sent the page no scroll since the last look; what
// it sent.
func (r *webTapRig) noScroll(what string) []string {
	r.t.Helper()
	got := r.toWeb()
	for _, m := range got {
		if strings.Contains(m, `"op":"scroll"`) {
			r.t.Fatalf("%s: the Shell scrolled the page: %q", what, got)
		}
	}
	return got
}

// On a keyboard (ref-qwerty's Fn + arrows, a Bluetooth keyboard's own
// keys) Page Down, Page Up, Home and End scroll the page a screen or to an
// end; the digits do not (Fn + x is the app's 8, as any letter's Fn
// character). Not in a text field of the page; a page holding the keys (a
// map, a game) has them first (TestWebPageKeysToAPageHoldingThem).
func TestWebPageKeysOnAKeyboard(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webPagingRig(t, ime.QWERTY)
	r.says(webHelpLink)
	for _, c := range []struct{ key, to string }{
		{KeyPageDown, ui.ScrollDown}, {KeyPageUp, ui.ScrollUp}, {KeyLast, ui.ScrollBottom}, {KeyFirst, ui.ScrollTop},
	} {
		r.press(Named(c.key))
		r.sent(c.key+" on a link", webScrollSent(c.to))
	}
	r.press(Key{Name: KeyPageDown, Long: true})
	r.sent("Page Down held", webScrollSent(ui.ScrollDown))
	r.press(Runes("8"))
	r.sent("8 on a keyboard")
	r.noAction()

	r.says(webHelpText)
	r.toWeb()
	for _, k := range []string{KeyPageDown, KeyFirst} {
		r.press(Named(k))
		r.noScroll(k + " in a text field")
	}

	r.says(webHelpHeld)
	r.press(Named(KeyPageDown))
	r.sent("Page Down on a map holding the keys", webPageKeySent("pagedown"))
	r.says(webHelpLink)
	r.press(Named(KeyPageDown))
	r.sent("Page Down once the map let go", webScrollSent(ui.ScrollDown))
	r.noAction()
}

// A page that holds the keys (a map's own control, a game) has Page Down,
// Page Up, Home and End first, as its key presses (nav.js's pageKey), held
// ones too, as it has the characters; one it lets by scrolls as on a page
// that holds none, and the keys given before it were the page's. So does a
// page that listens for keys but took none yet (under link hints:
// TestWebPageKeysEndTheHints). Before, such a page got none of them, and
// they did nothing until Back made it let go.
func TestWebPageKeysToAPageHoldingThem(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webPagingRig(t, ime.QWERTY)
	r.says(webHelpHeld)
	for _, c := range []struct{ key, name string }{
		{KeyPageDown, "pagedown"}, {KeyPageUp, "pageup"}, {KeyFirst, "home"}, {KeyLast, "end"},
	} {
		r.press(Named(c.key))
		r.sent(c.key+" on a map holding the keys", webPageKeySent(c.name))
	}
	r.says(`{"t":"unused","view":1,"key":"pageup"}`)
	r.sent("the Page Up the map let by", webScrollSent(ui.ScrollUp))
	r.says(`{"t":"unused","view":1,"key":"end"}`)
	r.sent("the End the map let by", webScrollSent(ui.ScrollBottom))
	r.says(`{"t":"unused","view":1,"key":"home"}`)
	r.sent("a Home given before that End: the map's")
	r.press(Key{Name: KeyPageDown, Long: true})
	r.sent("Page Down held on the map", webPageKeySent("pagedown"))
	r.says(`{"t":"unused","view":1,"key":"pagedown"}`)
	r.sent("the held Page Down the map let by", webScrollSent(ui.ScrollDown))
	r.noAction()

	r.says(webHelpListens)
	r.press(Named(KeyLast))
	r.sent("End on a page that listens for keys", webPageKeySent("end"))
	r.says(`{"t":"unused","view":1,"key":"end"}`)
	r.sent("the End it let by", webScrollSent(ui.ScrollBottom))

	r.says(webHelpLink)
	r.press(Named(KeyPageDown))
	r.sent("Page Down on a page holding no keys", webScrollSent(ui.ScrollDown))
	r.noAction()
}

// While link hints are up (l) a page key ends them, as an arrow does, and
// then does what it does without them: the page is given it, whatever it
// holds, and its nav.js ends the hints. A page holding no keys lets it by,
// and the Shell scrolls, before the page says the hints ended too; a map
// holding the keys has it. A letter is still the labels'. Before, the page
// keys did nothing under the hints.
func TestWebPageKeysEndTheHints(t *testing.T) {
	if !alone(t) {
		return
	}
	const mapHinted = `{"t":"state","view":1,"url":"https://help.example/","title":"Help","focus":"Map","keys":true,"hints":true}`
	r := webPagingRig(t, ime.QWERTY)
	for _, c := range []struct{ key, name, to string }{
		{KeyPageDown, "pagedown", ui.ScrollDown}, {KeyPageUp, "pageup", ui.ScrollUp}, {KeyLast, "end", ui.ScrollBottom}, {KeyFirst, "home", ui.ScrollTop},
	} {
		r.says(webHelpHints)
		r.press(Named(c.key))
		r.sent(c.key+" under link hints", webPageKeySent(c.name))
		r.says(`{"t":"unused","view":1,"key":"` + c.name + `"}`)
		r.sent("the "+c.key+" the page let by, its hints ended", webScrollSent(c.to))
	}
	r.says(webHelpLink)
	r.press(Named(KeyPageDown))
	r.sent("Page Down once the page said the hints ended", webScrollSent(ui.ScrollDown))

	r.says(mapHinted)
	r.press(Named(KeyPageDown))
	r.sent("Page Down under link hints on a map holding the keys", webPageKeySent("pagedown"))
	r.noAction()

	r.says(webHelpHints)
	r.press(Runes("a"))
	r.sent("a under link hints", `{"key":"text","t":"key","text":"a","view":1}`)
	r.press(Named(KeyDown))
	r.sent("↓ under link hints", `{"key":"down","t":"key","view":1}`)
	r.noAction()
}

// On a 9-key pad (ref-t9, ref-flip) 2 and 8 scroll the page a screen,
// held too, where the app has no action on them; the other digits stay as
// they were. In a field they type. A page holding the keys gets them
// first, and one it lets by scrolls; one it takes does not. A Bluetooth
// keyboard's Page Down pages there too.
func TestWebPageDigitsOnA9KeyPad(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webPagingRig(t, ime.T9Pad, ui.Action{ID: "share", Label: "Share", Key: "5"})
	r.says(webHelpLink)
	r.press(Runes("8"))
	r.sent("8 on a link", webScrollSent(ui.ScrollDown))
	r.press(Runes("2"))
	r.sent("2 on a link", webScrollSent(ui.ScrollUp))
	r.press(LongRunes("8"))
	r.sent("8 held", webScrollSent(ui.ScrollDown))
	for _, d := range []string{"1", "7", "0"} {
		r.press(Runes(d))
		r.sent(d + " on a link")
	}
	r.noAction()
	r.press(Runes("5"))
	r.action("web share")
	r.sent("5, the app's")
	r.press(Named(KeyPageDown))
	r.sent("a keyboard's Page Down on a 9-key phone", webScrollSent(ui.ScrollDown))

	r.says(webHelpNumber)
	r.toWeb()
	r.press(Runes("8"))
	if got := r.noScroll("8 in a number field"); len(got) != 1 || !strings.Contains(got[0], `"t":"value"`) || !strings.Contains(got[0], `"value":"8"`) {
		t.Fatalf("8 in a number field sent %q, want the value 8", got)
	}

	r.says(webHelpHeld)
	r.press(Runes("8"))
	r.sent("8 on a map holding the keys", `{"key":"text","t":"key","text":"8","view":1}`)
	r.says(`{"t":"unused","view":1,"text":"8"}`)
	r.sent("the 8 the map let by", webScrollSent(ui.ScrollDown))
	r.press(Runes("2"))
	r.sent("2 on the map", `{"key":"text","t":"key","text":"2","view":1}`)
	r.press(LongRunes("8"))
	r.sent("8 held on the map")
	r.press(Named(KeyPageDown))
	r.sent("a keyboard's Page Down on the map", webPageKeySent("pagedown"))
	r.noAction()
}

// The app's own action on 2 or 8 (a hidden one too; the browser's digits
// are such) goes first, and the page is not scrolled besides it.
func TestWebPageDigitsAreTheAppsFirst(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webPagingRig(t, ime.T9Pad, ui.Action{ID: "next", Label: "Next chapter", Key: "8"}, ui.Action{ID: "toc", Label: "Contents", Key: "2", Hidden: true})
	r.says(webHelpLink)
	r.press(Runes("8"))
	r.action("web next")
	r.sent("8, the app's")
	r.press(LongRunes("8"))
	r.action("web next")
	r.sent("8 held, the app's")
	r.press(Runes("2"))
	r.action("web toc")
	r.sent("2, the app's hidden one")
	r.press(Named(KeyPageDown))
	r.sent("Page Down", webScrollSent(ui.ScrollDown))
	r.noAction()
}
