package shell

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	cv "github.com/kario-os/kario/canvas"
)

func artText(a *mermaidArt) string {
	var b strings.Builder
	for _, l := range a.lines {
		b.WriteString(string(plain(l)) + "\n")
	}
	return b.String()
}

// The labels are Chinese, two columns a character: "user scans", "merchant
// trusted?", "confirm payment", "warn of the risk".
func TestMermaidFlowchartCJK(t *testing.T) {
	art, note := renderMermaid("flowchart TD\n  A[\u7528\u6237\u626b\u7801] --> B{\u5546\u6237\u53ef\u4fe1?}\n  B -->|\u662f| C[\u786e\u8ba4\u4ed8\u6b3e]\n  B -->|\u5426| D[\u63d0\u793a\u98ce\u9669]", 37, false)
	if art == nil {
		t.Fatalf("not rendered: %s", note)
	}
	text := artText(art)
	for _, want := range []string{"\u7528\u6237\u626b\u7801", "\u786e\u8ba4\u4ed8\u6b3e", "\u63d0\u793a\u98ce\u9669", "▼"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	for _, l := range art.lines {
		if w := cv.StringWidth(string(plain(l))); w > 37 {
			t.Fatalf("line wider than screen (%d): %q", w, string(plain(l)))
		}
	}
}

// Six two-character Chinese steps in a row are too wide for 37 columns.
func TestMermaidWideFallsBackToVertical(t *testing.T) {
	art, note := renderMermaid("flowchart LR\n A[\u5f00\u59cb] --> B[\u626b\u7801] --> C[\u786e\u8ba4] --> D[\u652f\u4ed8] --> E[\u5b8c\u6210] --> F[\u8bc4\u4ef7]", 37, false)
	if art == nil || note != tr.T("(The screen is narrow; laid out top to bottom)") {
		t.Fatalf("expected vertical fallback, got note %q", note)
	}
}

// A state diagram may ask to go left to right (direction LR): four states
// in a row are 79 columns, top to bottom 10; a class diagram goes top to
// bottom unless asked, and these three classes fit 32 columns only left
// to right. Each kind's own statement is rewritten, its art the library's.
func TestMermaidDirectionTurned(t *testing.T) {
	state := "stateDiagram-v2\n  direction LR\n  [*] --> Unpaid\n  Unpaid --> Paid: pay\n  Paid --> Shipped: ship\n  Shipped --> Done: receive\n  Done --> [*]"
	if art, note := renderMermaid(state, 32, false); art == nil || art.width > 32 || note != tr.T("(The screen is narrow; laid out top to bottom)") {
		t.Errorf("state diagram: %v, note %q", art != nil, note)
	}
	class := mermaidTypical[4].en
	if wide, _, _ := renderMermaidOnce(class); wide == nil || wide.width <= 32 {
		t.Fatalf("the classes fit 32 columns as written: %v", wide != nil)
	}
	art, note := renderMermaid(class, 32, false)
	if art == nil || art.width > 32 || note != tr.T("(The screen is narrow; laid out left to right)") {
		t.Errorf("class diagram: %v, note %q", art != nil, note)
	}
	for src, want := range map[string]string{
		"flowchart LR\n A --> B":           "flowchart TB\n A --> B",
		"graph\n A --> B":                  "graph LR\n A --> B",
		"graph TD;A-->B":                   "graph LR;A-->B",
		"classDiagram\n A <|-- B":          "classDiagram\ndirection LR\n A <|-- B",
		"stateDiagram-v2\n direction RL\n": "stateDiagram-v2\n direction TB\n",
	} {
		kind := map[byte]string{'f': "flowchart", 'g': "flowchart", 'c': "class", 's': "state"}[src[0]]
		if got, _ := turned(src, kind); got != want {
			t.Errorf("turned(%q) = %q, want %q", src, got, want)
		}
	}
	if got, _ := turned("sequenceDiagram\n A->>B: x", "sequence"); got != "" {
		t.Errorf("a sequence diagram turned: %q", got)
	}
}

// A kind lovely-mermaid does not draw (gantt) shows its source, under a
// note in the reader's language; so does a drawable kind of which nothing
// could be read.
func TestMermaidUnsupportedShowsSource(t *testing.T) {
	for src, note := range map[string]string{
		"gantt\n  title Release\n  section Build\n  Image :a1, 2026-12-01, 3d": tr.T("(Diagrams of this kind are not drawn; showing the source)"),
		"sequenceDiagram\n  %% nothing yet":                                    tr.T("(Nothing in the diagram could be read; showing the source)"),
	} {
		var all strings.Builder
		for _, l := range renderDoc("```mermaid\n"+src+"\n```\n", 80).lines {
			all.WriteString(string(plain(l)) + "\n")
		}
		head, _, _ := strings.Cut(src, "\n")
		if !strings.Contains(all.String(), note) || !strings.Contains(all.String(), head) {
			t.Errorf("%s: no %q and source in:\n%s", head, note, all.String())
		}
	}
}

// bundleHeaders: the diagram headers the embedded lovely-mermaid's registry
// names (lower case, as it matches them), each with its kind.
func bundleHeaders(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range regexp.MustCompile(`headers:\[([^\]]*)\]`).FindAllStringSubmatch(mermaidJS, -1) {
		for _, h := range strings.Split(m[1], ",") {
			h = strings.TrimSuffix(strings.Trim(strings.TrimSpace(h), `"`), ":")
			_, kind, err := renderMermaidOnce(h)
			if err != nil || kind == "" {
				t.Fatalf("header %q of the bundle: kind %q, %v", h, kind, err)
			}
			out[h] = kind
		}
	}
	if len(out) == 0 {
		t.Fatal("no diagram registry (headers:[...]) in the bundle: read the new release's and change bundleHeaders")
	}
	return out
}

func mermaidVersion(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`^// lovely-mermaid (\S+) `).FindStringSubmatch(mermaidJS)
	if m == nil {
		t.Fatal("the bundle's first line names no version: make mermaid-bundle writes it")
	}
	return m[1]
}

