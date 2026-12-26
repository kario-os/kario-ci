package jsrt

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

func TestFetchOffline(t *testing.T)         { testFetchOffline(t, jsrtEngine(t)) }
func TestNodeFetchOffline(t *testing.T)     { testFetchOffline(t, nodeEngine(t)) }
func TestWebSocketOffline(t *testing.T)     { testWebSocketOffline(t, jsrtEngine(t)) }
func TestNodeWebSocketOffline(t *testing.T) { testWebSocketOffline(t, nodeEngine(t)) }
func TestOfflineAtStart(t *testing.T)       { testOfflineAtStart(t, jsrtEngine(t)) }
func TestNodeOfflineAtStart(t *testing.T)   { testOfflineAtStart(t, nodeEngine(t)) }

// netStateEvent is the Shell's net.state event with st.
func netStateEvent(st ui.NetState) ui.Msg {
	raw, _ := json.Marshal(st)
	return ui.Msg{T: ui.MsgEvent, Event: ui.EventNetState, Value: string(raw)}
}

// selfSigned is a certificate for ips that is its own CA, and its PEM.
func selfSigned(t *testing.T, ips ...net.IP) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "kario fetch test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: ips}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// offlineServer serves mux over TLS to the fetch app, which trusts it. The
// server is at host (0.0.0.0, which Linux connects to the loopback but no
// rule takes for it) and lo (127.0.0.1).
func offlineServer(t *testing.T, mux *http.ServeMux) (host, lo string) {
	srv := httptest.NewUnstartedServer(mux)
	cert, ca := selfSigned(t, net.IPv4zero, net.IPv4(127, 0, 0, 1))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	// Closed after the app: a request the app still holds ends with it.
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, ca, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fetchCAEnv, caFile)
	t.Setenv("NODE_EXTRA_CA_CERTS", caFile)
	return "0.0.0.0:" + port, "127.0.0.1:" + port
}

// offlineApp starts the fetch app against offlineServer's server: run
// sends the app a plan, wait waits for the server to see a path on ch.
func offlineApp(t *testing.T, start engine, mux *http.ServeMux) (s *shell, run func(map[string]any), wait func(chan string, string), host, lo string) {
	host, lo = offlineServer(t, mux)
	s = start(t, t.TempDir(), "en", filepath.Join(appCopy(t, "fetch"), "main.js"))
	s.hello("", nil)
	s.screenText("ready")
	run = func(plan map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(plan)
		s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "fetch", Value: string(raw)})
	}
	wait = func(ch chan string, want string) {
		t.Helper()
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("the server saw %s, not %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the server did not see %s; log:\n%s", want, s.log())
		}
	}
	return s, run, wait, host, lo
}

