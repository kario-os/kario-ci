package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/appstore"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

const staff = "staff-token"

// testStore is the store backend's own code (appstore, which
// phone-storesrv runs) with a verified developer, whose key and
// certificate kario package signs with.
type testStore struct {
	dir  string
	ts   *httptest.Server
	root *pkg.Store
	o    packageOptions
}

func newTestStore(t *testing.T) *testStore {
	t.Helper()
	root, err := pkg.DevStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root.Name = "store"
	s := &testStore{dir: t.TempDir(), root: root}
	s.restart(t, nil)

	pub, key, _ := ed25519.GenerateKey(nil)
	reg := map[string]string{"name": "Example", "pub": base64.StdEncoding.EncodeToString(pub), "kind": "company", "number": "91110108MA01ABCD2H"}
	var dev appstore.Developer
	if code := s.post(t, "/v1/developers", "", reg, nil); code != 200 {
		t.Fatalf("register: %d", code)
	}
	if code := s.post(t, "/v1/admin/developers/Example", staff, map[string]string{}, &dev); code != 200 || dev.Cert == nil {
		t.Fatalf("verify: %d %+v", code, dev)
	}
	keys := t.TempDir()
	s.o = packageOptions{key: filepath.Join(keys, "dev.key"), cert: filepath.Join(keys, "dev.cert"), out: filepath.Join(keys, "app.phoneapp")}
	cert, _ := json.Marshal(dev.Cert)
	_ = os.WriteFile(s.o.key, []byte(base64.StdEncoding.EncodeToString(key.Seed())), 0o600)
	_ = os.WriteFile(s.o.cert, cert, 0o644)
	return s
}

// restart starts the store again over its state, set up by setup.
func (s *testStore) restart(t *testing.T, setup func(*appstore.Server)) {
	t.Helper()
	if s.ts != nil {
		s.ts.Close()
	}
	srv := appstore.New(s.dir, s.root, staff)
	if setup != nil {
		setup(srv)
	}
	s.ts = httptest.NewServer(srv.Routes())
	t.Cleanup(s.ts.Close)
}

func (s *testStore) post(t *testing.T, path, auth string, body any, out any) int {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", s.ts.URL+path, bytes.NewReader(raw))
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode
}

// release packages the project and publishes it.
func (s *testStore) release(t *testing.T, dir string, rollout int) (*submission, error) {
	t.Helper()
	if _, err := packageApp(dir, s.o); err != nil {
		t.Fatal(err)
	}
	return publish(s.o.out, publishOptions{store: s.ts.URL, rollout: rollout, key: s.o.key})
}

