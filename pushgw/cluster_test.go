package pushgw

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
)

type node struct {
	g   *Gateway
	srv *httptest.Server
}

// start runs an instance whose URL goes in its own addr file, peered with
// the others' files.
func start(t *testing.T, dir, name string, peers ...string) *node {
	t.Helper()
	return startWith(t, &http.Client{Timeout: 5 * time.Second}, dir, name, peers...)
}

func startWith(t *testing.T, client *http.Client, dir, name string, peers ...string) *node {
	t.Helper()
	g := &Gateway{devices: map[string]*device{}, heartbeat: time.Second, node: name}
	var files []string
	for _, p := range peers {
		files = append(files, filepath.Join(dir, p+".addr"))
	}
	// In phone-pushgw's order: a peer that found the file before Join
	// returned would be served while Join still sets the gateway up.
	g.Join([]byte("0123456789abcdef0123456789abcdef"), client, files)
	n := &node{g: g, srv: httptest.NewServer(g.Routes())}
	t.Cleanup(n.srv.Close)
	if err := os.WriteFile(filepath.Join(dir, name+".addr"), []byte(n.srv.URL+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return n
}

// heldOps keeps an instance's operations from its peers until release is
// closed; posted then gets a value for each batch a peer has applied.
type heldOps struct {
	release chan struct{}
	posted  chan struct{}
}

func (h *heldOps) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/v1/peer/ops" {
		return http.DefaultTransport.RoundTrip(r)
	}
	<-h.release
	resp, err := http.DefaultTransport.RoundTrip(r)
	select {
	case h.posted <- struct{}{}:
	default:
	}
	return resp, err
}

// connectAt holds the device's connection to an instance and returns, once
// the instance said hello, the messages it delivers.
func connectAt(t *testing.T, url, dev string) <-chan push.Message {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"device": dev, "secret": "0123456789abcdef"})
	resp, err := http.Post(url+"/v1/device/connect", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() {
		t.Fatalf("connect: %s, no hello", resp.Status)
	}
	msgs := make(chan push.Message, 16)
	go func() {
		for sc.Scan() {
			var l line
			if json.Unmarshal(sc.Bytes(), &l) == nil && l.T == "msg" {
				msgs <- *l.Msg
			}
		}
	}()
	return msgs
}

func queuedFor(g *Gateway, dev, app string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	if d := g.devices[dev]; d != nil {
		for _, m := range d.Queue {
			if m.App == app {
				n++
			}
		}
	}
	return n
}

func post(t *testing.T, url string, body, out any) int {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("%s: not within 5 s", what)
}

func queued(g *Gateway, dev string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if d := g.devices[dev]; d != nil {
		return len(d.Queue)
	}
	return -1
}

