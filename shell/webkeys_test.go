package shell

import (
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// A control of a web page's own that takes the keys itself (a map's area:
// nav.js says "keys" while its focus is there). Its page has had the
// arrows and OK (nav.js); the characters typed went to the app's
// shortcuts, the browser's zoom on + and -, and never reached the page (a
// map zooms on + and -, on a 9-key pad on * and #), and Back left the
// page. The test plays the page's phone-webview; websandbox_test.go has
// nav.js in a real one.

// webKeysRig is webTapRig's page with a shortcut of the app's on r.
func webKeysRig(t *testing.T) *webTapRig {
	t.Helper()
	r := &webTapRig{touchRig: newTouchRig(t)}
	shell, web := webPair(t)
	r.web = web
	page := ui.Screen{ID: "page", Title: "Map", Actions: []ui.Action{{ID: "reload", Label: "Reload", Key: "r"}},
		Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: "http://127.0.0.1:8791/web-test/map/"}}}
	p := &webProc{app: r.a, cmd: &exec.Cmd{}, ctl: shell}
	_ = r.c.onLoop(func() error {
		v := newView(page)
		r.a.stack = append(r.a.stack, v)
		r.c.webprocs[r.a.M.ID] = p
		key := webKey(r.a, v, &v.S.Body[0])
		r.wv = &webView{proc: p, id: 1, key: key, src: page.Body[0].Src, url: page.Body[0].Src, visible: true, canBack: true}
		r.wv.w, r.wv.h, r.wv.scale = r.c.webSize()
		r.c.webviews[key] = r.wv
		return nil
	})
	go p.read(r.c)
	r.drawn()
	r.toWeb()
	return r
}

// says is a message of the page's phone-webview, handled before it returns.
func (r *webTapRig) says(msg string) {
	r.t.Helper()
	if err := webSend(r.web, []byte(msg)); err != nil {
		r.t.Fatal(err)
	}
	webRigSync(r.t, r.c, r.wv, r.web)
}

// webRigSync is webRig.sync for a view and its web process's end.
func webRigSync(t *testing.T, c *Core, wv *webView, web *net.UnixConn) {
	t.Helper()
	(&webRig{c: c, wv: wv, p: wv.proc, web: web}).sync(t)
}

func (r *webTapRig) press(k Key) {
	r.t.Helper()
	_ = r.c.onLoop(func() error { r.c.Key(k); return nil })
}

const (
	webKeysHeld  = `{"t":"state","view":1,"url":"http://127.0.0.1:8791/web-test/map/","title":"Map","focus":"Map","keys":true}`
	webKeysFree  = `{"t":"state","view":1,"url":"http://127.0.0.1:8791/web-test/map/","title":"Map","focus":"Map","can_back":true}`
	webKeysLetGo = `{"t":"state","view":1,"url":"http://127.0.0.1:8791/web-test/map/","title":"Map","focus":"Map","can_back":true,"freed":true}`
	// A page that listens for keys itself with nothing focused (a game),
	// before it took one.
	webKeysListens = `{"t":"state","view":1,"url":"http://127.0.0.1:8791/web-test/map/","title":"Map","listens":true`
)

// The characters go to the page while its focus takes the keys, the app's
// shortcuts first otherwise; / is always the system's search. One the page
// lets by does what it does on a page that takes no keys.
func TestWebPageGetsTheCharacters(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	r.press(Runes("r"))
	r.action("web reload")
	r.sent("r on a link")

	r.says(webKeysHeld)
	for _, ch := range []string{"+", "-", "*", "#", "5", "r"} {
		r.press(Runes(ch))
		r.sent(ch+" on the map", `{"key":"text","t":"key","text":"`+ch+`","view":1}`)
	}
	r.noAction()
	r.press(Runes("/"))
	r.sent("/ on the map")
	until(t, r.c, "the search menu", func() bool { return len(r.c.overlays) == 1 })
	r.press(Named(KeyEsc))
	until(t, r.c, "the menu closed", func() bool { return len(r.c.overlays) == 0 })

	// The page took the + to the 5 and let the r by: the r is the app's.
	r.says(`{"t":"unused","view":1,"text":"r"}`)
	r.action("web reload")
	r.sent("the r the page let by")
	// Answered once only.
	r.says(`{"t":"unused","view":1,"text":"r"}`)
	r.noAction()
	r.sent("the r the page let by twice")
	// A held key is the Shell's (a long 0 is the torch on standby).
	r.press(LongRunes("r"))
	r.sent("r held")
}

