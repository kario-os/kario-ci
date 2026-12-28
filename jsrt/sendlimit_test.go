package jsrt

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// sendLimitApp sends what an action asks for: n times c, as a page (titled
// title), a toast, a notification or a call's argument, and says on its
// page what came of it.
const sendLimitApp = `import * as kario from "kario";

const report = (text) => kario.update({ id: "main", title: "Limit", body: [{ kind: "text", text }] });
const tried = (what, f) => {
  try {
    f();
    report(what + " sent");
  } catch (e) {
    report(what + " " + e.name + ": " + e.message);
  }
};
kario.on("start", () => kario.reset({ id: "main", title: "Limit", body: [{ kind: "text", text: "ready" }] }));
kario.on("resync", () => report("resynced"));
kario.on("action", (e) => {
  const [n, c, title] = e.value.split(" ");
  const text = c.repeat(Number(n));
  if (e.action === "push") tried("push " + title, () => kario.push({ id: "big", title, body: [{ kind: "text", text }] }));
  else if (e.action === "toast") tried("toast", () => kario.toast(text));
  else if (e.action === "notify") tried("notify", () => kario.notify({ id: "n", title: text }));
  else if (e.action === "call")
    kario.call("clipboard.set", { text }).then(
      () => report("call ok " + n),
      (err) => report("call " + err.name + ": " + err.message + " " + err.cap),
    );
});
`

func TestSendLimit(t *testing.T)     { testSendLimit(t, jsrtEngine(t)) }
func TestNodeSendLimit(t *testing.T) { testSendLimit(t, nodeEngine(t)) }

// A message whose line, its newline included, would be longer than the
// Shell reads (wire.MaxLine) is not sent, on both engines alike: the
// Shell's read would fail and the app be ended (docs/22 §8.1). A page,
// toast or notification throws a RangeError, a call rejects with "the
// message is over 4 MB", and the connection goes on; a page refused is not
// sent again after a resync. A page of wire.MaxLine bytes still goes, and
// UTF-8 bytes count, not characters.
func testSendLimit(t *testing.T, start engine) {
	main := filepath.Join(t.TempDir(), "main.js")
	if err := os.WriteFile(main, []byte(sendLimitApp), 0o644); err != nil {
		t.Fatal(err)
	}
	s := start(t, t.TempDir(), "en", main)
	s.hello("", nil)
	s.screenText("ready")
	act := func(action string, n int, c, title string) {
		t.Helper()
		s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: action, Value: fmt.Sprintf("%d %s %s", n, c, title)})
	}
	// fill is how many c make the push of a page titled title, newline
	// included, wire.MaxLine bytes, or one less for a c of 2 bytes.
	fill := func(c, title string) int {
		empty := `{"t":"push","screen":{"id":"big","title":"` + title + `","body":[{"kind":"text","text":""}]}}`
		return (wire.MaxLine - 1 - len(empty)) / len(c)
	}
	const refused = "RangeError: push: the message is over 4 MB"
	for _, c := range []struct{ c, fits, over string }{{"x", "fits", "over"}, {"\u00e9", "wide-fits", "wide-over"}} {
		n := fill(c.c, c.fits)
		act("push", n, c.c, c.fits)
		p, text := s.expect(ui.MsgPush), ""
		if len(p.Screen.Body) == 1 {
			text = p.Screen.Body[0].Text
		}
		if p.Screen.Title != c.fits || len(text) != n*len(c.c) {
			t.Fatalf("push %q with %d bytes of text, want %q with %d", p.Screen.Title, len(text), c.fits, n*len(c.c))
		}
		s.screenText("push " + c.fits + " sent")
		act("push", fill(c.c, c.over)+1, c.c, c.over)
		s.screenText("push " + c.over + " " + refused)
	}
	act("toast", wire.MaxLine, "x", "-")
	s.screenText("toast RangeError: toast: the message is over 4 MB")
	act("notify", wire.MaxLine, "x", "-")
	s.screenText("notify RangeError: notify: the message is over 4 MB")
	act("call", wire.MaxLine, "x", "-")
	s.screenText("call Error: the message is over 4 MB " + ui.CapClipboardSet)

	act("call", 3, "x", "-")
	req := s.expect(ui.MsgReq)
	if req.Cap != ui.CapClipboardSet || string(req.Args) != `{"text":"xxx"}` {
		t.Fatalf("request %+v", req)
	}
	s.send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true})
	s.screenText("call ok 3")

	s.send(ui.Msg{T: ui.MsgResync})
	var pages []string
	for timeout := time.After(10 * time.Second); ; {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				t.Fatalf("app exited during the resync; log:\n%s", s.log())
			}
			if m.Screen == nil {
				continue
			}
			if m.T == ui.MsgUpdate && strings.Contains(screenString(m.Screen), "resynced") {
				if want := []string{"reset Limit", "push fits", "push wide-fits"}; !slices.Equal(pages, want) {
					t.Fatalf("pages sent again %q, want %q", pages, want)
				}
				return
			}
			pages = append(pages, m.T+" "+m.Screen.Title)
		case <-timeout:
			t.Fatalf("no resync (pages so far %q); log:\n%s", pages, s.log())
		}
	}
}
