package jsrt

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/ui"
)

// withdrawApp withdraws the incoming call an action names, or calls
// withdrawCall with a number or nothing, and says on its page what came
// of it.
const withdrawApp = `import * as kario from "kario";

const report = (text) => kario.update({ id: "main", title: "Calls", body: [{ kind: "text", text }] });
kario.on("start", () => kario.reset({ id: "main", title: "Calls", body: [{ kind: "text", text: "ready" }] }));
kario.on("action", (e) => {
  try {
    if (e.value === "none") kario.withdrawCall();
    else if (e.value === "number") kario.withdrawCall(7);
    else kario.withdrawCall(e.value);
    report("sent " + e.value);
  } catch (err) {
    report(e.value + " " + err.name + ": " + err.message);
  }
});
`

func TestWithdrawCall(t *testing.T)     { testWithdrawCall(t, jsrtEngine(t)) }
func TestNodeWithdrawCall(t *testing.T) { testWithdrawCall(t, nodeEngine(t)) }

// kario.withdrawCall(id) sends withdraw_call naming the call notification
// (22-developer-api.md §3) on both engines alike; an id that is no string
// throws a TypeError and sends nothing, so the first withdraw_call is the
// good one's.
func testWithdrawCall(t *testing.T, start engine) {
	main := filepath.Join(t.TempDir(), "main.js")
	if err := os.WriteFile(main, []byte(withdrawApp), 0o644); err != nil {
		t.Fatal(err)
	}
	s := start(t, t.TempDir(), "en", main)
	s.hello("", nil)
	s.screenText("ready")
	act := func(value string) {
		t.Helper()
		s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "withdraw", Value: value})
	}
	for _, bad := range []string{"none", "number"} {
		act(bad)
		s.screenText(bad + " TypeError: withdrawCall: the argument is the call notification's id")
	}
	act("ring:1")
	if m := s.expect(ui.MsgWithdrawCall); m.Value != "ring:1" || m.Notif != nil || m.Action != "" {
		t.Fatalf("withdraw_call %+v, want value ring:1 alone", m)
	}
	s.screenText("sent ring:1")
}
