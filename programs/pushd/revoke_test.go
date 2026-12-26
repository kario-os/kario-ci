package pushd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
)

// revokeGateway hands out tokens as the gateway does, the app's install
// count in them (push.TokenAt), a revoke counting one more and answered
// with the new count; while down it answers nothing but errors.
type revokeGateway struct {
	*httptest.Server
	mu   sync.Mutex
	down bool
	gen  map[string]int
}

func newRevokeGateway(t *testing.T) *revokeGateway {
	g := &revokeGateway{gen: map[string]int{}}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ App string }
		_ = json.NewDecoder(r.Body).Decode(&q)
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.down {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/v1/device/token":
			_ = json.NewEncoder(w).Encode(map[string]string{"token": fmt.Sprintf("t-%s-%d", q.App, g.gen[q.App])})
		case "/v1/device/revoke":
			g.gen[q.App]++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "gen": g.gen[q.App]})
		}
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *revokeGateway) setDown(on bool) {
	g.mu.Lock()
	g.down = on
	g.mu.Unlock()
}

func (g *revokeGateway) revokes(app string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gen[app]
}

func revokeDaemon(t *testing.T, gw *revokeGateway, dir string) *daemon {
	d := &daemon{gwFlag: gw.URL, stateDir: dir, keystore: filepath.Join(dir, "none.sock"), tokens: map[string]string{},
		http: gw.Client(), stream: gw.Client(), hb: push.NewHeartbeat(), ctx: t.Context()}
	t.Cleanup(d.bg.Wait)
	return d
}

func token(t *testing.T, d *daemon, app string) (string, error) {
	t.Helper()
	res, err := d.handle(svc.PushRegister, json.RawMessage(`{"app":"`+app+`"}`))
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(res)
	var out struct{ Token string }
	_ = json.Unmarshal(raw, &out)
	return out.Token, nil
}

// An unregister the gateway cannot take yet is kept on the disk: a pushd
// started again on the same state sends it at its next connection. Before,
// the one revoke was lost with the gateway away, and the app's server kept
// reaching the phone under its token.
func TestUnregisterOutlivesTheGatewayAndARestart(t *testing.T) {
	gw := newRevokeGateway(t)
	dir := t.TempDir()
	gw.setDown(true)
	d := revokeDaemon(t, gw, dir)
	if _, err := d.handle(svc.PushUnregister, json.RawMessage(`{"app":"com.example.chat"}`)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	gw.setDown(false)
	again := revokeDaemon(t, gw, dir)
	again.loadRevokes()
	_ = again.session(gw.URL)
	for deadline := time.Now().Add(5 * time.Second); gw.revokes("com.example.chat") == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the restarted pushd never revoked the token")
		}
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		raw, _ := os.ReadFile(filepath.Join(dir, "push-revoke.json"))
		if !strings.Contains(string(raw), "com.example.chat") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("revoked, still owed: %s", raw)
		}
	}
}

// The app installed again under the id gets a token its uninstalled
// namesake's server never had, even if the gateway took no revoke between
// the two: the revoke owed goes first, and with the gateway away the
// register fails rather than hand out the old token. Unregistering twice,
// or an app never registered, is no error. Before, the register handed out
// the old token.
func TestRegisterAfterUnregisterIsANewToken(t *testing.T) {
	gw := newRevokeGateway(t)
	d := revokeDaemon(t, gw, t.TempDir())
	old, err := token(t, d, "com.example.chat")
	if err != nil {
		t.Fatal(err)
	}
	gw.setDown(true)
	for _, app := range []string{"com.example.chat", "com.example.chat", "com.example.never"} {
		if _, err := d.handle(svc.PushUnregister, json.RawMessage(`{"app":"`+app+`"}`)); err != nil {
			t.Fatalf("unregister %s: %v", app, err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if tok, err := token(t, d, "com.example.chat"); err == nil {
		t.Fatalf("a token with the revoke not taken: %s", tok)
	}
	gw.setDown(false)
	tok, err := token(t, d, "com.example.chat")
	if err != nil || tok == old {
		t.Fatalf("the token after the uninstall: %q (the old one %q): %v", tok, old, err)
	}
	time.Sleep(200 * time.Millisecond)
	if again, err := token(t, d, "com.example.chat"); err != nil || again != tok || gw.revokes("com.example.chat") != 1 {
		t.Fatalf("revoked again after the new token: %q %v, %d revokes", again, err, gw.revokes("com.example.chat"))
	}
	d.revokeAll()
}
