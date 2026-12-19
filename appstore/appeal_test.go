package appstore

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/appreview"
	"github.com/kario-os/kario/pkg"
)

// fileAppeal sends an appeal as name, signed with key over body (over
// signText instead when given).
func fileAppeal(t *testing.T, ts *httptest.Server, name string, key ed25519.PrivateKey, body map[string]string, signText ...string) (int, Appeal) {
	t.Helper()
	text := body["text"]
	if len(signText) > 0 {
		text = signText[0]
	}
	now := time.Now().Unix()
	req, _ := http.NewRequest("POST", ts.URL+"/v1/developer/appeals", jsonBody(body))
	req.Header.Set("X-Developer", name)
	req.Header.Set("X-Time", strconv.FormatInt(now, 10))
	req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(key, []byte(pkg.AppealMsg(name, now, body["kind"], body["app"]+body["sha256"], text)))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var a Appeal
	_ = json.NewDecoder(res.Body).Decode(&a)
	return res.StatusCode, a
}

// devState is GET /v1/developer as name.
func devState(t *testing.T, ts *httptest.Server, name string, key ed25519.PrivateKey, out any) int {
	t.Helper()
	now := time.Now().Unix()
	req, _ := http.NewRequest("GET", ts.URL+"/v1/developer", nil)
	req.Header.Set("X-Developer", name)
	req.Header.Set("X-Time", strconv.FormatInt(now, 10))
	req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(key, []byte(DevReadMsg(name, now)))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_ = json.NewDecoder(res.Body).Decode(out)
	return res.StatusCode
}

// signedRevocations is GET /v1/revocations, verified.
func signedRevocations(t *testing.T, srv *Server, ts *httptest.Server) *pkg.Revocations {
	t.Helper()
	res, err := http.Get(ts.URL + "/v1/revocations")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	l, err := pkg.VerifyRevocations(raw, srv.store.Roots())
	if err != nil {
		t.Fatalf("revocations: %v", err)
	}
	return l
}

