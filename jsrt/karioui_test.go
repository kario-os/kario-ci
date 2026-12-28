package jsrt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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

// karioUIPlatformApp shows the platform level KarioUI passes on.
const karioUIPlatformApp = `import { Text, app, page, platform } from "@kario/ui";

app(page("main", () => ({ title: "Level", body: [Text("level " + platform + " " + typeof platform)] })));
`

// KarioUI passes the platform level on as platform: the level a runtime
// with kario.platform reads, and 1 on one without it (a kario-jsrt older
// than it, played by the same bundle reading an export no runtime has),
// where the app still starts: KarioUI reads it through its module object.
func TestKarioUIPlatform(t *testing.T)     { testKarioUIPlatform(t, []string{binary(t)}) }
func TestNodeKarioUIPlatform(t *testing.T) { testKarioUIPlatform(t, nodeArgv(t)) }

func testKarioUIPlatform(t *testing.T, argv []string) {
	main := karioUIApp(t, karioUIPlatformApp)
	code, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	reads := regexp.MustCompile(`([\w$]+)\.platform\b`)
	if n := len(reads.FindAll(code, -1)); n != 1 || regexp.MustCompile(`import\s*\{[^}]*\bplatform\b[^}]*\}\s*from\s*"kario"`).Match(code) {
		t.Fatalf("the bundle reads .platform %d times, want KarioUI's one through the module object:\n%s", n, code)
	}
	older := filepath.Join(t.TempDir(), DefaultMain)
	if err := os.WriteFile(older, reads.ReplaceAll(code, []byte("${1}.platformOfNoRuntime")), 0o644); err != nil {
		t.Fatal(err)
	}
	this := strconv.Itoa(ui.PlatformLevel)
	for _, c := range []struct{ main, env, want string }{
		{main, this, this}, {main, "17", "17"}, {main, "", "1"}, {older, this, "1"},
	} {
		s := launchWith(t, t.TempDir(), "en", nil, []string{ui.EnvPlatform + "=" + c.env}, argv[0], append(argv[1:], c.main)...)
		s.hello("", nil)
		s.screenText("level " + c.want + " number")
	}
}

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

// onFocusApp's first page has onFocus alone and previews the row the focus
// is on; the page it opens has onView and onFocus, the one after that
// neither. What they were told is in plain variables: only the pages being
// drawn again after a handler shows it.
const onFocusApp = `import { Item, Text, act, app, nav, page } from "@kario/ui";

let preview = "none";
let seen = "nothing";
let at = "nowhere";
const heard: string[] = [];

const Plain = page("plain", () => ({
  title: "Plain",
  body: [Item("A", { id: "a" }), Text("heard " + heard.join(" ") + "; preview " + preview)],
}));

const Both = page("both", () => ({
  title: "Both",
  body: [Text("seen " + seen + " at " + at), ...Array.from({ length: 40 }, (_, i) => Item("Row " + i, { id: "r" + i }))],
  actions: [act("plain", "Plain", () => nav.push(Plain, undefined))],
  onView: (first, last) => {
    seen = first + "-" + last;
  },
  onFocus: async (id) => {
    await Promise.resolve();
    at = id;
  },
}));

const Themes = page("themes", () => ({
  title: "Themes",
  body: [Text("preview " + preview), ...["light", "dark", "paper"].map((t) => Item(t, { id: t }))],
  actions: [act("both", "Both", () => nav.push(Both, undefined))],
  onFocus: (id) => {
    preview = id || "none";
  },
}));

app({ root: Themes, onEvent: (name) => void heard.push(name) });
`

func focusEvent(screen, first, last, focus string) ui.Msg {
	v, _ := json.Marshal(ui.ViewState{Screen: screen, First: first, Last: last, Focus: focus})
	return ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(v)}
}

// A KarioUI page with onFocus asks where the focus is (Screen.ViewFocus)
// and gets the view event's focus ("" none), the pages drawn again after
// it and after its promise; one with onView too asks for both and hands
// each event to both; one with neither asks for nothing, and a view event
// naming it reaches no other page's onFocus nor the app's onEvent.
func TestKarioUIOnFocus(t *testing.T)     { testKarioUIOnFocus(t, jsrtEngine(t)) }
func TestNodeKarioUIOnFocus(t *testing.T) { testKarioUIOnFocus(t, nodeEngine(t)) }

func testKarioUIOnFocus(t *testing.T, start engine) {
	s := start(t, t.TempDir(), "en", karioUIApp(t, onFocusApp))
	s.hello("", nil)
	if m := s.expect(ui.MsgReset); m.Screen.ID != "themes" || !m.Screen.ViewFocus || m.Screen.View {
		t.Fatalf("the page with onFocus: %s, view %v, view focus %v", screenString(m.Screen), m.Screen.View, m.Screen.ViewFocus)
	}
	s.send(focusEvent("themes", "", "", "dark"))
	s.screenText("preview dark")
	s.send(focusEvent("themes", "", "", ""))
	s.screenText("preview none")

	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "themes", Action: "both", Fields: map[string]string{}})
	if m := s.expect(ui.MsgPush); m.Screen.ID != "both" || !m.Screen.View || !m.Screen.ViewFocus {
		t.Fatalf("the page with onView and onFocus: %s, view %v, view focus %v", screenString(m.Screen), m.Screen.View, m.Screen.ViewFocus)
	}
	s.send(focusEvent("both", "r0", "r9", "r3"))
	s.screenText("seen r0-r9 at r3")
	s.send(focusEvent("both", "r1", "r10", "r4"))
	s.screenText("seen r1-r10 at r4")

	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "both", Action: "plain", Fields: map[string]string{}})
	if m := s.expect(ui.MsgPush); m.Screen.ID != "plain" || m.Screen.View || m.Screen.ViewFocus {
		t.Fatalf("the page with neither: %s, view %v, view focus %v", screenString(m.Screen), m.Screen.View, m.Screen.ViewFocus)
	}
	s.send(focusEvent("plain", "", "", "a"))
	s.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventContacts})
	for {
		text := screenString(s.expect(ui.MsgUpdate).Screen)
		if strings.Contains(text, "preview a") || strings.Contains(text, "at a") || strings.Contains(text, "heard view") {
			t.Fatalf("the focus on a page without onFocus was handed on: %q", text)
		}
		if strings.Contains(text, "heard contacts") {
			break
		}
	}
}
