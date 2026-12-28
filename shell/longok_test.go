package shell

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// OK held on a web page (22-developer-api.md §3): the page's action whose
// key is ui.KeyLongOK (the browser's "Open in a new page" on a link) goes
// to the app and the page has no OK; a short OK presses the ring's link in
// the page as before. On a page with no such action (the chat sample's, a
// mini program's) OK held is the page's OK, as it was. The menu names the
// action's key: OK held, on a keypad that has OK. Before, OK held was OK
// everywhere and no action could take it.
func TestLongOKOnAWebPage(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newWebTapRig(t)
	long := func() { _ = r.c.onLoop(func() error { r.c.Key(Key{Name: KeyEnter, Long: true}); return nil }) }
	long()
	r.sent("OK held on a page with no action for it", `{"key":"enter","t":"key","view":1}`)
	r.noAction()

	page := ui.Screen{ID: "page", Title: "Bing", Actions: []ui.Action{{ID: "linkpage", Label: "Open in a new page", Key: ui.KeyLongOK}},
		Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: "https://www.bing.com/"}}}
	r.send(ui.Msg{T: ui.MsgUpdate, Screen: &page})
	until(t, r.c, "the page's action", func() bool { return r.a.top().S.Actions[0].Key == ui.KeyLongOK })
	long()
	r.action("web linkpage")
	r.sent("OK held on a page with the action")
	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyEnter)); return nil })
	r.sent("OK", `{"key":"enter","t":"key","view":1}`)
	r.noAction()

	_ = r.c.onLoop(func() error { r.c.Key(Named(KeyTab)); return nil })
	until(t, r.c, "Options", r.options)
	held := keyLabel(ui.KeyLongOK)
	if got := r.menuEntries(); !slices.Contains(got, "Open in a new page ["+held+"]") {
		t.Fatalf("Options: %q, want Open in a new page with OK held (%s) its key", got, held)
	}
	var key string
	for _, it := range r.frame().Overlay.Items {
		if it.Text == "Open in a new page" {
			key = it.Key
		}
	}
	if key != held {
		t.Fatalf("the menu's frame names the key %q, want %q (the 9-key pad has OK)", key, held)
	}
}

// The renderer is told whether a long OK on the focus runs an action (the
// keys message's ok_long), each time that changes and only then, so that it
// holds OK back only there: on the page with the action, not under a menu,
// not on a page without one.
func TestLongOKTellsTheRenderer(t *testing.T) {
	c := loopCore(t, t.TempDir())
	g, w, _ := latencyGUI(t, c)
	page := func(acts ...ui.Action) *View {
		return newView(ui.Screen{ID: "page", Title: "Page", Actions: acts, Body: []ui.Node{{ID: "n", Kind: ui.KindText, Text: "page"}}})
	}
	_ = c.onLoop(func() error {
		g.info.Features = append(g.info.Features, "keys")
		c.booted = time.Now().Add(-bootDuration)
		a := &App{M: &Manifest{ID: "com.example.browser", Name: "Browser"}, running: true, ready: true,
			started: time.Now().Add(-time.Minute), stack: []*View{page()}}
		c.fg = a
		defer func() { c.fg = nil }()
		_ = g.Push()
		a.stack = append(a.stack, page(ui.Action{ID: "linkpage", Label: "Open in a new page", Key: ui.KeyLongOK}))
		_ = g.Push()
		_ = g.Push()
		c.openMenu(a, a.top(), false)
		_ = g.Push()
		c.popOverlay(c.overlays[len(c.overlays)-1])
		_ = g.Push()
		a.stack = a.stack[:1]
		_ = g.Push()
		return nil
	})
	var got []string
	w.mu.Lock()
	for _, l := range w.lines {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) == nil && m["t"] == "keys" {
			got = append(got, fmt.Sprint(m["ok_long"]))
		}
	}
	w.mu.Unlock()
	if want := []string{"true", "false", "true", "false"}; !slices.Equal(got, want) {
		t.Fatalf("ok_long told %v, want %v", got, want)
	}
}
