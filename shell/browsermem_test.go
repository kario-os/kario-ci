package shell

import (
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// phoneMemTotal makes MemTotal mb for the test.
func phoneMemTotal(t *testing.T, mb int) {
	old := webMemTotal
	t.Cleanup(func() { webMemTotal = old })
	webMemTotal = func() int { return mb }
}

// The browser comes with a phone of 4 GB or more, by the phone's own
// memory (the 6T, an 8 GB phone on the 2 GB tier, has it), by the SKU's
// tier only where MemTotal cannot be read, and on a phone whose memory is
// not known at all; phone-memory stands in for the phone's. No other app
// is held back for memory.
func TestBrowserNeedsFourGB(t *testing.T) {
	browser, app := &App{M: &Manifest{ID: appBrowser}}, &App{M: &Manifest{ID: "com.example.news"}}
	// MemTotal in MB: the carve-outs take some 400 MB of a 2 GB phone,
	// 600 MB of a 4 GB QCM6490, 800 MB of an 8 GB SDM845.
	for _, tc := range []struct {
		memTotal, tier, phone int
		held                  bool
		gb                    int
	}{
		{memTotal: 900, tier: 1024, held: true, gb: 1},
		{memTotal: 1_850, tier: 2048, held: true, gb: 2},
		{memTotal: 2_700, tier: 3072, held: true, gb: 3},
		{memTotal: 3_400, tier: 4096},
		{memTotal: 7_300, tier: 2048},
		{memTotal: 0, tier: 2048, held: true, gb: 2},
		{memTotal: 0, tier: 4096},
		{memTotal: 0},
		{memTotal: 1_850, tier: 2048, phone: 8192},
		{memTotal: 7_300, tier: 2048, phone: 2048, held: true, gb: 2},
	} {
		phoneMemTotal(t, tc.memTotal)
		c := &Core{phoneMB: tc.phone}
		c.cfg.SKU.MemoryMB = tc.tier
		if got := c.browserHeld(browser); got != tc.held || c.browserHeld(app) || c.browserHeld(nil) {
			t.Errorf("MemTotal %d MB, tier %d MB, phone-memory %d: browser held %v, want %v (another app %v)", tc.memTotal, tc.tier, tc.phone, got, tc.held, c.browserHeld(app))
		}
		if want := tr.T("The browser needs a phone with 4 GB of memory or more; this one has %d GB.", tc.gb); tc.held && c.browserHeldText() != want {
			t.Errorf("MemTotal %d MB: %q, want %q", tc.memTotal, c.browserHeldText(), want)
		}
	}
}

// browserCore is a phone of memTotal MB with a browser running and another
// app.
func browserCore(t *testing.T, memTotal int) (*Core, *App, *App) {
	phoneMemTotal(t, memTotal)
	c := snapCore(t)
	browser := &App{M: &Manifest{ID: appBrowser, Name: "Browser", Share: []string{"link"}}, running: true, ready: true, out: make(chan outbound, 64)}
	other := &App{M: &Manifest{ID: "com.example.news", Name: "News"}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, browser, other)
	return c, browser, other
}

// offered: the app is on the menu, and in the palette's apps.
func offered(c *Core, a *App) (menu, palette bool) {
	menu = slices.ContainsFunc(c.menuScreen().Body, func(n ui.Node) bool { return n.ID == "app:"+a.M.ID })
	c.openMenu(c.sys, c.sys.top(), true)
	m, _ := overlayOf[*menuOverlay](c)
	palette = slices.ContainsFunc(m.entries, func(e menuEntry) bool { return e.group == tr.T("Apps") && e.label == a.M.Name })
	c.popOverlay(m)
	return menu, palette
}

// Below 4 GB the browser is on neither the menu nor the palette, and
// opening it otherwise (Settings, a shortcut) says why instead, as long as
// it is not running; a 4 GB phone has it. Before, every phone had it.
func TestBrowserOffTheMenuBelowFourGB(t *testing.T) {
	c, browser, other := browserCore(t, 1_850)
	if menu, palette := offered(c, browser); menu || palette {
		t.Fatalf("2 GB: the browser on the menu %v, in the palette %v", menu, palette)
	}
	if menu, palette := offered(c, other); !menu || !palette {
		t.Fatalf("2 GB: another app on the menu %v, in the palette %v", menu, palette)
	}
	browser.running, browser.ready = false, false
	c.Launch(browser, "")
	s := c.sys.top().S
	if c.fg != nil || s.ID != "sys.held" || s.Title != tr.T("Not on this phone") || !strings.Contains(strings.Join(texts(s), "\n"), c.browserHeldText()) {
		t.Fatalf("opened below 4 GB: in front %v, the screen %s %q: %q", c.fg, s.ID, s.Title, texts(s))
	}
	if slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.ID == "held-more" || n.ID == "held-day" || n.ID == "held-ask" }) {
		t.Fatalf("more time offered for memory: %q", texts(s))
	}
	c.back()

	c2, browser2, _ := browserCore(t, 3_400)
	if menu, palette := offered(c2, browser2); !menu || !palette {
		t.Fatalf("4 GB: the browser on the menu %v, in the palette %v", menu, palette)
	}
}

