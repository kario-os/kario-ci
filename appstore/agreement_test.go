package appstore

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
)

// agreementV is version v of a store's developer agreement.
func agreementV(v string) *Agreement {
	sum := sha256.Sum256([]byte("The developer agreement, version " + v))
	return &Agreement{ID: "kario-store", Version: v, SHA256: hex.EncodeToString(sum[:]), URL: "https://store.example/agreement/" + v}
}

func refTo(a *Agreement) agreementRef {
	return agreementRef{ID: a.ID, Version: a.Version, SHA256: a.SHA256}
}

// agreementAnswer is a developer, or the store's error.
type agreementAnswer struct {
	Developer
	Error string `json:"error"`
}

// signedPost posts body as name, signed with key at now over msg.
func signedPost(t *testing.T, ts *httptest.Server, path, name string, key ed25519.PrivateKey, now int64, msg func(string, int64) string, body, out any) int {
	t.Helper()
	req, _ := http.NewRequest("POST", ts.URL+path, jsonBody(body))
	req.Header.Set("X-Developer", name)
	req.Header.Set("X-Time", strconv.FormatInt(now, 10))
	req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(key, []byte(msg(name, now)))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_ = json.NewDecoder(res.Body).Decode(out)
	return res.StatusCode
}

// registerAccepting registers name with pub, accepting ref, signed with
// key at now.
func registerAccepting(t *testing.T, ts *httptest.Server, name string, pub ed25519.PublicKey, key ed25519.PrivateKey, now int64, ref agreementRef) (int, agreementAnswer) {
	t.Helper()
	body := map[string]any{"name": name, "pub": b64.EncodeToString(pub), "kind": "company", "number": "91110108MA01ABCD2H", "agreement": ref}
	var a agreementAnswer
	code := signedPost(t, ts, "/v1/developers", name, key, now, ref.msg, body, &a)
	return code, a
}

// acceptAs is name accepting ref later, signed with key.
func acceptAs(t *testing.T, ts *httptest.Server, name string, key ed25519.PrivateKey, ref agreementRef) (int, agreementAnswer) {
	t.Helper()
	var a agreementAnswer
	code := signedPost(t, ts, "/v1/developer/agreement", name, key, time.Now().Unix(), ref.msg, ref, &a)
	return code, a
}

func isTrue(b *bool) bool  { return b != nil && *b }
func isFalse(b *bool) bool { return b != nil && !*b }

