package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// phone-pkg products lists and sets as the developer dev.cert names,
// signed with dev.key, at $PHONE_STORE_SERVER's store by default.
func TestProducts(t *testing.T) {
	const app = "com.example.gems"
	pub, key, _ := ed25519.GenerateKey(nil)
	dir := t.TempDir()
	keyFile, certFile := filepath.Join(dir, "dev.key"), filepath.Join(dir, "dev.cert")
	cert, _ := json.Marshal(pkg.DevCert{Name: "Example", Pub: b64.EncodeToString(pub), Store: "store"})
	if os.WriteFile(keyFile, []byte(b64.EncodeToString(key.Seed())), 0o600) != nil || os.WriteFile(certFile, cert, 0o644) != nil {
		t.Fatal("cannot write the developer's files")
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tm, _ := strconv.ParseInt(r.Header.Get("X-Time"), 10, 64)
		sig, _ := b64.DecodeString(r.Header.Get("X-Signature"))
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(r.Body)
		msg := licence.ProductsListMsg("Example", tm, app)
		if r.Method == "POST" {
			msg = licence.ProductsMsg("Example", tm, app, body.Bytes())
		}
		if r.URL.Path != "/v1/developer/products" || r.URL.Query().Get("app") != app || !ed25519.Verify(pub, []byte(msg), sig) {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error": "bad signature"}`))
			return
		}
		if r.Method == "POST" {
			_, _ = w.Write([]byte(`{"products": [{"app": "com.example.gems", "kind": "app", "price": 800}], "removed": ["gems"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"products": [{"app": "com.example.gems", "kind": "app", "price": 600}]}`))
	}))
	defer ts.Close()
	t.Setenv(ui.EnvStoreServer, ts.URL)

	var out, stderr bytes.Buffer
	if err := products([]string{"list", "-key", keyFile, "-cert", certFile, "-toml", app}, &out, &stderr); err != nil ||
		!strings.Contains(out.String(), "\n[[products]]\nkind = \"app\"\nprice = 600  # \u00a56.00\n") {
		t.Fatalf("list: %v\n%s", err, out.String())
	}
	file := filepath.Join(dir, "products.toml")
	if err := os.WriteFile(file, bytes.ReplaceAll(out.Bytes(), []byte("600"), []byte("800")), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := products([]string{"set", "-key", keyFile, "-cert", certFile, app, file}, &out, &stderr); err != nil ||
		out.String() != app+": 1 product set\n  gems taken off sale\n" {
		t.Fatalf("set: %v\n%s", err, out.String())
	}
	if err := products([]string{"lists", app}, &out, &stderr); err == nil || !strings.HasPrefix(err.Error(), "usage: phone-pkg products list") {
		t.Fatalf("a wrong command: %v", err)
	}
}
