package pushgw

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
)

const testKey = "0123456789abcdef0123456789abcdef"

// gatewayWith opens a gateway on a state file of n devices, dev-0 to
// dev-<n-1>, each with acked tombstones, as one that ran a while leaves it,
// and as edit then changes it.
func gatewayWith(tb testing.TB, path string, n, acked int, edit ...func(*savedState)) *Gateway {
	tb.Helper()
	stateWith(tb, path, n, acked, edit...)
	g, err := New(path, "", time.Minute)
	if err != nil {
		tb.Fatal(err)
	}
	return g
}

// saved is the state file as g would write it now: its key, sequence and
// devices, numbered as its last write, after the snapshot before its last.
func saved(g *Gateway) []byte {
	g.wmu.Lock()
	defer g.wmu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	raw, _ := json.Marshal(savedState{Key: base64.StdEncoding.EncodeToString(g.key), Seq: g.seq, Write: g.out.writes, Prev: g.out.prev, Devices: g.devices})
	return raw
}

// stateWith writes gatewayWith's state file.
func stateWith(tb testing.TB, path string, n, acked int, edit ...func(*savedState)) {
	tb.Helper()
	exp := time.Now().Add(time.Hour).UnixMilli()
	st := savedState{Key: base64.StdEncoding.EncodeToString([]byte(testKey)), Seq: 1, Devices: map[string]*device{}}
	for i := range n {
		d := &device{Secret: "0123456789abcdef"}
		for j := range acked {
			if d.Acked == nil {
				d.Acked = map[string]int64{}
			}
			d.Acked[fmt.Sprintf("m%d-%08x%d", exp/1000, i, j)] = exp
		}
		st.Devices[fmt.Sprintf("dev-%d", i)] = d
	}
	for _, f := range edit {
		f(&st)
	}
	raw, _ := json.Marshal(st)
	if err := statefile.WriteKeep(path, raw, 0o600); err != nil {
		tb.Fatal(err)
	}
}

