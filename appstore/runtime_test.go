package appstore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/appreview"
)

// fakeRuntime answers each review with the verdict queued for the app's
// version, after release is closed (so the test sees the submission wait).
type fakeRuntime struct {
	mu       sync.Mutex
	verdicts map[string]string
	release  chan struct{}
	paths    []string
}

func (f *fakeRuntime) review(path string) (*appreview.Report, error) {
	<-f.release
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	id, version := filepath.Base(filepath.Dir(path)), strings.TrimSuffix(filepath.Base(path), ".phoneapp")
	f.mu.Lock()
	f.paths = append(f.paths, path)
	v := f.verdicts[version]
	f.mu.Unlock()
	switch v {
	case "fail":
		return nil, errors.New("the Shell did not start")
	case appreview.Reject:
		return &appreview.Report{App: id, Version: version, Verdict: v, Reasons: []appreview.Reason{{Verdict: v, Kind: appreview.KindAds,
			Text: "contacted an advertising service", Evidence: []string{"pangolin-sdk-toutiao.com over tls on bar-t9"}}}}, nil
	case appreview.Flag:
		return &appreview.Report{App: id, Version: version, Verdict: v, Reasons: []appreview.Reason{{Verdict: v, Kind: appreview.KindLaunchCrash,
			Text: "crashed as it started", Evidence: []string{"bar-qwerty: exit status 1 at 300 ms"}}}, Network: appreview.Network{Isolation: "namespace"}}, nil
	}
	return &appreview.Report{App: id, Version: version, Verdict: appreview.Clean}, nil
}

// waitFor runs until cond holds under the server's lock, or fails.
func waitFor(t *testing.T, srv *Server, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		srv.mu.Lock()
		ok := cond()
		srv.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s: not within 10 s", what)
		}
	}
}

