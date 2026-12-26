package main

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// --notice-ca and --notice-private let a developer's test server on this
// machine, with a certificate of its own, take the notices; without
// either it does not.
func TestNoticeClient(t *testing.T) {
	var got atomic.Int32
	ts := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { got.Add(1) }))
	defer ts.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	post := func(caFile string, private bool) error {
		t.Helper()
		c, err := noticeClient(caFile, private)
		if err != nil {
			t.Fatal(err)
		}
		res, err := c.Post(ts.URL+"/n", "application/json", strings.NewReader("{}"))
		if err == nil {
			res.Body.Close()
		}
		return err
	}
	if err := post(ca, true); err != nil || got.Load() != 1 {
		t.Fatalf("with both: %v, %d posted", err, got.Load())
	}
	if err := post(ca, false); err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Errorf("to loopback without --notice-private: %v", err)
	}
	if err := post("", true); err == nil {
		t.Error("a certificate no root trusts was taken")
	}
	if got.Load() != 1 {
		t.Errorf("%d posted, want 1", got.Load())
	}
	if err := os.WriteFile(filepath.Join(dir, "none.pem"), []byte("not a certificate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(dir, "none.pem"), filepath.Join(dir, "missing.pem")} {
		if _, err := noticeClient(f, true); err == nil {
			t.Errorf("%s taken", filepath.Base(f))
		}
	}
}
