package shell

import (
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// A page pushed only once a request of the action was answered is noted;
// one pushed when the action came in is not.
func TestLatePagesAreNoted(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{"test.asks": "", "test.slowchoice": ""})
	for _, id := range []string{"test.slowchoice", "test.asks"} {
		a := r.launch(id)
		if !r.until(5*time.Second, func() bool { return a.top() != nil && a.top().S.ID == "main" }) {
			t.Fatalf("%s: no main page", id)
		}
		r.c.Key(Named(KeyEnter))
		if !r.until(5*time.Second, func() bool { return a.top().S.ID == "detail" }) {
			t.Fatalf("%s: no detail page", id)
		}
	}
	got := r.c.LatePages()
	if len(got) != 1 || got[0].App != "test.asks" || got[0].Screen != "main" || got[0].Action != "open" || got[0].Cap != ui.CapAppSettings || got[0].N != 1 {
		t.Fatalf("late pages %+v, want the asks app's detail page after %s", got, ui.CapAppSettings)
	}
	rep := LateReport(append(got, got...))
	if !strings.HasPrefix(rep, "2 pages") || !strings.Contains(rep, "test.asks main:open after "+ui.CapAppSettings) || !strings.Contains(rep, "2 times") {
		t.Fatalf("report %q", rep)
	}
	if rep := LateReport(nil); rep != "none" {
		t.Fatalf("report of no pages %q, want none", rep)
	}
}

// A key whose page waits for a request of its action is named by that
// page's frame, not dropped once the app has answered the action with
// nothing new: the renderer's numbers time a page that waited for a
// capability. A key with nothing out is dropped as before.
func TestAPageAfterAnAnswerNamesItsKey(t *testing.T) {
	c := loopCore(t, t.TempDir())
	g, w, _ := latencyGUI(t, c)
	page := func(id string) *View {
		return newView(ui.Screen{ID: id, Title: id, Body: []ui.Node{{ID: "n", Kind: ui.KindText, Text: id}}})
	}
	_ = c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		a := &App{M: &Manifest{ID: "com.example.player", Name: "Player"}, running: true, ready: true,
			started: time.Now().Add(-time.Minute), stack: []*View{page("list")}}
		c.fg = a
		defer func() { c.fg = nil }()
		_ = g.Push()
		g.taken(1, time.Now())
		_ = g.Push()
		if len(g.awaiting) != 0 {
			t.Errorf("a key that showed nothing, with nothing out, still waits: %v", g.awaiting)
		}
		g.taken(2, time.Now())
		c.watchLate(a, ui.Msg{T: ui.MsgAction, ScreenID: "list", Action: "play"})
		gen := c.lateReq(a, false)
		_ = g.Push()
		if len(g.awaiting) != 1 {
			t.Errorf("the key was dropped while its action's request was out")
		}
		c.lateAnswer(a, gen, ui.CapAudioPlay)
		_ = g.Push()
		if len(g.awaiting) != 1 {
			t.Errorf("the key was dropped as the answer came, before the page")
		}
		a.stack = append(a.stack, page("now"))
		_ = g.Push()
		if ids := named(w.last(t)); len(ids) != 1 || ids[0] != 2 {
			t.Errorf("the page's frame names %v, want the key 2", ids)
		}
		return nil
	})
}

// What a dialog or an overlay answered, the person waited for, and a page
// the screen showed first, or long after the answer, is not late.
func TestLatePagesLeaveOut(t *testing.T) {
	act := ui.Msg{T: ui.MsgAction, ScreenID: "list", Action: "open"}
	push := ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: "detail"}}
	for _, tc := range []struct {
		name string
		run  func(c *Core, a *App)
		want int
	}{
		{"push after the answer", func(c *Core, a *App) {
			c.lateAnswer(a, c.lateReq(a, false), "x.get")
		}, 1},
		{"a dialog request", func(c *Core, a *App) {
			c.lateAnswer(a, c.lateReq(a, true), ui.CapFilePick)
		}, 0},
		{"an overlay came up", func(c *Core, a *App) {
			g := c.lateReq(a, false)
			c.overlayUp(&permOverlay{})
			c.lateAnswer(a, g, "x.get")
		}, 0},
		{"the screen answered first", func(c *Core, a *App) {
			g := c.lateReq(a, false)
			c.pageSeen(a, ui.Msg{T: ui.MsgUpdate, Screen: &ui.Screen{ID: "list"}})
			c.lateAnswer(a, g, "x.get")
		}, 0},
		{"another action meanwhile", func(c *Core, a *App) {
			g := c.lateReq(a, false)
			c.watchLate(a, act)
			c.lateAnswer(a, g, "x.get")
		}, 0},
		{"long after the answer", func(c *Core, a *App) {
			c.lateAnswer(a, c.lateReq(a, false), "x.get")
			a.late.answered = a.late.answered.Add(-2 * lateLink)
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Core{log: log.New(io.Discard, "", 0)}
			a := &App{M: &Manifest{ID: "x"}, running: true, ready: true}
			c.watchLate(a, act)
			tc.run(c, a)
			c.pageSeen(a, push)
			if got := len(c.LatePages()); got != tc.want {
				t.Fatalf("%d late pages, want %d", got, tc.want)
			}
		})
	}
}
