package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/ui"
)

// Each manifest is a site of this program's, the site its id names, whose
// page is that site's at the sample server; an id of another app is no
// site; without the server's address the screen says so, with no page.
func TestSites(t *testing.T) {
	manifests, _ := filepath.Glob(filepath.Join("manifests", "*", "manifest.json"))
	if len(manifests) < 4 {
		t.Fatalf("%d sample sites, want at least 4 for the switching run", len(manifests))
	}
	seen := map[int]bool{}
	for _, p := range manifests {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			ID, Exec    string
			Permissions []string
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		n, err := siteOf(m.ID)
		if err != nil || seen[n] || m.Exec != "phone-app-websites" || len(m.Permissions) != 1 || m.Permissions[0] != "net" {
			t.Errorf("%s: id %q (site %d, %v), exec %q, permissions %v", p, m.ID, n, err, m.Exec, m.Permissions)
		}
		seen[n] = true
		s := screen(n, "http://127.0.0.1:8791/")
		if len(s.Body) != 1 || s.Body[0].Kind != ui.KindWeb || s.Focus != s.Body[0].ID ||
			s.Body[0].Src != "http://127.0.0.1:8791/web-test/site/"+m.ID[len(idPrefix):]+"/" {
			t.Errorf("%s: screen %+v", p, s)
		}
	}
	for _, id := range []string{"com.example.site", "com.example.site0", "com.example.site10", "com.example.site01",
		"com.example.sitex", "com.example.chat", "org.example.site1"} {
		if n, err := siteOf(id); err == nil {
			t.Errorf("siteOf(%q) = %d, want an error", id, n)
		}
	}
	if s := screen(2, ""); len(s.Body) != 1 || s.Body[0].Kind != ui.KindText || s.Focus != "" {
		t.Errorf("without a server: %+v", s)
	}
}
