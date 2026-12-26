package main

import (
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"testing"

	"github.com/kario-os/kario/ui"
)

// The browser's privacy label (its manifest's, 33-app-guidelines.md §3)
// says what it sends off the phone: what is typed that is no address goes
// to the search engine its settings name (address), and the location to a
// page that asks once the user allowed its site. Both go to others than the
// browser's developer (shared), for what the user does (use app), with
// nothing of the user's added (not linked); nothing a permission opens
// stays on the phone only. The label passes the check the build, the
// installer and the store apply.
func TestBrowserPrivacyLabel(t *testing.T) {
	var m struct {
		Permissions []string    `json:"permissions"`
		Privacy     *ui.Privacy `json:"privacy"`
	}
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Privacy == nil {
		t.Fatalf("the browser goes online and has no privacy label: %s", ui.PrivacyHint(m.Permissions))
	}
	if err := ui.CheckPrivacy(m.Privacy, m.Permissions); err != nil {
		t.Fatal(err)
	}
	var sent []string
	for _, c := range m.Privacy.Collects {
		sent = append(sent, c.Data)
		if c.Linked || !c.Shared || !slices.Equal(c.Use, []string{ui.UseApp}) {
			t.Errorf("%s: the browser sends it for what the user does (use app), to the sites and the search engine (shared), with nothing of the user's (not linked): %+v", c.Data, c)
		}
	}
	if want := []string{ui.DataLocation, ui.DataUsage}; !slices.Equal(sent, want) {
		t.Errorf("the label sends %v, want %v", sent, want)
	}
	if len(m.Privacy.Local) > 0 {
		t.Errorf("local %v: what the location permission opens goes to the pages", m.Privacy.Local)
	}
	for _, engine := range []string{"", searchBaidu} {
		b := &browser{search: engine}
		u, err := url.Parse(b.address("kario phone"))
		if err != nil || u.Host == "" || u.RawQuery == "" || !slices.ContainsFunc([]string{"q", "wd"}, func(k string) bool { return u.Query().Get(k) == "kario phone" }) {
			t.Errorf("a search (%q) goes to %v (%v), want the engine's server with the words", engine, u, err)
		}
	}
}
