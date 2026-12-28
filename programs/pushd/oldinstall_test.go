package pushd

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// msgGateway writes each message sent on send to the open connection,
// takes no revoke while refuse is set (answering a taken one with the
// app's new install generation, as pushgw does) and notes the acks.
type msgGateway struct {
	*httptest.Server
	send   chan push.Message
	mu     sync.Mutex
	refuse bool
	gen    map[string]int
	acked  []string
}

func newMsgGateway(t *testing.T) *msgGateway {
	g := &msgGateway{send: make(chan push.Message), gen: map[string]int{}}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ App, ID string }
		_ = json.NewDecoder(r.Body).Decode(&q)
		switch r.URL.Path {
		case "/v1/device/connect":
			fmt.Fprintln(w, `{"t":"hello","heartbeat_ms":240000}`)
			w.(http.Flusher).Flush()
			for {
				select {
				case m := <-g.send:
					_ = json.NewEncoder(w).Encode(gwLine{T: "msg", Msg: &m})
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		case "/v1/device/revoke":
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.refuse {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			g.gen[q.App]++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "gen": g.gen[q.App]})
		case "/v1/device/ack":
			g.mu.Lock()
			g.acked = append(g.acked, q.ID)
			g.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		}
	}))
	t.Cleanup(func() {
		g.CloseClientConnections()
		g.Close()
	})
	return g
}

func (g *msgGateway) setRefuse(on bool) {
	g.mu.Lock()
	g.refuse = on
	g.mu.Unlock()
}

func (g *msgGateway) waitAcked(t *testing.T, id string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		g.mu.Lock()
		ok := slices.Contains(g.acked, id)
		g.mu.Unlock()
		if ok {
			return
		}
	}
	t.Fatalf("%s never acknowledged to the gateway", id)
}

// shellPushes subscribes to d as the Shell does and returns the ids of the
// pushes it is handed.
func shellPushes(t *testing.T, d *daemon) <-chan string {
	t.Helper()
	nc, err := net.Dial("unix", filepath.Join(d.stateDir, svc.PushdSock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	c := wire.New(nc)
	var ok json.RawMessage
	if err := c.Send(wire.RPC{ID: 1, Method: wire.Subscribe}); err != nil || c.Recv(&ok) != nil {
		t.Fatal("subscribe", err)
	}
	ids := make(chan string, 16)
	go func() {
		for {
			var ev struct {
				Event string        `json:"event"`
				Msg   *push.Message `json:"msg"`
			}
			if c.Recv(&ev) != nil {
				return
			}
			if ev.Event == svc.PushEvent && ev.Msg != nil {
				ids <- ev.Msg.ID
			}
		}
	}()
	return ids
}

func connectTo(t *testing.T, d *daemon, gw *msgGateway) {
	t.Helper()
	d.bg.Go(func() { _ = d.session(gw.URL) })
	for end := time.Now().Add(5 * time.Second); !d.isConnected(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never connected")
		}
	}
}

func handed(t *testing.T, ids <-chan string, want string) {
	t.Helper()
	select {
	case id := <-ids:
		if id != want {
			t.Fatalf("the Shell was handed %s, want %s", id, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%s never reached the Shell", want)
	}
}

func pendingIDs(t *testing.T, d *daemon) []string {
	t.Helper()
	res, err := d.handle(svc.PushPending, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range res.([]push.Message) {
		ids = append(ids, m.ID)
	}
	return ids
}

// The app was uninstalled while the gateway could not take the revoke, and
// the gateway sends a message queued for it before the revoke reaches it:
// pushd has given the app no token since, so the message is the old
// install's. It never reaches the Shell (which would hand it to the app
// installed again under the id) and is acknowledged, so the gateway forgets
// it; another app's message still arrives. After the revoke a message of
// the old install that was on its way meanwhile is dropped too, the new
// install's arrives. Before, pushd handed the Shell every message.
func TestOwedRevokeDropsTheOldInstallsMessages(t *testing.T) {
	gw := newMsgGateway(t)
	d := testDaemon(t, gw.URL, gw.Client())
	ids := shellPushes(t, d)
	gw.setRefuse(true)
	if _, err := d.handle(svc.PushUnregister, json.RawMessage(`{"app":"com.example.chat"}`)); err != nil {
		t.Fatal(err)
	}
	connectTo(t, d, gw)
	gw.send <- push.Message{ID: "m-old", App: "com.example.chat", Title: "for the old install"}
	gw.send <- push.Message{ID: "m-mail", App: "com.example.mail", Title: "mail"}
	handed(t, ids, "m-mail")
	gw.waitAcked(t, "m-old")
	if got := pendingIDs(t, d); !slices.Equal(got, []string{"m-mail"}) {
		t.Fatalf("pending %v, want only m-mail", got)
	}

	gw.setRefuse(false)
	d.revokeAll()
	d.mu.Lock()
	owed := d.owesRevoke("com.example.chat")
	d.mu.Unlock()
	if owed {
		t.Fatal("the revoke was not taken")
	}
	gw.send <- push.Message{ID: "m-late", App: "com.example.chat", Title: "on its way before the revoke"}
	gw.send <- push.Message{ID: "m-new", App: "com.example.chat", Gen: 1, Title: "for the new install"}
	handed(t, ids, "m-new")
	gw.waitAcked(t, "m-late")
}

// Messages pushd holds for the Shell when the app is uninstalled are the
// old install's: they leave pending and are acknowledged, so a Shell asking
// for pending later does not hand them to the app installed again. Before,
// they stayed in pending.
func TestUnregisterDropsThePendingMessages(t *testing.T) {
	gw := newMsgGateway(t)
	d := testDaemon(t, gw.URL, gw.Client())
	ids := shellPushes(t, d)
	connectTo(t, d, gw)
	gw.send <- push.Message{ID: "m1", App: "com.example.chat", Title: "hi"}
	gw.send <- push.Message{ID: "m2", App: "com.example.mail", Title: "mail"}
	handed(t, ids, "m1")
	handed(t, ids, "m2")
	gw.setRefuse(true)
	if _, err := d.handle(svc.PushUnregister, json.RawMessage(`{"app":"com.example.chat"}`)); err != nil {
		t.Fatal(err)
	}
	if got := pendingIDs(t, d); !slices.Equal(got, []string{"m2"}) {
		t.Fatalf("pending after the uninstall %v, want only m2", got)
	}
	gw.waitAcked(t, "m1")
}
