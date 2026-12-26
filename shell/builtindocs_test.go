package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/kario-os/kario/apps/settings/guide"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/i18n/i18ntest"
)

var mermaidFence = regexp.MustCompile("(?s)```mermaid\n(.*?)\n```")

// builtinLangs are the languages the system ships.
var builtinLangs = []string{"en", "zh-Hans", "zh-Hant", "es"}

// settingsDiagrams are Settings' diagrams in the language set: Help's
// topics on a phone with an A/B pair (the slot running known or not;
// without one the update's topic draws nothing) and the pages that draw
// live data, with data as wide as a phone gives.
func settingsDiagrams() map[string]string {
	out := map[string]string{}
	for _, slot := range []string{"a", "b", ""} {
		for _, t := range guide.Topics(slot, true) {
			out["help "+t.ID+" "+slot] = t.Doc
		}
	}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 14, h, m, 0, 0, time.UTC) }
	out["battery today"] = guide.BatteryPie(map[string]int{guide.ScreenOn: 95, guide.Awake: 47, guide.Asleep: 412, guide.Charging: 128})
	out["battery charger"] = guide.ChargerTimeline([]guide.Plug{{At: at(7, 5), In: false, Pct: 100}, {At: at(12, 30), In: true, Pct: 35}, {At: at(23, 59), In: false, Pct: 100}})
	out["storage use"] = guide.StoragePie(map[string]uint64{"apps": 3 << 30, "media": 9 << 30, "files": 1 << 30, "messages": 200 << 20, "system": 2 << 30})
	out["rollout held"] = guide.RolloutTimeline("0.10.12-rc.1", 12.5, 38)
	out["rollout offered"] = guide.RolloutTimeline("0.10.12-rc.1", 50, 12)
	return out
}

// noticePages runs the notice board mini-program's pages in lang as the
// runtime would (prelude.js, phone.t over its catalogs, each page's
// onLoad and render): the documents of the gallery's pages by kind, and
// the notice itself as "index".
func noticePages(t *testing.T, lang string) map[string]string {
	t.Helper()
	msgs := map[string]string{}
	chain := i18n.Chain(lang)
	for i := len(chain) - 1; i >= 0; i-- {
		raw, err := os.ReadFile("../apps/miniapp/programs/notice/locale/" + chain[i] + ".json")
		if err != nil {
			continue
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for k, v := range m {
			msgs[k] = v
		}
	}
	prelude, err := os.ReadFile("../apps/miniapp/prelude.js")
	if err != nil {
		t.Fatal(err)
	}
	app, err := os.ReadFile("../apps/miniapp/programs/notice/app.js")
	if err != nil {
		t.Fatal(err)
	}
	vm := goja.New()
	cat, _ := json.Marshal(msgs)
	harness := "var MSGS = " + string(cat) + `;
var PAGES = {};
function Page(name, def) { PAGES[name] = def; }
var phone = {
  t: function (m) {
    var a = Array.prototype.slice.call(arguments, 1), i = 0;
    m = Object.prototype.hasOwnProperty.call(MSGS, m) ? MSGS[m] : m;
    return a.length === 0 ? m : m.replace(/%[sd%]/g, function (v) { return v === "%%" ? "%" : String(a[i++]); });
  },
  navigateTo: function () {},
  toast: function () {},
};
function renderPage(name, query) {
  var def = PAGES[name], obj = {};
  for (var k in def) obj[k] = def[k];
  obj.data = {};
  obj.setData = function (p) { for (var k in p) obj.data[k] = p[k]; };
  if (obj.onLoad) obj.onLoad(query || {});
  return JSON.stringify({ title: obj.title, body: obj.render() });
}
`
	for _, src := range []string{harness, string(prelude), string(app)} {
		if _, err := vm.RunString(src); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
	}
	type page struct {
		Title string
		Body  []struct {
			Kind, ID, Title, Text string
		}
	}
	render := func(name, kind string) page {
		v, err := vm.RunString(fmt.Sprintf("renderPage(%q, {kind: %q})", name, kind))
		if err != nil {
			t.Fatalf("%s: page %s %s: %v", lang, name, kind, err)
		}
		var p page
		if err := json.Unmarshal([]byte(v.String()), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	out := map[string]string{"index": render("index", "").Body[0].Text}
	for _, it := range render("kinds", "").Body {
		p := render("kind", it.ID)
		if p.Title != it.ID || len(p.Body) != 1 || p.Body[0].Kind != "doc" {
			t.Fatalf("%s: the page of %s: %+v", lang, it.ID, p)
		}
		out[it.ID] = p.Body[0].Text
	}
	return out
}

// Every diagram the system shows of its own fits the bar phones'
// documents (32 columns on bar-t9) as written, in every language: Help,
// Battery › Today, Storage › What takes the space, the staged rollout,
// the notice board's gallery and docs/34's examples of every kind. One
// that does not is simplified, never the renderer changed.
func TestBuiltinDiagramsFit(t *testing.T) {
	const bar = 32
	check := func(where, md string, kinds map[string]bool) {
		t.Helper()
		fences := mermaidFence.FindAllStringSubmatch(md, -1)
		if len(fences) == 0 {
			t.Errorf("%s: no diagram", where)
		}
		for _, f := range fences {
			art, kind, err := renderMermaidOnce(f[1])
			head, _, _ := strings.Cut(f[1], "\n")
			switch {
			case err != nil || art == nil:
				t.Errorf("%s: %q not drawn (%q): %v", where, head, kind, err)
			case art.width > bar:
				t.Errorf("%s: %q is %d columns wide:\n%s", where, head, art.width, artText(art))
			}
			if kinds != nil {
				k, _, _ := strings.Cut(head, " ")
				kinds[k] = true
			}
		}
	}
	all := []string{"flowchart", "sequenceDiagram", "stateDiagram-v2", "classDiagram", "erDiagram", "gitGraph", "pie", "mindmap", "timeline"}
	for _, lang := range builtinLangs {
		i18ntest.SetLang(t, lang)
		for where, md := range settingsDiagrams() {
			check(lang+": "+where, md, nil)
		}
		pages := noticePages(t, lang)
		check(lang+": notice", pages["index"], nil)
		delete(pages, "index")
		kinds := map[string]bool{}
		for kind, md := range pages {
			check(lang+": notice "+kind, md, kinds)
		}
		if len(pages) != len(all) || len(kinds) != len(all) || slices.ContainsFunc(all, func(k string) bool { return !kinds[k] }) {
			t.Errorf("%s: the gallery has %d pages of kinds %v, want %v", lang, len(pages), kinds, all)
		}
	}
	for _, doc := range []string{"../docs/34-app-tutorial.md", "../docs/en/34-app-tutorial.md"} {
		raw, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		kinds := map[string]bool{}
		check(doc, string(raw), kinds)
		if len(kinds) != len(all) || slices.ContainsFunc(all, func(k string) bool { return !kinds[k] }) {
			t.Errorf("%s: examples of %v, want one of each of %v", doc, kinds, all)
		}
	}
}