// With a runtime review, each submission that passes the checks waits for
// it: a rejection removes the package and keeps the evidence for the
// developer and the staff; a flag puts even an update with nothing new in
// the staff's queue with the reasons and the report; a clean update is
// published; a review that does not run is a flag; a restart picks the
// reviews up again.
func TestRuntimeReview(t *testing.T) {
	srv, ts := newServer(t)
	f := &fakeRuntime{verdicts: map[string]string{"1.0": appreview.Clean, "1.1": appreview.Clean, "1.2": appreview.Reject,
		"1.3": appreview.Flag, "1.4": "fail"}, release: make(chan struct{})}
	srv.Runtime = f.review
	dev := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	app := func(version string) []byte {
		return build(t, dev, map[string]any{"id": "org.example.todo", "name": "To-do", "version": version, "exec": "phone-app-x"})
	}
	key := func(v string) string { return "org.example.todo@" + v }

	// A new app: clean, then the staff's queue as before.
	if code, st := submit(t, ts, app("1.0")); code != 200 || st != "runtime_review" {
		t.Fatalf("1.0: %d %s", code, st)
	}
	var queue struct {
		Reviews   map[string]Pending `json:"reviews"`
		Reviewing map[string]Pending `json:"runtime_reviewing"`
		Rejected  []RuntimeRejection `json:"runtime_rejected"`
	}
	if code := call(t, "GET", ts.URL+"/v1/admin/queue", token, nil, &queue); code != 200 || len(queue.Reviewing) != 1 || len(queue.Reviews) != 0 {
		t.Fatalf("queue while reviewing: %d %+v", code, queue)
	}
	if code, _ := submit(t, ts, app("1.0")); code != 422 {
		t.Fatalf("the same version again while it is reviewed: %d", code)
	}
	close(f.release)
	waitFor(t, srv, "1.0 in the queue", func() bool { return srv.pending[key("1.0")].Runtime != nil })
	if p := srv.pending[key("1.0")]; p.Why != "a new app" || p.Runtime.Verdict != appreview.Clean {
		t.Fatalf("1.0 pending: %+v %+v", p, p.Runtime)
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/reviews/org.example.todo/1.0", token, map[string]string{}, nil); code != 200 {
		t.Fatalf("publish 1.0: %d", code)
	}

	// An update with nothing new, clean: published without the staff.
	if code, st := submit(t, ts, app("1.1")); code != 200 || st != "runtime_review" {
		t.Fatalf("1.1: %d %s", code, st)
	}
	waitFor(t, srv, "1.1 published", func() bool { return srv.catalog["org.example.todo"].Version == "1.1" })

	// Rejected: gone, with the evidence.
	submit(t, ts, app("1.2"))
	waitFor(t, srv, "1.2 rejected", func() bool { return len(srv.rejected) == 1 })
	if path, _ := srv.packagePath("org.example.todo", "1.2"); fileExists(path) {
		t.Fatal("the rejected package is still kept")
	}
	if _, ok := srv.pending[key("1.2")]; ok || srv.catalog["org.example.todo"].Version != "1.1" {
		t.Fatal("the rejected version went on")
	}
	call(t, "GET", ts.URL+"/v1/admin/queue", token, nil, &queue)
	if len(queue.Rejected) != 1 || queue.Rejected[0].Version != "1.2" || queue.Rejected[0].Runtime.Reasons[0].Kind != appreview.KindAds ||
		!strings.Contains(queue.Rejected[0].Runtime.Reasons[0].Evidence[0], "pangolin") {
		t.Fatalf("the staff's view of the rejection: %+v", queue.Rejected)
	}
	srv.mu.Lock()
	appealable := srv.refusedOf("Alice", queue.Rejected[0].SHA256)
	srv.mu.Unlock()
	if !appealable {
		t.Fatal("the rejection is not kept for Alice's appeal")
	}

	// Flagged: an update with nothing new still waits for the staff, the
	// reasons in its why, the whole report one request away.
	submit(t, ts, app("1.3"))
	waitFor(t, srv, "1.3 flagged", func() bool { return srv.pending[key("1.3")].Runtime != nil })
	p := srv.pending[key("1.3")]
	if !strings.Contains(p.Why, "runtime review: flag (crash at launch)") || p.Runtime.Report != "/v1/admin/reviews/org.example.todo/1.3/report" ||
		p.Runtime.Isolation != "namespace" {
		t.Fatalf("1.3 pending: %q %+v", p.Why, p.Runtime)
	}
	var rep appreview.Report
	if code := call(t, "GET", ts.URL+p.Runtime.Report, "", nil, nil); code != 401 {
		t.Fatalf("the report without the staff token: %d", code)
	}
	if code := call(t, "GET", ts.URL+p.Runtime.Report, token, nil, &rep); code != 200 || rep.Verdict != appreview.Flag || rep.Reasons[0].Kind != appreview.KindLaunchCrash {
		t.Fatalf("the report: %d %+v", code, rep)
	}
	if code := call(t, "GET", ts.URL+"/v1/admin/reviews/org.example.todo/1.0/report", token, nil, &rep); code != 200 || rep.Verdict != appreview.Clean {
		t.Fatalf("1.0's clean report: %d %+v", code, rep)
	}
	if code := call(t, "GET", ts.URL+"/v1/admin/reviews/org.example.todo/..%2F..%2Fstate/report", token, nil, nil); code != 404 {
		t.Fatalf("a report outside reviews/: %d", code)
	}

	// The review does not run: the staff look.
	submit(t, ts, app("1.4"))
	waitFor(t, srv, "1.4 in the queue", func() bool { return srv.pending[key("1.4")].Runtime != nil })
	if p := srv.pending[key("1.4")]; p.Runtime.Verdict != RuntimeError || !strings.Contains(p.Why, "the Shell did not start") {
		t.Fatalf("1.4: %q %+v", p.Why, p.Runtime)
	}

	// A store stopped during a review takes it up again when it starts.
	srv.mu.Lock()
	srv.reviewing[key("1.5")] = Pending{Entry: Entry{ID: "org.example.todo", Version: "1.5", Developer: "Alice"}, Why: ""}
	srv.save()
	srv.mu.Unlock()
	raw := app("1.5")
	path, _ := srv.packagePath("org.example.todo", "1.5")
	if err := WriteAtomic(path, raw); err != nil {
		t.Fatal(err)
	}
	again := New(srv.dir, srv.store, token)
	again.Runtime = f.review
	again.StartRuntime()
	waitFor(t, again, "1.5 after a restart", func() bool { return again.catalog["org.example.todo"].Version == "1.5" })
	if _, ok := again.reviewing[key("1.5")]; ok {
		t.Fatal("1.5 still waits after its review")
	}
	// Without a runtime review a store sends what was left to the staff.
	again.mu.Lock()
	again.reviewing[key("1.6")] = Pending{Entry: Entry{ID: "org.example.todo", Version: "1.6", Developer: "Alice"}}
	again.save()
	again.mu.Unlock()
	third := New(srv.dir, srv.store, token)
	third.StartRuntime()
	if p, ok := third.pending[key("1.6")]; !ok || !strings.Contains(p.Why, "the runtime review did not run") {
		t.Fatalf("1.6 without a runtime review: %+v", third.pending)
	}
	var state struct {
		Rejected []RuntimeRejection `json:"runtime_rejected"`
	}
	raw, _ = os.ReadFile(filepath.Join(srv.dir, "state.json"))
	if err := json.Unmarshal(raw, &state); err != nil || len(state.Rejected) != 1 || state.Rejected[0].Runtime.Verdict != appreview.Reject {
		t.Fatalf("the rejection is not kept: %v %+v", err, state.Rejected)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
