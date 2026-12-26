package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/ui"
)

// webScopes stand in for the phone-webview processes the Shell starts for
// one app, each in a systemd scope of its own as on the phone, and for the
// kernel's OOM kills in them.
type webScopes struct {
	t       *testing.T
	c       *Core
	a       *App
	all     []*webScope
	kernel  int64    // the kernel's count of OOM kills
	opened  []string // the pages the Shell opened in a new view, in order
	scrolls []int    // how far down each of them opens (0: at its top)
}

type webScope struct {
	p     *webProc
	dir   string
	web   *net.UnixConn
	kills int
}

// stubWebScopes replaces the kernel's OOM count and log; before loopCore,
// so that its loop has stopped when they are put back.
func stubWebScopes(t *testing.T) *webScopes {
	s := &webScopes{t: t}
	oldKills, oldLog := systemOOMKills, kernelLog
	systemOOMKills = func() int64 { return s.kernel }
	kernelLog = func() string { return "" }
	t.Cleanup(func() { systemOOMKills, kernelLog = oldKills, oldLog })
	return s
}

func (s *webScopes) attach(c *Core, a *App) {
	s.c, s.a = c, a
	c.cg = &cgroups{scopes: true, dirs: map[string]string{}}
}

// start is the Shell starting phone-webview in a new scope.
func (s *webScopes) start() {
	shell, web := webPair(s.t)
	sc := &webScope{p: &webProc{app: s.a, cmd: &exec.Cmd{}, ctl: shell}, dir: s.t.TempDir(), web: web}
	s.c.cg.dirs[webGroup(s.a)] = sc.dir
	sc.events()
	s.c.webMemoryKill(sc.p)
	s.c.webprocs[s.a.M.ID] = sc.p
	s.all = append(s.all, sc)
}

func (sc *webScope) events() {
	_ = os.WriteFile(filepath.Join(sc.dir, "memory.events"), []byte(fmt.Sprintf("low 0\nhigh 0\nmax 40\noom %d\noom_kill %d\n", sc.kills, sc.kills)), 0o644)
}

func (s *webScopes) scope(p *webProc) *webScope {
	for _, sc := range s.all {
		if sc.p == p {
			return sc
		}
	}
	s.t.Fatalf("no scope for %p", p)
	return nil
}

// frame is a frame of the screen, phone-webview started first if the last
// one ended.
func (s *webScopes) frame(dev Device) *Frame {
	if p := s.c.webprocs[s.a.M.ID]; p == nil || p.ended {
		s.start()
	}
	f := s.c.Frame(dev)
	buf := make([]byte, 1<<16)
	for _, sc := range s.all {
		for {
			_ = sc.web.SetReadDeadline(time.Now().Add(5 * time.Millisecond))
			n, err := sc.web.Read(buf)
			if err != nil {
				break
			}
			var m struct {
				T      string `json:"t"`
				URL    string `json:"url"`
				W      int    `json:"w"`
				Scroll int    `json:"scroll"`
			}
			if json.Unmarshal(buf[:n], &m) == nil && m.T == "open" && m.W > 0 {
				s.opened, s.scrolls = append(s.opened, m.URL), append(s.scrolls, m.Scroll)
			}
		}
	}
	return f
}

// kill is the kernel killing the web process of the page in view key for
// its scope's memory, which phone-webview reports as a crash (each of
// 018's did), still saying where the page was, and reloads; false with no
// page there to kill.
func (s *webScopes) kill(key, page string) bool {
	wv := s.c.webviews[key]
	if wv == nil {
		return false
	}
	if wv.crashed {
		s.c.webMessage(wv.proc, webMsg{T: "state", View: wv.id, URL: page, Title: "Bing"}, nil)
	}
	sc := s.scope(wv.proc)
	sc.kills++
	sc.events()
	s.kernel++
	s.c.webMessage(wv.proc, webMsg{T: "state", View: wv.id, URL: page, Title: "Bing", Loading: true, Error: "This page crashed: Reloading it…", Crashed: true, Scroll: wv.scroll}, nil)
	return true
}

// stop is systemd stopping p's scope after an OOM kill in it, with its
// group and phone-webview; again: the reloaded page was killed first.
func (s *webScopes) stop(p *webProc, again bool) {
	if again {
		s.kernel++
	}
	_ = os.RemoveAll(s.scope(p).dir)
	s.c.webProcEnded(p)
}

