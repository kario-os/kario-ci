package main

import (
	"bytes"
	"crypto/ed25519"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/kario-os/kario/devctl"
)

// kario device logs in as the developer account with a key of this
// computer's own, made the first time as ssh-keygen would; when the phone
// refuses it, the key goes to the phone, which asks the person holding it,
// and once allowed the same command runs again, once.
func TestDeviceKey(t *testing.T) {
	phone, tmp, args := startFakePhone(t)
	keyFile := filepath.Join(tmp, "config", "devkey")
	allowed := filepath.Join(tmp, "allowed")
	t.Setenv("FAKE_SSH_ALLOWED", allowed)

	var mu sync.Mutex
	var offered []string
	answer := "allow"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		offered = append(offered, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
		if answer != "allow" {
			http.Error(w, answer, http.StatusForbidden)
			return
		}
		_ = os.WriteFile(allowed, nil, 0o644)
	}))
	defer srv.Close()
	offers := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(offered)
	}
	var hosts []string
	old := devKeyURL
	devKeyURL = func(host string) string {
		hosts = append(hosts, host)
		return srv.URL + devctl.KeyPath
	}
	defer func() { devKeyURL = old }()
	kario := func(a ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		err := deviceCommand(a, strings.NewReader(""), &out, &errOut)
		return out.String(), errOut.String(), err
	}

	out, errOut, err := kario("reload", "com.example.my_app")
	if err != nil || out != "reload com.example.my_app\n" {
		t.Fatalf("reload: %v %q %q", err, out, errOut)
	}
	pubLine, _ := os.ReadFile(keyFile + ".pub")
	pub, err := devctl.ParseKey(string(pubLine))
	if err != nil {
		t.Fatalf("%s.pub: %v", keyFile, err)
	}
	if st, err := os.Stat(keyFile); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the private key: %v %v", err, st)
	}
	raw, _ := os.ReadFile(keyFile)
	priv, err := ssh.ParseRawPrivateKey(raw)
	if err != nil {
		t.Fatalf("ssh cannot read the key: %v", err)
	}
	if k, ok := priv.(*ed25519.PrivateKey); !ok || !devctl.KeyOf(k.Public().(ed25519.PublicKey), "").Same(pub) {
		t.Fatalf("the private key is not the .pub's: %T", priv)
	}
	if o := offers(); len(o) != 1 || o[0] != "POST "+devctl.KeyPath+" "+pub.Line() || len(hosts) != 1 || hosts[0] != devctl.USBAddr {
		t.Fatalf("offered %q to %q", o, hosts)
	}
	if !strings.Contains(errOut, pub.Fingerprint()) || !strings.Contains(errOut, "allowed this computer") {
		t.Fatalf("what the computer was told: %q", errOut)
	}
	if ops := phone.ops(); len(ops) != 1 || ops[0] != devctl.OpReload {
		t.Fatalf("the phone was asked %v", ops)
	}

	// Known now: no question, the same key.
	if _, errOut, err := kario("restart", "com.example.my_app"); err != nil || len(offers()) != 1 || strings.Contains(errOut, "made this computer's key") {
		t.Fatalf("a second command: %v %q %d offers", err, errOut, len(offers()))
	}
	if again, _ := os.ReadFile(keyFile + ".pub"); !bytes.Equal(again, pubLine) {
		t.Fatal("the key changed")
	}

	// Refused on the phone: the reason, and no second try.
	os.Remove(allowed)
	mu.Lock()
	answer = "the person holding the phone did not allow this computer"
	mu.Unlock()
	before, _ := os.ReadFile(args)
	_, _, err = kario("uninstall", "com.example.my_app")
	if err == nil || !strings.Contains(err.Error(), "did not allow this computer") {
		t.Fatalf("a refused key: %v", err)
	}
	after, _ := os.ReadFile(args)
	if n := strings.Count(string(after[len(before):]), "\n"+devctl.Program+"\n"); n != 1 {
		t.Fatalf("ssh ran %d times after the refusal", n)
	}

	// The shell, whose error output goes out as it comes, tries again too.
	mu.Lock()
	answer = "allow"
	mu.Unlock()
	out, errOut, err = kario("shell", "echo", "on the phone")
	if err != nil || out != "on the phone\n" || !strings.Contains(errOut, "Permission denied (publickey)") {
		t.Fatalf("shell: %v %q %q", err, out, errOut)
	}

	// -key "": the ssh command's own keys, nothing offered.
	os.Remove(allowed)
	n := len(offers())
	before, _ = os.ReadFile(args)
	if _, _, err := kario("-key=", "reload", "com.example.my_app"); err == nil || len(offers()) != n {
		t.Fatalf("-key \"\": %v, %d offers", err, len(offers())-n)
	}
	if after, _ := os.ReadFile(args); strings.Contains(string(after[len(before):]), "-oIdentitiesOnly=yes") {
		t.Fatal("-key \"\" still named a key")
	}
}

// Without a configuration directory there is no key of ours, rather than a
// private key in a directory other users share.
func TestDefaultDevKeyNeedsAConfigDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("$XDG_CONFIG_HOME and $HOME name the configuration directory on Linux")
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if k := defaultDevKey(); k != "" {
		t.Errorf("without a configuration directory: %s", k)
	}
	t.Setenv("XDG_CONFIG_HOME", "/cfg")
	if k := defaultDevKey(); k != "/cfg/kario/devkey" {
		t.Errorf("with one: %s", k)
	}
}