// What the Shell's net.state tells the runtime (22-developer-api.md §9.4):
// while offline a new request fails at once (code "offline") but one to
// the loopback; a move fails at once the requests still waiting for their
// response's headers (code "network_changed"; while offline, "offline"),
// the loopback's not, and the transfer stops; a body coming in is left
// alone. A net.state without offline (an old Shell's) is online again.
// The server is reached at 0.0.0.0, which Linux connects to the loopback
// but no rule takes for it.
func testFetchOffline(t *testing.T, start engine) {
	came, gone, release := make(chan string, 8), make(chan string, 8), make(chan struct{}, 8)
	mux := http.NewServeMux()
	mux.Handle("/", fetchServer())
	mux.HandleFunc("/hold", func(w http.ResponseWriter, r *http.Request) {
		came <- r.URL.Path
		<-r.Context().Done()
		gone <- r.URL.Path
	})
	mux.HandleFunc("/later", func(w http.ResponseWriter, r *http.Request) {
		came <- r.URL.Path
		select {
		case <-release:
			fmt.Fprint(w, "later")
		case <-r.Context().Done():
		}
	})
	mux.HandleFunc("/trickle", func(w http.ResponseWriter, r *http.Request) {
		chunk := strings.Repeat("x", 100<<10)
		fmt.Fprint(w, chunk)
		http.NewResponseController(w).Flush()
		select {
		case <-release:
			fmt.Fprint(w, chunk)
		case <-r.Context().Done():
		}
	})
	s, run, wait, host, lo := offlineApp(t, start, mux)
	remote, local := "https://"+host, "https://"+lo
	// Each request has a long timeout: what fails, fails at once. The
	// app starts offline.
	slow := map[string]any{"timeout": 60000}
	s.send(netStateEvent(ui.NetState{Network: ui.NetNone, BackgroundData: true, Offline: true}))
	run(map[string]any{"url": remote + "/hello", "init": slow})
	s.screenText("err TypeError: fetch: offline (no network the app may use now) code=" + ui.FetchErrorOffline)
	run(map[string]any{"url": local + "/hello", "init": slow})
	s.screenText("ok 200 true false yes hi")
	s.send(netStateEvent(ui.NetState{Network: ui.NetMobile, Metered: true, BackgroundData: true}))
	run(map[string]any{"url": remote + "/hello", "init": slow})
	s.screenText("ok 200 true false yes hi")

	// A move while the request waits for its answer.
	run(map[string]any{"url": remote + "/hold", "init": slow})
	wait(came, "/hold")
	s.send(netStateEvent(ui.NetState{Network: ui.NetWifi, BackgroundData: true, Moved: true}))
	s.screenText("err TypeError: fetch: the network changed before the response came code=" + ui.FetchErrorNetworkChanged)
	wait(gone, "/hold")
	run(map[string]any{"url": remote + "/hold", "init": slow})
	wait(came, "/hold")
	s.send(netStateEvent(ui.NetState{Network: ui.NetNone, BackgroundData: true, Offline: true, Moved: true}))
	s.screenText("err TypeError: fetch: offline (no network the app may use now) code=" + ui.FetchErrorOffline)
	wait(gone, "/hold")
	s.send(netStateEvent(ui.NetState{Network: ui.NetWifi, BackgroundData: true, Moved: true}))

	// The loopback's request does not depend on the network.
	run(map[string]any{"url": local + "/later", "init": slow})
	wait(came, "/later")
	s.send(netStateEvent(ui.NetState{Network: ui.NetMobile, Metered: true, BackgroundData: true, Moved: true}))
	time.Sleep(200 * time.Millisecond)
	release <- struct{}{}
	s.screenText("ok 200 true false - later")

	// A body coming in is left alone.
	run(map[string]any{"url": remote + "/trickle", "read": "stream", "headed": true, "init": slow})
	s.screenText("headed 200")
	s.send(netStateEvent(ui.NetState{Network: ui.NetWifi, BackgroundData: true, Moved: true}))
	s.send(netStateEvent(ui.NetState{Network: ui.NetNone, BackgroundData: true, Offline: true, Moved: true}))
	time.Sleep(200 * time.Millisecond)
	release <- struct{}{}
	s.screenText(fmt.Sprintf("ok 200 true false - %d true true", 200<<10))
}

// An app that starts offline is told so in start's net, before its start
// handler runs (22-developer-api.md §9.4): what the handler fetches, or
// opens a WebSocket to, fails at once with code "offline" without
// connecting, ahead of the net.state event that follows start. A start
// without net (online, or an old Shell's) leaves the network there.
func testOfflineAtStart(t *testing.T, start engine) {
	came := make(chan string, 8)
	mux := http.NewServeMux()
	mux.Handle("/", fetchServer())
	mux.HandleFunc("/hold", func(w http.ResponseWriter, r *http.Request) {
		came <- r.URL.Path
		<-r.Context().Done()
	})
	host, _ := offlineServer(t, mux)
	offline := ui.NetState{Network: ui.NetNone, BackgroundData: true, Offline: true}
	begin := func(plan map[string]any, net *ui.NetState) *shell {
		t.Helper()
		s := start(t, t.TempDir(), "en", filepath.Join(appCopy(t, "fetch"), "main.js"))
		s.expect(ui.MsgHello)
		raw, _ := json.Marshal(plan)
		s.send(ui.Msg{T: ui.MsgStart, Value: string(raw), Net: net})
		s.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground})
		return s
	}
	unseen := func(what string) {
		t.Helper()
		select {
		case p := <-came:
			t.Fatalf("%s: the server saw %s", what, p)
		case <-time.After(100 * time.Millisecond):
		}
	}
	slow := map[string]any{"timeout": 60000}
	why := "offline (no network the app may use now)"

	s := begin(map[string]any{"url": "https://" + host + "/hold", "init": slow}, &offline)
	s.screenText("err TypeError: fetch: " + why + " code=" + ui.FetchErrorOffline)
	unseen("fetched at start")
	s.send(netStateEvent(offline))
	s.send(netStateEvent(ui.NetState{Network: ui.NetMobile, Metered: true, BackgroundData: true}))
	raw, _ := json.Marshal(map[string]any{"url": "https://" + host + "/hello", "init": slow})
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "fetch", Value: string(raw)})
	s.screenText("ok 200 true false yes hi")

	begin(map[string]any{"ws": "wss://" + host + "/hold"}, &offline).
		screenText("state 0 arraybuffer | error " + why + " code=" + ui.FetchErrorOffline + " | close 1006 " + why + " false 3")
	unseen("a WebSocket at start")

	begin(map[string]any{"url": "https://" + host + "/hello", "init": slow}, nil).screenText("ok 200 true false yes hi")
}