// A page that listens for keys itself with nothing focused (a game, a
// slideshow) gets the characters as well as the arrows, before it took
// one; one it lets by is the app's. Until it takes one Back stays Back:
// back in the page, and off it with nowhere to go back to. Before, the
// characters went to the app's shortcuts and never reached the page.
func TestWebPageListeningGetsTheCharacters(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	r.says(webKeysListens + `,"can_back":true}`)
	for _, ch := range []string{"+", "-", "5", "r"} {
		r.press(Runes(ch))
		r.sent(ch+" on the game", `{"key":"text","t":"key","text":"`+ch+`","view":1}`)
	}
	r.noAction()
	r.press(Named(KeyLeft))
	r.sent("← on the game", `{"key":"left","t":"key","view":1}`)
	r.says(`{"t":"unused","view":1,"text":"r"}`)
	r.action("web reload")
	r.sent("the r the game let by")
	r.press(Named(KeyEsc))
	r.sent("Back on the game that took no key", `{"t":"back","view":1}`)
	r.says(webKeysListens + `}`)
	r.press(Named(KeyEsc))
	r.sent("Back with nowhere to go back to")
	until(t, r.c, "the list under the game", func() bool { return r.a.top().S.ID == "list" })
}

// A character the page lets by after the screen changed is dropped: a
// menu over the page, or the page no longer in front.
func TestWebPageCharacterLetByLate(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	r.says(webKeysHeld)
	r.press(Runes("r"))
	r.sent("r on the map", `{"key":"text","t":"key","text":"r","view":1}`)
	r.press(Named(KeyTab))
	until(t, r.c, "the Options menu", func() bool { return len(r.c.overlays) == 1 })
	r.says(`{"t":"unused","view":1,"text":"r"}`)
	r.noAction()
	r.press(Named(KeyEsc))
	until(t, r.c, "the menu closed", func() bool { return len(r.c.overlays) == 0 })

	r.press(Runes("r"))
	r.sent("r on the map again", `{"key":"text","t":"key","text":"r","view":1}`)
	r.push(touchList)
	r.says(`{"t":"unused","view":1,"text":"r"}`)
	r.noAction()
}

// Back is the page's Escape while its focus takes the keys (the map closes
// its card, or lets go of the keys); then Back goes back in the page.
func TestWebPageBackIsEscape(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	r.says(webKeysHeld)
	r.press(Named(KeyEsc))
	r.sent("Back on the map", `{"key":"escape","t":"key","view":1}`)
	r.press(Named(KeyBackspace))
	r.sent("Backspace on the map", `{"key":"escape","t":"key","view":1}`)
	r.press(Named(KeyLeft))
	r.sent("← on the map", `{"key":"left","t":"key","view":1}`)
	r.says(webKeysFree)
	r.press(Named(KeyEsc))
	r.sent("Back once the map let go", `{"t":"back","view":1}`)
}

// The page says the keys are its own; the hint under it says how to get
// them back: Back while it holds them, OK once it let go of them. A page
// that listens for keys but took none has the links' hint. Before, the
// hint once it let go was the links' alone.
func TestWebPageKeysHint(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	_ = r.c.onLoop(func() error { r.c.booted = time.Now().Add(-bootDuration); return nil })
	part := func(s string, i int) string { return strings.Split(tr.T(s), " · ")[i] }
	hint := part("The page takes the keys · Back lets go of them", 0)
	back := part("OK gives the page the keys · ↑↓←→ move between links · Back go back", 0)
	links := part("↑↓←→ move between links · OK open · Back go back", 1)
	screen := func() string {
		var s string
		_ = r.c.onLoop(func() error { s = r.c.Render().Plain(); return nil })
		return s
	}
	says := func(what, msg, want string) {
		t.Helper()
		r.says(msg)
		s := screen()
		for _, h := range []string{hint, back, links} {
			if strings.Contains(s, h) != (h == want) {
				t.Fatalf("%s: the screen says %q %v, want the hint %q alone:\n%s", what, h, strings.Contains(s, h), want, s)
			}
		}
	}
	says("the page holds the keys", webKeysHeld, hint)
	says("the page let go of them", webKeysLetGo, back)
	says("the page lets the ring move", webKeysFree, links)
	says("the page listens but took no key", webKeysListens+`}`, links)
}
