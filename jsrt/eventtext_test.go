package jsrt

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/ui"
)

// eventTextApp shows what its event handler was handed: the name, the
// value, and the text with its type.
const eventTextApp = `import * as kario from "kario";

const show = (text) => kario.reset({ id: "main", title: "Events", body: [{ kind: "text", text }] });
kario.on("start", () => show("heard nothing"));
kario.on("event", (name, value, text) => show("heard " + name + " " + value + " [" + typeof text + " " + text + "]"));
`

// karioUIEventTextApp is the same in KarioUI, through AppConfig.onEvent.
const karioUIEventTextApp = `import { Text, app, page, state } from "@kario/ui";

const heard = state("nothing");

app({
  root: page("main", () => ({ title: "Events", body: [Text("heard " + heard.value)] })),
  onEvent: (name, value, text) => heard.set(name + " " + value + " [" + typeof text + " " + text + "]"),
});
`

func TestEventText(t *testing.T)     { testEventText(t, jsrtEngine(t)) }
func TestNodeEventText(t *testing.T) { testEventText(t, nodeEngine(t)) }

// An event's text (why the system ended a call, 22-developer-api.md §5)
// is the event handler's third argument on both engines alike, and
// KarioUI's onEvent's; an event without one gives an empty string.
func testEventText(t *testing.T, start engine) {
	plain := filepath.Join(t.TempDir(), "main.js")
	if err := os.WriteFile(plain, []byte(eventTextApp), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, main string }{{"plain", plain}, {"karioui", karioUIApp(t, karioUIEventTextApp)}} {
		t.Run(c.name, func(t *testing.T) {
			s := start(t, t.TempDir(), "en", c.main)
			s.hello("", nil)
			s.screenText("heard nothing")
			s.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventCallEnded, Value: "c1", Text: "the media service stopped"})
			s.screenText("heard call.ended c1 [string the media service stopped]")
			s.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventCallEnded, Value: "c2"})
			s.screenText("heard call.ended c2 [string ]")
		})
	}
}