// kario package and publish against the store backend: a new app waits
// for the staff, the catalogue carries its privacy label, an update
// collecting nothing new goes out staged at once, one collecting more
// data waits again.
func TestPublishToStore(t *testing.T) {
	st := newTestStore(t)
	dir := newTestProject(t)
	replace(t, dir, "manifest.json", `"permissions": []`,
		`"permissions": ["net"], "privacy": {"collects": [{"data": "diagnostics", "use": ["app"]}]}`)
	release := func(rollout int) *submission {
		t.Helper()
		s, err := st.release(t, dir, rollout)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(s.Symbols, "the store takes no symbol files") {
			t.Fatalf("symbols at a store without them: %q", s.Symbols)
		}
		return s
	}
	if s := release(100); s.Status != "pending_review" || s.Entry.ID != "com.example.my_app" || s.Entry.Version != "0.1" {
		t.Fatalf("new app: %+v", s)
	}
	if code := st.post(t, "/v1/admin/reviews/com.example.my_app/0.1", staff, map[string]string{}, nil); code != 200 {
		t.Fatalf("review: %d", code)
	}
	res, err := http.Get(st.ts.URL + "/v1/catalog")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	cat, err := pkg.VerifyCatalog(raw, st.root.Roots(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var apps []appstore.Entry
	if err := json.Unmarshal(cat.Apps, &apps); err != nil || len(apps) != 1 || !apps[0].Privacy.Sends(ui.DataDiagnostics) {
		t.Fatalf("catalogue %s: %v", cat.Apps, err)
	}

	replace(t, dir, "manifest.json", `"version": "0.1"`, `"version": "0.2"`)
	if s := release(10); s.Status != "published" {
		t.Fatalf("an update collecting nothing new: %+v", s)
	}
	replace(t, dir, "manifest.json", `"version": "0.2"`, `"version": "0.3"`)
	replace(t, dir, "manifest.json", `"use": ["app"]}`, `"use": ["app"]}, {"data": "usage", "use": ["analytics"]}`)
	if s := release(100); s.Status != "pending_review" {
		t.Fatalf("an update collecting usage data: %+v", s)
	}

	if _, err := packageApp(dir, packageOptions{out: st.o.out, devStore: t.TempDir(), name: "Example"}); err != nil {
		t.Fatal(err)
	}
	if _, err := publish(st.o.out, publishOptions{store: st.ts.URL, rollout: 100}); err == nil || !strings.HasPrefix(err.Error(), "store: ") {
		t.Fatalf("a package the store did not certify: %v", err)
	}
}

// An app that reaches an advertising network: kario build warns with where
// (its source map, which no package carries, aside) and still builds; the
// store refuses it with the same evidence (33-app-guidelines.md §4).
func TestPublishWithAds(t *testing.T) {
	st := newTestStore(t)
	dir := newTestProject(t)
	replace(t, dir, "src/main.ts", "app(Main);", "console.log(\"https://googleads.g.doubleclick.net/pagead/id\");\napp(Main);")
	r, err := build(dir, buildOptions{minify: true, sourcemap: true})
	if err != nil {
		t.Fatal(err)
	}
	s := r.summary()
	if len(r.ads) != 1 || r.ads[0].File != "main.js" || r.ads[0].Match != "doubleclick.net" || r.ads[0].Line == 0 ||
		!strings.Contains(s, "advertising or tracking: the Kario store refuses") || !strings.Contains(s, "(33-app-guidelines.md §4); found:\n  main.js:") {
		t.Fatalf("build: %+v\n%s", r.ads, s)
	}
	if _, err := st.release(t, dir, 100); err == nil || !strings.Contains(err.Error(), "store: found third-party advertising or tracking") ||
		!strings.Contains(err.Error(), "main.js:") || !strings.Contains(err.Error(), "doubleclick.net [ads: Google AdMob") {
		t.Fatalf("the store took it: %v", err)
	}
	replace(t, dir, "src/main.ts", "console.log(\"https://googleads.g.doubleclick.net/pagead/id\");\n", "")
	if r, err := build(dir, buildOptions{}); err != nil || len(r.ads) != 0 || strings.Contains(r.summary(), "advertising") {
		t.Fatalf("without it: %v %+v", err, r)
	}
}

// What only the Kario store refuses, kario manifest check -store and kario
// build -store refuse in the store's words, and take without -store (a
// sideloaded app need not meet it); the store refuses each such package.
// What every checker refuses (a link, the system's word in a command
// label) kario refuses either way. The template meets them all.
func TestStoreRules(t *testing.T) {
	st := newTestStore(t)
	st.restart(t, func(s *appstore.Server) { s.RequirePrivacy = true })
	for _, c := range []struct {
		name, field, old, new, want string
		shared                      bool
	}{
		{"a version with a word", "version", `"version": "0.1"`, `"version": "0.1-beta"`, `version "0.1-beta" is not dotted numbers`, false},
		{"a com.phone. id", "id", `"com.example.my_app"`, `"com.phone.my_app"`, `app id "com.phone.my_app": com.phone. is the system image's`, false},
		{"a long filing number", "filing", `"permissions": []`, `"permissions": [], "filing": "` + strings.Repeat("1", 65) + `"`,
			"the filing number is over 64 bytes", false},
		{"network access without a privacy label", "privacy", `"permissions": []`, `"permissions": ["net"]`, "no privacy label", false},
		{"the web's scheme as a link", "links", `"permissions": []`, `"permissions": [], "links": ["https:"]`, `link "https:"`, true},
		{"the system's word in a command label", "commands", `"permissions": []`,
			`"permissions": [], "commands": [{"id": "clean", "label": "Sistema"}]`, `command "clean"`, true},
	} {
		dir := newTestProject(t)
		replace(t, dir, "manifest.json", c.old, c.new)
		for _, store := range []bool{false, true} {
			rep, err := checkManifest(dir, "", store, nil)
			if err != nil {
				t.Fatal(err)
			}
			refused := slices.ContainsFunc(rep.Problems, func(p problem) bool { return p.Field == c.field && strings.Contains(p.Message, c.want) })
			if refused != (store || c.shared) || !refused && !rep.OK {
				t.Errorf("%s: manifest check (store %v): %+v, want %q on %s: %v", c.name, store, rep.Problems, c.want, c.field, store || c.shared)
			}
		}
		if _, err := build(dir, buildOptions{store: true}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: build -store: %v, want %q", c.name, err, c.want)
		}
		if _, err := build(dir, buildOptions{}); (err == nil) == c.shared {
			t.Errorf("%s: build: %v", c.name, err)
		}
		if c.shared {
			continue
		}
		if s, err := st.release(t, dir, 100); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: the store: %+v %v, want %q", c.name, s, err, c.want)
		}
	}

	dir := newTestProject(t)
	if rep, err := checkManifest(dir, "", true, nil); err != nil || !rep.OK {
		t.Fatalf("the template, -store: %+v %v", rep, err)
	}
	if _, err := build(dir, buildOptions{store: true}); err != nil {
		t.Fatalf("the template, build -store: %v", err)
	}
	if s, err := st.release(t, dir, 100); err != nil || s.Status != "pending_review" {
		t.Fatalf("the template at the store: %+v %v", s, err)
	}
}

// A store with a developer agreement in force refuses kario publish from a
// developer who has not accepted it, naming it; kario accept shows it,
// refuses a version not in force, and accepts the one named, signed as the
// certificate's developer; then the store takes the package.
func TestAcceptAgreement(t *testing.T) {
	st := newTestStore(t)
	dir := newTestProject(t)
	o := acceptOptions{store: st.ts.URL, key: st.o.key, cert: st.o.cert}
	if out, err := accept("", o); err != nil || out != "the store asks for no developer agreement" {
		t.Fatalf("a store without one: %q %v", out, err)
	}
	sum := strings.Repeat("ab", 32)
	st.restart(t, func(s *appstore.Server) {
		if err := s.SetAgreement(&appstore.Agreement{ID: "kario-store", Version: "1", SHA256: sum, URL: "https://store.example/agreement/1"}, 0); err != nil {
			t.Fatal(err)
		}
	})
	o.store = st.ts.URL
	named := "kario-store version 1 (https://store.example/agreement/1, SHA-256 " + sum + ")"
	if _, err := st.release(t, dir, 100); err == nil || !strings.Contains(err.Error(), "store: developer agreement: accept "+named) {
		t.Fatalf("publishing before accepting: %v", err)
	}
	out, err := accept("", o)
	if err != nil || !strings.Contains(out, "developer agreement kario-store version 1: https://store.example/agreement/1\nthe SHA-256 of its text: "+sum) ||
		!strings.HasSuffix(out, "kario accept -store "+st.ts.URL+" 1") {
		t.Fatalf("what kario accept shows: %q %v", out, err)
	}
	if _, err := accept("2", o); err == nil || !strings.Contains(err.Error(), "version 2 is not the one in force") {
		t.Fatalf("accepting version 2: %v", err)
	}
	if _, err := accept("1", acceptOptions{store: o.store, key: o.key, name: "Somebody"}); err == nil || !strings.Contains(err.Error(), "no such developer") {
		t.Fatalf("accepting as somebody else: %v", err)
	}
	if out, err := accept("1", o); err != nil || !strings.HasPrefix(out, "Example accepted the developer agreement kario-store version 1 at 20") {
		t.Fatalf("accepting version 1: %q %v", out, err)
	}
	if s, err := st.release(t, dir, 100); err != nil || s.Status != "pending_review" {
		t.Fatalf("publishing once accepted: %+v %v", s, err)
	}
}

// An app with network access and no privacy label: kario build says what
// to add; a store that requires labels refuses it with the same words, and
// takes an update of an app it published without one only in its grace,
// which kario publish passes on.
func TestPublishWithoutPrivacyLabel(t *testing.T) {
	st := newTestStore(t)
	dir := newTestProject(t)
	replace(t, dir, "manifest.json", `"permissions": []`, `"permissions": ["net", "camera"], "purposes": {"camera": "Scan a code"}`)
	r, err := build(dir, buildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s := r.summary(); !strings.Contains(s, "no privacy label: a store that requires one") || !strings.Contains(s, "open photos: list each") {
		t.Fatalf("build summary:\n%s", s)
	}
	s, err := st.release(t, dir, 100)
	if err != nil || s.Status != "pending_review" || s.Warning != "" {
		t.Fatalf("a store without the rule: %+v %v", s, err)
	}
	st.post(t, "/v1/admin/reviews/com.example.my_app/0.1", staff, map[string]string{}, nil)

	st.restart(t, func(s *appstore.Server) { s.RequirePrivacy = true })
	replace(t, dir, "manifest.json", `"version": "0.1"`, `"version": "0.2"`)
	if _, err := st.release(t, dir, 100); err == nil || !strings.Contains(err.Error(), "store: privacy: no privacy label") ||
		!strings.Contains(err.Error(), "open photos: list each") {
		t.Fatalf("a store that requires labels: %v", err)
	}
	st.restart(t, func(s *appstore.Server) { s.RequirePrivacy, s.PrivacyGrace = true, time.Now().Add(48*time.Hour) })
	if s, err := st.release(t, dir, 100); err != nil || s.Status != "published" || !strings.Contains(s.Warning, "this store refuses updates without one") {
		t.Fatalf("an update in the grace: %+v %v", s, err)
	}
	replace(t, dir, "manifest.json", `"version": "0.2"`, `"version": "0.3"`)
	replace(t, dir, "manifest.json", `"purposes"`, `"privacy": {"local": ["photos"]}, "purposes"`)
	if r, err := build(dir, buildOptions{}); err != nil || strings.Contains(r.summary(), "privacy") {
		t.Fatalf("with a label: %v %+v", err, r)
	}
	if s, err := st.release(t, dir, 100); err != nil || s.Status != "published" || s.Warning != "" {
		t.Fatalf("an update with a label: %+v %v", s, err)
	}
}
