package guide

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n/i18ntest"
)

var fenceRe = regexp.MustCompile("(?s)```mermaid\n(.*?)\n```")

func diagrams(md string) []string {
	var out []string
	for _, m := range fenceRe.FindAllStringSubmatch(md, -1) {
		out = append(out, m[1])
	}
	return out
}

// Each topic explains one diagram of its kind, in every language.
func TestTopics(t *testing.T) {
	want := map[string]string{"keys": "mindmap", "call": "stateDiagram-v2", "pay": "sequenceDiagram", "messages": "sequenceDiagram", "update": "sequenceDiagram"}
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "es"} {
		i18ntest.SetLang(t, lang)
		seen := map[string]bool{}
		for _, tp := range Topics("a", true) {
			if seen[tp.ID] || tp.Title == "" || tp.Summary == "" {
				t.Errorf("%s: topic %+v twice or untitled", lang, tp.ID)
			}
			seen[tp.ID] = true
			ds := diagrams(tp.Doc)
			if len(ds) != 1 || !strings.HasPrefix(ds[0], want[tp.ID]+"\n") {
				t.Errorf("%s: %s has diagrams %q", lang, tp.ID, ds)
			}
			if prose := fenceRe.ReplaceAllString(tp.Doc, ""); len(strings.TrimSpace(prose)) < 100 {
				t.Errorf("%s: %s explains too little: %q", lang, tp.ID, prose)
			}
		}
		if len(seen) != len(want) {
			t.Errorf("%s: topics %v", lang, seen)
		}
	}
}

func updateTopic(t *testing.T, slot string, pair bool) Topic {
	t.Helper()
	for _, tp := range Topics(slot, pair) {
		if tp.ID == "update" {
			return tp
		}
	}
	t.Fatal("no update topic")
	return Topic{}
}

// The update's page names the system running, and its diagram writes the
// update into the other one.
func TestUpdateTopicSlot(t *testing.T) {
	i18ntest.SetLang(t, "en")
	if d := updateTopic(t, "b", true).Doc; !strings.Contains(d, "it is running B now") || !strings.Contains(d, "participant C as B\n  participant O as A") ||
		!strings.Contains(d, "Back to B") {
		t.Fatalf("running B:\n%s", d)
	}
	if d := updateTopic(t, "", true).Doc; !strings.Contains(d, "and runs one of them") || !strings.Contains(d, "participant C as A") {
		t.Fatalf("no slot known:\n%s", d)
	}
}

// A phone with a pair running A reads as it always did.
func TestUpdateTopicSlotA(t *testing.T) {
	i18ntest.SetLang(t, "en")
	want := "The phone has two copies of the system, A and B; it is running A now.\n\n" +
		"```mermaid\nsequenceDiagram\n  participant S as Server\n  participant C as A\n  participant O as B\n" +
		"  S->>C: Update\n  C->>O: Write\n  C->>O: Restart\n  alt Starts\n    Note over O: Kept\n  else Fails\n    O->>C: Back to A\n  end\n```\n\n" +
		"1. The update downloads while you use the phone and is written into the other copy, B. The copy running, A, is not touched.\n" +
		"2. The new system takes over after a restart: the phone starts from B.\n" +
		"3. If B starts and works, the phone keeps it; the next update goes into A.\n" +
		"4. If B does not start properly, the phone goes back to A by itself, as it was before, and System update says so.\n\n" +
		"Contacts, messages, photos and apps' data are kept apart from both copies: an update, or going back, leaves them as they are."
	if tp := updateTopic(t, "a", true); tp.Title != "A system update" || tp.Summary != "Two systems, and the way back" || tp.Doc != want {
		t.Fatalf("running A: %q, %q:\n%s", tp.Title, tp.Summary, tp.Doc)
	}
}

