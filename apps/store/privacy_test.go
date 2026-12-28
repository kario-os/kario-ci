package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

func texts(nodes []ui.Node) string {
	var out []string
	for _, n := range nodes {
		out = append(out, n.Text)
	}
	return strings.Join(out, "\n")
}

// An app's page lists its permissions with their purposes, and its privacy
// label: the system's word when it has no network, else the developer's.
func TestPrivacyNodes(t *testing.T) {
	i18ntest.SetLang(t, "en")
	var e entry
	raw := `{"id": "org.example.maps", "permissions": ["net", "location", "contacts"], "lang": "en",
		"purposes": {"location": "Show where you are", "contacts": "Share a place"},
		"locales": {"zh-Hans": {"purposes": {"location": "zh"}}},
		"privacy": {"collects": [{"data": "usage", "use": ["analytics", "ads"], "shared": true},
			{"data": "location", "use": ["app"], "linked": true}], "local": ["contacts"]}}`
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	e.localize()
	want := "Permissions\nNetwork\nLocation: Show where you are\nContacts: Share a place"
	if got := texts(permissionNodes(e)); got != want {
		t.Errorf("permissions:\n%s\nwant:\n%s", got, want)
	}
	want = "Privacy\nSent: Location (app features, linked to you)\nSent: Usage data (analytics, advertising, shared with third parties)\n" +
		"Used on this phone only: Contacts\nDeclared by the developer and checked in the store's review"
	if got := texts(privacyNodes(e)); got != want {
		t.Errorf("label:\n%s\nwant:\n%s", got, want)
	}

	e.Privacy = &ui.Privacy{}
	if got := texts(privacyNodes(e)); !strings.Contains(got, "Collects no data") {
		t.Errorf("an empty label: %s", got)
	}
	e.Privacy = nil
	if got := texts(privacyNodes(e)); !strings.Contains(got, "has not provided") {
		t.Errorf("no label: %s", got)
	}
	e.Permissions = []string{ui.PermLocation}
	if got := privacyNodes(e); len(got) != 2 || got[1].Style != ui.StyleOK || !strings.Contains(got[1].Text, "no network access") {
		t.Errorf("no network: %+v", got)
	}
	e.Permissions = nil
	if got := texts(permissionNodes(e)); got != "Permissions\nNone" {
		t.Errorf("no permissions: %s", got)
	}
	if got := nativeNodes(e); got != nil {
		t.Errorf("no native code: %+v", got)
	}
	if err := json.Unmarshal([]byte(`{"native": true}`), &e); err != nil || !strings.Contains(texts(nativeNodes(e)), "Contains native code") {
		t.Errorf("native code: %v %+v", err, nativeNodes(e))
	}
}

// The store app's privacy label (its manifest's, 33-app-guidelines.md §3)
// says what it sends off the phone, all to the store it installs from and
// to no one else (not shared), to install (use app): which apps it fetches
// and from which version (a package's path and from=), the reports the user
// writes (usage), and with a paid app's package the account's licence, this
// phone's grant and its signature (ui.StoreDownload), identifiers tied to
// the account, with the app fetched (linked). Its permissions open no data
// to keep on the phone. The label passes the check the build, the
// installer and the store apply.
func TestStorePrivacyLabel(t *testing.T) {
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
		t.Fatalf("the store app goes online and has no privacy label: %s", ui.PrivacyHint(m.Permissions))
	}
	if err := ui.CheckPrivacy(m.Privacy, m.Permissions); err != nil {
		t.Fatal(err)
	}
	var sent []string
	for _, c := range m.Privacy.Collects {
		sent = append(sent, c.Data)
		if !c.Linked || c.Shared || !slices.Equal(c.Use, []string{ui.UseApp}) {
			t.Errorf("%s: the store app sends it to install (use app), to its store only (not shared), with a paid app's licence (linked): %+v", c.Data, c)
		}
	}
	if want := []string{ui.DataIdentifiers, ui.DataUsage}; !slices.Equal(sent, want) {
		t.Errorf("the label sends %v, want %v", sent, want)
	}
	if len(m.Privacy.Local) > 0 {
		t.Errorf("local %v: its permissions open no data", m.Privacy.Local)
	}
}
