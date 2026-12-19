package appstore

import (
	"fmt"
	"strings"
	"testing"
)

// The review refuses what every phone's installer refuses (packages ui's
// and pkg's rules for the id, commands, intents and links, the system's
// word in a command label among them): published, no phone could install
// it. Its own rules (the version, a com.phone. id, the filing number) it
// keeps.
func TestReviewManifestRules(t *testing.T) {
	_, ts := newServer(t)
	dev := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	app := func(key string, value any) map[string]any {
		m := map[string]any{"id": "org.example.notes", "name": "Notes", "version": "1.0", "exec": "phone-app-x"}
		if key != "" {
			m[key] = value
		}
		return m
	}
	var nine []map[string]string
	for i := range 9 {
		nine = append(nine, map[string]string{"id": fmt.Sprint("c", i), "label": "Open"})
	}
	for _, c := range []struct {
		name, key string
		value     any
		want      string
	}{
		{"an id part led by a digit", "id", "org.example.2048", "reverse domain name"},
		{"a system. id", "id", "system.notes", "system. is the system's own"},
		{"a command without a label", "commands", []map[string]string{{"id": "new"}}, `command "new"`},
		{"nine commands", "commands", nine, "at most 8 commands"},
		{"a long intent label", "intents", []map[string]string{{"action": "pay", "label": "Pay with Notes"}}, `intent "pay"`},
		{"an intent action in capitals", "intents", []map[string]string{{"action": "Pay", "label": "Pay"}}, `intent "Pay"`},
		{"the web's scheme as a link", "links", []string{"https:"}, `link "https:"`},
		{"an https link to an address", "links", []string{"https://192.168.1.1/pay"}, "not a domain name"},
		{"a link twice", "links", []string{"examplepay:", "examplepay:"}, `link "examplepay:" twice`},
		{"the system's word in a command label", "commands", []map[string]string{{"id": "clean", "label": "System cleaner"}}, `command "clean"`},
		{"the system's word in Spanish", "commands", []map[string]string{{"id": "clean", "label": "Sistema"}}, `command "clean"`},
		{"the system's word in Chinese", "commands", []map[string]string{{"id": "clean", "label": "\u7cfb\u7edf\u6e05\u7406"}}, `command "clean"`},
		{"a version that is not dotted numbers", "version", "1.0-beta", "not dotted numbers"},
		{"a com.phone. id", "id", "com.phone.notes", "com.phone."},
		{"a long filing number", "filing", strings.Repeat("1", 65), "filing number"},
		{"a name on two lines", "name", "Notes\nPrice: ¥0.06", "one line"},
		{"a name turning round", "name", "Notes \u202e60.0¥", "one line"},
	} {
		var out struct{ Error string }
		if code := call(t, "POST", ts.URL+"/v1/submissions", "", build(t, dev, app(c.key, c.value)), &out); code == 200 || !strings.Contains(out.Error, c.want) {
			t.Errorf("%s: %d %q, want %q", c.name, code, out.Error, c.want)
		}
	}
	m := app("commands", []map[string]string{{"id": "new", "label": "New note", "arg": "new"}})
	m["intents"] = []map[string]string{{"action": "share.text", "label": "Note"}}
	m["links"] = []string{"examplenotes:", "https://notes.example.com/n"}
	if code, st := submit(t, ts, build(t, dev, m)); code != 200 {
		t.Fatalf("a manifest within the rules: %d %s", code, st)
	}
}