func TestCluster(t *testing.T) {
	dir := t.TempDir()
	a, b := start(t, dir, "a", "b"), start(t, dir, "b", "a")
	dev := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	var tok struct{ Token string }
	if code := post(t, a.srv.URL+"/v1/device/token", dev, &tok); code != http.StatusOK {
		t.Fatalf("token at a: %d", code)
	}
	eventually(t, "b learns the device", func() bool { return queued(b.g, "dev-1") == 0 })

	// The device holds its connection to a; the app server posts to b.
	raw, _ := json.Marshal(map[string]any{"device": "dev-1", "secret": "0123456789abcdef"})
	resp, err := http.Post(a.srv.URL+"/v1/device/connect", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := make(chan line, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			var l line
			if json.Unmarshal(sc.Bytes(), &l) == nil && l.T == "msg" {
				lines <- l
			}
		}
	}()
	var sent struct{ ID string }
	if code := post(t, b.srv.URL+"/v1/push", push.Send{Token: tok.Token, Title: "sent through b"}, &sent); code != http.StatusOK {
		t.Fatalf("a's token at b: %d", code)
	}
	select {
	case l := <-lines:
		if l.Msg.ID != sent.ID || l.Msg.Title != "sent through b" {
			t.Fatalf("delivered %+v", l.Msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the push posted to b never reached the device on a")
	}
	ack := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "id": sent.ID}
	if code := post(t, a.srv.URL+"/v1/device/ack", ack, nil); code != http.StatusOK {
		t.Fatalf("ack at a: %d", code)
	}
	eventually(t, "the ack reaches b", func() bool { return queued(b.g, "dev-1") == 0 && queued(a.g, "dev-1") == 0 })
	if b.g.syncFromPeers(); queued(b.g, "dev-1") != 0 {
		t.Fatal("merging a's snapshot brought the acknowledged message back")
	}

	// a dies; a message waits at b; a new instance in a's place catches up
	// from b before the device comes back to it.
	a.srv.CloseClientConnections()
	a.srv.Close()
	if code := post(t, b.srv.URL+"/v1/push", push.Send{Token: tok.Token, Title: "while a is away"}, nil); code != http.StatusOK {
		t.Fatalf("push while a is down: %d", code)
	}
	revived := start(t, dir, "a", "b")
	if n := queued(revived.g, "dev-1"); n != 1 {
		t.Fatalf("the restarted instance has %d queued, want 1", n)
	}
	if code := post(t, revived.srv.URL+"/v1/push", push.Send{Token: tok.Token, Title: "the token still works"}, nil); code != http.StatusOK {
		t.Fatalf("the old token at the restarted instance: %d", code)
	}
	eventually(t, "b gets the restarted instance's message", func() bool { return queued(b.g, "dev-1") == 2 })

	// A request not signed with the cluster key changes nothing.
	body, _ := json.Marshal([]op{{Kind: "installs", Device: "dev-1", App: "com.example.chat", N: 9}})
	if r, err := http.Post(b.srv.URL+"/v1/peer/ops", "application/json", bytes.NewReader(body)); err != nil || r.StatusCode != http.StatusForbidden {
		t.Fatalf("unsigned peer ops: %v %v", err, r.StatusCode)
	}
	if code := post(t, b.srv.URL+"/v1/push", push.Send{Token: tok.Token, Title: "x"}, nil); code != http.StatusOK {
		t.Fatalf("token revoked by an unsigned request: %d", code)
	}
}

// A push b took before the revoke at a reaches a after it: the copy b sends
// on must not be delivered, and b must drop its own. Before, a queued and
// delivered the late copy, and b kept it.
func TestClusterRevokeBeatsALateSend(t *testing.T) {
	dir := t.TempDir()
	hold := &heldOps{release: make(chan struct{}), posted: make(chan struct{}, 16)}
	a := start(t, dir, "a", "b")
	b := startWith(t, &http.Client{Timeout: 5 * time.Second, Transport: hold}, dir, "b", "a")
	dev := func(app string) map[string]string {
		return map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": app}
	}
	var chat, mail struct{ Token string }
	post(t, a.srv.URL+"/v1/device/token", dev("com.example.chat"), &chat)
	post(t, a.srv.URL+"/v1/device/token", dev("com.example.mail"), &mail)
	eventually(t, "b learns the device", func() bool { return queued(b.g, "dev-1") == 0 })
	msgs := connectAt(t, a.srv.URL, "dev-1")

	if code := post(t, b.srv.URL+"/v1/push", push.Send{Token: chat.Token, Title: "for the old install"}, nil); code != http.StatusOK {
		t.Fatalf("push at b: %d", code)
	}
	if code := post(t, a.srv.URL+"/v1/device/revoke", dev("com.example.chat"), nil); code != http.StatusOK {
		t.Fatalf("revoke at a: %d", code)
	}
	close(hold.release)
	select {
	case <-hold.posted:
	case <-time.After(5 * time.Second):
		t.Fatal("b's copy never reached a")
	}
	if code := post(t, a.srv.URL+"/v1/push", push.Send{Token: mail.Token, Title: "mail"}, nil); code != http.StatusOK {
		t.Fatalf("push of another app: %d", code)
	}
	select {
	case m := <-msgs:
		if m.Title != "mail" {
			t.Fatalf("delivered after the revoke: %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the other app's push never arrived")
	}
	eventually(t, "b drops its copy", func() bool { return queuedFor(b.g, "dev-1", "com.example.chat") == 0 })
	if a.g.syncFromPeers(); queuedFor(a.g, "dev-1", "com.example.chat") != 0 {
		t.Fatal("merging b's snapshot queued the old install's message")
	}
}

// The app server pushes the new install's token to b before a's revoke
// reached b: b must not answer 410 Gone (the server would delete a good
// token). A token is signed for the app's current install only, so it
// proves the revoke behind it: b takes the push, voids the old token and
// drops the old install's message it held. Before, b answered 410 and kept
// delivering the old install's messages until the revoke reached it.
func TestClusterNewTokenBeforeTheRevoke(t *testing.T) {
	dir := t.TempDir()
	hold := &heldOps{release: make(chan struct{}), posted: make(chan struct{}, 16)}
	a := startWith(t, &http.Client{Timeout: 5 * time.Second, Transport: hold}, dir, "a", "b")
	b := start(t, dir, "b", "a")
	t.Cleanup(func() { close(hold.release) })
	dev := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	var old, tok struct{ Token string }
	post(t, b.srv.URL+"/v1/device/token", dev, &old)
	eventually(t, "a learns the device", func() bool { return queued(a.g, "dev-1") == 0 })
	if code := post(t, b.srv.URL+"/v1/push", push.Send{Token: old.Token, Title: "for the old install"}, nil); code != http.StatusOK {
		t.Fatalf("push at b: %d", code)
	}
	if code := post(t, a.srv.URL+"/v1/device/revoke", dev, nil); code != http.StatusOK {
		t.Fatalf("revoke at a: %d", code)
	}
	post(t, a.srv.URL+"/v1/device/token", dev, &tok)
	var sent struct{ ID string }
	if code := post(t, b.srv.URL+"/v1/push", push.Send{Token: tok.Token, Title: "for the new install"}, &sent); code != http.StatusOK {
		t.Fatalf("the new install's token at b, the revoke not there yet: %d", code)
	}
	if code := post(t, b.srv.URL+"/v1/push", push.Send{Token: old.Token, Title: "x"}, nil); code != http.StatusGone {
		t.Fatalf("the old token at b after the new one: %d, want 410", code)
	}
	msgs := connectAt(t, b.srv.URL, "dev-1")
	select {
	case m := <-msgs:
		if m.ID != sent.ID || m.Gen != 1 {
			t.Fatalf("delivered %+v, want the new install's", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the new install's push never arrived")
	}
	eventually(t, "a gets the new install's push", func() bool { return queuedFor(a.g, "dev-1", "com.example.chat") == 1 })
}

// A peer's snapshot copies the devices under g.mu and marshals them after
// unlocking: a push waits for the copy, not for the JSON of a day's
// tombstones. The whole marshal used to be made under the lock. While a
// snapshot is served another goroutine takes the lock again and again; the
// longest it waits must be well under what the snapshot takes (the best of
// three, for a busy machine). The snapshot is the state as before.
func TestPeerSnapshotOffTheLock(t *testing.T) {
	g := &Gateway{devices: map[string]*device{}, node: "n"}
	exp := time.Now().Add(time.Hour).UnixMilli()
	for i := range 2000 {
		d := &device{Secret: "0123456789abcdef", Acked: map[string]int64{}}
		for j := range 40 {
			d.Acked[fmt.Sprintf("m%d-%08x%d", exp/1000, i, j)] = exp
		}
		g.devices[fmt.Sprintf("dev-%d", i)] = d
	}
	g.Join([]byte("0123456789abcdef0123456789abcdef"), &http.Client{Timeout: time.Second}, nil)
	want, _ := json.Marshal(savedState{Seq: g.seq, Devices: g.devices})
	share := 1.0
	for range 3 {
		req := httptest.NewRequest(http.MethodGet, "/v1/peer/snapshot", nil)
		g.cl.sign(req, nil)
		rec := httptest.NewRecorder()
		took, waited := longestWait(&g.mu, func() { g.peerSnapshot(rec, req) })
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), want) {
			t.Fatalf("snapshot: %d, %d bytes, want the state's %d", rec.Code, rec.Body.Len(), len(want))
		}
		t.Logf("a snapshot took %v; the lock waited for at most %v", took, waited)
		share = min(share, float64(waited)/float64(took))
	}
	if share > 0.5 {
		t.Errorf("the lock was held for %.0f%% of a snapshot (the best of three)", 100*share)
	}
}

// longestWait runs f while another goroutine takes mu and lets it go, again
// and again; it returns how long f took and the longest that goroutine
// waited for mu meanwhile.
func longestWait(mu *sync.Mutex, f func()) (took, longest time.Duration) {
	stop, running := make(chan struct{}), make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		close(running)
		for {
			select {
			case <-stop:
				return
			default:
			}
			t0 := time.Now()
			mu.Lock()
			longest = max(longest, time.Since(t0))
			mu.Unlock()
		}
	})
	<-running
	start := time.Now()
	f()
	took = time.Since(start)
	close(stop)
	wg.Wait()
	return took, longest
}