// A push or an ack answered is on the disk: the gateway, killed (SIGKILL)
// right after the last answer, starts again with every one of them. The
// pushes come together, so most wait for a write after the first.
func TestAnsweredSurvivesAKill(t *testing.T) {
	if path := os.Getenv("PUSHGW_KILLED_CHILD"); path != "" {
		g, err := New(path, "", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(g.Routes())
		os.Stdout.WriteString(srv.URL + "\n")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(3)
	}
	path := filepath.Join(t.TempDir(), "state.json")
	cmd := exec.Command(os.Args[0], "-test.run=^TestAnsweredSurvivesAKill$")
	cmd.Env = append(os.Environ(), "PUSHGW_KILLED_CHILD="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	url, err := bufio.NewReader(out).ReadString('\n')
	if !strings.HasPrefix(url, "http://") {
		t.Fatalf("the child said %q, %v", url, err)
	}
	url = strings.TrimSpace(url)
	dev := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	var tok struct{ Token string }
	if code := post(t, url+"/v1/device/token", dev, &tok); code != http.StatusOK {
		t.Fatalf("token: %d", code)
	}
	ids := make([]string, 20)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			raw, _ := json.Marshal(push.Send{Token: tok.Token, Title: fmt.Sprint("push ", i)})
			resp, err := http.Post(url+"/v1/push", "application/json", bytes.NewReader(raw))
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			var sent struct{ ID string }
			if err := json.NewDecoder(resp.Body).Decode(&sent); err != nil || resp.StatusCode != http.StatusOK {
				t.Errorf("push %d: %s %v", i, resp.Status, err)
			}
			ids[i] = sent.ID
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	ack := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "id": ids[0]}
	if code := post(t, url+"/v1/device/ack", ack, nil); code != http.StatusOK {
		t.Fatalf("ack: %d", code)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("the child ended with %v", err)
	}
	again, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	d := again.devices["dev-1"]
	if d == nil {
		t.Fatal("the device is gone after the kill")
	}
	var queued []string
	for _, m := range d.Queue {
		queued = append(queued, m.ID)
	}
	slices.Sort(queued)
	want := slices.Clone(ids[1:])
	slices.Sort(want)
	if !slices.Equal(queued, want) {
		t.Errorf("queued after the kill: %q, want %q", queued, want)
	}
}

// Pushes that come together share a write: a thousand cost one or two
// (the first change after a quiet interval is written at once, the rest
// with the next), and the gateway takes them while a write is on its way
// to the disk. Every push used to write the whole state twice, under the
// lock the other pushes waited for. Every one answered is in the state.
// Each write syncs the log once: its first line after a snapshot (the
// first write after a start), or its record.
func TestPushesShareAWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	g := gatewayWith(t, path, 100, 0)
	held, release := make(chan struct{}), make(chan struct{})
	var holding atomic.Bool
	var once sync.Once
	var writes atomic.Int64
	statefile.WatchSyncs(func(p string) {
		if p == path+logSuffix {
			writes.Add(1)
		}
		if p != path {
			return
		}
		once.Do(func() {
			holding.Store(true)
			close(held)
			select {
			case <-release:
			case <-time.After(10 * time.Second):
			}
			holding.Store(false)
		})
	})
	t.Cleanup(func() { statefile.WatchSyncs(nil) })
	codes := make([]int, 1000)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			dev := fmt.Sprintf("dev-%d", i%100)
			s := push.Send{Token: push.TokenAt([]byte(testKey), dev, "com.example.chat", 0), Title: fmt.Sprint("push ", i)}
			codes[i] = do(t, g.push, s).Code
		})
	}
	<-held
	taken := func() int {
		g.mu.Lock()
		defer g.mu.Unlock()
		n := 0
		for _, d := range g.devices {
			n += len(d.Queue)
		}
		return n
	}
	all := false
	for end := time.Now().Add(10 * time.Second); !all && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		all = taken() == len(codes)
	}
	whileHeld := all && holding.Load()
	close(release)
	wg.Wait()
	if !whileHeld {
		t.Error("the pushes were not taken while the first write was on its way to the disk")
	}
	if n := writes.Load(); n < 1 || n > 2 {
		t.Errorf("%d pushes wrote the state %d times, want 1 or 2", len(codes), n)
	}
	for i, c := range codes {
		if c != http.StatusOK {
			t.Fatalf("push %d: %d", i, c)
		}
	}
	again, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, d := range again.devices {
		n += len(d.Queue)
	}
	if n != len(codes) {
		t.Errorf("%d pushes in the file, want %d", n, len(codes))
	}
}

// A write appends only the devices changed since the last to the log, yet
// the snapshot with its log replayed is the whole state as json.Marshal
// makes it, after every kind of change: devices loaded and not touched
// since, one trusted on first use, one that connects after the first write
// and so drops its message and (in a cluster: alone the first write drops
// them all) tombstone, expired since the load, pushes, a collapse, acks of
// a queued and of an unknown message, a revoke. Folded, the file and its
// copy alone are the state, byte for byte as the file was before the log.
func TestSavedFileIsTheState(t *testing.T) {
	t.Run("alone", func(t *testing.T) { savedFileIsTheState(t, false) })
	t.Run("cluster", func(t *testing.T) { savedFileIsTheState(t, true) })
}

