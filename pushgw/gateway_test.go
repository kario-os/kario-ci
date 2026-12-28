package pushgw

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

func do(t *testing.T, h http.HandlerFunc, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw)))
	return rec
}

func TestRevokeOnUninstall(t *testing.T) {
	g := &Gateway{key: []byte("0123456789abcdef0123456789abcdef"), devices: map[string]*device{}}
	dev := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	token := func() string {
		var out struct{ Token string }
		if rec := do(t, g.token, dev); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("token: %d %s", rec.Code, rec.Body)
		}
		return out.Token
	}
	send := func(tok string) int { return do(t, g.push, push.Send{Token: tok, Title: "hi"}).Code }
	first := token()
	if code := send(first); code != http.StatusOK {
		t.Fatalf("push with a fresh token: %d", code)
	}
	for want := 1; want <= 2; want++ {
		var rev struct{ Gen int }
		if rec := do(t, g.revoke, dev); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &rev) != nil || rev.Gen != want {
			t.Fatalf("revoke: %d %s, want generation %d", rec.Code, rec.Body, want)
		}
	}
	if code := send(first); code != http.StatusGone {
		t.Fatalf("push with a revoked token: %d, want 410", code)
	}
	second := token()
	if second == first {
		t.Fatal("the reinstalled app got the old token")
	}
	if code := send(second); code != http.StatusOK {
		t.Fatalf("push after reinstall: %d", code)
	}
}

// A revoke takes the messages queued for the app with it: they used to stay
// and reach the same id installed again before they expired. Other apps'
// messages stay, and the new install's are queued.
func TestRevokeDropsTheAppsQueue(t *testing.T) {
	g := &Gateway{key: []byte("0123456789abcdef0123456789abcdef"), devices: map[string]*device{}}
	chat := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	mail := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.mail"}
	token := func(dev map[string]string) string {
		var out struct{ Token string }
		if rec := do(t, g.token, dev); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("token: %d %s", rec.Code, rec.Body)
		}
		return out.Token
	}
	old, mailTok := token(chat), token(mail)
	for _, s := range []push.Send{
		{Token: old, Title: "for the old install"},
		{Token: mailTok, Title: "mail"},
		{Token: old, Title: "unread 3", Collapse: "unread"},
	} {
		if code := do(t, g.push, s).Code; code != http.StatusOK {
			t.Fatalf("push: %d", code)
		}
	}
	if rec := do(t, g.revoke, chat); rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	if code := do(t, g.push, push.Send{Token: token(chat), Title: "for the new install"}).Code; code != http.StatusOK {
		t.Fatalf("push after reinstall: %d", code)
	}
	var titles []string
	for _, m := range g.devices["dev-1"].Queue {
		titles = append(titles, m.Title)
	}
	if want := []string{"mail", "for the new install"}; !slices.Equal(titles, want) {
		t.Fatalf("queued after the revoke: %q, want %q", titles, want)
	}
}

// A message handed to the live connection just before a revoke is not
// written to it after.
func TestRevokeStopsAMessageOnItsWay(t *testing.T) {
	g := &Gateway{key: []byte("0123456789abcdef0123456789abcdef"), devices: map[string]*device{}, heartbeat: time.Second}
	srv := httptest.NewServer(g.Routes())
	t.Cleanup(srv.Close)
	chat := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	var mail struct{ Token string }
	_ = json.Unmarshal(do(t, g.token, map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.mail"}).Body.Bytes(), &mail)
	msgs := connectAt(t, srv.URL, "dev-1")
	g.mu.Lock()
	ch := g.devices["dev-1"].conn
	g.mu.Unlock()
	if rec := do(t, g.revoke, chat); rec.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body)
	}
	ch <- push.Message{ID: "m1-old", App: "com.example.chat", Title: "for the old install", Expires: time.Now().Add(time.Hour).UnixMilli()}
	if code := do(t, g.push, push.Send{Token: mail.Token, Title: "mail"}).Code; code != http.StatusOK {
		t.Fatalf("push: %d", code)
	}
	select {
	case m := <-msgs:
		if m.Title != "mail" {
			t.Fatalf("written after the revoke: %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the other app's push never arrived")
	}
}

// A state file in a directory whose key is not in the kernel
// (statefile.ErrLocked) may well be whole: the gateway does not start,
// and neither makes a new signing key nor writes one over it.
func TestLockedState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pushgw")
	path := filepath.Join(dir, "pushgw-state.json")
	statefiletest.Encrypt(t, map[string]statefile.Crypt{dir: statefile.Locked})
	if _, err := New(path, "", time.Minute); !errors.Is(err, statefile.ErrLocked) {
		t.Fatalf("New: %v; want ErrLocked", err)
	}
	for _, p := range []string{path, path + statefile.Bak} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s written: %v", p, err)
		}
	}
}