// Developers appeal a refused submission of theirs (by the package's
// digest, the store keeping whose packages it refused), a takedown of
// their own app or their account's suspension, signed like a rollout; the
// staff see the open appeals in the queue and answer each once with a
// decision and a reason, audited; each developer reads their own appeals
// and the answers, and the takedowns of their apps. Another's refusal, a
// digest the store refused nothing of, a takedown kept without whose app
// it was and a developer not verified yet are refused.
func TestAppeals(t *testing.T) {
	srv, ts := newServer(t)
	var audit []string
	srv.Audit = func(_ *http.Request, action, detail string) { audit = append(audit, action+" "+detail) }
	alice, bob := developer(t, ts, "Alice", "91110108MA01ABCD2H"), developer(t, ts, "Bob", "91310000MA1FL0000N")
	if code, _ := submit(t, ts, build(t, alice, map[string]any{"id": "org.example.todo", "name": "To-do", "version": "1.0", "exec": "phone-app-x"})); code != 200 {
		t.Fatal(code)
	}
	call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.todo/1.0", token, map[string]string{}, nil)
	call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.todo", token, map[string]string{"reason": "Carries an advertising SDK"}, nil)
	notes := build(t, alice, map[string]any{"id": "org.example.notes", "name": "Notes", "version": "1.0", "exec": "phone-app-x"})
	if code, st := submit(t, ts, notes); code != 200 || st != "pending_review" {
		t.Fatalf("Notes: %d %s", code, st)
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.notes/1.0", token, map[string]string{"reject": "It crashes at start"}, nil); code != 200 {
		t.Fatalf("Notes refused: %d", code)
	}
	sum := sha256.Sum256(notes)
	digest := hex.EncodeToString(sum[:])
	_, carol, _ := ed25519.GenerateKey(rand.Reader)
	reg := map[string]string{"name": "Carol", "pub": b64.EncodeToString(carol.Public().(ed25519.PublicKey)), "kind": "company", "number": "91110108MA01ABCD2H"}
	if code := call(t, "POST", ts.URL+"/v1/developers", "", reg, nil); code != 200 {
		t.Fatalf("Carol registers: %d", code)
	}
	srv.mu.Lock()
	srv.revoked = append(srv.revoked, takenDown{Revoked: pkg.Revoked{App: "org.example.old", Reason: "Malware", At: 5}})
	srv.mu.Unlock()

	text := "The scan matched the block list my content blocker ships with."
	refusal := map[string]string{"kind": AppealRefusal, "sha256": strings.ToUpper(digest), "text": text}
	madeUp := map[string]string{"kind": AppealRefusal, "sha256": strings.Repeat("ab", 32), "text": text}
	takedown := map[string]string{"kind": AppealTakedown, "app": "org.example.todo", "text": text}
	suspension := map[string]string{"kind": AppealSuspension, "text": text}
	for name, c := range map[string]struct {
		as   string
		key  ed25519.PrivateKey
		body map[string]string
		sign []string
		want int
	}{
		"another kind":             {"Alice", alice.Key, map[string]string{"kind": "price", "text": text}, nil, 400},
		"a refusal without digest": {"Alice", alice.Key, map[string]string{"kind": AppealRefusal, "sha256": "ab", "text": text}, nil, 400},
		"a refusal naming an app":  {"Alice", alice.Key, map[string]string{"kind": AppealRefusal, "sha256": digest, "app": "org.example.todo", "text": text}, nil, 400},
		"a suspension with an app": {"Alice", alice.Key, map[string]string{"kind": AppealSuspension, "app": "org.example.todo", "text": text}, nil, 400},
		"a short text":             {"Alice", alice.Key, map[string]string{"kind": AppealRefusal, "sha256": digest, "text": " too short "}, nil, 400},
		"a long text":              {"Alice", alice.Key, map[string]string{"kind": AppealRefusal, "sha256": digest, "text": strings.Repeat("x", 2001)}, nil, 400},
		"an app not taken down":    {"Alice", alice.Key, map[string]string{"kind": AppealTakedown, "app": "org.example.none", "text": text}, nil, 404},
		"another's takedown":       {"Bob", bob.Key, takedown, nil, 403},
		"a takedown of no one's":   {"Alice", alice.Key, map[string]string{"kind": AppealTakedown, "app": "org.example.old", "text": text}, nil, 403},
		"another's refusal":        {"Bob", bob.Key, refusal, nil, 404},
		"a refusal never made":     {"Alice", alice.Key, madeUp, nil, 404},
		"not verified yet":         {"Carol", carol, madeUp, nil, 403},
		"not suspended":            {"Alice", alice.Key, suspension, nil, 409},
		"Bob's key":                {"Alice", bob.Key, refusal, nil, 403},
		"signed another text":      {"Alice", alice.Key, refusal, []string{"Something else entirely."}, 403},
	} {
		if code, _ := fileAppeal(t, ts, c.as, c.key, c.body, c.sign...); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	if len(srv.appeals) != 0 {
		t.Fatalf("kept: %+v", srv.appeals)
	}

	code, first := fileAppeal(t, ts, "Alice", alice.Key, refusal)
	if code != 200 || first.ID == "" || first.Developer != "Alice" || first.SHA256 != digest || first.Text != text || first.Decision != "" {
		t.Fatalf("a refusal: %d %+v", code, first)
	}
	if code, _ := fileAppeal(t, ts, "Alice", alice.Key, refusal); code != 409 {
		t.Fatalf("the same again while open: %d", code)
	}
	long := map[string]string{"kind": AppealTakedown, "app": "org.example.todo", "text": strings.Repeat("\u4e00", maxAppealText)}
	code, down := fileAppeal(t, ts, "Alice", alice.Key, long)
	if code != 200 || down.App != "org.example.todo" {
		t.Fatalf("the takedown, %d characters: %d %+v", maxAppealText, code, down)
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/developers/Bob", token, map[string]string{"reject": "Ships advertising SDKs again and again"}, nil); code != 200 {
		t.Fatal(code)
	}
	if code, a := fileAppeal(t, ts, "Bob", bob.Key, suspension); code != 200 || a.Kind != AppealSuspension || a.App != "" || a.SHA256 != "" {
		t.Fatalf("the suspension: %d %+v", code, a)
	}
	srv.mu.Lock()
	for i := 2; i <= maxOpenAppeals; i++ {
		srv.keepRefusal("Alice", fmt.Sprintf("%064x", i), "org.example.notes", fmt.Sprintf("0.%d", i))
	}
	srv.mu.Unlock()
	for i := 2; i < maxOpenAppeals; i++ {
		if code, _ := fileAppeal(t, ts, "Alice", alice.Key, map[string]string{"kind": AppealRefusal, "sha256": fmt.Sprintf("%064x", i), "text": text}); code != 200 {
			t.Fatalf("appeal %d: %d", i+1, code)
		}
	}
	if code, _ := fileAppeal(t, ts, "Alice", alice.Key, map[string]string{"kind": AppealRefusal, "sha256": fmt.Sprintf("%064x", maxOpenAppeals), "text": text}); code != 429 {
		t.Fatalf("appeal %d open: %d", maxOpenAppeals+1, code)
	}

	queue := func() []Appeal {
		t.Helper()
		var q struct{ Appeals []Appeal }
		if code := call(t, "GET", ts.URL+"/v1/admin/queue", token, nil, &q); code != 200 {
			t.Fatal(code)
		}
		return q.Appeals
	}
	if q := queue(); len(q) != maxOpenAppeals+1 || q[0].ID != first.ID || q[1].ID != down.ID {
		t.Fatalf("the queue: %+v", q)
	}
	answer := func(auth, id, decision, reason string) (int, Appeal) {
		var a Appeal
		code := call(t, "POST", ts.URL+"/v1/admin/appeals/"+id, auth, map[string]string{"decision": decision, "reason": reason}, &a)
		return code, a
	}
	why := "The SDK is gone from 1.1; the takedown is withdrawn."
	for name, c := range map[string]struct {
		auth, id, decision, reason string
		want                       int
	}{
		"no token":        {"", down.ID, AppealUpheld, why, 401},
		"another answer":  {token, down.ID, "maybe", why, 400},
		"a short reason":  {token, down.ID, AppealUpheld, "ok", 400},
		"no such appeal":  {token, "0000", AppealUpheld, why, 404},
		"a long reason":   {token, down.ID, AppealDismissed, strings.Repeat("x", maxAppealText+1), 400},
		"an empty reason": {token, down.ID, AppealDismissed, "   ", 400},
	} {
		if code, _ := answer(c.auth, c.id, c.decision, c.reason); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	code, got := answer(token, down.ID, AppealUpheld, why)
	if code != 200 || got.Decision != AppealUpheld || got.Answer != why || got.By != "staff" || got.Answered == "" {
		t.Fatalf("the answer: %d %+v", code, got)
	}
	if code, _ := answer(token, down.ID, AppealDismissed, why); code != 409 {
		t.Fatalf("answered twice: %d", code)
	}
	if want := "appeal " + down.ID + " upheld takedown of Alice org.example.todo: " + why; !slices.Contains(audit, want) {
		t.Fatalf("the audit %q, want %q", audit, want)
	}
	if q := queue(); len(q) != maxOpenAppeals || slices.ContainsFunc(q, func(a Appeal) bool { return a.ID == down.ID }) {
		t.Fatalf("the queue after the answer: %+v", q)
	}

	var st struct {
		Appeals   []Appeal
		TakenDown []pkg.Revoked `json:"taken_down"`
	}
	if code := devState(t, ts, "Alice", alice.Key, &st); code != 200 || len(st.Appeals) != maxOpenAppeals ||
		len(st.TakenDown) != 1 || st.TakenDown[0].Reason != "Carries an advertising SDK" {
		t.Fatalf("Alice's state: %d %+v", code, st)
	}
	i := slices.IndexFunc(st.Appeals, func(a Appeal) bool { return a.ID == down.ID })
	if i < 0 || st.Appeals[i].Decision != AppealUpheld || st.Appeals[i].Answer != why || st.Appeals[i].By != "" {
		t.Fatalf("Alice's answer: %+v", st.Appeals)
	}
	st.Appeals, st.TakenDown = nil, nil
	if code := devState(t, ts, "Bob", bob.Key, &st); code != 200 || len(st.Appeals) != 1 || st.Appeals[0].Developer != "Bob" || len(st.TakenDown) != 0 {
		t.Fatalf("Bob's state: %d %+v", code, st)
	}

	again := New(srv.dir, srv.store, token)
	if len(again.appeals) != maxOpenAppeals+1 || len(again.openAppeals()) != maxOpenAppeals ||
		!slices.ContainsFunc(again.appeals, func(a Appeal) bool { return a.ID == down.ID && a.By == "staff" }) {
		t.Fatalf("restarted: %+v", again.appeals)
	}
	if !again.refusedOf("Alice", digest) || again.refusedOf("Bob", digest) {
		t.Fatal("the refusals did not survive a restart as they were")
	}
}

// The state of a store from before it kept the refusals takes them from
// the scan's and the runtime review's it kept, so their developers can
// still appeal them.
func TestRefusalsOfAnOlderState(t *testing.T) {
	srv, _ := newServer(t)
	ads, slow := strings.Repeat("a", 64), strings.Repeat("b", 64)
	srv.mu.Lock()
	srv.adRefusals = []AdRefusal{{SHA256: ads, App: "org.example.ads", Version: "1.0", Developer: "Alice"}}
	srv.rejected = []RuntimeRejection{{Entry: Entry{ID: "org.example.slow", Version: "2.0", Developer: "Bob", SHA256: slow}}}
	srv.refusals = nil
	srv.save()
	srv.mu.Unlock()
	again := New(srv.dir, srv.store, token)
	if !again.refusedOf("Alice", ads) || !again.refusedOf("Bob", slow) || again.refusedOf("Bob", ads) {
		t.Fatal("the scan's and the runtime review's refusals were not taken from the older state")
	}
}

// A takedown withdrawn: the app leaves the revocation list for its
// withdrawn takedowns, in a list issued later, goes back into the
// catalogue as it was and takes its developer's updates again; only the
// staff withdraw, with a reason, audited. Taken down again, it is no
// longer among the withdrawn. A takedown kept from before entries were is
// withdrawn without one.
func TestWithdrawTakedown(t *testing.T) {
	srv, ts := newServer(t)
	var audit []string
	srv.Audit = func(_ *http.Request, action, detail string) { audit = append(audit, action+" "+detail) }
	alice, bob := developer(t, ts, "Alice", "91110108MA01ABCD2H"), developer(t, ts, "Bob", "91310000MA1FL0000N")
	app := func(dev pkg.Developer, version string) []byte {
		return build(t, dev, map[string]any{"id": "org.example.todo", "name": "To-do", "version": version, "exec": "phone-app-x"})
	}
	if code, _ := submit(t, ts, app(alice, "1.0")); code != 200 {
		t.Fatal(code)
	}
	call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.todo/1.0", token, map[string]string{}, nil)
	withdraw := func(auth, id, reason string) int {
		return call(t, "POST", ts.URL+"/v1/admin/takedowns/"+id+"/withdraw", auth, map[string]string{"reason": reason}, nil)
	}
	if code := withdraw(token, "org.example.todo", "Appeal upheld"); code != 404 {
		t.Fatalf("withdrew what was not taken down: %d", code)
	}
	call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.todo", token, map[string]string{"reason": "Carries an advertising SDK"}, nil)
	down := signedRevocations(t, srv, ts)
	if len(down.Revoked) != 1 || len(down.Restored) != 0 {
		t.Fatalf("taken down: %+v", down)
	}
	for name, c := range map[string]struct {
		auth, reason string
		want         int
	}{
		"no token":      {"", "Appeal upheld", 401},
		"no reason":     {token, "  ", 400},
		"a long reason": {token, strings.Repeat("x", 501), 400},
	} {
		if code := withdraw(c.auth, "org.example.todo", c.reason); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	reason := "Appeal upheld: the scan matched a content blocker's list"
	var out struct {
		Status   string
		Relisted bool
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.todo/withdraw", token, map[string]string{"reason": reason}, &out); code != 200 || out.Status != "restored" || !out.Relisted {
		t.Fatalf("withdraw: %d %+v", code, out)
	}
	back := signedRevocations(t, srv, ts)
	want := pkg.Restored{App: "org.example.todo", Reason: reason, At: back.Issued, Revoked: down.Revoked[0].At}
	if len(back.Revoked) != 0 || len(back.Restored) != 1 || back.Restored[0] != want || back.Issued <= down.Issued {
		t.Fatalf("withdrawn: %+v, want %+v after %d", back, want, down.Issued)
	}
	if e, ok := srv.catalog["org.example.todo"]; !ok || e.Version != "1.0" || e.Developer != "Alice" {
		t.Fatalf("not in the catalogue again: %+v", e)
	}
	if !slices.Contains(audit, "restore org.example.todo: "+reason) {
		t.Fatalf("the audit: %q", audit)
	}
	if code := withdraw(token, "org.example.todo", reason); code != 404 {
		t.Fatalf("withdrawn twice: %d", code)
	}
	if code, _ := submit(t, ts, app(bob, "2.0")); code != 422 {
		t.Fatalf("another developer took the ID: %d", code)
	}
	if code, st := submit(t, ts, app(alice, "1.1")); code != 200 || st != "published" {
		t.Fatalf("an update: %d %s", code, st)
	}
	if l := New(srv.dir, srv.store, token).revocationList(); len(l.Revoked) != 0 || len(l.Restored) != 1 || l.Issued != back.Issued {
		t.Fatalf("restarted: %+v", l)
	}

	call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.todo", token, map[string]string{"reason": "Carries it again"}, nil)
	if l := signedRevocations(t, srv, ts); len(l.Revoked) != 1 || len(l.Restored) != 0 || l.Issued <= back.Issued {
		t.Fatalf("taken down again: %+v", l)
	}
	if code, _ := submit(t, ts, app(alice, "1.2")); code != 422 {
		t.Fatalf("an update of an app taken down again: %d", code)
	}

	srv.mu.Lock()
	srv.revoked = append(srv.revoked, takenDown{Revoked: pkg.Revoked{App: "org.example.old", Reason: "Malware", At: 5}})
	srv.mu.Unlock()
	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.old/withdraw", token, map[string]string{"reason": "A mistake"}, &out); code != 200 || out.Relisted {
		t.Fatalf("an old takedown: %d %+v", code, out)
	}
	if _, ok := srv.catalog["org.example.old"]; ok {
		t.Fatal("an entry made up")
	}
}

// A takedown refuses the app's submissions waiting for the staff, with its
// reason, audited, so that approving one cannot put the app back in the
// catalogue while phones refuse it; a submission of an app on the
// revocation list that is in the queue anyway (a store's state from before)
// is not approved either. The package of a version the withdrawal lists
// again stays. Withdrawn, the app takes its developer's submissions again.
func TestTakedownRefusesWaitingSubmissions(t *testing.T) {
	srv, ts := newServer(t)
	var audit []string
	srv.Audit = func(_ *http.Request, action, detail string) { audit = append(audit, action+" "+detail) }
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	camera := map[string]any{"permissions": []string{"camera"}, "purposes": map[string]string{"camera": "Scan a list's barcode"}}
	app := func(version string, extra map[string]any, files ...string) []byte {
		m := map[string]any{"id": "org.example.todo", "name": "To-do", "version": version, "exec": "phone-app-x"}
		maps.Copy(m, extra)
		return build(t, alice, m, files...)
	}
	approve := func(version string, out any) int {
		return call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.todo/"+version, token, map[string]string{}, out)
	}
	path := func(version string) string {
		p, _ := srv.packagePath("org.example.todo", version)
		return p
	}
	if code, _ := submit(t, ts, app("1.0", nil)); code != 200 || approve("1.0", nil) != 200 {
		t.Fatal(code)
	}
	if code, st := submit(t, ts, app("1.1", camera)); code != 200 || st != "pending_review" {
		t.Fatalf("1.1: %d %s", code, st)
	}
	// 1.2 waits for its review and, sent again without the camera, is out;
	// an older store kept its waiting entry beside it.
	if code, st := submit(t, ts, app("1.2", camera)); code != 200 || st != "pending_review" {
		t.Fatalf("1.2: %d %s", code, st)
	}
	if code, st := submit(t, ts, app("1.2", nil, "notes.txt")); code != 200 || st != "published" {
		t.Fatalf("1.2 again: %d %s", code, st)
	}
	srv.mu.Lock()
	srv.pending["org.example.todo@1.2"] = Pending{Entry: Entry{ID: "org.example.todo", Version: "1.2", Developer: "Alice"}, Why: "asks for the new permission camera"}
	srv.mu.Unlock()

	reason := "Carries an advertising SDK"
	var down struct {
		Status  string
		Refused []string
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.todo", token, map[string]string{"reason": reason}, &down); code != 200 {
		t.Fatalf("takedown: %d", code)
	}
	if code := approve("1.1", nil); code == 200 || srv.catalog["org.example.todo"].Version != "" {
		t.Fatalf("approved after the takedown: %d, in the catalogue %+v", code, srv.catalog["org.example.todo"])
	}
	if down.Status != "revoked" || !slices.Equal(down.Refused, []string{"org.example.todo@1.1", "org.example.todo@1.2"}) {
		t.Fatalf("the takedown's answer: %+v", down)
	}
	for _, v := range []string{"1.1", "1.2"} {
		if want := "review org.example.todo@" + v + " rejected: taken down: " + reason; !slices.Contains(audit, want) {
			t.Errorf("the audit %q, want %q", audit, want)
		}
	}
	if len(srv.pending) != 0 || fileExists(path("1.1")) || !fileExists(path("1.2")) {
		t.Fatalf("waiting %+v; 1.1's package kept %v, 1.2's %v", srv.pending, fileExists(path("1.1")), fileExists(path("1.2")))
	}
	var st struct{ Pending []Pending }
	if code := devState(t, ts, "Alice", alice.Key, &st); code != 200 || len(st.Pending) != 0 {
		t.Fatalf("Alice's state: %d %+v", code, st)
	}

	srv.mu.Lock()
	srv.pending["org.example.todo@1.3"] = Pending{Entry: Entry{ID: "org.example.todo", Version: "1.3", Developer: "Alice"}, Why: "asks for the new permission camera"}
	srv.mu.Unlock()
	if err := WriteAtomic(path("1.3"), app("1.3", camera)); err != nil {
		t.Fatal(err)
	}
	var refusal struct{ Error string }
	if code := approve("1.3", &refusal); code != 409 || !strings.Contains(refusal.Error, "taken down ("+reason+")") {
		t.Fatalf("approved in the queue from before: %d %q", code, refusal.Error)
	}
	if _, ok := srv.catalog["org.example.todo"]; ok || len(srv.pending) != 0 || fileExists(path("1.3")) ||
		!slices.Contains(audit, "review org.example.todo@1.3 rejected: taken down: "+reason) {
		t.Fatalf("after the refusal: catalogue %+v, waiting %+v, the audit %q", srv.catalog, srv.pending, audit)
	}

	var back struct{ Relisted bool }
	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.todo/withdraw", token, map[string]string{"reason": "Appeal upheld"}, &back); code != 200 || !back.Relisted {
		t.Fatalf("withdraw: %d %+v", code, back)
	}
	res, err := http.Get(ts.URL + "/v1/packages/org.example.todo/1.2")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("the relisted version's package: %d", res.StatusCode)
	}
	if code, st := submit(t, ts, app("1.3", camera)); code != 200 || st != "pending_review" {
		t.Fatalf("1.3 after the withdrawal: %d %s", code, st)
	}
	if code := approve("1.3", nil); code != 200 || srv.catalog["org.example.todo"].Version != "1.3" {
		t.Fatalf("1.3 approved: %d %+v", code, srv.catalog["org.example.todo"])
	}
}