func savedFileIsTheState(t *testing.T, cluster bool) {
	path := filepath.Join(t.TempDir(), "state.json")
	soon := time.Now().Add(300 * time.Millisecond)
	g := gatewayWith(t, path, 3, 2, func(st *savedState) {
		d := st.Devices["dev-2"]
		d.Acked["m1-expiring"] = soon.UnixMilli()
		d.Queue = []push.Message{{ID: "m1-expiring-too", App: "com.example.chat", Title: "old", Expires: soon.UnixMilli()}}
	})
	if cluster {
		g.Join([]byte(testKey), &http.Client{Timeout: time.Second}, nil)
	}
	tok := func(dev, app string) string { return push.TokenAt(g.key, dev, app, 0) }
	fresh := map[string]string{"device": "dev-new", "secret": "fedcba9876543210", "app": "com.example.chat"}
	var out struct{ Token string }
	if rec := do(t, g.token, fresh); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("token: %d %s", rec.Code, rec.Body)
	}
	srv := httptest.NewServer(g.Routes())
	t.Cleanup(srv.Close)
	time.Sleep(time.Until(soon))
	connectAt(t, srv.URL, "dev-2")
	if n := queuedFor(g, "dev-2", "com.example.chat"); n != 0 {
		t.Fatalf("dev-2 has %d expired messages queued after connecting, want 0", n)
	}
	var ids []string
	for _, s := range []push.Send{
		{Token: out.Token, Title: "to the new device"},
		{Token: tok("dev-0", "com.example.chat"), Title: "unread 1", Collapse: "unread"},
		{Token: tok("dev-0", "com.example.chat"), Title: "unread 2", Collapse: "unread"},
		{Token: tok("dev-0", "com.example.mail"), Title: "mail"},
		{Token: tok("dev-1", "com.example.chat"), Title: "chat"},
	} {
		var sent struct{ ID string }
		if rec := do(t, g.push, s); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &sent) != nil {
			t.Fatalf("push %q: %d %s", s.Title, rec.Code, rec.Body)
		}
		ids = append(ids, sent.ID)
	}
	for _, q := range []map[string]string{
		{"device": "dev-new", "secret": "fedcba9876543210", "id": ids[0]},
		{"device": "dev-1", "secret": "0123456789abcdef", "id": "m1-unknown"},
	} {
		if rec := do(t, g.ack, q); rec.Code != http.StatusOK {
			t.Fatalf("ack %s: %d %s", q["id"], rec.Code, rec.Body)
		}
	}
	if rec := do(t, g.revoke, map[string]string{"device": "dev-0", "secret": "0123456789abcdef", "app": "com.example.chat"}); rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	want := saved(g)
	st, _, records, err := readState(path)
	if got, _ := json.Marshal(st); err != nil || records == 0 || !bytes.Equal(got, want) {
		t.Errorf("the snapshot and %d records of its log (%v):\n%s\nwant the state:\n%s", records, err, got, want)
	}
	if err := g.Fold(); err != nil {
		t.Fatal(err)
	}
	want = saved(g)
	for _, p := range []string{path, path + statefile.Bak} {
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s folded (%v):\n%s\nwant the state:\n%s", p, err, got, want)
		}
	}
	if _, err := os.Lstat(path + logSuffix); err == nil {
		t.Error("the log is still there after Fold")
	}
}