// Without a pair (the 6T's userdata layout) the update's page says what
// System update says there and how the system is replaced, with no
// diagram of two systems, in every language.
func TestUpdateTopicNoPair(t *testing.T) {
	i18ntest.SetLang(t, "en")
	tp := updateTopic(t, "", false)
	if tp.Title != "A system update" || tp.Summary != "No online update: flashed from a computer" ||
		!strings.HasPrefix(tp.Doc, "This device cannot update online: it has no A/B pair of system partitions.\n\nA new system is flashed onto the phone from a computer") ||
		!strings.Contains(tp.Doc, "My device › Backup and restore") {
		t.Fatalf("no pair: %q, %q:\n%s", tp.Title, tp.Summary, tp.Doc)
	}
	for _, lang := range []string{"en", "zh-Hans", "zh-Hant", "es"} {
		i18ntest.SetLang(t, lang)
		ab, none := updateTopic(t, "", true), updateTopic(t, "", false)
		first, _, _ := strings.Cut(ab.Doc, "\n\n")
		if strings.Contains(none.Doc, "```") || strings.Contains(none.Doc, first) || none.Summary == ab.Summary || none.Title != ab.Title {
			t.Errorf("%s: no pair: %q, %q:\n%s", lang, none.Title, none.Summary, none.Doc)
		}
	}
}

// A pie leaves out what took no time and is not drawn for nothing.
func TestBatteryPie(t *testing.T) {
	i18ntest.SetLang(t, "en")
	got := BatteryPie(map[string]int{ScreenOn: 80, Asleep: 360})
	if want := "```mermaid\npie title Today\n  \"Use\" : 80\n  \"Sleep\" : 360\n```"; got != want {
		t.Fatalf("pie:\n%s\nwant:\n%s", got, want)
	}
	if BatteryPie(map[string]int{}) != "" || StoragePie(map[string]uint64{}) != "" {
		t.Fatal("a pie of nothing")
	}
	if got := StoragePie(map[string]uint64{"system": 3, "apps": 5, "caches": 2}); got != "```mermaid\npie title What takes the space\n  \"Apps\" : 5\n  \"Cache\" : 2\n  \"OS\" : 3\n```" {
		t.Fatalf("storage pie:\n%s", got)
	}
}

// A timeline's colon separates its events: the times have none, in any
// language.
func TestChargerTimeline(t *testing.T) {
	plugs := []Plug{{time.Date(2026, 12, 14, 7, 5, 0, 0, time.UTC), false, 100}, {time.Date(2026, 12, 14, 13, 30, 0, 0, time.UTC), true, -1}}
	i18ntest.SetLang(t, "en")
	if got := ChargerTimeline(plugs); !strings.Contains(got, "\n  7.05 : Unplugged at 100%\n  13.30 : Plugged in\n") {
		t.Fatalf("timeline:\n%s", got)
	}
	for _, lang := range []string{"zh-Hans", "zh-Hant", "es"} {
		i18ntest.SetLang(t, lang)
		for _, l := range strings.Split(diagrams(ChargerTimeline(plugs))[0], "\n")[2:] {
			if strings.Count(l, ":") != 1 || strings.Contains(l, ";") {
				t.Errorf("%s: %q", lang, l)
			}
		}
	}
	if ChargerTimeline(nil) != "" {
		t.Fatal("a timeline of nothing")
	}
}

// The stages in order of the share: this phone's turn before "now" when
// it has come, and no stage past every phone.
func TestRolloutTimeline(t *testing.T) {
	i18ntest.SetLang(t, "en")
	for _, c := range []struct {
		share, turn float64
		want        string
	}{
		{10, 38, "10% : Now|38% : This phone|100% : Every phone"},
		{50, 12, "12% : This phone|50% : Now|100% : Every phone"},
		{10, 10, "10% : This phone|10% : Now|100% : Every phone"},
		{12.5, 100, "12.5% : Now|100% : This phone"},
	} {
		lines := strings.Split(diagrams(RolloutTimeline("9.1.0", c.share, c.turn))[0], "\n")
		if lines[1] != "  title Rollout of 9.1.0" {
			t.Errorf("title %q", lines[1])
		}
		var got []string
		for _, l := range lines[2:] {
			got = append(got, strings.TrimSpace(l))
		}
		if strings.Join(got, "|") != c.want {
			t.Errorf("share %g, turn %g: %q, want %q", c.share, c.turn, strings.Join(got, "|"), c.want)
		}
	}
}