func texts(s ui.Screen) []string {
	var out []string
	for _, n := range s.Body {
		out = append(out, n.Title+n.Text)
	}
	return out
}

// Below 4 GB a web link handed to the browser (shared with its title, an
// NFC tag's) opens in its reading mode, and the reading page in the
// background comes back as it is; before, it opened the full browser. A
// 4 GB phone opens the link in the browser as before.
func TestBrowserLinkReadsBelowFourGB(t *testing.T) {
	c, browser, _ := browserCore(t, 1_850)
	c.Launch(browser, "open:https://kario.example/demo")
	c.Launch(browser, "share:link:https://a.example/post\nA post")
	c.openTagLink("https://kario.example/tag")
	want := []string{"read:https://kario.example/demo", "read:https://a.example/post", "read:https://kario.example/tag"}
	if got := opens(browser); c.fg != browser || !slices.Equal(got, want) {
		t.Fatalf("in front %v, the browser opened %q, want %q", c.fg, got, want)
	}
	c.setForeground(nil)
	if c.Launch(browser, ""); c.fg != browser || len(opens(browser)) != 0 || c.sysTop() == "sys.held" {
		t.Fatalf("the reading page in the background: in front %v, the screen %s", c.fg, c.sysTop())
	}

	c2, browser2, _ := browserCore(t, 3_400)
	c2.Launch(browser2, "open:https://kario.example/demo")
	if got := opens(browser2); !slices.Equal(got, []string{"open:https://kario.example/demo"}) {
		t.Fatalf("4 GB: the browser opened %q", got)
	}
}

// Below 4 GB the browser's pages get no web process (its reading mode
// needs none), whatever its screens ask; another app's are not refused
// for the browser's sake.
func TestBrowserNoWebProcessBelowFourGB(t *testing.T) {
	c, browser, other := browserCore(t, 1_850)
	if _, err := c.webProcFor(browser); err == nil || err.Error() != c.browserHeldText() || c.webStarted != 0 {
		t.Fatalf("the browser's web process: %v (%d started)", err, c.webStarted)
	}
	if _, err := c.webProcFor(other); err != nil && err.Error() == c.browserHeldText() {
		t.Fatalf("another app's web process refused for the browser's memory: %v", err)
	}
}

// A shared link still offers the browser below 4 GB: it reads the link.
func TestBrowserShareTargetBelowFourGB(t *testing.T) {
	c, browser, other := browserCore(t, 1_850)
	c.share(other, "", ui.ShareArgs{Kind: "link", URL: "https://kario.example/demo", Text: "Demo"}, func(any, error) {})
	o, ok := overlayOf[*shareOverlay](c)
	if !ok || !slices.Contains(o.targets, browser) {
		t.Fatalf("share sheet %v: targets %v", ok, o)
	}
	o.done(browser)
	if got := opens(browser); !slices.Equal(got, []string{"read:https://kario.example/demo"}) {
		t.Fatalf("the browser opened %q", got)
	}
}