// The 6T's Bing results page outgrew its web process tree's limit and was
// killed five times in four minutes (47-6t-checklist-part1.md §14.29, report
// 018): phone-webview reloaded it after each kill, and once systemd had
// stopped its scope for the kill the Shell started another for the page.
// Now a page killed for memory loads again once; killed again within ten
// minutes it waits, saying why, until the user reloads it. The app's other
// pages open as usual.
func TestWebOOMReloadsOnceThenWaits(t *testing.T) {
	t.Setenv("PHONE_WEBVIEW", "")
	s := stubWebScopes(t)
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	const page, news = "https://cn.bing.com/search?q=localhost%3A8791%2Fweb-test", "https://example.com/news"
	why := webOOMWhy()
	if err := c.onLoop(func() error {
		var logged bytes.Buffer
		c.log = log.New(&logged, "", 0)
		a := webPage(c, page)
		s.attach(c, a)
		key := a.M.ID + "/page/web"
		start := c.now()
		at := func(d time.Duration) { c.clockSkew += start.Add(d).Sub(c.now()) }
		s.frame(dev)
		killed := 0
		// 018's kills, after the page opened at 02:55:30.
		for _, d := range []time.Duration{2 * time.Second, 7900 * time.Millisecond, 30200 * time.Millisecond, 147500 * time.Millisecond, 240900 * time.Millisecond} {
			at(d)
			if wv := c.webviews[key]; s.kill(key, page) {
				killed++
				if c.webviews[key] != nil {
					at(d + 2700*time.Millisecond)
					s.stop(wv.proc, false)
				}
			}
			s.frame(dev)
		}
		if killed != 2 || len(s.opened) != 2 {
			return fmt.Errorf("the page was killed %d times and opened %d times in four minutes, want twice each (loaded again once)\n%s", killed, len(s.opened), logged.String())
		}
		got, err := webWaiting(s.frame(dev))
		if err != nil {
			return err
		}
		if got != why {
			return fmt.Errorf("the page waiting for Reload shows %q, want %q", got, why)
		}
		ev, err := webEvents(a)
		if err != nil {
			return err
		}
		if len(ev) == 0 || ev[len(ev)-1].Error != why || ev[len(ev)-1].URL != page {
			return fmt.Errorf("the app's web events %+v, want the last saying why", ev)
		}
		if !strings.Contains(logged.String(), "ran out of memory again") {
			return fmt.Errorf("the log does not say why the page waits:\n%s", logged.String())
		}

		a.stack = append(a.stack, newView(ui.Screen{ID: "news", Title: "News", Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: news}}}))
		s.frame(dev)
		if s.opened[len(s.opened)-1] != news {
			return fmt.Errorf("another page of the app did not open: opened %q", s.opened)
		}
		a.stack = a.stack[:1]
		if got, _ := webWaiting(s.frame(dev)); got != why || len(s.opened) != 3 {
			return fmt.Errorf("back on the page: it shows %q, opened %q", got, s.opened)
		}

		v := a.top()
		if !c.webNodeKey(a, v, &v.S.Body[0], Key{Name: KeyEnter}) {
			return fmt.Errorf("OK on the page waiting for Reload did nothing")
		}
		s.frame(dev)
		if len(s.opened) != 4 || s.opened[3] != page {
			return fmt.Errorf("Reload: opened %q", s.opened)
		}
		at(5 * time.Minute)
		s.kill(key, page)
		s.frame(dev)
		if c.webviews[key] != nil || len(s.opened) != 4 {
			return fmt.Errorf("killed again within ten minutes of the last time after the user's Reload: loaded again (%d opens)", len(s.opened))
		}
		if err := c.webControl(a, ui.WebControlArgs{Screen: "page", Node: "web", Op: ui.WebReload}); err != nil {
			return fmt.Errorf("the app's Reload: %v", err)
		}
		s.frame(dev)
		if len(s.opened) != 5 {
			return fmt.Errorf("the app's Reload: opened %q", s.opened)
		}
		at(16 * time.Minute)
		if !s.kill(key, page) || c.webviews[key] == nil {
			return fmt.Errorf("killed eleven minutes after the last time, the page was not loaded again")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// systemd stops a web process tree's scope after an OOM kill in it and
// removes its group, possibly before the Shell reads it: the kernel's own
// count says the reloaded page was killed again, and it waits.
func TestWebOOMScopeGone(t *testing.T) {
	t.Setenv("PHONE_WEBVIEW", "")
	s := stubWebScopes(t)
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	const page = "https://cn.bing.com/search?q=news"
	if err := c.onLoop(func() error {
		a := webPage(c, page)
		s.attach(c, a)
		key := a.M.ID + "/page/web"
		s.frame(dev)
		p := c.webviews[key].proc
		s.kill(key, page)
		c.clockSkew += 3 * time.Second
		s.stop(p, true)
		got, err := webWaiting(s.frame(dev))
		if err != nil {
			return err
		}
		if len(s.opened) != 1 || got != webOOMWhy() {
			return fmt.Errorf("killed twice in one scope: opened %d times, the page shows %q", len(s.opened), got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A page the Shell opens again after the system took its web process for
// memory opens where it was scrolled to (14 §5), as one let go of and
// chosen again does: after the kernel's kill, systemd stopping the scope
// once the page reloading in it was at its top again, and at the user's
// Reload of a page killed again; one the user went on to from the node's
// opens too (TestWebOOMOpensThePageItWasAt). Before, every one opened at
// its top.
func TestWebOOMOpensWhereItWas(t *testing.T) {
	t.Setenv("PHONE_WEBVIEW", "")
	s := stubWebScopes(t)
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	const page, next = "https://kario.example/long", "https://kario.example/next"
	if err := c.onLoop(func() error {
		a := webPage(c, page)
		s.attach(c, a)
		key := a.M.ID + "/page/web"
		// said is phone-webview's state of the page at url, scroll CSS px down.
		said := func(url string, scroll int, loading bool) {
			wv := c.webviews[key]
			c.webMessage(wv.proc, webMsg{T: "state", View: wv.id, URL: url, Title: "Long", Loading: loading, Scroll: scroll}, nil)
		}
		// opened checks the page the last frame opened, n opens in all.
		opened := func(what string, n int, want string) error {
			s.frame(dev)
			if len(s.opened) != n || fmt.Sprint(s.opened[n-1], " ", s.scrolls[n-1]) != want {
				return fmt.Errorf("%s: opened %q scrolled %v, want the last %q", what, s.opened, s.scrolls, want)
			}
			return nil
		}
		s.frame(dev)
		said(page, 1200, false)
		wv := c.webviews[key]
		s.kill(key, page)
		said(page, 0, true)
		c.clockSkew += 3 * time.Second
		s.stop(wv.proc, false)
		if err := opened("after the kernel's kill", 2, page+" 1200"); err != nil {
			return err
		}

		said(page, 1500, false)
		s.kill(key, page)
		if s.frame(dev); c.webviews[key] != nil || len(s.opened) != 2 {
			return fmt.Errorf("killed again within ten minutes: loaded again (%d opens)", len(s.opened))
		}
		v := a.top()
		if !c.webNodeKey(a, v, &v.S.Body[0], Key{Name: KeyEnter}) {
			return fmt.Errorf("OK on the page waiting for Reload did nothing")
		}
		if err := opened("Reload of the page killed again", 3, page+" 1500"); err != nil {
			return err
		}

		c.clockSkew += 11 * time.Minute
		said(next, 600, false)
		wv = c.webviews[key]
		s.kill(key, next)
		said(next, 0, true)
		s.stop(wv.proc, false)
		return opened("killed on a page the user went on to", 4, next+" 600")
	}); err != nil {
		t.Fatal(err)
	}
}

// The page the Shell opens again after the system took its web process
// for memory is the one its node was at, where it was scrolled to (14 §5):
// an article the user went on to by a link from the node's first page, not
// that first page; the node's own page as before. So too when systemd
// stops the scope while phone-webview reloads the page after the kill:
// until the reload commits, its states still say the dead page's scroll,
// then its top. Ended again before the page opened there said anything, it
// opens there again. Before, the article opened as the node's first page at
// its top, and so did the node's own page stopped while it reloaded or
// opened again.
func TestWebOOMOpensThePageItWasAt(t *testing.T) {
	const list, article = "https://kario.example/list", "https://kario.example/2026/12/25/long-read"
	for _, tc := range []struct {
		what   string
		page   string
		reload bool
	}{
		{"an article reached by a link", article, false},
		{"an article reached by a link, stopped while it reloads", article, true},
		{"the node's own page", list, false},
		{"the node's own page, stopped while it reloads", list, true},
	} {
		t.Run(tc.what, func(t *testing.T) {
			t.Setenv("PHONE_WEBVIEW", "")
			s := stubWebScopes(t)
			c := loopCore(t, t.TempDir())
			dev, _ := DeviceByID("bar-t9")
			if err := c.onLoop(func() error {
				a := webPage(c, list)
				s.attach(c, a)
				key := a.M.ID + "/page/web"
				// said is phone-webview's state of the page.
				said := func(m webMsg) {
					wv := c.webviews[key]
					m.T, m.View, m.Title = "state", wv.id, "Long read"
					c.webMessage(wv.proc, m, nil)
				}
				// opened checks that the last frame opened the page where it
				// was, n opens in all.
				opened := func(what string, n int) error {
					s.frame(dev)
					if want := tc.page + " 2400"; len(s.opened) != n || fmt.Sprint(s.opened[n-1], " ", s.scrolls[n-1]) != want {
						return fmt.Errorf("%s: opened %q scrolled %v, want the last %q", what, s.opened, s.scrolls, want)
					}
					return nil
				}
				s.frame(dev)
				said(webMsg{URL: list, Scroll: 300})
				if tc.page != list {
					said(webMsg{URL: tc.page, Loading: true, Provisional: true, Scroll: 300})
					said(webMsg{URL: tc.page, Loading: true})
				}
				said(webMsg{URL: tc.page, Scroll: 2400})
				wv := c.webviews[key]
				s.kill(key, tc.page)
				if tc.reload {
					said(webMsg{URL: tc.page, Loading: true, Provisional: true, Error: wv.err, Crashed: true, Scroll: 2400})
					said(webMsg{URL: tc.page, Loading: true, Error: wv.err, Crashed: true})
				}
				c.clockSkew += 3 * time.Second
				s.stop(wv.proc, false)
				if err := opened("after the kernel's kill", 2); err != nil {
					return err
				}
				s.stop(c.webviews[key].proc, false)
				return opened("phone-webview ended before the page opened said anything", 3)
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// In place of a page its node has only from a page of its web process
// (about:, data:, blob:), and of a page past the first on a secure screen
// (a bill's, a bank card's), the Shell opens the web node's src again at
// its top after a memory kill, as before, and now also at the user's
// Reload of such a page killed again within ten minutes, which opened the
// page itself before. A node the app gave another src meanwhile opens
// that.
func TestWebOOMOpensItsSrcInstead(t *testing.T) {
	const list, bill = "https://kario.example/list", "https://kario.example/bills/2026-12"
	for _, tc := range []struct {
		what, at string
		secure   bool
		src      string // the node's src the app gives it before it opens again
	}{
		{"a data: address", "data:text/html;charset=utf-8,%3Cp%3ELong%20read%3C%2Fp%3E", false, ""},
		{"a blob: address", "blob:https://kario.example/5f0c3a4e-8d2b-4c1a-9e3f-1b2c3d4e5f60", false, ""},
		{"about:blank", "about:blank", false, ""},
		{"a page past the first on a secure screen", bill, true, ""},
		{"another src from the app", bill, false, "https://kario.example/other"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			t.Setenv("PHONE_WEBVIEW", "")
			s := stubWebScopes(t)
			c := loopCore(t, t.TempDir())
			dev, _ := DeviceByID("bar-t9")
			if err := c.onLoop(func() error {
				a := webPage(c, list)
				a.top().S.Secure = tc.secure
				s.attach(c, a)
				key := a.M.ID + "/page/web"
				// went is the page going on to tc.at, scroll CSS px down.
				went := func(scroll int) {
					wv := c.webviews[key]
					c.webMessage(wv.proc, webMsg{T: "state", View: wv.id, URL: tc.at, Title: "Away", Scroll: scroll}, nil)
				}
				src := firstNonEmpty(tc.src, list)
				// opened checks that the last frame opened src at its top, n
				// opens in all.
				opened := func(what string, n int) error {
					s.frame(dev)
					if want := src + " 0"; len(s.opened) != n || fmt.Sprint(s.opened[n-1], " ", s.scrolls[n-1]) != want {
						return fmt.Errorf("%s: opened %q scrolled %v, want the last %q", what, s.opened, s.scrolls, want)
					}
					return nil
				}
				s.frame(dev)
				went(500)
				wv := c.webviews[key]
				s.kill(key, tc.at)
				c.clockSkew += 3 * time.Second
				s.stop(wv.proc, false)
				a.top().S.Body[0].Src = src
				if err := opened("after the kernel's kill", 2); err != nil || tc.src != "" {
					return err
				}
				went(700)
				s.kill(key, tc.at)
				if s.frame(dev); c.webviews[key] != nil || len(s.opened) != 2 {
					return fmt.Errorf("killed again within ten minutes: loaded again (%d opens)", len(s.opened))
				}
				v := a.top()
				if !c.webNodeKey(a, v, &v.S.Body[0], Key{Name: KeyEnter}) {
					return fmt.Errorf("OK on the page waiting for Reload did nothing")
				}
				return opened("Reload of the page killed again", 3)
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The 6T's SKU is the 2 GB memory tier, which the phones tested (6 and
// 8 GB) are well over: a search page in the browser outgrew the tier's
// 512 MB (47-6t-checklist-part1.md §14.29). The browser's pages get what the
// phone's memory allows; an app's keep its tier's; with no SKU the tier is
// the phone's memory, not a guess.
func TestWebMemoryFollowsThePhone(t *testing.T) {
	var fajita, ref, qwerty, flip SKU
	for _, s := range skuJSONs(t) {
		switch s.ID {
		case "oneplus-fajita-t9":
			fajita = s
		case "ref-t9-qcm6490-4g":
			ref = s
		case "ref-qwerty-qcm6490-4g":
			qwerty = s
		case "ref-flip-qcm6490-4g":
			flip = s
		}
	}
	if fajita.ID == "" || ref.ID == "" || qwerty.ID == "" || flip.ID == "" {
		t.Fatal("no SKU for the OnePlus 6T or one of the QCM6490 reference phones")
	}
	old := webMemTotal
	t.Cleanup(func() { webMemTotal = old })
	browser, app := &App{M: &Manifest{ID: appBrowser}}, &App{M: &Manifest{ID: "com.example.news"}}
	// MemTotal in MB: an SDM845's carve-outs take some 800 MB of 6 GB.
	for _, tc := range []struct {
		what     string
		sku      SKU
		memTotal int
		a        *App
		want     int64
	}{
		{"the browser on a 6 GB 6T", fajita, 5_300, browser, webBrowserMemory},
		{"the browser on an 8 GB 6T", fajita, 7_300, browser, webBrowserMemory},
		{"an app's page on the 6T", fajita, 7_300, app, 512 << 20},
		{"the browser on the 4 GB QCM6490 phone", ref, 3_700, browser, webBrowserMemory4GB},
		{"an app's page on the 4 GB QCM6490 phone", ref, 3_700, app, 768 << 20},
		{"the browser on the 4 GB QCM6490 QWERTY phone", qwerty, 3_700, browser, webBrowserMemory4GB},
		{"an app's page on the 4 GB QCM6490 QWERTY phone", qwerty, 3_700, app, 768 << 20},
		{"the browser on the 4 GB QCM6490 flip phone", flip, 3_700, browser, webBrowserMemory4GB},
		{"an app's page on the 4 GB QCM6490 flip phone", flip, 3_700, app, 768 << 20},
		{"an app's page on a 4 GB phone with no SKU", SKU{}, 3_700, app, 768 << 20},
		{"the browser on a 1 GB phone with no SKU", SKU{}, 900, browser, 384 << 20},
		{"the browser where nothing says the memory", SKU{}, 0, browser, 512 << 20},
	} {
		webMemTotal = func() int { return tc.memTotal }
		c := &Core{}
		c.cfg.SKU = tc.sku
		if got := c.webMemory(tc.a); got != tc.want {
			t.Errorf("%s (MemTotal %d MB): %d MB, want %d MB", tc.what, tc.memTotal, got>>20, tc.want>>20)
		}
	}
}

// An app's web process tree may run a task per 2 MB of its memory limit,
// never fewer than an app's 256: as many views as its memory holds on each
// product (TestWebSandboxViewsOfOneApp), in its cgroup and as its uid
// alike, which the launcher's policy says (phone-sandbox's RLIMIT_NPROC).
func TestWebTasks(t *testing.T) {
	var fajita, ref SKU
	for _, s := range skuJSONs(t) {
		switch s.ID {
		case "oneplus-fajita-t9":
			fajita = s
		case "ref-t9-qcm6490-4g":
			ref = s
		}
	}
	if fajita.ID == "" || ref.ID == "" {
		t.Fatal("no SKU for the OnePlus 6T or the QCM6490 reference phone")
	}
	old := webMemTotal
	t.Cleanup(func() { webMemTotal = old })
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "phone-sandbox"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	browser, app := &App{M: &Manifest{ID: appBrowser}}, &App{M: &Manifest{ID: "com.example.news"}}
	for _, tc := range []struct {
		what     string
		sku      SKU
		memTotal int
		a        *App
		want     int
	}{
		{"an app's pages on the 6T", fajita, 7_300, app, 256},
		{"the browser on the 6T", fajita, 7_300, browser, 768},
		{"an app's pages on the 4 GB QCM6490 phone", ref, 3_700, app, 384},
		{"the browser on the 4 GB QCM6490 phone", ref, 3_700, browser, 640},
		{"the browser on a 1 GB phone with no SKU", SKU{}, 900, browser, 256},
	} {
		webMemTotal = func() int { return tc.memTotal }
		c := &Core{}
		c.cfg.SKU, c.cfg.AppBinDir = tc.sku, bin
		if got := webTasks(c.webMemory(tc.a)); got != tc.want {
			t.Errorf("%s: %d tasks, want %d", tc.what, got, tc.want)
		}
		cmd, err := c.webCommand(tc.a, "/usr/lib/phone/bin/phone-webview", t.TempDir(), nil, false, webDecoder{}, webDebug{})
		if err != nil {
			t.Fatal(err)
		}
		var p sandbox.Policy
		if err := json.Unmarshal([]byte(cmd.Args[1]), &p); err != nil {
			t.Fatal(err)
		}
		if p.Tasks != uint64(tc.want) {
			t.Errorf("%s: the launcher's policy gives %d tasks, want %d", tc.what, p.Tasks, tc.want)
		}
	}
}

// WebKit is told to end a web process below its tree's cgroup limit, and
// to measure often enough to come before the kernel: told only a limit,
// it measures every 30 s and ends none (its kill threshold is off), and
// the kernel killed the 6T's page instead, over and over (§14.29).
func TestWebMemoryPressureBelowTheCap(t *testing.T) {
	old := webMemTotal
	t.Cleanup(func() { webMemTotal = old })
	for _, sku := range append(skuJSONs(t), SKU{}) {
		for _, mb := range []int{0, 900, 3_700, 7_300} {
			for _, a := range []*App{{M: &Manifest{ID: appBrowser}}, {M: &Manifest{ID: "com.example.news"}}} {
				webMemTotal = func() int { return mb }
				c := &Core{}
				c.cfg.SKU = sku
				args, limit, poll := c.webArgs(a, false), -1, -1.0
				for i := 0; i+1 < len(args); i++ {
					switch args[i] {
					case "--memory-limit":
						limit, _ = strconv.Atoi(args[i+1])
					case "--memory-poll":
						poll, _ = strconv.ParseFloat(args[i+1], 64)
					}
				}
				what := fmt.Sprintf("%s, %s, MemTotal %d MB: %q", firstNonEmpty(sku.ID, "no SKU"), a.M.ID, mb, args)
				if tree := c.webMemory(a); limit <= 0 || int64(limit)<<20 >= tree {
					t.Errorf("%s: WebKit's limit is not below the cgroup's %d MB", what, tree>>20)
				}
				if poll <= 0 || poll > 5 {
					t.Errorf("%s: WebKit measures every %g s", what, poll)
				}
			}
		}
	}
}
