package jsrt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evanw/esbuild/pkg/api"

	sdkts "github.com/kario-os/kario/sdk/ts"
	"github.com/kario-os/kario/ui"
)

// karioUIApp is src, a KarioUI app's main.ts, bundled as kario build does:
// @kario/ui from the SDK, "kario" left to the runtime.
func karioUIApp(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	sdk := api.Plugin{Name: "kario-sdk", Setup: func(b api.PluginBuild) {
		b.OnResolve(api.OnResolveOptions{Filter: `^@kario/ui$`}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
			return api.OnResolveResult{Path: a.Path, Namespace: "kario-sdk"}, nil
		})
		b.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: "kario-sdk"}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
			raw, err := sdkts.Source(a.Path)
			s := string(raw)
			return api.OnLoadResult{Contents: &s, Loader: api.LoaderTS}, err
		})
	}}
	out := filepath.Join(dir, "out", DefaultMain)
	r := api.Build(api.BuildOptions{EntryPoints: []string{filepath.Join(dir, "main.ts")}, Bundle: true, Format: api.FormatESModule, Target: api.ES2023,
		Platform: api.PlatformNeutral, MainFields: []string{"module", "main"}, External: []string{"kario"}, Plugins: []api.Plugin{sdk},
		Outfile: out, AbsWorkingDir: dir, Charset: api.CharsetUTF8, Write: true})
	if len(r.Errors) > 0 {
		t.Fatal(r.Errors)
	}
	return out
}

// onViewApp's first page has onView and shows what it was told; the page
// it opens has none and shows the events the app heard.
const onViewApp = `import { Item, Text, act, app, nav, page, state } from "@kario/ui";

const seen = state("nothing");
const heard = state<string[]>([]);

const Plain = page("plain", () => ({
  title: "Plain",
  body: [Item("A", { id: "a" }), Item("B", { id: "b" }), Text("heard " + heard.value.join(" "))],
}));

const Long = page("long", () => ({
  title: "Long",
  body: [Text("seen " + seen.value), ...Array.from({ length: 40 }, (_, i) => Item("Row " + i, { id: "r" + i }))],
  actions: [act("plain", "Plain", () => nav.push(Plain, undefined))],
  onView: async (first, last) => {
    await Promise.resolve();
    seen.set(first + "-" + last);
  },
}));

app({ root: Long, onEvent: (name) => heard.update((h) => [...h, name]) });
`

func viewEvent(screen, first, last string) ui.Msg {
	v, _ := json.Marshal(ui.ViewState{Screen: screen, First: first, Last: last})
	return ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(v)}
}

// A KarioUI page with onView asks for the view event (Screen.View) and
// gets it with the ids, the pages drawn again after its promise; a page
// without onView asks for nothing, and a view event naming it reaches
// neither another page's onView nor the app's onEvent.
func TestKarioUIOnView(t *testing.T)     { testKarioUIOnView(t, jsrtEngine(t)) }
func TestNodeKarioUIOnView(t *testing.T) { testKarioUIOnView(t, nodeEngine(t)) }

func testKarioUIOnView(t *testing.T, start engine) {
	s := start(t, t.TempDir(), "en", karioUIApp(t, onViewApp))
	s.hello("", nil)
	if m := s.expect(ui.MsgReset); m.Screen.ID != "long" || !m.Screen.View {
		t.Fatalf("the page with onView: %s, view %v", screenString(m.Screen), m.Screen.View)
	}
	s.send(viewEvent("long", "r0", "r9"))
	s.screenText("seen r0-r9")

	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "long", Action: "plain", Fields: map[string]string{}})
	if m := s.expect(ui.MsgPush); m.Screen.ID != "plain" || m.Screen.View {
		t.Fatalf("the page without onView: %s, view %v", screenString(m.Screen), m.Screen.View)
	}
	s.send(viewEvent("plain", "a", "b"))
	s.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventContacts})
	for {
		text := screenString(s.expect(ui.MsgUpdate).Screen)
		if strings.Contains(text, "seen a-b") || strings.Contains(text, "heard view") {
			t.Fatalf("the view of a page without onView was handed on: %q", text)
		}
		if strings.Contains(text, "heard contacts") {
			break
		}
	}
}