// A WebSocket off the loopback still in its opening handshake fails as
// fetch's requests do (22-developer-api.md §9.4), with an error event
// carrying fetch's code and then the close (1006): made while offline at
// once, without connecting; on a move, or offline, while the server holds
// its handshake, at once, the server seeing the connection go. The
// loopback's goes on through a move, and so does an open one through a
// move and offline.
func testWebSocketOffline(t *testing.T, start engine) {
	came, gone, release := make(chan string, 8), make(chan string, 8), make(chan struct{}, 8)
	ws := &wsServer{later: make(chan struct{}, 1)}
	mux := http.NewServeMux()
	mux.Handle("/ws", ws)
	mux.HandleFunc("/hold", func(w http.ResponseWriter, r *http.Request) {
		came <- r.URL.Path
		<-r.Context().Done()
		gone <- r.URL.Path
	})
	mux.HandleFunc("/late", func(w http.ResponseWriter, r *http.Request) {
		came <- r.URL.Path
		<-release
		ws.ServeHTTP(w, r)
	})
	s, run, wait, host, lo := offlineApp(t, start, mux)
	remote, local := "wss://"+host, "wss://"+lo
	offline := "offline (no network the app may use now)"
	changed := "the network changed before the connection opened"

	s.send(netStateEvent(ui.NetState{Network: ui.NetNone, BackgroundData: true, Offline: true}))
	run(map[string]any{"ws": remote + "/hold"})
	s.screenText("state 0 arraybuffer | error " + offline + " code=" + ui.FetchErrorOffline + " | close 1006 " + offline + " false 3")
	select {
	case p := <-came:
		t.Fatalf("made offline, the server saw %s", p)
	case <-time.After(100 * time.Millisecond):
	}
	run(map[string]any{"ws": local + "/ws?hello", "count": 1})
	s.screenText("open  1 | text hello | got 1 | close 1000 enough true 3")

	// A move while the server holds the handshake.
	s.send(netStateEvent(ui.NetState{Network: ui.NetMobile, Metered: true, BackgroundData: true}))
	run(map[string]any{"ws": remote + "/hold"})
	wait(came, "/hold")
	s.send(netStateEvent(ui.NetState{Network: ui.NetWifi, BackgroundData: true, Moved: true}))
	s.screenText("state 0 arraybuffer | error " + changed + " code=" + ui.FetchErrorNetworkChanged + " | close 1006 " + changed + " false 3")
	wait(gone, "/hold")
	run(map[string]any{"ws": remote + "/hold"})
	wait(came, "/hold")
	s.send(netStateEvent(ui.NetState{Network: ui.NetNone, BackgroundData: true, Offline: true, Moved: true}))
	s.screenText("state 0 arraybuffer | error " + offline + " code=" + ui.FetchErrorOffline + " | close 1006 " + offline + " false 3")
	wait(gone, "/hold")
	s.send(netStateEvent(ui.NetState{Network: ui.NetWifi, BackgroundData: true, Moved: true}))

	// The loopback's handshake does not depend on the network.
	run(map[string]any{"ws": local + "/late?hello", "count": 1})
	wait(came, "/late")
	s.send(netStateEvent(ui.NetState{Network: ui.NetMobile, Metered: true, BackgroundData: true, Moved: true}))
	time.Sleep(200 * time.Millisecond)
	release <- struct{}{}
	s.screenText("state 0 arraybuffer | open  1 | text hello | got 1 | close 1000 enough true 3")

	// An open one is left alone.
	run(map[string]any{"ws": remote + "/ws?later", "count": 1, "opened": true})
	s.screenText("opened")
	s.send(netStateEvent(ui.NetState{Network: ui.NetWifi, BackgroundData: true, Moved: true}))
	s.send(netStateEvent(ui.NetState{Network: ui.NetNone, BackgroundData: true, Offline: true, Moved: true}))
	time.Sleep(200 * time.Millisecond)
	ws.later <- struct{}{}
	s.screenText("state 0 arraybuffer | open  1 | text later | got 1 | close 1000 enough true 3")
}
