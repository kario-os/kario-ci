package jsrt

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// resyncApp makes a call before its start and counts the resyncs its
// handler hears.
const resyncApp = `import * as kario from "kario";

let resyncs = 0;
const show = (text) => kario.reset({ id: "main", title: "Resync", body: [{ kind: "text", text }] });
kario.call("clipboard.set", { text: "x" }).catch((e) => show("early call " + e.message));
kario.on("start", () => show("started after " + resyncs + " resyncs"));
kario.on("resync", () => show("resynced " + ++resyncs));
`

// A Shell that took the connection over before the app had its start (the
// one before went after it read hello) has never heard hello: resync gets
// hello again (sdk/c for kario-jsrt), a call made before fails as with any
// resync, and start starts the app; the handler waits for a resync after
// start, which gets no hello. The same on Node.js (sdk/ts/node).
func TestResyncBeforeStart(t *testing.T)     { testResyncBeforeStart(t, jsrtEngine(t)) }
func TestNodeResyncBeforeStart(t *testing.T) { testResyncBeforeStart(t, nodeEngine(t)) }

func testResyncBeforeStart(t *testing.T, start engine) {
	main := filepath.Join(t.TempDir(), "main.js")
	if err := os.WriteFile(main, []byte(resyncApp), 0o644); err != nil {
		t.Fatal(err)
	}
	s := start(t, t.TempDir(), "en", main)
	first := s.expect(ui.MsgHello)
	s.expect(ui.MsgReq)
	s.send(ui.Msg{T: ui.MsgResync})
	if again := s.expect(ui.MsgHello); again.App != first.App || again.Proto != first.Proto {
		t.Fatalf("hello again %+v, the first %+v", again, first)
	}
	s.screenText("early call the shell restarted")
	s.send(ui.Msg{T: ui.MsgStart})
	s.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground})
	s.screenText("started after 0 resyncs")
	s.send(ui.Msg{T: ui.MsgResync})
	s.screenText("resynced 1")
	s.send(ui.Msg{T: ui.MsgPing, Value: "after"})
	for timeout := time.After(5 * time.Second); ; {
		select {
		case m, ok := <-s.msgs:
			switch {
			case !ok:
				t.Fatalf("app exited waiting for pong; log:\n%s", s.log())
			case m.T == ui.MsgHello:
				t.Fatalf("hello again after start")
			case m.T == ui.MsgPong:
				return
			}
		case <-timeout:
			t.Fatalf("no pong; log:\n%s", s.log())
		}
	}
}
