package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
)

// webPage puts an app showing one web node (screen "page", node "web") in
// front.
func webPage(c *Core, src string) *App {
	a := &App{M: &Manifest{ID: "com.test.web", Name: "Web"}, running: true, ready: true, out: make(chan outbound, 64)}
	a.stack = []*View{newView(ui.Screen{ID: "page", Title: "Web", Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: src}}})}
	c.apps = append(c.apps, a)
	c.fg = a
	return a
}

// What the user types into a web page's field is the page's: an action of
// the app showing the page carries the app's own fields, never the page's
// (a password typed into a sign-in page; docs/14 §5).
func TestWebFieldNotTheAppsField(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		a := webPage(c, "https://bank.example/")
		v := newView(ui.Screen{ID: "page", Title: "Sign in", Body: []ui.Node{
			{Kind: ui.KindWeb, ID: "web", Src: "https://bank.example/"},
			{Kind: ui.KindInput, ID: "note", Value: "own text"},
		}})
		a.stack = []*View{v}
		c.webEditKey(v, &v.S.Body[0], &webView{edit: "password"}, Key{Name: KeyRunes, Runes: []rune("hunter2")})
		if got := v.inputs["web"]; got != "hunter2" {
			return fmt.Errorf("the Shell's copy of the page's field is %q", got)
		}
		c.invoke(a, v, nil, ui.Action{ID: "done"})
		for len(a.out) > 0 {
			o := <-a.out
			if o.m.T != ui.MsgAction {
				continue
			}
			if _, ok := o.m.Fields["web"]; ok || o.m.Fields["note"] != "own text" {
				return fmt.Errorf("the app's action has the fields %q, want its own note and not the page's field", o.m.Fields)
			}
			return nil
		}
		return errors.New("the app was sent no action")
	}); err != nil {
		t.Fatal(err)
	}
}