func TestStateSurvivesRestart(t *testing.T) {
	path := t.TempDir() + "/state.json"
	g := &Gateway{devices: map[string]*device{}, statePath: path}
	if err := g.load(); err != nil {
		t.Fatal(err)
	}
	dev := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	var out struct{ Token string }
	rec := do(t, g.token, dev)
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	do(t, g.push, push.Send{Token: out.Token, Title: "queued"})
	again := &Gateway{devices: map[string]*device{}, statePath: path}
	if err := again.load(); err != nil {
		t.Fatal(err)
	}
	if code := do(t, again.push, push.Send{Token: out.Token, Title: "after restart"}).Code; code != http.StatusOK {
		t.Fatalf("token after a restart: %d", code)
	}
	if n := len(again.devices["dev-1"].Queue); n != 2 {
		t.Fatalf("%d queued after a restart, want 2", n)
	}
}

// A state file of a gateway before push.Message.Gen still loads: the
// devices, the sequence and the tokens given out stay. A message of an app
// uninstalled since its first install may be the old install's and goes,
// tombstoned; other apps' stay. One taken since keeps its install over the
// next restart.
func TestOldStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	key := []byte("0123456789abcdef0123456789abcdef")
	exp := time.Now().Add(time.Hour).UnixMilli()
	old := fmt.Sprintf(`{"key":%q,"seq":7,"devices":{"dev-1":{"secret":"0123456789abcdef","queue":[`+
		`{"id":"m1-x1","app":"com.example.chat","title":"chat","sent":1,"expires":%d},`+
		`{"id":"m1-x2","app":"com.example.mail","title":"mail","sent":2,"expires":%[2]d}],`+
		`"installs":{"com.example.chat":1},"acked":{"m1-x0":%[2]d}}}}`, base64.StdEncoding.EncodeToString(key), exp)
	if err := statefile.WriteKeep(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	d := g.devices["dev-1"]
	if g.seq != 7 || d == nil || d.Secret != "0123456789abcdef" || len(d.Queue) != 1 || d.Queue[0].ID != "m1-x2" {
		t.Fatalf("old state: seq %d, device %+v", g.seq, d)
	}
	if d.Acked["m1-x0"] == 0 || d.Acked["m1-x1"] == 0 {
		t.Fatalf("tombstones %v, want the old one and the dropped message's", d.Acked)
	}
	for _, c := range []struct {
		app  string
		gen  int
		want int
	}{{"com.example.chat", 0, http.StatusGone}, {"com.example.chat", 1, http.StatusOK}, {"com.example.mail", 0, http.StatusOK}} {
		s := push.Send{Token: push.TokenAt(key, "dev-1", c.app, c.gen), Title: "after the upgrade"}
		if code := do(t, g.push, s).Code; code != c.want {
			t.Fatalf("%s generation %d after the upgrade: %d, want %d", c.app, c.gen, code, c.want)
		}
	}
	again, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range again.devices["dev-1"].Queue {
		got = append(got, fmt.Sprintf("%s/%d", m.App, m.Gen))
	}
	if want := []string{"com.example.mail/0", "com.example.chat/1", "com.example.mail/0"}; !slices.Equal(got, want) {
		t.Fatalf("queued after the next restart: %q, want %q", got, want)
	}
}

