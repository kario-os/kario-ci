package appstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/appreview"
	"github.com/kario-os/kario/pkg"
)

// No third-party advertising or tracking (33-app-guidelines.md §4): a
// submission carrying an SDK's code or reaching its servers is refused
// with where, one with compressed data the scan cannot open as unscanned;
// a staff override with a written reason, kept in the audit
// and the state, sends that very package to the human review, which sees
// why. A developer who keeps at it is suspended: rejecting their identity
// stops their submissions.
func TestAdsScan(t *testing.T) {
	srv, ts := newServer(t)
	dev := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	var audit []string
	srv.Audit = func(r *http.Request, action, detail string) { audit = append(audit, action+" "+detail) }
	pack := func(id string, manifest map[string]any, files map[string]string) []byte {
		t.Helper()
		dir := t.TempDir()
		m := map[string]any{"id": id, "name": "Notes", "version": "1.0", "runtime": "js", "main": "main.js"}
		for k, v := range manifest {
			m[k] = v
		}
		raw, _ := json.Marshal(m)
		_ = os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644)
		for name, body := range files {
			p := filepath.Join(dir, filepath.FromSlash(name))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, []byte(body), 0o644)
		}
		pk, err := pkg.Build(dir, dev)
		if err != nil {
			t.Fatal(err)
		}
		return pk
	}
	clean := `import * as kario from "kario";`
	if code, st := submit(t, ts, pack("org.example.clean", nil, map[string]string{"main.js": clean})); code != 200 || st != "pending_review" {
		t.Fatalf("an app without: %d %s", code, st)
	}

	blocker := pack("org.example.blocker", nil, map[string]string{"main.js": clean + "\nconst blocked = ['doubleclick.net'];", "rules/list.txt": "x\nhm.baidu.com\n"})
	var refused struct {
		Error    string
		Findings []adscan.Finding
		SHA256   string
	}
	sum := sha256.Sum256(blocker)
	if code := call(t, "POST", ts.URL+"/v1/submissions", "", blocker, &refused); code != 422 || len(refused.Findings) != 2 ||
		refused.SHA256 != hex.EncodeToString(sum[:]) || refused.Findings[1].File != "rules/list.txt" || refused.Findings[1].Line != 2 ||
		!strings.Contains(refused.Error, "(33-app-guidelines.md §4): main.js:2:19: doubleclick.net [ads: Google AdMob") ||
		!strings.Contains(refused.Error, "rules/list.txt:2:1: hm.baidu.com [tracking: ") || !strings.Contains(refused.Error, refused.SHA256) {
		t.Fatalf("an app with: %d %+v", code, refused)
	}
	srv.mu.Lock()
	appealable := srv.refusedOf("Alice", refused.SHA256)
	srv.mu.Unlock()
	if !appealable {
		t.Fatal("the scan's refusal is not kept for Alice's appeal")
	}
	var unscanned struct {
		Error    string
		Findings []adscan.Finding
	}
	if code := call(t, "POST", ts.URL+"/v1/submissions", "", pack("org.example.packed", nil, map[string]string{"main.js": clean, "assets/data.zip": "PK\x03\x04 and then no zip"}), &unscanned); code != 422 ||
		len(unscanned.Findings) != 1 || unscanned.Findings[0].Kind != adscan.KindUnscanned || unscanned.Findings[0].Entry != "format" ||
		unscanned.Findings[0].File != "assets/data.zip" || !strings.Contains(unscanned.Error, "compressed data the scan for third-party advertising or tracking cannot look into") {
		t.Fatalf("a zip that cannot be opened: %d %+v", code, unscanned)
	}
	var out struct{ Error string }
	for _, c := range []struct {
		name string
		meta map[string]any
		want string
	}{
		{"described", map[string]any{"description": "Stats by umeng.com"}, "manifest.json:1:"},
		{"label", map[string]any{"permissions": []string{"net"}, "privacy": map[string]any{"collects": []map[string]any{{"data": "usage", "use": []string{"ads"}}}}},
			`use "ads": third-party advertising is not allowed`},
		{"tracker", map[string]any{"permissions": []string{"net"}, "privacy": map[string]any{"collects": []map[string]any{{"data": "identifiers", "use": []string{"analytics"}, "linked": true, "shared": true}}}},
			"track the user across apps and sites"},
	} {
		if code := call(t, "POST", ts.URL+"/v1/submissions", "", pack("org.example."+c.name, c.meta, map[string]string{"main.js": clean}), &out); code != 422 ||
			!strings.Contains(out.Error, c.want) || !strings.Contains(out.Error, "§4") {
			t.Errorf("%s: %d %q", c.name, code, out.Error)
		}
	}

	why := "A content blocker: it names the servers it blocks"
	for _, c := range []struct {
		auth, sha, reason string
		code              int
	}{
		{"", refused.SHA256, why, 401},
		{token, "abc", why, 400},
		{token, refused.SHA256, " too short ", 400},
	} {
		if code := call(t, "POST", ts.URL+"/v1/admin/adscan-overrides", c.auth, map[string]string{"sha256": c.sha, "reason": c.reason}, nil); code != c.code {
			t.Errorf("override %+v: %d", c, code)
		}
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/adscan-overrides", token, map[string]string{"sha256": refused.SHA256, "reason": why}, nil); code != 200 ||
		len(audit) != 1 || audit[0] != "adscan-override "+refused.SHA256+": "+why {
		t.Fatalf("override: %d %q", code, audit)
	}
	if code, st := submit(t, ts, blocker); code != 200 || st != "pending_review" {
		t.Fatalf("the overridden package: %d %s", code, st)
	}
	var q struct{ Reviews map[string]Pending }
	call(t, "GET", ts.URL+"/v1/admin/queue", token, nil, &q)
	if p := q.Reviews["org.example.blocker@1.0"]; !strings.HasPrefix(p.Why, "advertising scan overridden by staff ("+why+"): main.js:2:19: doubleclick.net") ||
		!strings.HasSuffix(p.Why, "; a new app") {
		t.Fatalf("what the review sees: %q", p.Why)
	}
	if code := call(t, "POST", ts.URL+"/v1/submissions", "", pack("org.example.blocker", map[string]any{"version": "1.1"},
		map[string]string{"main.js": clean + "\nconst blocked = ['doubleclick.net'];"}), &out); code != 422 {
		t.Fatalf("another package under the override: %d %q", code, out.Error)
	}
	if again := New(srv.dir, srv.store, token); again.adOverrides[refused.SHA256].Reason != why || again.adOverrides[refused.SHA256].By != "staff" {
		t.Fatalf("overrides after a restart: %+v", again.adOverrides)
	}

	if code := call(t, "POST", ts.URL+"/v1/admin/developers/Alice", token, map[string]string{"reject": "advertising SDKs again and again (§4)"}, nil); code != 200 {
		t.Fatalf("suspend: %d", code)
	}
	if code := call(t, "POST", ts.URL+"/v1/submissions", "", pack("org.example.next", nil, map[string]string{"main.js": clean}), &out); code != 422 ||
		!strings.Contains(out.Error, "not verified") {
		t.Fatalf("a suspended developer: %d %q", code, out.Error)
	}
}