// The text UI shows a web page's password field as the Shell's own: a dot
// for each character as the user sees it, ❤️, 👍🏽 and e with U+0301
// three. Regression: a dot for each code point, six.
func TestWebPasswordShowsADotACharacter(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		a := webPage(c, "https://bank.example/")
		v := a.top()
		n := &v.S.Body[0]
		old := c.webviews
		defer func() { c.webviews = old }()
		c.webviews = map[string]*webView{webKey(a, v, n): {edit: "password", value: password3}}
		if s := c.drawWeb(a, v, n, 60, true).Plain(); strings.Count(s, "•") != 3 {
			return fmt.Errorf("a web page's password of three characters in the text UI:\n%s\nwant three dots", s)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// webWaiting is what the frame's web node shows while it has no page.
func webWaiting(f *Frame) (string, error) {
	for _, n := range f.Body {
		if n.Kind == ui.KindMedia && n.Fill {
			return n.Waiting, nil
		}
	}
	return "", fmt.Errorf("no web node in %+v", f.Body)
}

// webEvents are the "web" events the app has been sent.
func webEvents(a *App) ([]ui.WebState, error) {
	var got []ui.WebState
	for len(a.out) > 0 {
		o := <-a.out
		if o.m.T != ui.MsgEvent || o.m.Event != ui.EventWeb {
			continue
		}
		var s ui.WebState
		if err := json.Unmarshal([]byte(o.m.Value), &s); err != nil {
			return got, err
		}
		got = append(got, s)
	}
	return got, nil
}

// An image without the web view (the 6T's: 47 §14.29): the page says why
// instead of "Opening the web page…" for ever, its app is told once per
// page, the cause is logged once and the start is not tried at every frame.
func TestWebViewMissingSaysWhy(t *testing.T) {
	t.Setenv("PHONE_WEBVIEW", "")
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error {
		var logged bytes.Buffer
		c.log = log.New(&logged, "", 0)
		a := webPage(c, "https://bing.com")
		why := tr.T("This phone's system has no web view: web pages cannot open")
		for i := range 5 {
			got, err := webWaiting(c.Frame(dev))
			if err != nil {
				return err
			}
			if i > 0 && got != why {
				return fmt.Errorf("frame %d: the page shows %q, want %q", i, got, why)
			}
		}
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 1 || ev[0] != (ui.WebState{Screen: "page", Node: "web", URL: "https://bing.com", Error: why}) {
			return fmt.Errorf("web events %+v, want one with the reason", ev)
		}
		if n := strings.Count(logged.String(), "not started"); n != 1 || !strings.Contains(logged.String(), errNoWebView.Error()) {
			return fmt.Errorf("logged %d times:\n%s", n, logged.String())
		}
		a.top().S.Body[0].Src = "https://example.com"
		c.Frame(dev)
		if ev, err = webEvents(a); err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].URL != "https://example.com" || ev[0].Error != why {
			return fmt.Errorf("another page: web events %+v", ev)
		}
		a.stack = append(a.stack, newView(ui.Screen{ID: "other", Title: "Other"}))
		c.Frame(dev)
		a.stack = a.stack[:1]
		c.Frame(dev)
		if ev, err = webEvents(a); err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].Error != why {
			return fmt.Errorf("the page shown again: web events %+v", ev)
		}
		c.webFailed[a.M.ID].at = c.webFailed[a.M.ID].at.Add(-webRetry)
		c.Frame(dev)
		if n := strings.Count(logged.String(), "not started"); n != 2 {
			return fmt.Errorf("a minute on, the start was tried %d times, want 2:\n%s", n, logged.String())
		}
		if _, err := webEvents(a); err != nil {
			return err
		}
		if err := c.webControl(a, ui.WebControlArgs{Screen: "page", Node: "web", Op: ui.WebZoom, Value: 2}); err == nil || err.Error() != why {
			return fmt.Errorf("zoom: %v, want the reason", err)
		}
		if err := c.webControl(a, ui.WebControlArgs{Screen: "page", Node: "web", Op: ui.WebReload}); err != nil {
			return fmt.Errorf("reload: %v", err)
		}
		c.Frame(dev)
		if n := strings.Count(logged.String(), "not started"); n != 3 {
			return fmt.Errorf("reload tried the start %d times, want 3:\n%s", n, logged.String())
		}
		if ev, err = webEvents(a); err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].Error != why {
			return fmt.Errorf("after reload: web events %+v", ev)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A web view that does not start says why too.
func TestWebViewStartFailureSaysWhy(t *testing.T) {
	t.Setenv("PHONE_WEBVIEW", "/nonexistent/phone-webview")
	c := loopCore(t, t.TempDir())
	if c.Sandboxed() {
		t.Skip("PHONE_WEBVIEW is not taken by a sandboxed Shell")
	}
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error {
		a := webPage(c, "https://bing.com")
		c.Frame(dev)
		got, err := webWaiting(c.Frame(dev))
		if err != nil {
			return err
		}
		if prefix := tr.T("The web view could not start: %s", ""); !strings.HasPrefix(got, prefix) || got == prefix {
			return fmt.Errorf("the page shows %q", got)
		}
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].Error != got {
			return fmt.Errorf("web events %+v", ev)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// An app's web process is not started again once it ended on its own (a
// crash, the kernel's kill) three times within a minute: a crash loop. The
// ends the Shell asked for do not count. Every start counted, so after the
// user cleared the data, low memory ended the process and an idle one was
// stopped, the next page said "The web view has quit" for a minute.
func TestWebRestartLimitCountsCrashesOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("PHONE_WEBVIEW is not taken as root")
	}
	webview := filepath.Join(t.TempDir(), "phone-webview")
	standIn(t, webview, "", "exec sleep 600\n")
	t.Setenv("PHONE_WEBVIEW", webview)
	c := loopCore(t, t.TempDir())
	var a *App
	var p *webProc
	_ = c.onLoop(func() error { a = webPage(c, "https://example.com/"); return nil })
	start := func(what string) {
		t.Helper()
		if err := c.onLoop(func() (err error) { p, err = c.webProcFor(a); return err }); err != nil {
			t.Fatalf("%s: the web process did not start: %v", what, err)
		}
	}
	end := func(what string, f func()) {
		t.Helper()
		var ended bool
		_ = c.onLoop(func() error { f(); ended = p.ended; return nil })
		if !ended {
			t.Fatalf("%s: the web process was not ended", what)
		}
	}
	crash := func() {
		t.Helper()
		_ = c.onLoop(func() error { return p.cmd.Process.Kill() })
		until(t, c, "end of the killed web process", func() bool { return p.ended })
	}

	start("the first page")
	end("the user clearing its data", func() { _ = c.clearWebData(a) })
	start("a page after the data was cleared")
	end("low memory with the app in the background", func() {
		c.fg = nil
		c.SimulateLowMemory(1)
		c.checkMemory()
		c.fg = a
	})
	start("the page again after low memory")
	end("the process left without a page", func() {
		c.reapWebProcs()
		c.clockSkew += webIdle
		c.reapWebProcs()
	})
	start("a page within the minute after three ends the Shell asked for")

	for i := range webRestarts - 1 {
		crash()
		start(fmt.Sprintf("a page after crash %d", i+1))
	}
	crash()
	why := tr.T("The web view has quit")
	if err := c.onLoop(func() error { _, err := c.webProcFor(a); return err }); err == nil || err.Error() != why {
		t.Fatalf("after %d crashes within a minute: %v, want %q", webRestarts, err, why)
	}
	_ = c.onLoop(func() error { c.clockSkew += time.Minute; return nil })
	start("a page a minute after the crashes")
}

// A page that did not load (phone-webview's error page) is an error in the
// app's web event, and the next page that loads clears it.
func TestWebStateError(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		a := webPage(c, "https://bing.com")
		p := &webProc{app: a}
		c.webviews[a.M.ID+"/page/web"] = &webView{proc: p, id: 1, key: a.M.ID + "/page/web", src: "https://bing.com", loading: true}
		defer delete(c.webviews, a.M.ID+"/page/web")
		c.webMessage(p, webMsg{T: "state", View: 1, URL: "https://bing.com/", Title: "bing.com", Error: "No network"}, nil)
		c.webMessage(p, webMsg{T: "state", View: 1, URL: "https://bing.com/", Title: "Bing"}, nil)
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 2 || ev[0].Error != "No network" || ev[0].Loading || ev[1].Error != "" || ev[1].Title != "Bing" {
			return fmt.Errorf("web events %+v", ev)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A page's title is one line wherever it shows (the app's web event, the
// text renderer's line about the page): line breaks and tabs a space,
// control characters left out. Before, it was what the page set
// (document.title keeps U+2028 and control characters).
func TestWebStateTitleIsOneLine(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		a := webPage(c, "https://bing.com")
		p := &webProc{app: a}
		key := a.M.ID + "/page/web"
		c.webviews[key] = &webView{proc: p, id: 1, key: key, src: "https://bing.com", loading: true}
		defer delete(c.webviews, key)
		c.webMessage(p, webMsg{T: "state", View: 1, URL: "https://bing.com/", Title: "Bing\u2028Search\x1b"}, nil)
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].Title != "Bing Search" || c.webviews[key].title != "Bing Search" {
			return fmt.Errorf("web events %+v, title %q", ev, c.webviews[key].title)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The link the focus is on (phone-webview's state's "link") is the app's
// web event's Link, told when only it changes (the focus on another link
// of the page): a browser offers to open it in a new page (14 §5).
func TestWebStateLink(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		a := webPage(c, "https://a.example/")
		p := &webProc{app: a}
		key := a.M.ID + "/page/web"
		c.webviews[key] = &webView{proc: p, id: 1, key: key, src: "https://a.example/", loading: true}
		defer delete(c.webviews, key)
		for _, raw := range []string{
			`{"t":"state","view":1,"url":"https://a.example/","title":"A","focus":"More","link":"https://b.example/x"}`,
			`{"t":"state","view":1,"url":"https://a.example/","title":"A","focus":"More","link":"https://c.example/"}`,
			`{"t":"state","view":1,"url":"https://a.example/","title":"A","focus":"Press"}`,
		} {
			var m webMsg
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				return err
			}
			c.webMessage(p, m, nil)
		}
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 3 || ev[0].Link != "https://b.example/x" || ev[1].Link != "https://c.example/" || ev[2].Link != "" {
			return fmt.Errorf("web events %+v, want the links b.example/x, c.example/ and none", ev)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A page whose web process ended says why in place of its last frame (of
// the dead page), and shows frames again once phone-webview has a new one.
func TestWebCrashShowsWhy(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	s, err := media.NewSurface(8, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	f := media.NewFrame(8, 8)
	f.Seq = 1
	s.Publish(f)
	const why = "This page crashed: Reloading it…"
	var events []ui.WebState
	err = c.onLoop(func() error {
		a := webPage(c, "https://bing.com")
		key := a.M.ID + "/page/web"
		p := &webProc{app: a}
		c.webviews[key] = &webView{proc: p, id: 1, key: key, src: "https://bing.com", file: s.File(), w: 8, h: 8, visible: true}
		defer delete(c.webviews, key)
		send := func(raw string) error {
			var m webMsg
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				return err
			}
			c.webMessage(p, m, nil)
			return nil
		}
		node := func() FrameNode {
			for _, n := range c.Frame(dev).Body {
				if n.Kind == ui.KindMedia && n.Fill {
					return n
				}
			}
			return FrameNode{Waiting: "(no web node)"}
		}
		if err := errors.Join(send(`{"t":"frame","view":1,"seq":1}`),
			send(`{"t":"state","view":1,"url":"https://www.bing.com/","title":"Bing"}`)); err != nil {
			return err
		}
		if n := node(); n.Image == nil {
			return fmt.Errorf("a drawn page shows no frame: %+v", n)
		}
		if err := send(`{"t":"state","view":1,"url":"https://www.bing.com/","title":"Bing","loading":true,"error":"` + why + `","crashed":true}`); err != nil {
			return err
		}
		if n := node(); n.Image != nil || n.Waiting != why {
			return fmt.Errorf("after the crash the page shows a frame %v, %q; want %q", n.Image != nil, n.Waiting, why)
		}
		if ok, reason := c.WebPainted(); ok || !strings.Contains(reason, why) {
			return fmt.Errorf("WebPainted after the crash: %v %q", ok, reason)
		}
		for len(a.out) > 0 {
			if o := <-a.out; o.m.T == ui.MsgEvent && o.m.Event == ui.EventWeb {
				var st ui.WebState
				_ = json.Unmarshal([]byte(o.m.Value), &st)
				events = append(events, st)
			}
		}
		if err := errors.Join(send(`{"t":"frame","view":1,"seq":2}`),
			send(`{"t":"state","view":1,"url":"https://www.bing.com/","title":"Bing","loading":true}`)); err != nil {
			return err
		}
		if n := node(); n.Image == nil {
			return fmt.Errorf("the reloaded page shows no frame: %+v", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || events[len(events)-1].Error != why {
		t.Fatalf("the app's web events %+v, want the last with error %q", events, why)
	}
}

// A view that never drew (refused, or silent) is opened again on reload;
// one showing a page or phone-webview's error page reloads in place.
func TestWebViewReloadReopens(t *testing.T) {
	c := loopCore(t, t.TempDir())
	srv, cli, err := sidePair()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	defer cli.Close()
	err = c.onLoop(func() error {
		a := webPage(c, "https://bing.com")
		p := &webProc{app: a, ctl: srv}
		key := a.M.ID + "/page/web"
		defer delete(c.webviews, key)
		reload := func() error {
			return c.webControl(a, ui.WebControlArgs{Screen: "page", Node: "web", Op: ui.WebReload})
		}
		refused := &webView{proc: p, id: 1, key: key, src: "https://bing.com", loading: true, visible: true}
		c.webviews[key] = refused
		c.webMessage(p, webMsg{T: "refused", View: 1}, nil)
		if refused.err == "" {
			return errors.New("a refused view has no error")
		}
		if err := reload(); err != nil {
			return err
		}
		if c.webviews[key] != nil {
			return errors.New("reload kept the refused view")
		}
		drawn := &webView{proc: p, id: 2, key: key, src: "https://bing.com", frames: 3, err: "an error page"}
		c.webviews[key] = drawn
		if err := reload(); err != nil {
			return err
		}
		if c.webviews[key] != drawn {
			return errors.New("reload dropped a view showing phone-webview's error page")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A view phone-webview never answers for is logged with the end of its
// log, and the page says so instead of "Opening the web page…".
func TestWebViewSilentSaysWhy(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error {
		var logged bytes.Buffer
		c.log = log.New(&logged, "", 0)
		if err := os.WriteFile(c.webLog(), []byte("== start\nphone-webview: bad view 1 (1026x1892 at 4.50)\n"), 0o600); err != nil {
			return err
		}
		a := webPage(c, "https://bing.com")
		p := &webProc{app: a, up: true}
		key := a.M.ID + "/page/web"
		wv := &webView{proc: p, id: 1, key: key, src: "https://bing.com", loading: true, visible: true, asked: c.now().Add(-webSilent)}
		c.webviews[key] = wv
		defer delete(c.webviews, key)
		c.webSilentCheck(wv)
		why := tr.T("The web view did not answer in %d seconds: its log is %s", 20, c.webLog())
		got, err := webWaiting(c.Frame(dev))
		if err != nil {
			return err
		}
		if got != why {
			return fmt.Errorf("the page shows %q, want %q", got, why)
		}
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) != 1 || ev[0].Error != why {
			return fmt.Errorf("web events %+v", ev)
		}
		if !strings.Contains(logged.String(), "no answer from phone-webview in 20s") || !strings.Contains(logged.String(), "== start | phone-webview: bad view 1") {
			return fmt.Errorf("logged:\n%s", logged.String())
		}
		answered := &webView{proc: p, id: 2, key: key, answered: true, asked: c.now().Add(-webSilent)}
		c.webviews[key] = answered
		logged.Reset()
		c.webSilentCheck(answered)
		if logged.Len() != 0 || answered.err != "" {
			return fmt.Errorf("a view that answered: %q, logged %q", answered.err, logged.String())
		}
		starting := &webView{proc: &webProc{app: a, started: c.now().Add(-webSilent)}, id: 3, key: key}
		c.webviews[key] = starting
		c.webSilentCheck(starting)
		if logged.Len() != 0 || starting.err != "" {
			return fmt.Errorf("a view of a web process still starting: %q, logged %q", starting.err, logged.String())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A view opened while its web process is starting (the browser's first page
// after its website data was cleared, on a busy machine) is not said to be
// silent before the process says it is up: phone-webview reads no view's
// message before that. Its webSilent counts from the ready, and a view still
// silent then says so. Before, it counted from the open, so a start that took
// longer left the page saying "did not answer" (release chain r163's host
// webselftest).
func TestWebViewSilenceCountsFromReady(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("PHONE_WEBVIEW is not taken as root")
	}
	webview := filepath.Join(t.TempDir(), "phone-webview")
	standIn(t, webview, "", "exec sleep 600\n")
	t.Setenv("PHONE_WEBVIEW", webview)
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error {
		var logged bytes.Buffer
		c.log = log.New(&logged, "", 0)
		a := webPage(c, "https://example.com/")
		defer c.endWebProc(a)
		c.Frame(dev)
		wv := c.webviews[a.M.ID+"/page/web"]
		if wv == nil {
			return fmt.Errorf("no view opened; logged:\n%s", logged.String())
		}
		c.clockSkew += webSilent + time.Second
		c.webSilentCheck(wv)
		if wv.err != "" {
			return fmt.Errorf("%v after its open, its web process not up yet, the page shows %q", webSilent+time.Second, wv.err)
		}
		c.webMessage(wv.proc, webMsg{T: "ready"}, nil)
		c.clockSkew += webSilent - time.Second
		c.webSilentCheck(wv)
		if wv.err != "" {
			return fmt.Errorf("%v after its web process said it was up, the page shows %q", webSilent-time.Second, wv.err)
		}
		c.clockSkew += time.Second
		c.webSilentCheck(wv)
		why := tr.T("The web view did not answer in %d seconds: its log is %s", 20, c.webLog())
		if got, err := webWaiting(c.Frame(dev)); err != nil || got != why {
			return fmt.Errorf("%v after its web process said it was up: the page shows %q (%v), want %q", webSilent, got, err, why)
		}
		if !strings.Contains(logged.String(), "no answer from phone-webview in 20s") {
			return fmt.Errorf("logged:\n%s", logged.String())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A web process that never says it is up leaves its views saying so once
// webStartWait has passed since its start, not "Opening the web page…" for
// ever; the view a reload opens in it after that says so at once.
func TestWebViewNeverUpSaysWhy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("PHONE_WEBVIEW is not taken as root")
	}
	webview := filepath.Join(t.TempDir(), "phone-webview")
	standIn(t, webview, "", "exec sleep 600\n")
	t.Setenv("PHONE_WEBVIEW", webview)
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	why := tr.T("The web view did not answer in %d seconds: its log is %s", int(webStartWait/time.Second), c.webLog())
	var a *App
	if err := c.onLoop(func() error {
		var logged bytes.Buffer
		c.log = log.New(&logged, "", 0)
		a = webPage(c, "https://example.com/")
		c.Frame(dev)
		wv := c.webviews[a.M.ID+"/page/web"]
		if wv == nil {
			return fmt.Errorf("no view opened; logged:\n%s", logged.String())
		}
		c.clockSkew += webStartWait - time.Second
		c.webSilentCheck(wv)
		if wv.err != "" {
			return fmt.Errorf("%v after its web process's start, the page shows %q", webStartWait-time.Second, wv.err)
		}
		c.clockSkew += time.Second
		c.webSilentCheck(wv)
		if got, err := webWaiting(c.Frame(dev)); err != nil || got != why {
			return fmt.Errorf("%v after its web process's start: the page shows %q (%v), want %q", webStartWait, got, err, why)
		}
		if !strings.Contains(logged.String(), "its web process was not up 1m0s after its start") {
			return fmt.Errorf("logged:\n%s", logged.String())
		}
		if err := c.webControl(a, ui.WebControlArgs{Screen: "page", Node: "web", Op: ui.WebReload}); err != nil {
			return fmt.Errorf("reload: %v", err)
		}
		c.Frame(dev)
		again := c.webviews[a.M.ID+"/page/web"]
		if again == nil || again == wv {
			return errors.New("reload did not open the page again")
		}
		c.webSilentCheck(again)
		if again.err != why {
			return fmt.Errorf("the page reloaded in a web process not up %v after its start shows %q, want %q", webStartWait, again.err, why)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	until(t, c, "the page reloaded saying why", func() bool {
		wv := c.webviews[a.M.ID+"/page/web"]
		return wv != nil && wv.err == why
	})
	_ = c.onLoop(func() error { c.endWebProc(a); return nil })
}

// A page's origin is what grants are kept under and what system dialogs
// name, so only http(s) pages with a host get one; anything else is refused.
func TestWebOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://mp.weixin.qq.com/s/abc?x=1": "https:mp.weixin.qq.com",
		"http://127.0.0.1:8080/article":      "http:127.0.0.1:8080",
		"javascript:alert(1)":                "",
		"file:///etc/passwd":                 "",
		"data:text/html,hi":                  "",
		"about:blank":                        "",
		"https:///nohost":                    "",
		"":                                   "",
	} {
		if got := webOrigin(raw); got != want {
			t.Errorf("webOrigin(%q) = %q, want %q", raw, got, want)
		}
	}
}

// Pages get a short allowlist; signing keys, scanning, the camera, photos and
// files stay with apps.
// The system screen in front is redrawn twice a second; a page's prompt
// there keeps its text and stays up, while the task list follows the apps.
func TestPromptSurvivesRefresh(t *testing.T) {
	c := &Core{sys: &App{system: true}}
	prompt := newView(ui.Screen{ID: "sys.prompt", Title: tr.T("The page asks"), Body: []ui.Node{{Kind: ui.KindInput, ID: "text"}}})
	prompt.inputs["text"] = "keyboard phone"
	c.sys.stack = []*View{prompt}
	c.refreshSystemTop()
	if top := c.sys.top(); top.S.ID != "sys.prompt" || top.inputs["text"] != "keyboard phone" {
		t.Fatalf("after a refresh the prompt became %s %q", top.S.ID, top.inputs["text"])
	}
	tasks := newView(ui.Screen{ID: "sys.tasks", Title: "old"})
	c.sys.stack = []*View{tasks}
	c.refreshSystemTop()
	if tasks.S.Title != tr.T("Switch apps") {
		t.Fatalf("the task list was not redrawn: %q", tasks.S.Title)
	}
}

// F3 again, the task list still the system screen under the app switched
// to from it: the apps in their order now, at once. F3, Down, Down, OK
// pressed together landed on a row of the old order, which the refresh
// above replaced only up to half a second later.
func TestTaskListReopenedFollowsTheApps(t *testing.T) {
	app := func(id string) *App { return &App{M: &Manifest{ID: id, Name: id}} }
	a, b, d := app("a"), app("b"), app("d")
	c := &Core{sys: &App{system: true}}
	c.mru = []*App{a, b, d}
	c.openSystem("sys.tasks")
	c.mru = []*App{d, a, b}
	c.openSystem("sys.tasks")
	if len(c.sys.stack) != 1 {
		t.Fatalf("%d system screens, want the one task list", len(c.sys.stack))
	}
	var got []string
	for _, n := range c.sys.top().S.Body {
		got = append(got, n.ID)
	}
	if want := []string{"app:d", "app:a", "app:b"}; !slices.Equal(got, want) {
		t.Fatalf("the task list shows %v, want %v", got, want)
	}
}

// A web process's group has the foreground CPU weight only while its app's
// page is on screen in front, and is frozen while it has no page at all
// (closed, its process kept webIdle for a return) until a page opens in it
// again. It kept the weight it starts with and ran on: a closed page's
// WebKit went on working for the 30 s, outweighing the Shell's group (the
// renderer, and in the emulator's selftest the services under the Shell),
// and a chat reply sent just after a page closed took 34 s
// (40-testing.md §15.4).
func TestWebPageOffScreenYieldsTheCPU(t *testing.T) {
	base := t.TempDir()
	c := &Core{log: log.New(io.Discard, "", 0), cg: &cgroups{base: base, feat: cgFeatures{Freezer: true, CPU: true}}, ev: make(chan func(), 16),
		webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	a := webPage(c, "https://example.com/")
	group := filepath.Join(base, "app."+webGroup(a))
	if err := os.MkdirAll(group, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, v := range map[string]string{"cpu.weight": strconv.Itoa(cpuFG), "cgroup.freeze": "0"} {
		if err := os.WriteFile(filepath.Join(group, file), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shell, web := webPair(t)
	go func() { _, _ = io.Copy(io.Discard, web) }()
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	page := a.top()
	key := webKey(a, page, &page.S.Body[0])
	c.webviews[key] = &webView{proc: p, id: 1, key: key, src: "https://example.com/", visible: true}
	list := newView(ui.Screen{ID: "list", Title: "List"})
	frame := func(what string, shown bool, weight int, frozen string) {
		t.Helper()
		c.wantWeb = map[string]webWant{}
		if shown {
			c.wantWeb[key] = webWant{a, "https://example.com/"}
		}
		c.reconcileWeb()
		if got := cgRead(filepath.Join(group, "cpu.weight")); got != strconv.Itoa(weight) {
			t.Errorf("%s: cpu.weight %s, want %d", what, got, weight)
		}
		if got := cgRead(filepath.Join(group, "cgroup.freeze")); got != frozen {
			t.Errorf("%s: cgroup.freeze %s, want %s", what, got, frozen)
		}
	}
	frame("the page in front", true, cpuFG, "0")
	a.stack = append(a.stack, list)
	frame("another screen of the app over the page", false, cpuBG, "0")
	a.stack = a.stack[:1]
	frame("back on the page", true, cpuFG, "0")
	c.fg = nil
	frame("the app behind", false, cpuBG, "0")
	c.fg = a
	frame("in front again", true, cpuFG, "0")
	a.stack = []*View{list}
	frame("the page closed, its process kept for a return", false, cpuBG, "1")
	if c.webprocs[a.M.ID] != p || len(c.webviews) != 0 {
		t.Fatalf("after the page closed: process %p (want %p kept), %d views", c.webprocs[a.M.ID], p, len(c.webviews))
	}
	c.freezeWeb(a, false)
	if got := cgRead(filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Errorf("the app thawed: its web process without a page thawed too (cgroup.freeze %s)", got)
	}
	a.stack = []*View{page}
	frame("a page again within the keep, in the same process", true, cpuFG, "0")
	if c.webprocs[a.M.ID] != p || len(c.webviews) != 1 {
		t.Fatalf("the page again: process %p (want %p), %d views", c.webprocs[a.M.ID], p, len(c.webviews))
	}
	stat := func(us int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(group, "cpu.stat"), []byte(fmt.Sprintf("usage_usec %d\nuser_usec 0\n", us)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stat(4_000_000)
	a.stack = []*View{list}
	frame("the page closed again", false, cpuBG, "1")
	var logged syncBuffer
	c.log = log.New(&logged, "", 0)
	stat(4_250_000)
	c.clockSkew += webIdle
	c.reconcileWeb()
	if c.webprocs[a.M.ID] != nil {
		t.Fatalf("the web process is kept after %v without a page", webIdle)
	}
	if want := "web process for com.test.web: 30s without a page, 250ms of CPU in them"; !strings.Contains(logged.String(), want) {
		t.Errorf("the log says\n%s\nwant %q", logged.String(), want)
	}
}

// A web node's Keep (a browser's other pages, 14 §5) keeps those pages
// open, hidden, while the node is on the app's stack: one shown again is
// shown as it was, not opened again, and one no longer kept closes.
// Before, a page that left the body closed, and showing it again loaded it
// anew.
func TestWebKeptPagesStayOpen(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0), ev: make(chan func(), 16), webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	a := webPage(c, "https://a.example/")
	shell, web := webPair(t)
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	page := a.top()
	key := func(id string) string { return webKey(a, page, &ui.Node{ID: id}) }
	src := map[string]string{"p1": "https://a.example/", "p2": "https://b.example/"}
	c.webviews[key("p1")] = &webView{proc: p, id: 1, key: key("p1"), src: src["p1"], visible: true}
	c.webviews[key("p2")] = &webView{proc: p, id: 2, key: key("p2"), src: src["p2"]}
	frame := func(what, shown string, keep []string, want ...string) {
		t.Helper()
		page.S.Body = []ui.Node{{Kind: ui.KindWeb, ID: shown, Src: src[shown], Keep: keep}}
		c.wantWeb = map[string]webWant{key(shown): {a, src[shown]}}
		c.reconcileWeb()
		if got := webSent(web); !slices.Equal(got, want) {
			t.Fatalf("%s: sent %q, want %q", what, got, want)
		}
	}
	frame("the second page shown, the first kept", "p2", []string{"p1"}, "show 2 true", "show 1 false")
	frame("the first page shown again", "p1", []string{"p2"}, "show 1 true", "show 2 false")
	frame("the second page no longer kept", "p1", nil, "close 2")
	if len(c.webviews) != 1 || c.webviews[key("p1")] == nil {
		t.Fatalf("views open: %v", slices.Collect(maps.Keys(c.webviews)))
	}
}

// webSent is what the Shell sent the web process until it sent nothing for
// 100 ms, each message as its kind, its view and whether it shows it
// ("show 2 true").
func webSent(web *net.UnixConn) []string {
	var got []string
	buf := make([]byte, 1<<16)
	defer web.SetReadDeadline(time.Time{})
	for {
		_ = web.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, err := web.Read(buf)
		if err != nil {
			return got
		}
		var m map[string]any
		if json.Unmarshal(buf[:n], &m) != nil {
			continue
		}
		s := fmt.Sprint(m["t"], " ", m["view"])
		if v, ok := m["visible"]; ok {
			s += fmt.Sprint(" ", v)
		}
		got = append(got, s)
	}
}

// webAnswer is the Shell's reply to the page's call id, as the web process
// reads it, within wait; nil for none.
func webAnswer(r *webRig, id int, wait time.Duration) map[string]any {
	buf := make([]byte, 1<<16)
	_ = r.web.SetReadDeadline(time.Now().Add(wait))
	defer r.web.SetReadDeadline(time.Time{})
	for {
		n, err := r.web.Read(buf)
		if err != nil {
			return nil
		}
		var m map[string]any
		if json.Unmarshal(buf[:n], &m) == nil && m["t"] == "reply" && m["id"] == float64(id) {
			return m
		}
	}
}

// webMapsGranted is a rig whose app may have the location, which the user
// gave maps.example's pages; a fix has just come.
func webMapsGranted(t *testing.T) *webRig {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	onLoopIn(t, c, "granting maps.example the location", func() {
		r.a.M.Permissions = []string{ui.PermLocation}
		c.broker.perms[permKey(r.a, webOrigin("https://maps.example/"))] = map[string]string{ui.PermLocation: "granted"}
		c.locInit()
		c.loc.last, c.loc.lastAt = beijing, time.Now()
	})
	return r
}

func (r *webRig) send(t *testing.T, msgs ...string) {
	t.Helper()
	for _, m := range msgs {
		if err := webSend(r.web, []byte(m)); err != nil {
			t.Fatal(err)
		}
	}
}

// A page's phone.call is answered under the origin of the page that made
// it, and only while that page is the one committed in the view. Before a
// load commits WebKit may give the view the coming page's address (where a
// redirect goes, an address asked for) while the page before runs on: a
// page that went to a site the user gave the location by a redirect of its
// own, and called on, got that site's location (report wt-evalsecurity2,
// finding 21).
func TestWebCallUnderItsOwnOrigin(t *testing.T) {
	r := webMapsGranted(t)
	get := func(id int, origin string) map[string]any {
		t.Helper()
		r.send(t, fmt.Sprintf(`{"t":"call","view":1,"id":%d,"cap":"location.get","args":{},"origin":%q}`, id, origin))
		m := webAnswer(r, id, 5*time.Second)
		if m == nil {
			t.Fatalf("call %d was not answered", id)
		}
		return m
	}
	r.send(t, `{"t":"state","view":1,"url":"https://evil.example/","title":"Evil","origin":"https://evil.example"}`,
		`{"t":"state","view":1,"url":"https://maps.example/","title":"Evil","loading":true,"origin":"https://evil.example","provisional":true}`)
	if m := get(1, "https://evil.example"); m["ok"] != false {
		t.Errorf("evil.example's call while maps.example loads in its place: %v, want it refused", m)
	}
	if m := get(2, "https://maps.example"); m["ok"] != false {
		t.Errorf("a call of maps.example before maps.example committed: %v, want it refused", m)
	}
	r.send(t, `{"t":"state","view":1,"url":"https://maps.example/","title":"Maps","loading":true,"origin":"https://maps.example"}`)
	if m := get(3, "https://evil.example"); m["ok"] != false {
		t.Errorf("evil.example's call that came after maps.example committed: %v, want it refused", m)
	}
	if m := get(4, ""); m["ok"] != false {
		t.Errorf("a call of no origin: %v, want it refused", m)
	}
	m := get(5, "https://maps.example")
	if res, _ := m["result"].(map[string]any); m["ok"] != true || res["lat"] != beijing.Lat {
		t.Errorf("maps.example's own call: %v, want its location", m)
	}
}

// While the view has another site's address that has not committed, what
// the page there shows and asks for names that page: its alert, and the
// location dialog of its call (not the other site's grant).
func TestWebDialogsNameTheCommittedPage(t *testing.T) {
	r := webMapsGranted(t)
	c := r.c
	evil, maps := webPageName("https://evil.example/"), webPageName("https://maps.example/")
	r.send(t, `{"t":"state","view":1,"url":"https://evil.example/","title":"Evil","origin":"https://evil.example"}`,
		`{"t":"state","view":1,"url":"https://maps.example/","title":"Evil","loading":true,"origin":"https://evil.example"}`,
		`{"t":"dialog","view":1,"id":1,"kind":"alert","message":"Hello"}`)
	r.sync(t)
	onLoopIn(t, c, "the alert", func() {
		var text string
		if n := len(c.overlays); n > 0 {
			if o, ok := c.overlays[n-1].(*confirmOverlay); ok {
				text = o.text
			}
		}
		if !strings.Contains(text, evil) || strings.Contains(text, maps) {
			t.Errorf("the page's alert says %q, want it named %q", text, evil)
		}
	})
	r.send(t, `{"t":"call","view":1,"id":2,"cap":"location.get","args":{},"origin":"https://evil.example"}`)
	if m := webAnswer(r, 2, 300*time.Millisecond); m != nil {
		t.Fatalf("evil.example's call was answered at once: %v, want the location dialog for evil.example", m)
	}
	onLoopIn(t, c, "the location dialog", func() {
		var origin string
		if n := len(c.overlays); n > 0 {
			if o, ok := c.overlays[n-1].(*permOverlay); ok {
				origin = o.origin
			}
		}
		if want := webOrigin("https://evil.example/"); origin != want {
			t.Errorf("the location dialog is for %q, want %q", origin, want)
		}
	})
}

// A page's dialog on a 40-column screen, where the page's site fills the
// dialog's line (32 cells): the full-width colon after the site takes its
// last digit down rather than start a line alone.
func TestWebDialogColonGoesDownWithTheSite(t *testing.T) {
	c := textCore(t)
	page := "\u300c\u6d4f\u89c8\u5668\u300d\u91cc\u7684\u7f51\u9875"
	c.pushOverlay(&confirmOverlay{text: page + " phone-test-other.localhost:40179\uff1a\nThe page that came", onYes: func() {}})
	screen := c.Render().Plain()
	for _, want := range []string{"│ " + page + " ", "│ phone-test-other.localhost:4017  │", "│ 9\uff1a ", "│ The page that came "} {
		if !strings.Contains(screen, want) {
			t.Errorf("the dialog has no %q:\n%s", want, screen)
		}
	}
}

// A page learns its own grant of the location, nobody asked (its
// navigator.permissions.query), and a frame its top page's. A frame's call,
// which phone-webview makes only for a frame the frames above it let have
// the location, is the location under the top page's origin, its dialog
// naming that page, and nothing else.
func TestWebFramesAndLocationState(t *testing.T) {
	r := webMapsGranted(t)
	c := r.c
	call := func(id int, cap, args, origin, frame string, wait time.Duration) map[string]any {
		t.Helper()
		r.send(t, fmt.Sprintf(`{"t":"call","view":1,"id":%d,"cap":%q,"args":%s,"origin":%q,"frame":%q}`, id, cap, args, origin, frame))
		return webAnswer(r, id, wait)
	}
	result := func(m map[string]any) map[string]any {
		res, _ := m["result"].(map[string]any)
		return res
	}
	r.send(t, `{"t":"state","view":1,"url":"https://maps.example/","title":"Maps","origin":"https://maps.example"}`)
	if m := call(1, ui.CapLocationGet, `{"state":true}`, "https://maps.example", "", 5*time.Second); m["ok"] != true || result(m)["state"] != "granted" {
		t.Errorf("maps.example's state: %v, want granted", m)
	}
	if m := call(2, ui.CapLocationGet, `{}`, "https://maps.example", "https://tiles.example", 5*time.Second); m["ok"] != true || result(m)["lat"] != beijing.Lat {
		t.Errorf("the location in a frame of maps.example: %v, want maps.example's", m)
	}
	if m := call(3, ui.CapLocationGet, `{"state":true}`, "https://maps.example", "https://tiles.example", 5*time.Second); result(m)["state"] != "granted" {
		t.Errorf("the state in a frame of maps.example: %v, want maps.example's, granted", m)
	}
	if m := call(4, ui.CapClipboardSet, `{"text":"x"}`, "https://maps.example", "https://tiles.example", 5*time.Second); m == nil || m["ok"] != false {
		t.Errorf("a frame's clipboard.set: %v, want it refused", m)
	}

	r.send(t, `{"t":"state","view":1,"url":"https://shop.example/","title":"Shop","origin":"https://shop.example"}`)
	if m := call(5, ui.CapLocationGet, `{"state":true}`, "https://shop.example", "", 5*time.Second); result(m)["state"] != "prompt" {
		t.Errorf("shop.example's state, never asked: %v, want prompt", m)
	}
	if m := call(6, ui.CapLocationGet, `{}`, "https://shop.example", "https://maps.example", 300*time.Millisecond); m != nil {
		t.Fatalf("a frame of maps.example in shop.example's page was answered at once: %v, want the dialog for shop.example", m)
	}
	shop := webOrigin("https://shop.example/")
	onLoopIn(t, c, "the location dialog", func() {
		o, ok := overlayOf[*permOverlay](c)
		if !ok || o.origin != shop {
			t.Errorf("the dialog: %+v, want one for %q", c.overlays, shop)
			return
		}
		o.key(c, Named(KeyLeft))
		o.key(c, Named(KeyEnter))
	})
	if m := webAnswer(r, 6, 5*time.Second); m == nil || m["ok"] != false {
		t.Errorf("the frame's call the user said no to: %v", m)
	}
	if m := call(7, ui.CapLocationGet, `{"state":true}`, "https://shop.example", "", 5*time.Second); result(m)["state"] != "denied" {
		t.Errorf("shop.example's state after the user's no: %v, want denied", m)
	}
	onLoopIn(t, c, "the grants", func() {
		if g := c.broker.perms[permKey(r.a, shop)][ui.PermLocation]; g != "denied" {
			t.Errorf("shop.example's grant %q, want denied", g)
		}
		if _, ok := c.broker.perms[permKey(r.a, webOrigin("https://tiles.example/"))]; ok {
			t.Error("a frame's origin has a grant of its own")
		}
	})

	r.send(t, `{"t":"state","view":1,"url":"https://news.example/","title":"News","origin":"https://news.example"}`)
	if m := call(8, ui.CapLocationGet, `{}`, "https://news.example", "", 300*time.Millisecond); m != nil {
		t.Fatalf("news.example's call was answered at once: %v, want the dialog", m)
	}
	onLoopIn(t, c, "the location dialog", func() {
		o, ok := overlayOf[*permOverlay](c)
		if !ok {
			t.Errorf("the dialog: %+v, want the location's", c.overlays)
			return
		}
		o.key(c, Named(KeyRight))
		o.key(c, Named(KeyRight))
		if !o.thisTime {
			t.Errorf("two steps right of Precise is not This time only: %+v", o)
		}
		o.key(c, Named(KeyEnter))
	})
	if m := webAnswer(r, 8, 5*time.Second); m == nil || m["ok"] != true {
		t.Errorf("news.example's call allowed this time only: %v", m)
	}
	if m := call(9, ui.CapLocationGet, `{"state":true}`, "https://news.example", "", 5*time.Second); result(m)["state"] != "granted" {
		t.Errorf("news.example's state while allowed this time only: %v, want granted", m)
	}
}

// A link the page tries while another site's page loads in its place (a
// redirect of its own sent the view there) is offered as the page's, and
// the app that opens it hears it came from the page: before, from the site
// loading, a shop's payment link where the page was another site's.
func TestWebLinkFromTheCommittedPage(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	pay := &App{M: &Manifest{ID: "com.example.pay", Name: "Pay", Links: []string{"examplepay:"}}, running: true, ready: true,
		out: make(chan outbound, 64)}
	onLoopIn(t, c, "adding the pay app", func() { c.apps = append(c.apps, pay) })
	r.send(t, `{"t":"state","view":1,"url":"https://evil.example/","title":"Evil","origin":"https://evil.example"}`,
		`{"t":"state","view":1,"url":"https://shop.example/","title":"Evil","loading":true,"origin":"https://evil.example","provisional":true}`,
		`{"t":"blocked","view":1,"uri":"examplepay:pay?order=1"}`)
	r.sync(t)
	evil := webPageName("https://evil.example/")
	onLoopIn(t, c, "the offer", func() {
		o, ok := overlayOf[*confirmOverlay](c)
		if !ok || !strings.Contains(o.text, evil) || strings.Contains(o.text, "shop.example") {
			t.Errorf("the offer: %+v, want one named %q", c.overlays, evil)
			return
		}
		o.key(c, Key{Name: KeyEnter})
	})
	want := ui.Link{URL: "examplepay:pay?order=1", From: "https://evil.example", FromName: evil}
	if l, ok := linkOpened(t, pay); !ok || l != want {
		t.Errorf("the pay app opened with %+v (%v), want %+v", l, ok, want)
	}
}

// A page that commits while another load is asked for (the user's back
// just before a link of maps.example's page to evil.example commits) has
// the asked-for address in the view, maps.example's, and its own origin in
// the state: what it shows and does names it, and maps.example's grant is
// not its. phone-webview took the origin from the address there until
// 2026-12-16, so evil.example's alert, file chooser, downloads and links
// named maps.example (TestWebSandboxCommitOrigin has WebKit's states).
func TestWebCommitUnderAnAskedForAddress(t *testing.T) {
	r := webMapsGranted(t)
	c := r.c
	evil, maps := webPageName("https://evil.example/"), webPageName("https://maps.example/")
	r.send(t, `{"t":"state","view":1,"url":"https://maps.example/b","title":"Maps","origin":"https://maps.example"}`,
		`{"t":"state","view":1,"url":"https://maps.example/b","title":"Maps","loading":true,"origin":"https://maps.example","provisional":true}`,
		`{"t":"state","view":1,"url":"https://maps.example/a","title":"Maps","loading":true,"origin":"https://maps.example","provisional":true}`,
		`{"t":"state","view":1,"url":"https://maps.example/a","title":"","loading":true,"origin":"https://evil.example"}`,
		`{"t":"dialog","view":1,"id":1,"kind":"alert","message":"Hello"}`)
	r.sync(t)
	onLoopIn(t, c, "the alert", func() {
		o, ok := overlayOf[*confirmOverlay](c)
		if !ok || !strings.Contains(o.text, evil) || strings.Contains(o.text, maps) {
			t.Errorf("the page's alert: %+v, want it named %q", c.overlays, evil)
			return
		}
		o.key(c, Key{Name: KeyEnter})
	})
	r.send(t, `{"t":"call","view":1,"id":2,"cap":"location.get","args":{},"origin":"https://maps.example"}`)
	if m := webAnswer(r, 2, 5*time.Second); m == nil || m["ok"] != false {
		t.Errorf("a call of maps.example's while evil.example is committed: %v, want it refused", m)
	}
	r.send(t, `{"t":"call","view":1,"id":3,"cap":"location.get","args":{},"origin":"https://evil.example"}`)
	if m := webAnswer(r, 3, 300*time.Millisecond); m != nil {
		t.Fatalf("evil.example's call was answered at once: %v, want the location dialog for evil.example", m)
	}
	onLoopIn(t, c, "the location dialog", func() {
		if o, ok := overlayOf[*permOverlay](c); !ok || o.origin != webOrigin("https://evil.example/") {
			t.Errorf("the location dialog: %+v, want one for %q", c.overlays, evil)
		}
	})
}

// A web process keeps its CPU weight while the screen is dark, as its
// app's group does: its views are hidden, but a page may be playing sound.
// A frame made meanwhile (a screenshot's) changes neither.
func TestAWebPageKeepsItsCPUWeightWhileTheScreenIsDark(t *testing.T) {
	const src = "https://radio.example/"
	base := t.TempDir()
	c := &Core{log: log.New(io.Discard, "", 0), cg: &cgroups{base: base, feat: cgFeatures{CPU: true}}, ev: make(chan func(), 16),
		webprocs: map[string]*webProc{}, webviews: map[string]*webView{}}
	a := webPage(c, src)
	group := filepath.Join(base, "app."+webGroup(a))
	if err := os.MkdirAll(group, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(group, "cpu.weight"), []byte("100"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell, web := webPair(t)
	p := &webProc{app: a, cmd: &exec.Cmd{}, ctl: shell}
	c.webprocs[a.M.ID] = p
	page := a.top()
	key := webKey(a, page, &page.S.Body[0])
	c.webviews[key] = &webView{proc: p, id: 1, key: key, src: src, visible: true}
	const hidden, shown = `{"t":"show","view":1,"visible":false}`, `{"t":"show","view":1,"visible":true}`
	frame := func(on bool) {
		c.wantWeb = map[string]webWant{}
		if on {
			c.wantWeb[key] = webWant{a, src}
		}
		c.reconcileWeb()
	}
	step := func(what string, act func(), weight int, want ...string) {
		t.Helper()
		act()
		var got []string
		for m := webNext(web, 100*time.Millisecond); m != ""; m = webNext(web, 100*time.Millisecond) {
			got = append(got, m)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: the Shell sent the web process %q, want %q", what, got, want)
		}
		if w := cgRead(filepath.Join(group, "cpu.weight")); w != strconv.Itoa(weight) {
			t.Errorf("%s: cpu.weight %s, want %d", what, w, weight)
		}
	}
	// screen turns the screen off or on, then makes a frame showing the
	// page or not.
	screen := func(off, page bool) func() {
		return func() {
			c.screen.off = off
			if off {
				c.darken()
			}
			frame(page)
		}
	}
	step("the page in front", func() { frame(true) }, cpuFG)
	step("the screen off", screen(true, true), cpuFG, hidden)
	step("the screen on", screen(false, true), cpuFG, shown)
	step("another screen over the page", func() { frame(false) }, cpuBG, hidden)
	step("the screen off", screen(true, false), cpuBG)
	step("the screen on, the page in front", screen(false, true), cpuFG, shown)
}

func TestWebCaps(t *testing.T) {
	for _, c := range []string{ui.CapKeySign, ui.CapScanQR, ui.CapCameraCapture, ui.CapMediaList, ui.CapFilePick, ui.CapSettingsSet} {
		if webCaps[c] {
			t.Errorf("%s is open to web pages", c)
		}
	}
	for _, c := range []string{ui.CapShareOpen, ui.CapClipboardSet, ui.CapLocationGet, ui.CapAuthConfirm} {
		if !webCaps[c] {
			t.Errorf("%s is not open to web pages", c)
		}
	}
}

// A blank page (black before WebKit paints, or all white) is not painted.
func TestVaried(t *testing.T) {
	black, white := make([]byte, 30), make([]byte, 30)
	for i := range white {
		white[i] = 0xff
	}
	page := append([]byte(nil), white...)
	page[16] = 0x40
	if varied(black) || varied(white) || !varied(page) {
		t.Fatalf("varied: black %v, white %v, page %v", varied(black), varied(white), varied(page))
	}
}