// A store puts a version of its developer agreement in force; a developer
// registering accepts it, signing its ID, version and digest with the key
// they register, and the store keeps the version, the digest, the time and
// the signature, which show who accepted which text when, across a restart.
// An acceptance signed with another key or at another time, of another
// version or text, or at a store without an agreement registers nobody.
// The staff see who accepted what; the same version with another text is
// refused.
func TestAgreementAtRegistration(t *testing.T) {
	srv, ts := newServer(t)
	start := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	clock := start
	srv.Clock = func() time.Time { return clock }
	v1, v2 := agreementV("1"), agreementV("2")
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now().Unix()

	if code := call(t, "GET", ts.URL+"/v1/agreement", "", nil, nil); code != 404 {
		t.Fatalf("a store without an agreement: %d", code)
	}
	if code, a := registerAccepting(t, ts, "Alice", pub, key, now, refTo(v1)); code != 404 || !strings.Contains(a.Error, "no developer agreement") {
		t.Fatalf("accepting at a store without one: %d %+v", code, a)
	}
	if err := srv.SetAgreement(v1, 30*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	inForce := *v1
	inForce.Since = "2027-01-04T09:00:00Z"
	var in agreementView
	if code := call(t, "GET", ts.URL+"/v1/agreement", "", nil, &in); code != 200 || in.Agreement != inForce || in.Due != "2027-02-03T09:00:00Z" || in.Accepted != nil {
		t.Fatalf("the agreement in force: %d %+v", code, in)
	}

	named := "the developer agreement in force is kario-store version 1 (https://store.example/agreement/1, SHA-256 " + v1.SHA256 + ")"
	for name, c := range map[string]struct {
		key  ed25519.PrivateKey
		at   int64
		ref  agreementRef
		code int
		want string
	}{
		"signed with another key": {other, now, refTo(v1), 403, "bad signature"},
		"signed an hour ago":      {key, now - 3600, refTo(v1), 403, "current time"},
		"another version":         {key, now, refTo(v2), 409, named},
		"another text":            {key, now, agreementRef{ID: v1.ID, Version: v1.Version, SHA256: v2.SHA256}, 409, named},
	} {
		if code, a := registerAccepting(t, ts, "Alice", pub, c.key, c.at, c.ref); code != c.code || !strings.Contains(a.Error, c.want) {
			t.Errorf("%s: %d %+v, want %d %q", name, code, a, c.code, c.want)
		}
	}
	srv.mu.Lock()
	n := len(srv.developers)
	srv.mu.Unlock()
	if n != 0 {
		t.Fatalf("refused acceptances registered %d developers", n)
	}

	code, a := registerAccepting(t, ts, "Alice", pub, key, now, refTo(v1))
	if code != 200 || a.Status != "pending" || len(a.Agreements) != 1 {
		t.Fatalf("Alice registers, accepting version 1: %d %+v", code, a)
	}
	got := a.Agreements[0]
	at, err := time.Parse(time.RFC3339, got.At)
	sig, _ := b64.DecodeString(got.Signature)
	if got.ID != "kario-store" || got.Version != "1" || got.SHA256 != v1.SHA256 || err != nil || at.Unix() != now ||
		!ed25519.Verify(pub, []byte(pkg.AgreementMsg("Alice", at.Unix(), got.ID, got.Version, got.SHA256)), sig) {
		t.Fatalf("the acceptance kept: %+v", got)
	}
	if code, again := registerAccepting(t, ts, "Alice", pub, key, now+1, refTo(v1)); code != 200 || len(again.Agreements) != 1 || again.Agreements[0] != got {
		t.Fatalf("accepting the same version again: %d %+v", code, again)
	}
	bobPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if code := call(t, "POST", ts.URL+"/v1/developers", "", map[string]string{"name": "Bob", "pub": b64.EncodeToString(bobPub), "kind": "company",
		"number": "91310000MA1FL0000N"}, nil); code != 200 {
		t.Fatalf("Bob registers accepting nothing: %d", code)
	}

	var staff struct {
		Agreement  *agreementView
		Versions   []Agreement
		Developers []struct {
			Name       string
			Accepted   *bool
			Agreements []Acceptance
		}
	}
	if code := call(t, "GET", ts.URL+"/v1/admin/agreement", "", nil, nil); code != 401 {
		t.Fatalf("the acceptances without the staff token: %d", code)
	}
	if code := call(t, "GET", ts.URL+"/v1/admin/agreement", token, nil, &staff); code != 200 || staff.Agreement == nil || staff.Agreement.Agreement != inForce ||
		len(staff.Versions) != 1 || staff.Versions[0] != inForce || len(staff.Developers) != 2 ||
		staff.Developers[0].Name != "Alice" || !isTrue(staff.Developers[0].Accepted) || len(staff.Developers[0].Agreements) != 1 || staff.Developers[0].Agreements[0] != got ||
		staff.Developers[1].Name != "Bob" || !isFalse(staff.Developers[1].Accepted) || len(staff.Developers[1].Agreements) != 0 {
		t.Fatalf("what the staff see: %d %+v", code, staff)
	}

	clock = start.Add(10 * 24 * time.Hour)
	restarted := New(srv.dir, srv.store, token)
	restarted.Clock = srv.Clock
	moved := *v1
	moved.URL = "https://store.example/legal/agreement-1"
	if err := restarted.SetAgreement(&moved, 30*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	rts := httptest.NewServer(restarted.Routes())
	t.Cleanup(rts.Close)
	in = agreementView{}
	if code := call(t, "GET", rts.URL+"/v1/agreement", "", nil, &in); code != 200 || in.Since != inForce.Since || in.Due != "2027-02-03T09:00:00Z" || in.URL != moved.URL {
		t.Fatalf("after a restart, at its new address: %d %+v", code, in)
	}
	restarted.mu.Lock()
	kept := restarted.developers["Alice"].Agreements
	restarted.mu.Unlock()
	if len(kept) != 1 || kept[0] != got {
		t.Fatalf("Alice's acceptance after a restart: %+v", kept)
	}
	changed := *v1
	changed.SHA256 = v2.SHA256
	if err := restarted.SetAgreement(&changed, 0); err == nil || !strings.Contains(err.Error(), "a changed text is a new version") {
		t.Fatalf("version 1 with another text: %v", err)
	}
	for name, bad := range map[string]Agreement{
		"no id":                {Version: "1", SHA256: v1.SHA256, URL: v1.URL},
		"a bar in the version": {ID: "kario-store", Version: "1|2", SHA256: v1.SHA256, URL: v1.URL},
		"a short digest":       {ID: "kario-store", Version: "3", SHA256: "abcd", URL: v1.URL},
		"no URL":               {ID: "kario-store", Version: "3", SHA256: v1.SHA256},
		"a path for a URL":     {ID: "kario-store", Version: "3", SHA256: v1.SHA256, URL: "/agreement/3"},
	} {
		if err := restarted.SetAgreement(&bad, 0); err == nil {
			t.Errorf("%s: put in force", name)
		}
	}
	if err := restarted.SetAgreement(v2, -time.Hour); err == nil {
		t.Errorf("a negative transition taken")
	}
}

// Once a version has been in force for the transition, the store takes no
// submission from a developer who has not accepted it, saying which version
// and where to read it; in the transition it takes it with a warning. The
// developer accepts it later, signed, and submits again; a new version
// starts a new transition. A store without an agreement asks for nothing.
func TestAgreementRequired(t *testing.T) {
	srv, ts := newServer(t)
	clock := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC)
	srv.Clock = func() time.Time { return clock }
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	app := func(version string) []byte {
		return build(t, alice, map[string]any{"id": "org.example.todo", "name": "To-do", "version": version, "exec": "phone-app-x"})
	}
	type result struct{ Status, Warning, Error string }
	send := func(version string) (int, result) {
		t.Helper()
		var r result
		code := call(t, "POST", ts.URL+"/v1/submissions", "", app(version), &r)
		return code, r
	}
	state := func() *agreementView {
		t.Helper()
		var st struct{ Agreement *agreementView }
		if code := devState(t, ts, "Alice", alice.Key, &st); code != 200 {
			t.Fatalf("Alice's state: %d", code)
		}
		return st.Agreement
	}

	if code, r := send("1.0"); code != 200 || r.Status != "pending_review" || r.Warning != "" || state() != nil {
		t.Fatalf("a store without an agreement: %d %+v", code, r)
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.todo/1.0", token, map[string]string{}, nil); code != 200 {
		t.Fatalf("review: %d", code)
	}
	v1 := agreementV("1")
	if err := srv.SetAgreement(v1, 72*time.Hour); err != nil {
		t.Fatal(err)
	}
	named := "kario-store version 1 (https://store.example/agreement/1, SHA-256 " + v1.SHA256 + ")"
	if code, r := send("1.1"); code != 200 || r.Status != "published" ||
		r.Warning != "developer agreement: from 2027-01-07T09:00:00Z this store takes submissions and product changes only from developers who accepted "+named+
			" (POST /v1/developer/agreement, kario accept)" {
		t.Fatalf("in the transition: %d %+v", code, r)
	}
	clock = clock.Add(72 * time.Hour)
	refused := "developer agreement: accept " + named + ", which this store requires since 2027-01-07T09:00:00Z of a developer who submits or changes products"
	if code, r := send("1.2"); code != 422 || !strings.HasPrefix(r.Error, refused) {
		t.Fatalf("after the transition: %d %+v", code, r)
	}
	if in := state(); in == nil || in.Version != "1" || in.Due != "2027-01-07T09:00:00Z" || !isFalse(in.Accepted) {
		t.Fatalf("what Alice reads: %+v", in)
	}

	_, mallory, _ := ed25519.GenerateKey(rand.Reader)
	if code, _ := acceptAs(t, ts, "Alice", mallory, refTo(v1)); code != 403 {
		t.Fatalf("accepted for Alice with another key: %d", code)
	}
	if code, a := acceptAs(t, ts, "Alice", alice.Key, refTo(agreementV("2"))); code != 409 || !strings.Contains(a.Error, named) {
		t.Fatalf("accepting a version not in force: %d %+v", code, a)
	}
	if code, _ := send("1.2"); code != 422 {
		t.Fatalf("after refused acceptances: %d", code)
	}
	if code, a := acceptAs(t, ts, "Alice", alice.Key, refTo(v1)); code != 200 || len(a.Agreements) != 1 || a.Agreements[0].Version != "1" {
		t.Fatalf("Alice accepts version 1: %d %+v", code, a)
	}
	if code, r := send("1.2"); code != 200 || r.Status != "published" || r.Warning != "" || !isTrue(state().Accepted) {
		t.Fatalf("once accepted: %d %+v", code, r)
	}

	v2 := agreementV("2")
	if err := srv.SetAgreement(v2, 72*time.Hour); err != nil {
		t.Fatal(err)
	}
	if code, r := send("1.3"); code != 200 || !strings.Contains(r.Warning, "from 2027-01-10T09:00:00Z") || !strings.Contains(r.Warning, "kario-store version 2") {
		t.Fatalf("version 2 in its transition: %d %+v", code, r)
	}
	clock = clock.Add(73 * time.Hour)
	if code, r := send("1.4"); code != 422 || !strings.Contains(r.Error, "accept kario-store version 2") {
		t.Fatalf("version 1 accepted, version 2 required: %d %+v", code, r)
	}
	if code, a := acceptAs(t, ts, "Alice", alice.Key, refTo(v2)); code != 200 || len(a.Agreements) != 2 || a.Agreements[1].Version != "2" {
		t.Fatalf("Alice accepts version 2: %d %+v", code, a)
	}
	if code, r := send("1.4"); code != 200 || r.Warning != "" {
		t.Fatalf("version 2 accepted: %d %+v", code, r)
	}

	if err := srv.SetAgreement(nil, 0); err != nil {
		t.Fatal(err)
	}
	bob := developer(t, ts, "Bob", "91310000MA1FL0000N")
	if code, st := submit(t, ts, build(t, bob, map[string]any{"id": "org.example.notes", "name": "Notes", "version": "1.0", "exec": "phone-app-x"})); code != 200 || st != "pending_review" {
		t.Fatalf("no agreement any more: %d %s", code, st)
	}
	if code, _ := acceptAs(t, ts, "Bob", bob.Key, refTo(v2)); code != 404 {
		t.Fatalf("accepting at a store without an agreement: %d", code)
	}
}

// A developer who has not accepted the agreement in force changes their
// app's products in the transition, not after it, until they accept it.
func TestAgreementProducts(t *testing.T) {
	f := newBuyFixture(t)
	v1 := agreementV("1")
	if err := f.srv.SetAgreement(v1, time.Hour); err != nil {
		t.Fatal(err)
	}
	price := func(fen int64) licence.Product {
		return licence.Product{App: paidApp, Kind: licence.KindApp, Price: fen}
	}
	f.products(t, paidApp, "Alice", f.dev, 200, price(800))
	f.clock = f.clock.Add(time.Hour)
	f.products(t, paidApp, "Alice", f.dev, 403, price(900))
	if code, _ := acceptAs(t, f.ts, "Alice", f.dev.Key, refTo(v1)); code != 200 {
		t.Fatalf("Alice accepts: %d", code)
	}
	f.products(t, paidApp, "Alice", f.dev, 200, price(900))
}