// A report of ads or tracking needs no reason of its own; other kinds are
// refused.
func TestReportAds(t *testing.T) {
	s, ts := newServer(t)
	s.catalog["com.example.notes"] = Entry{ID: "com.example.notes", Name: "Notes", Version: "1.0"}
	if code := call(t, "POST", ts.URL+"/v1/reports", "", map[string]string{"app": "com.example.notes", "kind": "ads"}, nil); code != 200 {
		t.Fatalf("ads: %d", code)
	}
	if code := call(t, "POST", ts.URL+"/v1/reports", "", map[string]string{"app": "com.example.notes", "kind": "ads", "reason": "A pop-up on start"}, nil); code != 200 {
		t.Fatalf("ads with a reason: %d", code)
	}
	if code := call(t, "POST", ts.URL+"/v1/reports", "", map[string]string{"app": "com.example.notes", "kind": "spam", "reason": "x"}, nil); code != 400 {
		t.Fatalf("another kind: %d", code)
	}
	var q struct {
		Reports []Report `json:"reports"`
	}
	call(t, "GET", ts.URL+"/v1/admin/queue", token, nil, &q)
	reasons := map[string]string{}
	for _, r := range q.Reports {
		reasons[r.Reason] = r.Kind
	}
	if len(q.Reports) != 2 || reasons["ads or tracking"] != "ads" || reasons["A pop-up on start"] != "ads" {
		t.Fatalf("queue: %+v", q.Reports)
	}
}

// pangleJS reaches an advertising SDK's server: pangle.io, at line 1,
// column 16.
const pangleJS = "fetch(\"https://pangle.io/api\");\n"