// Every kind the bundle registers is drawn here, a sample each (a release
// that adds a kind fails this until it has one).
func TestMermaidDiagramKinds(t *testing.T) {
	samples := map[string]string{
		"flowchart": "flowchart TD\n A[Start] --> B{Ok?}\n B -->|yes| C[Done]",
		"sequence":  "sequenceDiagram\n User->>Wallet: scan\n Wallet-->>User: result",
		"state":     "stateDiagram-v2\n [*] --> Unpaid\n Unpaid --> Done: pay\n Done --> [*]",
		"class":     "classDiagram\n class Order {\n  +amount\n  +pay()\n }\n Order <|-- DeliveryOrder",
		"er":        "erDiagram\n User ||--o{ Order : places",
		"pie":       "pie title Spending\n \"Food\" : 40\n \"Transport\" : 20",
		"mindmap":   "mindmap\n  root((Phone))\n    Calls\n    Payments",
		"timeline":  "timeline\n 2026 : Prototype\n 2027 : Production",
		"gitgraph":  "gitGraph\n commit\n branch dev\n commit\n checkout main\n merge dev",
	}
	kinds := map[string]bool{}
	for _, kind := range bundleHeaders(t) {
		kinds[kind] = true
	}
	for kind := range kinds {
		src, ok := samples[kind]
		if !ok {
			t.Errorf("the bundle draws %s diagrams: add a sample here, and the kind to docs/14 §8.1 and docs/22 §3.2", kind)
			continue
		}
		if _, got, _ := renderMermaidOnce(src); got != kind {
			t.Errorf("%s sample is a %q diagram", kind, got)
		}
		if art, note := renderMermaid(src, 60, false); art == nil {
			t.Errorf("%s not rendered: %s", kind, note)
		}
	}
	if len(kinds) != len(samples) {
		t.Errorf("the bundle draws %d kinds, %d samples", len(kinds), len(samples))
	}
}

// The documents list the kinds of the bundled release, from its registry:
// docs/14 §8.1 and docs/22 §3.2, Chinese and English, each on its line
// naming the version, which is the Makefile's pin.
func TestMermaidKindsDocumented(t *testing.T) {
	version := mermaidVersion(t)
	mk, err := os.ReadFile("../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	if m := regexp.MustCompile(`(?m)^MERMAID_VERSION := (\S+)$`).FindSubmatch(mk); m == nil || string(m[1]) != version {
		t.Errorf("the Makefile pins lovely-mermaid %q, the bundle is %s: make mermaid-bundle", m, version)
	}
	var want []string
	for h := range bundleHeaders(t) {
		want = append(want, h)
	}
	slices.Sort(want)
	tick := regexp.MustCompile("`([^`]+)`")
	for _, doc := range []string{"../docs/14-tui-route-and-app-framework.md", "../docs/en/14-tui-route-and-app-framework.md",
		"../docs/22-developer-api.md", "../docs/en/22-developer-api.md"} {
		raw, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		line := ""
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.Contains(l, "lovely-mermaid "+version) && strings.Contains(l, "`") {
				line = l
				break
			}
		}
		var got []string
		for _, m := range tick.FindAllStringSubmatch(line, -1) {
			if h := strings.ToLower(m[1]); !slices.Contains(got, h) {
				got = append(got, h)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: the line naming lovely-mermaid %s lists %q; the bundle draws %q", doc, version, got, want)
		}
	}
}