// A message on the connection keeps the NAT mapping alive as a ping would:
// the next ping comes a full interval after it, so the radio wakes once.
func TestTrafficDefersPing(t *testing.T) {
	g := &Gateway{key: []byte("0123456789abcdef0123456789abcdef"), devices: map[string]*device{}, heartbeat: 400 * time.Millisecond, node: "n"}
	srv := httptest.NewServer(g.Routes())
	defer srv.Close()
	dev := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	var tok struct{ Token string }
	post(t, srv.URL+"/v1/device/token", dev, &tok)
	raw, _ := json.Marshal(map[string]any{"device": "dev-1", "secret": "0123456789abcdef"})
	resp, err := http.Post(srv.URL+"/v1/device/connect", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	start := time.Now()
	type ev struct {
		t  string
		at time.Duration
	}
	evs := make(chan ev, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			var l line
			if json.Unmarshal(sc.Bytes(), &l) == nil {
				evs <- ev{l.T, time.Since(start)}
			}
		}
	}()
	time.Sleep(300 * time.Millisecond)
	post(t, srv.URL+"/v1/push", push.Send{Token: tok.Token, Title: "x"}, nil)
	var msgAt time.Duration
	for e := range evs {
		switch e.t {
		case "msg":
			msgAt = e.at
		case "ping":
			if msgAt == 0 {
				t.Fatalf("ping at %v before the message", e.at)
			}
			if gap := e.at - msgAt; gap < 350*time.Millisecond {
				t.Fatalf("ping %v after the message, want a full interval", gap)
			}
			return
		}
	}
}