// adPackage is a TypeScript app of dev's, id at version, with files beside
// its main.js.
func adPackage(t *testing.T, dev pkg.Developer, id, version string, files map[string]string) []byte {
	t.Helper()
	dir := t.TempDir()
	raw, _ := json.Marshal(map[string]any{"id": id, "name": "Blocker", "version": version, "runtime": "js", "main": "main.js"})
	_ = os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644)
	_ = os.WriteFile(filepath.Join(dir, "main.js"), []byte(`import * as kario from "kario";`), 0o644)
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(body), 0o644)
	}
	pk, err := pkg.Build(dir, dev)
	if err != nil {
		t.Fatal(err)
	}
	return pk
}

// refusedAds submits raw, which the scan refuses: its digest and findings.
func refusedAds(t *testing.T, ts *httptest.Server, raw []byte) (string, []adscan.Finding) {
	t.Helper()
	var no struct {
		SHA256   string
		Findings []adscan.Finding
	}
	if code := call(t, "POST", ts.URL+"/v1/submissions", "", raw, &no); code != 422 || len(no.Findings) == 0 || no.SHA256 == "" {
		t.Fatalf("a package with an ad SDK: %d %+v", code, no)
	}
	return no.SHA256, no.Findings
}

// queuedRefusal is a refusal of the scan's as the staff's queue lists it.
type queuedRefusal struct {
	SHA256, App, Version, Developer, At string
	Findings                            []adscan.Finding
	Total                               int
	Override                            *AdOverride
}

// adQueue is the scan's refusals the staff's queue lists.
func adQueue(t *testing.T, ts *httptest.Server) []queuedRefusal {
	t.Helper()
	var q struct{ Adscan []queuedRefusal }
	if code := call(t, "GET", ts.URL+"/v1/admin/queue", token, nil, &q); code != 200 {
		t.Fatalf("queue: %d", code)
	}
	return q.Adscan
}

// asLisi names the staff token's holder lisi.
func asLisi(srv *Server) {
	srv.Staff = func(r *http.Request) string {
		if r.Header.Get("Authorization") == "Bearer "+token {
			return "lisi"
		}
		return ""
	}
}

// pendingRead is what a developer reads of their submissions waiting for
// a review; none names a staff member.
func pendingRead(t *testing.T, ts *httptest.Server, name string, dev pkg.Developer) []Pending {
	t.Helper()
	var st struct{ Pending json.RawMessage }
	if code := devState(t, ts, name, dev.Key, &st); code != 200 || bytes.Contains(st.Pending, []byte("lisi")) {
		t.Fatalf("%s reads: %d %s", name, code, st.Pending)
	}
	var out []Pending
	_ = json.Unmarshal(st.Pending, &out)
	return out
}