// mermaidTypical: a diagram of each kind at a size a help page or article
// has, Chinese labels and English (docs/22 §3.2's table).
var mermaidTypical = []struct{ key, zh, en string }{
	{"flowchart TD",
		"flowchart TD\n  A[\u626b\u7801] --> B{\u5546\u6237\u53ef\u4fe1?}\n  B -->|\u662f| C[\u7cfb\u7edf\u5b89\u5168\u786e\u8ba4]\n  B -->|\u5426| D[\u63d0\u793a\u98ce\u9669]",
		"flowchart TD\n  A[Scan the code] --> B{Merchant trusted?}\n  B -->|yes| C[Confirm payment]\n  B -->|no| D[Warn of the risk]"},
	{"flowchart LR",
		"flowchart LR\n  A[\u4e0b\u5355] --> B[\u4ed8\u6b3e] --> C[\u53d1\u8d27] --> D[\u6536\u8d27]",
		"flowchart LR\n  A[Order] --> B[Pay] --> C[Ship] --> D[Receive]"},
	{"sequenceDiagram",
		"sequenceDiagram\n  participant U as \u7528\u6237\n  participant A as \u94b1\u5305\n  participant S as \u670d\u52a1\u5668\n  U->>A: \u626b\u7801\n  A->>S: \u4e0b\u5355\n  S-->>A: \u8ba2\u5355\n  A-->>U: \u786e\u8ba4\u4ed8\u6b3e",
		"sequenceDiagram\n  User->>Wallet: scan\n  Wallet->>Server: create order\n  Server-->>Wallet: order\n  Wallet-->>User: confirm"},
	{"stateDiagram-v2",
		"stateDiagram-v2\n  [*] --> \u5f85\u4ed8\u6b3e\n  \u5f85\u4ed8\u6b3e --> \u5df2\u4ed8\u6b3e: \u4ed8\u6b3e\n  \u5df2\u4ed8\u6b3e --> \u5df2\u53d1\u8d27: \u53d1\u8d27\n  \u5df2\u53d1\u8d27 --> \u5df2\u5b8c\u6210: \u6536\u8d27\n  \u5df2\u5b8c\u6210 --> [*]",
		"stateDiagram-v2\n  [*] --> Unpaid\n  Unpaid --> Paid: pay\n  Paid --> Shipped: ship\n  Shipped --> Done: receive\n  Done --> [*]"},
	{"classDiagram",
		"classDiagram\n  class Order[\"\u8ba2\u5355\"] {\n    +\u91d1\u989d\n    +\u4ed8\u6b3e()\n  }\n  class Delivery[\"\u5916\u5356\u8ba2\u5355\"] {\n    +\u5730\u5740\n  }\n  class Pickup[\"\u81ea\u53d6\u8ba2\u5355\"] {\n    +\u95e8\u5e97\n  }\n  Order <|-- Delivery\n  Order <|-- Pickup",
		"classDiagram\n  class Order {\n    +amount\n    +pay()\n  }\n  class DeliveryOrder {\n    +address\n  }\n  class PickupOrder {\n    +shop\n  }\n  Order <|-- DeliveryOrder\n  Order <|-- PickupOrder"},
	{"erDiagram",
		"erDiagram\n  \u7528\u6237 ||--o{ \u8ba2\u5355 : \u4e0b\u5355\n  \u8ba2\u5355 ||--|{ \u5546\u54c1 : \u5305\u542b",
		"erDiagram\n  USER ||--o{ ORDER : places\n  ORDER ||--|{ LINE : contains"},
	{"pie",
		"pie title \u672c\u6708\u652f\u51fa\n  \"\u9910\u996e\" : 40\n  \"\u4ea4\u901a\" : 20\n  \"\u8d2d\u7269\" : 25\n  \"\u5176\u4ed6\" : 15",
		"pie title Spending\n  \"Food\" : 40\n  \"Transport\" : 20\n  \"Shopping\" : 25\n  \"Other\" : 15"},
	{"mindmap",
		"mindmap\n  root((\u624b\u673a))\n    \u901a\u8bdd\n      \u62e8\u53f7\n      \u901a\u8baf\u5f55\n    \u652f\u4ed8\n      \u626b\u7801\n      \u4ed8\u6b3e\u7801\n    \u8bbe\u7f6e",
		"mindmap\n  root((Phone))\n    Calls\n      Dialer\n      Contacts\n    Payments\n      Scan\n      Pay code\n    Settings"},
	{"timeline",
		"timeline\n  title \u8def\u7ebf\u56fe\n  2026 : \u539f\u578b\n  2027 : \u91cf\u4ea7 : \u4e0a\u5e02\n  2028 : \u6d77\u5916",
		"timeline\n  title Roadmap\n  2026 : Prototype\n  2027 : Production : Launch\n  2028 : Overseas"},
	{"gitGraph",
		"gitGraph\n  commit id: \"\u521d\u59cb\"\n  branch develop\n  commit id: \"\u767b\u5f55\"\n  commit id: \"\u652f\u4ed8\"\n  checkout main\n  merge develop tag: \"v1.0\"",
		"gitGraph\n  commit id: \"init\"\n  branch develop\n  commit id: \"feat-login\"\n  commit id: \"feat-pay\"\n  checkout main\n  merge develop tag: \"v1.0\""},
}

