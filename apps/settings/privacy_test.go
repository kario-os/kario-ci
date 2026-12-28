package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

// labelLines are the privacy label's lines on an app's page: the texts from
// its Privacy heading on.
func labelLines(s ui.Screen) []string {
	var out []string
	for _, n := range s.Body {
		if n.Kind == ui.KindSection && n.Text == "Privacy" || len(out) > 0 {
			out = append(out, n.Text)
		}
	}
	return out
}

// Settings › Apps lists every app the system gives, those without settings
// too, and each app's page shows its privacy label below its settings: the
// Mini-programs host (its manifest's label) what it sends and what it uses
// on the phone only, an app without network access that no data leaves the
// phone, a part of the system that what the system's services send is not
// listed, an app going online without a label that it has none. An app
// the Shell gives no privacy of (a Shell before labels) gets no label.
// Before, the list had only the apps with settings and no page a label.
func TestAppPagesShowPrivacyLabels(t *testing.T) {
	i18ntest.SetLang(t, "en")
	raw, err := os.ReadFile(filepath.Join("..", "miniapp", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mini struct {
		Permissions json.RawMessage `json:"permissions"`
		Privacy     json.RawMessage `json:"privacy"`
	}
	if err := json.Unmarshal(raw, &mini); err != nil || mini.Privacy == nil {
		t.Fatalf("the host's manifest: %v, label %s", err, mini.Privacy)
	}
	list := `[{"app": "com.phone.miniapp", "name": "Mini-programs", "icon": "M", "settings": null,
			"privacy": {"permissions": ` + string(mini.Permissions) + `, "label": ` + string(mini.Privacy) + `}},
		{"app": "com.phone.calc", "name": "Calculator", "settings": null, "privacy": {}},
		{"app": "com.phone.settings", "name": "Settings", "settings": null, "privacy": {"permissions": ["system"]}},
		{"app": "com.example.chat", "name": "Chat", "settings": null, "privacy": {"permissions": ["net", "camera"]}},
		{"app": "com.phone.weather", "name": "Weather", "settings": [{"key": "units", "title": "Units", "type": "choice", "choices": ["c", "f"], "value": "c"}]}]`
	p := &app{}
	if err := json.Unmarshal([]byte(list), &p.apps); err != nil {
		t.Fatal(err)
	}

	var rows []string
	for _, n := range p.appsScreen().Body {
		rows = append(rows, n.ID+" "+n.Subtitle)
	}
	if want := []string{"a:com.phone.miniapp ", "a:com.phone.calc ", "a:com.phone.settings ", "a:com.example.chat ", "a:com.phone.weather 1 settings"}; !slices.Equal(rows, want) {
		t.Errorf("App settings lists %q, want every app, a subtitle only for settings: %q", rows, want)
	}

	if got, want := labelLines(p.appScreen("com.phone.miniapp")), []string{
		"Privacy",
		"Sent: Payment and card details (app features, shared with third parties)",
		"Sent: Identifiers (app features, shared with third parties)",
		"Sent: Usage data (app features, shared with third parties)",
		"Used on this phone only: Photos and videos",
		"Declared by the app's developer",
	}; !slices.Equal(got, want) {
		t.Errorf("the Mini-programs page's label:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for id, want := range map[string]string{
		"com.phone.calc":     "No data leaves the phone: the app has no network access (checked by the system)",
		"com.phone.settings": "Part of the system, without network access of its own: what the system's services send for it is not listed here",
		"com.example.chat":   "The developer has not provided privacy details",
	} {
		s := p.appScreen(id)
		if got := labelLines(s); !slices.Equal(got, []string{"Privacy", want}) {
			t.Errorf("%s's label: %q, want %q", id, got, want)
		}
	}
	s := p.appScreen("com.phone.weather")
	if got := labelLines(s); got != nil || len(s.Body) != 1 || s.Body[0].ID != "k:units" {
		t.Errorf("an app given without privacy: label %q, page %+v; want its setting only", got, s.Body)
	}
}