// The store keeps each refusal of the scan's with its evidence, across a
// restart, and the staff's queue lists those still open, newest first:
// the same package refused again replaces its refusal; a staff member's
// override marks it and takes it off; a version of the app its developer
// gets in takes the app's others off, not another developer's. The
// overridden package waits for the review: the staff read who overrode
// the scan, its developer that the store's staff did.
func TestAdRefusalsKept(t *testing.T) {
	srv, ts := newServer(t)
	alice, bob := developer(t, ts, "Alice", "91110108MA01ABCD2H"), developer(t, ts, "Bob", "91310000MA1FL0000N")
	asLisi(srv)
	var audit []string
	srv.Audit = func(r *http.Request, action, detail string) { audit = append(audit, srv.Who(r)+" "+action+" "+detail) }
	restart := func() *httptest.Server {
		r := httptest.NewServer(New(srv.dir, srv.store, token).Routes())
		t.Cleanup(r.Close)
		return r
	}

	blocker := adPackage(t, alice, "org.example.blocker", "1.0", map[string]string{"sdk/ads.js": pangleJS})
	sha, found := refusedAds(t, ts, blocker)
	q := adQueue(t, ts)
	if len(q) != 1 {
		t.Fatalf("the queue's refusals: %+v", q)
	}
	f := found[0]
	if a := q[0]; a.SHA256 != sha || a.App != "org.example.blocker" || a.Version != "1.0" || a.Developer != "Alice" || a.Total != 1 ||
		!slices.Equal(a.Findings, found) || f.File != "sdk/ads.js" || f.Line != 1 || f.Column != 16 || f.Match != "pangle.io" || a.Override != nil {
		t.Fatalf("the refusal: %+v", a)
	}
	if _, err := time.Parse(time.RFC3339, q[0].At); err != nil {
		t.Fatalf("the refusal's time: %v", err)
	}
	if r := adQueue(t, restart()); len(r) != 1 || r[0].SHA256 != sha || !slices.Equal(r[0].Findings, found) || r[0].At != q[0].At {
		t.Fatalf("after a restart: %+v", r)
	}

	if again, _ := refusedAds(t, ts, blocker); again != sha {
		t.Fatalf("the same package's digest: %s, was %s", again, sha)
	}
	if q := adQueue(t, ts); len(q) != 1 || q[0].SHA256 != sha {
		t.Fatalf("refused again: %+v", q)
	}
	many := map[string]string{}
	for i := range 25 {
		many[fmt.Sprintf("sdk/a%02d.js", i)] = pangleJS
	}
	sha11, found11 := refusedAds(t, ts, adPackage(t, alice, "org.example.blocker", "1.1", many))
	shaBob, _ := refusedAds(t, ts, adPackage(t, bob, "org.example.blocker", "2.0", map[string]string{"sdk/ads.js": pangleJS}))
	q = adQueue(t, ts)
	if len(found11) != 25 || len(q) != 3 || q[0].SHA256 != shaBob || q[0].Developer != "Bob" || q[1].SHA256 != sha11 || q[2].SHA256 != sha {
		t.Fatalf("three refusals: %d findings, %+v", len(found11), q)
	}
	if q[1].Total != 25 || !slices.Equal(q[1].Findings, found11[:20]) {
		t.Fatalf("a refusal of 25 findings keeps %d of %d", len(q[1].Findings), q[1].Total)
	}

	reason := "Its block list names the servers it blocks"
	if code := call(t, "POST", ts.URL+"/v1/admin/adscan-overrides", token, map[string]string{"sha256": sha, "reason": reason}, nil); code != 200 {
		t.Fatalf("override: %d", code)
	}
	if q := adQueue(t, ts); len(q) != 2 || q[0].SHA256 != shaBob || q[1].SHA256 != sha11 {
		t.Fatalf("after the override: %+v", q)
	}
	if len(audit) != 1 || audit[0] != "lisi adscan-override "+sha+": "+reason {
		t.Fatalf("the audit: %q", audit)
	}
	var state struct {
		AdRefusals []queuedRefusal `json:"ad_refusals"`
	}
	raw, _ := os.ReadFile(filepath.Join(srv.dir, "state.json"))
	_ = json.Unmarshal(raw, &state)
	if i := slices.IndexFunc(state.AdRefusals, func(a queuedRefusal) bool { return a.SHA256 == sha }); i < 0 ||
		state.AdRefusals[i].Override == nil || state.AdRefusals[i].Override.By != "lisi" || state.AdRefusals[i].Override.Reason != reason {
		t.Fatalf("the overridden refusal: %+v", state.AdRefusals)
	}

	if code, st := submit(t, ts, adPackage(t, alice, "org.example.blocker", "1.2", nil)); code != 200 || st != "pending_review" {
		t.Fatalf("a version without the SDK: %d %s", code, st)
	}
	if q := adQueue(t, ts); len(q) != 1 || q[0].SHA256 != shaBob {
		t.Fatalf("after Alice's version went in: %+v", q)
	}

	if code, st := submit(t, ts, blocker); code != 200 || st != "pending_review" {
		t.Fatalf("the overridden package: %d %s", code, st)
	}
	var staff struct{ Reviews map[string]Pending }
	call(t, "GET", ts.URL+"/v1/admin/queue", token, nil, &staff)
	why := staff.Reviews["org.example.blocker@1.0"].Why
	if !strings.HasPrefix(why, "advertising scan overridden by lisi ("+reason+"): sdk/ads.js:1:16: pangle.io") || !strings.HasSuffix(why, "; a new app") {
		t.Fatalf("what the staff read: %q", why)
	}
	want := strings.Replace(why, "by lisi (", "by the store's staff (", 1)
	for name, at := range map[string]*httptest.Server{"": ts, " after a restart": restart()} {
		pending := pendingRead(t, at, "Alice", alice)
		if i := slices.IndexFunc(pending, func(p Pending) bool { return p.Version == "1.0" }); i < 0 || pending[i].Why != want {
			t.Errorf("what Alice reads%s: %+v, want %q", name, pending, want)
		}
	}
}

// The store keeps the newest 100 refusals.
func TestAdRefusalsBounded(t *testing.T) {
	_, ts := newServer(t)
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	for i := range 105 {
		refusedAds(t, ts, adPackage(t, alice, "org.example.blocker", fmt.Sprintf("1.%d", i), map[string]string{"sdk/ads.js": pangleJS}))
	}
	q := adQueue(t, ts)
	if len(q) != 100 {
		t.Fatalf("%d refusals kept", len(q))
	}
	if q[0].Version != "1.104" || q[99].Version != "1.5" {
		t.Fatalf("kept from %s to %s", q[99].Version, q[0].Version)
	}
}

