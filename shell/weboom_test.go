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

	"github.com/kario-os/kario/ui"
)

// webScopes stand in for the phone-webview processes the Shell starts for
// one app, each in a systemd scope of its own as on the phone, and for the
// kernel's OOM kills in them.
type webScopes struct {
	t      *testing.T
	c      *Core
	a      *App
	all    []*webScope
	kernel int64    // the kernel's count of OOM kills
	opened []string // the pages the Shell opened in a new view, in order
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
				T   string `json:"t"`
				URL string `json:"url"`
				W   int    `json:"w"`
			}
			if json.Unmarshal(buf[:n], &m) == nil && m.T == "open" && m.W > 0 {
				s.opened = append(s.opened, m.URL)
			}
		}
	}
	return f
}

// kill is the kernel killing the web process of the page in view key for
// its scope's memory, which phone-webview reports as a crash (each of
// 018's did) and reloads; false with no page there to kill.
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
	s.c.webMessage(wv.proc, webMsg{T: "state", View: wv.id, URL: page, Title: "Bing", Loading: true, Error: "This page crashed: Reloading it…", Crashed: true}, nil)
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