// A state file cut short (a power cut in mid-write) is read from its copy,
// the devices and their queues kept; with neither whole the gateway still
// starts, with a new key, so no token it gave out before verifies, and no
// devices: it used to refuse to start, and systemd restarted it for ever.
// The temporary file of the writer before statefile (state.json.tmp, the
// signing key in it) that a gateway killed before the rename left goes as
// the next one starts.
func TestOldTemporaryStateGoesAtStart(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "state.json.tmp")
	statefiletest.LeaveOld(t, stale, []byte(`{"key":"bm90LWEta2V5","seq":1}`))
	if _, err := New(filepath.Join(dir, "state.json"), "", time.Minute); err != nil {
		t.Fatal(err)
	}
	statefiletest.Gone(t, stale)
}

func TestDamagedStateFromItsCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	g, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	dev := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	var out struct{ Token string }
	_ = json.Unmarshal(do(t, g.token, dev).Body.Bytes(), &out)
	do(t, g.push, push.Send{Token: out.Token, Title: "queued"})
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, st.Size()/2); err != nil {
		t.Fatal(err)
	}
	again, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatalf("a state file cut short: %v", err)
	}
	if code := do(t, again.push, push.Send{Token: out.Token, Title: "after"}).Code; code != http.StatusOK {
		t.Fatalf("token after the copy was read: %d", code)
	}
	if d := again.devices["dev-1"]; d == nil || len(d.Queue) != 2 {
		t.Fatalf("device after the copy was read: %+v", d)
	}
	for _, p := range []string{path, path + statefile.Bak} {
		if err := os.WriteFile(p, []byte(`{"key":"`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fresh, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatalf("neither file whole: %v", err)
	}
	if len(fresh.devices) != 0 || bytes.Equal(fresh.key, again.key) {
		t.Fatalf("neither file whole: %d devices, the old key %v", len(fresh.devices), bytes.Equal(fresh.key, again.key))
	}
	if code := do(t, fresh.push, push.Send{Token: out.Token, Title: "old token"}).Code; code == http.StatusOK {
		t.Fatal("a token of the key lost was taken")
	}
}

func TestCollapse(t *testing.T) {
	g := &Gateway{key: []byte("0123456789abcdef0123456789abcdef"), devices: map[string]*device{}}
	dev := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	var out struct{ Token string }
	_ = json.Unmarshal(do(t, g.token, dev).Body.Bytes(), &out)
	for _, s := range []push.Send{
		{Token: out.Token, Title: "unread 1", Collapse: "unread"},
		{Token: out.Token, Title: "other"},
		{Token: out.Token, Title: "unread 2", Collapse: "unread"},
	} {
		if code := do(t, g.push, s).Code; code != http.StatusOK {
			t.Fatalf("push: %d", code)
		}
	}
	var titles []string
	for _, m := range g.devices["dev-1"].Queue {
		titles = append(titles, m.Title)
	}
	if len(titles) != 2 || titles[0] != "other" || titles[1] != "unread 2" {
		t.Fatalf("queue after collapse: %v", titles)
	}
	long := push.Send{Token: out.Token, Title: "x", Collapse: string(make([]byte, push.MaxCollapse+1))}
	if code := do(t, g.push, long).Code; code != http.StatusBadRequest {
		t.Fatalf("over-long collapse_id: %d", code)
	}
}

// A token joins the push identity, the app and the install with NULs
// (push.CheckToken), so a device naming one in either gets no token:
// identity "dev-1\x00com.example.chat" asking for app "7" used to get a
// token of dev-1's com.example.chat, install 7, which pushed to dev-1 and
// voided dev-1's own token. Nor is such an identity registered, attested by
// a phone of the root or not.
func TestTokenRefusesNUL(t *testing.T) {
	g := &Gateway{key: []byte("0123456789abcdef0123456789abcdef"), devices: map[string]*device{}}
	var own struct{ Token string }
	if rec := do(t, g.token, map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}); rec.Code != http.StatusOK ||
		json.Unmarshal(rec.Body.Bytes(), &own) != nil {
		t.Fatalf("token: %d %s", rec.Code, rec.Body)
	}
	for _, q := range []map[string]string{
		{"device": "dev-1\x00com.example.chat", "secret": "fedcba9876543210", "app": "7"},
		{"device": "dev-2", "secret": "fedcba9876543210", "app": "com.example.chat\x007"},
	} {
		rec := do(t, g.token, q)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%q asking for %q: %d, want 403", q["device"], q["app"], rec.Code)
		}
		var out struct{ Token string }
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if dev, app, gen, err := push.ParseTokenGen(g.key, out.Token); err == nil {
			t.Errorf("%q asking for %q got a token of %s's %s, install %d", q["device"], q["app"], dev, app, gen)
			if code := do(t, g.push, push.Send{Token: out.Token, Title: "not yours"}).Code; code == http.StatusOK {
				t.Errorf("it pushed to %s's %s", dev, app)
			}
		}
	}
	if code := do(t, g.push, push.Send{Token: own.Token, Title: "still mine"}).Code; code != http.StatusOK {
		t.Errorf("dev-1's own token after: %d, want 200", code)
	}
	if _, ok := g.devices["dev-1\x00com.example.chat"]; ok {
		t.Error("the identity with a NUL was trusted on first use")
	}

	dir := t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := &Gateway{key: []byte("0123456789abcdef0123456789abcdef"), devices: map[string]*device{}, rootPath: keystore.RootPubPath(dir)}
	bad := "dev-1\x00com.example.chat"
	att, err := ks.Attest(push.RegisterApp, push.RegisterNonce(bad, "fedcba9876543210"), "")
	if err != nil {
		t.Fatal(err)
	}
	if code := do(t, r.register, map[string]any{"device": bad, "secret": "fedcba9876543210", "attestation": att}).Code; code != http.StatusBadRequest {
		t.Errorf("registering %q: %d, want 400", bad, code)
	}
	if _, ok := r.devices[bad]; ok {
		t.Error("the identity with a NUL was registered")
	}
}

