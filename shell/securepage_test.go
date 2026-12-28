package shell

import (
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// cardPage is a bank card's page, its number and balance the secrets a
// capture must not show.
var cardPage = ui.Screen{ID: "card", Title: "Card 6222 0000 1234", Body: []ui.Node{
	{Kind: ui.KindText, Text: "Balance 9,999.00", Style: ui.StyleBig},
	{Kind: ui.KindItem, ID: "bill", Title: "Morning Coffee", Trailing: "-30.00", Actions: []ui.Action{{ID: ui.ActionOpen, Label: "Open", Primary: true}}},
}}

// showPage puts s in front as com.test.a's only page.
func showPage(c *Core, s ui.Screen) {
	a := c.appByID("com.test.a")
	a.running, a.ready = true, true
	a.stack = []*View{newView(s)}
	c.fg = a
}

// textCore is a Shell past its boot, of 40×24 cells, with com.test.a
// installed; the process's language and region come back afterwards.
func textCore(t *testing.T) *Core {
	t.Helper()
	keepLocale(t)
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "a"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "a", "manifest.json"), []byte(`{"id": "com.test.a", "name": "A", "exec": "true"}`), 0o644)
	run, err := os.MkdirTemp("", "securepage-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: run, StateDir: t.TempDir(), Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	c.booted = time.Now().Add(-bootDuration)
	return c
}

// The text renderer's snapshot of a secure page is its status bar over
// secure cells, a toast and the menu included, while the screen (and the
// selftest's waits, which read it) shows the page; a page without the
// flag is captured as it is shown.
func TestSecurePageCaptured(t *testing.T) {
	c := textCore(t)
	showPage(c, cardPage)
	if shown, kept := c.Render().Plain(), c.Capture().Plain(); kept != shown || !strings.Contains(kept, "9,999.00") {
		t.Fatalf("a page without the flag is captured otherwise than shown:\n%s\nshown:\n%s", kept, shown)
	}
	page := cardPage
	page.Secure = true
	showPage(c, page)
	c.toast = &banner{body: "Copied 6222 0000 1234", until: time.Now().Add(time.Hour)}
	c.pushOverlay(&menuOverlay{title: "Options", entries: []menuEntry{{label: "Show the card number 6222"}}})
	shown, kept := c.Render().Plain(), c.Capture().Plain()
	if !strings.Contains(shown, "9,999.00") {
		t.Fatalf("the secure page is not on the screen:\n%s", shown)
	}
	shownRows, keptRows := strings.Split(shown, "\n"), strings.Split(kept, "\n")
	if keptRows[0] != shownRows[0] {
		t.Errorf("the status bar captured %q, shown %q", keptRows[0], shownRows[0])
	}
	for i, row := range keptRows[1:24] {
		if row == "" || strings.Trim(row, "▒") != "" {
			t.Errorf("row %d of the secure page's snapshot: %q", i+1, row)
		}
	}
	if strings.Contains(c.Capture().ANSIMasked(), "6222") {
		t.Error("the coloured snapshot shows the card number")
	}
}

// The app switcher has no picture of an app; under its name it shows the
// title of its page on top, a secure page's left out, also once the app
// was ended in the background.
func TestSwitcherLeavesOutASecureTitle(t *testing.T) {
	app := func(id, title string, secure bool) *App {
		return &App{M: &Manifest{ID: id, Name: id}, stack: []*View{newView(ui.Screen{ID: "main", Title: title, Secure: secure})}}
	}
	pay, notes, ended := app("pay", "Card 6222 0000 1234", true), app("notes", "Shopping", false), app("bank", "", false)
	ended.stack, ended.tomb = nil, &tombstone{views: []*View{newView(ui.Screen{ID: "bills", Title: "Bills of December", Secure: true})}}
	c := &Core{sys: &App{system: true}}
	c.mru = []*App{pay, notes, ended}
	got := map[string]string{}
	for _, n := range c.systemScreen("sys.tasks").Body {
		got[n.ID] = n.Subtitle
	}
	if got["app:pay"] != "" || got["app:notes"] != "Shopping" || got["app:bank"] != "" {
		t.Fatalf("the switcher's titles: %q", got)
	}
}

// phone-paint's snapshot of a secure page is the status bar of the same
// page without the flag over one secure mask, alike for any page; the
// page that drops the flag is drawn as before it had it.
func TestSecurePagePainted(t *testing.T) {
	paint := prebuilt.Paint(t)
	dev, _ := DeviceByID("bar-t9")
	c, g, snaps := paintCore(t, paint, dev)
	c.snapping = &snapView{}
	shot := func(name string, s ui.Screen) image.Image {
		t.Helper()
		showPage(c, s)
		c.Render()
		if err := g.Snap(name); err != nil {
			t.Fatal(err)
		}
		img, err := readPNG(filepath.Join(snaps, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	bills := ui.Screen{ID: "bills", Title: "Bills", Body: []ui.Node{{Kind: ui.KindText, Text: "December"},
		{Kind: ui.KindItem, ID: "coffee", Title: "Morning Coffee", Trailing: "-30.00", Actions: []ui.Action{{ID: ui.ActionOpen, Label: "Open", Primary: true}}}}}
	plain := shot("plain", bills)
	bills.Secure = true
	card := cardPage
	card.Secure = true
	a, b := shot("bills", bills), shot("card", card)
	bar := int(math.Ceil(16 * dev.Scale))
	if !rowsAlike(a, plain, 0, bar) {
		t.Error("the secure page's status bar differs from the page's without the flag")
	}
	if rowsAlike(a, plain, bar, plain.Bounds().Dy()) {
		t.Error("the secure page shows in the snapshot")
	}
	if pixelSum(a) != pixelSum(b) {
		t.Error("what the secure page holds shows in the snapshot")
	}
	bills.Secure = false
	if pixelSum(shot("plain-again", bills)) != pixelSum(plain) {
		t.Error("the page that dropped the flag is drawn otherwise than before it had it")
	}
}

func rowsAlike(a, b image.Image, y0, y1 int) bool {
	for y := y0; y < y1; y++ {
		for x := 0; x < a.Bounds().Dx(); x++ {
			if a.At(x, y) != b.At(x, y) {
				return false
			}
		}
	}
	return true
}
