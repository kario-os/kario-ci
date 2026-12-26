package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// phone-pkg notices sets and shows an app's notice URL and reads the log
// as the developer dev.cert names, signed with dev.key, and saves the
// store's revocation list, at $PHONE_STORE_SERVER's store by default.
func TestNotices(t *testing.T) {
	const app = "com.example.gems"
	pub, key, _ := ed25519.GenerateKey(nil)
	dir := t.TempDir()
	keyFile, certFile := filepath.Join(dir, "dev.key"), filepath.Join(dir, "dev.cert")
	cert, _ := json.Marshal(pkg.DevCert{Name: "Example", Pub: b64.EncodeToString(pub), Store: "store"})
	if os.WriteFile(keyFile, []byte(b64.EncodeToString(key.Seed())), 0o600) != nil || os.WriteFile(certFile, cert, 0o644) != nil {
		t.Fatal("cannot write the developer's files")
	}
	_, rootKey, _ := ed25519.GenerateKey(nil)
	store := &pkg.Store{Name: "store", Key: rootKey}
	rv, err := store.SignRevocations(pkg.Revocations{Issued: 1, Revoked: []pkg.Revoked{}})
	if err != nil {
		t.Fatal(err)
	}
	list, _ := json.Marshal(rv)
	var kept atomic.Value
	kept.Store("")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/revocations" {
			_, _ = w.Write(list)
			return
		}
		tm, _ := strconv.ParseInt(r.Header.Get("X-Time"), 10, 64)
		sig, _ := b64.DecodeString(r.Header.Get("X-Signature"))
		body, _ := io.ReadAll(r.Body)
		msg := licence.NoticeURLReadMsg("Example", tm, app)
		switch {
		case r.URL.Path == "/v1/iap/notices":
			msg = licence.NoticesMsg("Example", tm)
		case r.Method == "POST":
			msg = licence.NoticeURLMsg("Example", tm, app, body)
		}
		if !ed25519.Verify(pub, []byte(msg), sig) || r.URL.Path != "/v1/iap/notices" && r.URL.Query().Get("app") != app {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error": "bad signature"}`))
			return
		}
		switch {
		case r.URL.Path == "/v1/iap/notices" && r.URL.Query().Get("since") == "0":
			_, _ = w.Write([]byte(`{"notices": [{"seq": 1, "notice": "r", "app": "com.example.gems", "status": "pending", "tries": 2, "retry": 1800000000, "error": "HTTP 503"}], "next": 1}`))
		case r.URL.Path == "/v1/iap/notices":
			_, _ = w.Write([]byte(`{"notices": [], "next": 1}`))
		case r.Method == "POST":
			var req struct{ URL string }
			_ = json.Unmarshal(body, &req)
			kept.Store(req.URL)
			_ = json.NewEncoder(w).Encode(licence.NoticeURL{App: app, URL: req.URL})
		default:
			_ = json.NewEncoder(w).Encode(licence.NoticeURL{App: app, URL: kept.Load().(string)})
		}
	}))
	defer ts.Close()
	t.Setenv(ui.EnvStoreServer, ts.URL)

	var out, stderr bytes.Buffer
	if err := notices([]string{"url", "set", "-key", keyFile, "-cert", certFile, app, "https://dev.example.com/n"}, nil, &out, &stderr); err != nil ||
		out.String() != app+": notices go to https://dev.example.com/n\n" {
		t.Fatalf("url set: %v %q", err, out.String())
	}
	out.Reset()
	if err := notices([]string{"url", "show", "-key", keyFile, "-cert", certFile, app}, nil, &out, &stderr); err != nil ||
		out.String() != app+": notices go to https://dev.example.com/n\n" {
		t.Fatalf("url show: %v %q", err, out.String())
	}
	out.Reset()
	if err := notices([]string{"log", "-key", keyFile, "-cert", certFile}, nil, &out, &stderr); err != nil ||
		!strings.Contains(out.String(), " pending ") || !strings.Contains(out.String(), " HTTP 503\n") ||
		!strings.HasSuffix(out.String(), "next: 1 (phone-pkg notices log -since 1 lists the notices after these)\n") {
		t.Fatalf("log: %v\n%s", err, out.String())
	}
	root, saved := filepath.Join(dir, "store.pub"), filepath.Join(dir, "revocations.json")
	if os.WriteFile(root, []byte(store.Keys().String()), 0o644) != nil {
		t.Fatal("cannot write the store's root")
	}
	out.Reset()
	if err := notices([]string{"revocations", "-root", root, "-out", saved}, nil, &out, &stderr); err != nil ||
		out.String() != "store \"store\"'s revocation list saved in "+saved+": 0 licence keys retired\n" {
		t.Fatalf("revocations: %v %q", err, out.String())
	}
	if err := notices([]string{"lists"}, nil, &out, &stderr); err == nil || !strings.HasPrefix(err.Error(), "usage: phone-pkg notices url set") {
		t.Fatalf("a wrong command: %v", err)
	}
}