// A takedown refuses the app's submission under the runtime review too:
// the verdict, when it comes, publishes nothing, nor decides for the same
// version sent again once the takedown is withdrawn, which has a review of
// its own. A review a store left unfinished, of an app taken down since,
// sends the submission to the staff instead of the catalogue.
func TestTakedownRefusesRuntimeReview(t *testing.T) {
	srv, ts := newServer(t)
	var audit []string
	srv.Audit = func(_ *http.Request, action, detail string) { audit = append(audit, action+" "+detail) }
	alice := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	app := func(version string, files ...string) []byte {
		return build(t, alice, map[string]any{"id": "org.example.todo", "name": "To-do", "version": version, "exec": "phone-app-x"}, files...)
	}
	if code, _ := submit(t, ts, app("1.0")); code != 200 || call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.todo/1.0", token, map[string]string{}, nil) != 200 {
		t.Fatal(code)
	}
	gate := make(chan struct{})
	var mu sync.Mutex
	verdicts := []string{appreview.Clean, appreview.Flag}
	srv.mu.Lock()
	srv.Runtime = func(string) (*appreview.Report, error) {
		<-gate
		mu.Lock()
		defer mu.Unlock()
		v := verdicts[0]
		verdicts = verdicts[1:]
		return &appreview.Report{Verdict: v}, nil
	}
	srv.mu.Unlock()
	key := "org.example.todo@1.1"
	if code, st := submit(t, ts, app("1.1")); code != 200 || st != "runtime_review" {
		t.Fatalf("1.1: %d %s", code, st)
	}

	reason := "Carries an advertising SDK"
	var down struct{ Refused []string }
	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.todo", token, map[string]string{"reason": reason}, &down); code != 200 {
		t.Fatalf("takedown: %d", code)
	}
	srv.mu.Lock()
	_, waiting := srv.reviewing[key]
	srv.mu.Unlock()
	if waiting {
		t.Fatal("1.1 is under the runtime review still, whose clean verdict publishes it")
	}
	if !slices.Equal(down.Refused, []string{key}) || !slices.Contains(audit, "review "+key+" rejected: taken down: "+reason) {
		t.Fatalf("the takedown's answer %+v, the audit %q", down, audit)
	}

	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.todo/withdraw", token, map[string]string{"reason": "Appeal upheld"}, nil); code != 200 {
		t.Fatalf("withdraw: %d", code)
	}
	if code, st := submit(t, ts, app("1.1", "notes.txt")); code != 200 || st != "runtime_review" {
		t.Fatalf("1.1 sent again: %d %s", code, st)
	}
	gate <- struct{}{} // the review of the package refused: clean
	gate <- struct{}{} // of the one sent again: flagged
	waitFor(t, srv, "1.1 sent again in the staff's queue", func() bool { return srv.pending[key].Runtime != nil })
	srv.mu.Lock()
	p, e := srv.pending[key], srv.catalog["org.example.todo"]
	srv.mu.Unlock()
	if p.Runtime.Verdict != appreview.Flag || e.Version != "1.0" {
		t.Fatalf("1.1 sent again: %+v, the catalogue's %s", p.Runtime, e.Version)
	}

	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/org.example.todo", token, map[string]string{"reason": reason}, nil); code != 200 {
		t.Fatalf("taken down again: %d", code)
	}
	left := "org.example.todo@1.2"
	srv.mu.Lock()
	srv.reviewing[left] = Pending{Entry: Entry{ID: "org.example.todo", Version: "1.2", Developer: "Alice"}}
	srv.save()
	srv.mu.Unlock()
	path, _ := srv.packagePath("org.example.todo", "1.2")
	if err := WriteAtomic(path, app("1.2")); err != nil {
		t.Fatal(err)
	}
	again := New(srv.dir, srv.store, token)
	again.Runtime = func(string) (*appreview.Report, error) { return &appreview.Report{Verdict: appreview.Clean}, nil }
	again.StartRuntime()
	waitFor(t, again, "1.2 after a restart", func() bool { return again.pending[left].Runtime != nil })
	if p := again.pending[left]; p.Why != "the app is taken down: "+reason || len(again.catalog) != 0 {
		t.Fatalf("1.2 after a restart: %q, the catalogue %+v", p.Why, again.catalog)
	}
}
