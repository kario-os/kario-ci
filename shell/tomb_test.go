package shell

import (
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// Only the low-memory killer leaves a tombstone; a rebuilt page gets the
// typing back, the old pages stop showing at the first new one, and a day
// later nothing is restored.
func TestTombstones(t *testing.T) {
	logged := &strings.Builder{}
	c := &Core{log: log.New(logged, "", 0)}
	page := ui.Screen{ID: "chat:zs", Body: []ui.Node{{Kind: ui.KindInput, ID: "compose"}, {Kind: ui.KindButton, ID: "send"}}}
	a := &App{M: &Manifest{ID: "com.example.chat"}}
	a.stack = []*View{newView(ui.Screen{ID: "list"}), newView(page)}
	a.stack[1].inputs["compose"], a.stack[1].focus = "see you tomorrow", "compose"
	a.saved = json.RawMessage(`{"open":"zs"}`)

	c.bury(a)
	if a.tomb != nil || a.saved != nil {
		t.Fatal("a crash or a kill left a tombstone")
	}

	a.saved, a.ending = json.RawMessage(`{"open":"zs"}`), true
	c.bury(a)
	if a.tomb == nil || string(a.tomb.state) != `{"open":"zs"}` {
		t.Fatalf("tombstone %+v", a.tomb)
	}
	a.stack, a.ending = nil, false

	if got := string(c.exhume(a)); got != `{"open":"zs"}` || !a.stale || len(a.stack) != 2 {
		t.Fatalf("exhumed %q, stale %v, %d pages", got, a.stale, len(a.stack))
	}
	// The stress and soak runs count these lines (apps not kept warm).
	if n := strings.Count(logged.String(), "com.example.chat: started again from its tombstone"); n != 1 {
		t.Fatalf("%d revivals logged, want 1; log:\n%s", n, logged)
	}
	a.stack = []*View{a.page(ui.Screen{ID: "list"})}
	if a.stale {
		t.Fatal("the old pages still show after the first new one")
	}
	v := a.page(page)
	if v.inputs["compose"] != "see you tomorrow" || v.focus != "compose" {
		t.Fatalf("rebuilt page: input %q, focus %q", v.inputs["compose"], v.focus)
	}

	a.tomb = &tombstone{state: json.RawMessage(`{}`), views: []*View{newView(page)}, at: c.now().Add(-tombKeep - time.Minute)}
	if c.exhume(a) != nil || a.tomb != nil {
		t.Fatal("a day-old tombstone came back")
	}
	if n := strings.Count(logged.String(), "started again from its tombstone"); n != 1 {
		t.Fatalf("a day-old tombstone logged as a revival; log:\n%s", logged)
	}
}

// A start with a deep link goes where the link points: the green key on the
// idle screen opens a dialer the low-memory killer ended at its latest call,
// which a second press calls back. The old page's focus on the number field
// took that press, which only showed the recent calls again (the
// 2026-12-12 race run's call key case). The typing still comes back, and a
// start without a link (Switch apps) still gets the old focus.
func TestTombstoneDeepLinkKeepsItsFocus(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0)}
	page := func(focus string) ui.Screen {
		return ui.Screen{ID: "main", Focus: focus, Body: []ui.Node{
			{Kind: ui.KindInput, ID: "number"},
			{Kind: ui.KindItem, ID: "log:0", Actions: []ui.Action{{ID: "call", Primary: true}}},
		}}
	}
	for _, tc := range []struct{ arg, want string }{{"log", "log:0"}, {"", "number"}} {
		a := &App{M: &Manifest{ID: "com.phone.dialer"}}
		a.stack = []*View{newView(page(""))}
		a.stack[0].inputs["number"] = "138"
		a.ending = true
		c.bury(a)
		a.stack, a.ending, a.arg = nil, false, tc.arg
		c.exhume(a)
		v := a.page(page("log:0"))
		if v.focus != tc.want || v.inputs["number"] != "138" {
			t.Errorf("started with %q: focus %q, typed %q; want focus %q, typed 138", tc.arg, v.focus, v.inputs["number"], tc.want)
		}
	}
}