// fitAt is how a diagram shows in w columns: ✓ as written, ↻ the other
// way round, ←→ wider still (← → move it), src its source.
func fitAt(src string, w int) string {
	art, note := renderMermaid(src, w, true)
	switch {
	case art == nil:
		return "src"
	case art.width > w:
		return "←→"
	case note != "":
		return "↻"
	}
	return "✓"
}

// docs/22 §3.2's table of what fits the bar phones' documents (32 columns
// on bar-t9, 43 on bar-qwerty) is this release's drawing of mermaidTypical,
// in both languages' documents.
func TestMermaidSmallScreens(t *testing.T) {
	version := mermaidVersion(t)
	want := map[string][3]string{}
	for _, c := range mermaidTypical {
		zh, _, err := renderMermaidOnce(c.zh)
		en, _, err2 := renderMermaidOnce(c.en)
		if zh == nil || en == nil || err != nil || err2 != nil {
			t.Fatalf("%s not drawn: %v %v", c.key, err, err2)
		}
		want[c.key] = [3]string{fmt.Sprintf("%d / %d", zh.width, en.width),
			fitAt(c.zh, 32) + " / " + fitAt(c.en, 32), fitAt(c.zh, 43) + " / " + fitAt(c.en, 43)}
		t.Logf("| `%s` | | %s | %s | %s |", c.key, want[c.key][0], want[c.key][1], want[c.key][2])
	}
	tick := regexp.MustCompile("`([^`]+)`")
	for _, doc := range []string{"../docs/22-developer-api.md", "../docs/en/22-developer-api.md"} {
		raw, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		seen, in := map[string]bool{}, false
		for _, l := range strings.Split(string(raw), "\n") {
			switch {
			case strings.Contains(l, "lovely-mermaid "+version):
				in = true
			case in && strings.HasPrefix(l, "#"):
				in = false
			case in && strings.HasPrefix(l, "|"):
				cells := strings.Split(l, "|")
				m := tick.FindStringSubmatch(cells[1])
				if m == nil || len(cells) < 7 {
					continue
				}
				w, ok := want[m[1]]
				if !ok {
					continue
				}
				seen[m[1]] = true
				if got := [3]string{strings.TrimSpace(cells[3]), strings.TrimSpace(cells[4]), strings.TrimSpace(cells[5])}; got != w {
					t.Errorf("%s: `%s` is %q, the bundle draws %q", doc, m[1], got, w)
				}
			}
		}
		for _, c := range mermaidTypical {
			if !seen[c.key] {
				t.Errorf("%s: no row for `%s` in the table after lovely-mermaid %s", doc, c.key, version)
			}
		}
	}
}

func TestMermaidInDoc(t *testing.T) {
	res := renderDoc("# Flow\n\n```mermaid\nsequenceDiagram\n User->>Wallet: scan\n Wallet-->>User: result\n```\n", 37)
	var all strings.Builder
	for _, l := range res.lines {
		all.WriteString(string(plain(l)) + "\n")
	}
	if !strings.Contains(all.String(), "Wallet") || strings.Contains(all.String(), "sequenceDiagram") {
		t.Fatalf("mermaid fence not drawn:\n%s", all.String())
	}
}
