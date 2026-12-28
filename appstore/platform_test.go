package appstore

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// The capability versions an app needs are ones the store knows, of a
// level its min_platform reaches.
func TestSubmitCapabilities(t *testing.T) {
	_, ts := newServer(t)
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	app := func(level int, caps ...string) []byte {
		return build(t, alice, map[string]any{"id": "org.example.music", "name": "N", "version": "1.0", "exec": "phone-app-x",
			"min_platform": level, "capabilities": caps})
	}
	for _, bad := range [][]byte{app(1, ui.CapMediaList2), app(2, "media.list@3"), app(2, "no.such")} {
		if code, _ := submit(t, ts, bad); code != 422 {
			t.Errorf("%d, want 422", code)
		}
	}
	if code, _ := submit(t, ts, app(2, ui.CapMediaList2, ui.CapClipboardSet)); code != 200 {
		t.Fatalf("media.list@2 at level 2 refused: %d", code)
	}
}

// A TypeScript app's module importing an export of "kario" by name above
// min_platform is refused with kario build's words, since an older system
// does not start it; read through the module object, or with a
// min_platform that reaches the export, it is taken.
func TestSubmitImportLevels(t *testing.T) {
	_, ts := newServer(t)
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	n := 0
	app := func(manifest map[string]any, main string) []byte {
		t.Helper()
		n++
		manifest["id"], manifest["name"], manifest["version"], manifest["runtime"] = "org.example.level"+strconv.Itoa(n), "Level", "1.0", "js"
		dir := t.TempDir()
		raw, _ := json.Marshal(manifest)
		_ = os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644)
		_ = os.WriteFile(filepath.Join(dir, "main.js"), []byte(main), 0o644)
		pk, err := pkg.Build(dir, alice)
		if err != nil {
			t.Fatal(err)
		}
		return pk
	}
	for _, c := range []struct {
		main string
		name string
	}{
		{"import { on, platform, reset } from \"kario\";\non(\"start\", () => reset({ id: \"main\", title: \"Level \" + platform, body: [] }));\n", "platform"},
		{`var a=1;import{db as d,on as o}from"kario";o("start",async()=>d.all("SELECT 1"));`, "db"},
	} {
		var out struct{ Error string }
		want := ui.CheckImports([]string{c.name}, 0).Error()
		if code := call(t, "POST", ts.URL+"/v1/submissions", "", app(map[string]any{}, c.main), &out); code != 422 || out.Error != want {
			t.Errorf("%s by name, min_platform unset: %d %q, want 422 %q", c.name, code, out.Error, want)
		}
	}
	star := "import * as kario from \"kario\";\nkario.on(\"start\", () => kario.reset({ id: \"main\", title: \"Level \" + (kario.platform ?? 1), body: [] }));\n"
	if code, st := submit(t, ts, app(map[string]any{}, star)); code != 200 || st != "pending_review" {
		t.Errorf("platform through the module object refused: %d %s", code, st)
	}
	named := "import { platform, toast } from \"kario\";\ntoast(\"level \" + platform);\n"
	if code, st := submit(t, ts, app(map[string]any{"min_platform": 2}, named)); code != 200 || st != "pending_review" {
		t.Errorf("platform by name at min_platform 2 refused: %d %s", code, st)
	}
}

// An app names the platform level it needs, one the store knows; a phone
// that says its level is not sent the apps it can run no release of.
func TestCatalogByPlatform(t *testing.T) {
	srv, ts := newServer(t)
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	app := func(id string, level int) []byte {
		return build(t, alice, map[string]any{"id": id, "name": "N", "version": "1.0", "exec": "phone-app-x", "min_platform": level})
	}
	for _, bad := range []int{-1, ui.PlatformLevel + 1} {
		if code, _ := submit(t, ts, app("org.example.bad", bad)); code != 422 {
			t.Errorf("min_platform %d: %d, want 422", bad, code)
		}
	}
	if code, _ := submit(t, ts, app("org.example.todo", ui.PlatformLevel)); code != 200 {
		t.Fatalf("min_platform %d refused: %d", ui.PlatformLevel, code)
	}
	call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.todo/1.0", token, map[string]string{}, nil)
	if e := srv.catalog["org.example.todo"]; e.MinPlatform != ui.PlatformLevel {
		t.Fatalf("entry %+v", e)
	}

	next := ui.PlatformLevel + 1
	srv.mu.Lock()
	srv.catalog["org.example.next"] = Entry{ID: "org.example.next", Name: "Next", Version: "1.0", MinPlatform: next}
	srv.catalog["org.example.staged"] = Entry{ID: "org.example.staged", Name: "Staged", Version: "2.0", MinPlatform: next,
		Rollout: 50, Previous: &pkg.Release{Version: "1.0", MinPlatform: ui.PlatformLevel}}
	srv.mu.Unlock()
	listed := func(query string) string {
		t.Helper()
		res, err := http.Get(ts.URL + "/v1/catalog" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		signed, err := pkg.VerifyCatalog(raw, srv.store.Roots(), time.Now())
		if err != nil {
			t.Fatalf("catalog%s: %v", query, err)
		}
		var cat []Entry
		_ = json.Unmarshal(signed.Apps, &cat)
		var ids []string
		for _, e := range cat {
			ids = append(ids, strings.TrimPrefix(e.ID, "org.example."))
		}
		sort.Strings(ids)
		return strings.Join(ids, " ")
	}
	for query, want := range map[string]string{
		"":                                "next staged todo",
		"?platform=" + strconv.Itoa(next): "next staged todo",
		"?platform=" + strconv.Itoa(ui.PlatformLevel): "staged todo",
		"?platform=0": "next staged todo",
		"?platform=x": "next staged todo",
	} {
		if got := listed(query); got != want {
			t.Errorf("catalog%s: %s, want %s", query, got, want)
		}
	}
}