// What the runtime review adds to why an overridden package waits, its
// developer reads too, still without the staff member's name.
func TestAdOverrideRuntimeReview(t *testing.T) {
	srv, ts := newServer(t)
	f := &fakeRuntime{verdicts: map[string]string{"1.0": appreview.Flag}, release: make(chan struct{})}
	srv.Runtime = f.review
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	asLisi(srv)
	blocker := adPackage(t, alice, "org.example.blocker", "1.0", map[string]string{"sdk/ads.js": pangleJS})
	sha, _ := refusedAds(t, ts, blocker)
	reason := "Its block list names the servers it blocks"
	if code := call(t, "POST", ts.URL+"/v1/admin/adscan-overrides", token, map[string]string{"sha256": sha, "reason": reason}, nil); code != 200 {
		t.Fatalf("override: %d", code)
	}
	if code, st := submit(t, ts, blocker); code != 200 || st != "runtime_review" {
		t.Fatalf("the overridden package: %d %s", code, st)
	}
	key := "org.example.blocker@1.0"
	srv.mu.Lock()
	why := srv.reviewing[key].Why
	srv.mu.Unlock()
	if !strings.HasPrefix(why, "advertising scan overridden by lisi ("+reason+"): sdk/ads.js:1:16: pangle.io") || !strings.HasSuffix(why, "; a new app") {
		t.Fatalf("what the staff read: %q", why)
	}
	want := strings.Replace(why, "by lisi (", "by the store's staff (", 1)
	if p := pendingRead(t, ts, "Alice", alice); len(p) != 1 || p[0].Why != want {
		t.Fatalf("under the runtime review, Alice reads %+v, want %q", p, want)
	}
	close(f.release)
	waitFor(t, srv, "the runtime review", func() bool { return srv.pending[key].Runtime != nil })
	flagged := "; runtime review: " + appreview.Flag + " (" + appreview.KindLaunchCrash + ")"
	srv.mu.Lock()
	reviewed := srv.pending[key].Why
	srv.mu.Unlock()
	if reviewed != why+flagged {
		t.Fatalf("what the staff read after the runtime review: %q", reviewed)
	}
	if p := pendingRead(t, ts, "Alice", alice); len(p) != 1 || p[0].Why != want+flagged {
		t.Fatalf("after the runtime review, Alice reads %+v, want %q", p, want+flagged)
	}
}

// A state from before developer_why has the name of the staff member who
// overrode the scan in a waiting package's why only: its developer still
// reads that the store's staff did, the staff who.
func TestAdOverrideOfAnOlderState(t *testing.T) {
	srv, ts := newServer(t)
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	asLisi(srv)
	blocker := adPackage(t, alice, "org.example.blocker", "1.0", map[string]string{"sdk/ads.js": pangleJS})
	sha, _ := refusedAds(t, ts, blocker)
	reason := "Its block list names the servers it blocks"
	if code := call(t, "POST", ts.URL+"/v1/admin/adscan-overrides", token, map[string]string{"sha256": sha, "reason": reason}, nil); code != 200 {
		t.Fatalf("override: %d", code)
	}
	if code, st := submit(t, ts, blocker); code != 200 || st != "pending_review" {
		t.Fatalf("the overridden package: %d %s", code, st)
	}
	path := filepath.Join(srv.dir, "state.json")
	raw, _ := os.ReadFile(path)
	var state map[string]json.RawMessage
	var pending map[string]map[string]any
	if json.Unmarshal(raw, &state) != nil || json.Unmarshal(state["pending"], &pending) != nil || len(pending) != 1 {
		t.Fatalf("the state: %s", raw)
	}
	for _, p := range pending {
		delete(p, "developer_why")
	}
	state["pending"], _ = json.Marshal(pending)
	raw, _ = json.Marshal(state)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	older := httptest.NewServer(New(srv.dir, srv.store, token).Routes())
	t.Cleanup(older.Close)
	var staff struct{ Reviews map[string]Pending }
	call(t, "GET", older.URL+"/v1/admin/queue", token, nil, &staff)
	why := staff.Reviews["org.example.blocker@1.0"].Why
	if !strings.HasPrefix(why, "advertising scan overridden by lisi ("+reason+"): sdk/ads.js:1:16: pangle.io") {
		t.Fatalf("what the staff read: %q", why)
	}
	want := strings.Replace(why, "by lisi (", "by the store's staff (", 1)
	if p := pendingRead(t, older, "Alice", alice); len(p) != 1 || p[0].Why != want {
		t.Fatalf("Alice reads %+v, want %q", p, want)
	}
}