func TestAttestedRegistration(t *testing.T) {
	dir := t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	g := &Gateway{key: []byte("0123456789abcdef0123456789abcdef"), devices: map[string]*device{}, rootPath: keystore.RootPubPath(dir)}
	dev := map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "app": "com.example.chat"}
	if code := do(t, g.token, dev).Code; code != http.StatusForbidden {
		t.Fatalf("unregistered device got a token: %d", code)
	}
	att, _ := ks.Attest(push.RegisterApp, push.RegisterNonce("dev-1", "0123456789abcdef"), "")
	forged := *att
	forged.Nonce = push.RegisterNonce("dev-1", "another-secret-0000")
	if code := do(t, g.register, map[string]any{"device": "dev-1", "secret": "another-secret-0000", "attestation": &forged}).Code; code != http.StatusForbidden {
		t.Fatalf("reused attestation for another secret: %d", code)
	}
	if code := do(t, g.register, map[string]any{"device": "dev-1", "secret": "0123456789abcdef", "attestation": att}).Code; code != http.StatusOK {
		t.Fatalf("register: %d", code)
	}
	if code := do(t, g.token, dev).Code; code != http.StatusOK {
		t.Fatalf("registered device: %d", code)
	}
	other, _ := keystore.Open(t.TempDir())
	att2, _ := other.Attest(push.RegisterApp, push.RegisterNonce("dev-1", "fedcba9876543210"), "")
	if code := do(t, g.register, map[string]any{"device": "dev-1", "secret": "fedcba9876543210", "attestation": att2}).Code; code != http.StatusForbidden {
		t.Fatalf("a device of another root took over the id: %d", code)
	}
}