// A gateway alone keeps no tombstones: only a peer's late copy could bring
// back a message acknowledged, replaced or revoked (docs/21 §5). A day of
// acks on a device, an ack of an unknown message, a collapse and a revoke
// leave none, in memory or in the file, and the day's it loaded go with
// its first write; the messages stay gone after a restart. Every one used
// to be kept and written for 24 hours.
func TestAloneKeepsNoTombstones(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	g := gatewayWith(t, path, 3, 40)
	tok := func(dev, app string) string { return push.TokenAt([]byte(testKey), dev, app, 0) }
	send := func(s push.Send) string {
		var sent struct{ ID string }
		if rec := do(t, g.push, s); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &sent) != nil {
			t.Errorf("push %q: %d %s", s.Title, rec.Code, rec.Body)
		}
		return sent.ID
	}
	ids := make([]string, 40)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			ids[i] = send(push.Send{Token: tok("dev-1", "com.example.chat"), Title: fmt.Sprint("chat ", i)})
		})
	}
	wg.Wait()
	for _, id := range append(ids, "m1-unknown") {
		wg.Go(func() {
			if rec := do(t, g.ack, map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "id": id}); rec.Code != http.StatusOK {
				t.Errorf("ack %s: %d %s", id, rec.Code, rec.Body)
			}
		})
	}
	send(push.Send{Token: tok("dev-0", "com.example.chat"), Title: "unread 1", Collapse: "unread"})
	latest := send(push.Send{Token: tok("dev-0", "com.example.chat"), Title: "unread 2", Collapse: "unread"})
	send(push.Send{Token: tok("dev-2", "com.example.chat"), Title: "for the old install"})
	if rec := do(t, g.revoke, map[string]string{"device": "dev-2", "secret": "0123456789abcdef", "app": "com.example.chat"}); rec.Code != http.StatusOK {
		t.Errorf("revoke: %d %s", rec.Code, rec.Body)
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	g.mu.Lock()
	for id, d := range g.devices {
		if len(d.Acked) != 0 {
			t.Errorf("%s keeps %d tombstones", id, len(d.Acked))
		}
	}
	g.mu.Unlock()
	for _, p := range []string{path, path + logSuffix} {
		if raw, err := os.ReadFile(p); err != nil || bytes.Contains(raw, []byte(`"acked"`)) {
			t.Errorf("%s (%v) has tombstones, %d bytes", p, err, len(raw))
		}
	}
	again, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for dev, want := range map[string][]string{"dev-0": {latest}, "dev-1": nil, "dev-2": nil} {
		var got []string
		for _, m := range again.devices[dev].Queue {
			got = append(got, m.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s has %q queued after a restart, want %q", dev, got, want)
		}
	}
}

// An instance of a cluster keeps its tombstones as before, those it loaded
// too: a peer's late copy of a message acknowledged here, or of one of the
// day's tombstones, is not queued again, also after a restart, and the
// saved state keeps the tombstones of acks, collapses and revokes.
func TestClusterKeepsTombstones(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	client := &http.Client{Timeout: 5 * time.Second}
	join := func(g *Gateway) string {
		g.Join([]byte(testKey), client, nil)
		srv := httptest.NewServer(g.Routes())
		t.Cleanup(srv.Close)
		return srv.URL
	}
	late := func(g *Gateway, url string, ms ...push.Message) {
		t.Helper()
		var ops []op
		for i := range ms {
			ops = append(ops, op{Kind: "msg", Device: "dev-0", Msg: &ms[i]})
		}
		body, _ := json.Marshal(ops)
		req, _ := http.NewRequest(http.MethodPost, url+"/v1/peer/ops", bytes.NewReader(body))
		g.cl.sign(req, body)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("peer ops: %s", resp.Status)
		}
	}
	g := gatewayWith(t, path, 1, 40)
	url := join(g)
	var loaded push.Message
	g.mu.Lock()
	for id, exp := range g.devices["dev-0"].Acked {
		loaded = push.Message{ID: id, App: "com.example.chat", Title: "late", Expires: exp}
		break
	}
	g.mu.Unlock()
	send := func(app, title, collapse string) push.Message {
		t.Helper()
		var sent struct{ ID string }
		s := push.Send{Token: push.TokenAt(g.key, "dev-0", app, 0), Title: title, Collapse: collapse}
		if rec := do(t, g.push, s); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &sent) != nil {
			t.Fatalf("push %q: %d %s", title, rec.Code, rec.Body)
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		for _, m := range g.devices["dev-0"].Queue {
			if m.ID == sent.ID {
				return m
			}
		}
		t.Fatalf("push %q: %s not queued", title, sent.ID)
		return push.Message{}
	}
	read := send("com.example.chat", "read", "")
	if rec := do(t, g.ack, map[string]string{"device": "dev-0", "secret": "0123456789abcdef", "id": read.ID}); rec.Code != http.StatusOK {
		t.Fatalf("ack: %d %s", rec.Code, rec.Body)
	}
	replaced := send("com.example.chat", "unread 1", "unread")
	latest := send("com.example.chat", "unread 2", "unread")
	mail := send("com.example.mail", "mail", "")
	if rec := do(t, g.revoke, map[string]string{"device": "dev-0", "secret": "0123456789abcdef", "app": "com.example.mail"}); rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	check := func(g *Gateway, when string) {
		t.Helper()
		g.mu.Lock()
		q := slices.Clone(g.devices["dev-0"].Queue)
		g.mu.Unlock()
		if len(q) != 1 || q[0].ID != latest.ID {
			t.Errorf("%s: queued %+v, want only %s", when, q, latest.ID)
		}
		st, _, _, err := readState(path)
		if err != nil || st.Devices["dev-0"] == nil {
			t.Fatalf("%s: the saved state: %v", when, err)
		}
		for _, m := range []push.Message{read, replaced, mail, loaded} {
			if st.Devices["dev-0"].Acked[m.ID] == 0 {
				t.Errorf("%s: no tombstone of %q (%s) in the saved state", when, m.Title, m.ID)
			}
		}
	}
	late(g, url, read, loaded)
	check(g, "late copies")
	again, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	url = join(again)
	late(again, url, read, loaded)
	check(again, "late copies after a restart")
}
