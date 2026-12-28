package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/appstore"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/storedev"
)

// mainArgs has the test binary run phone-pkg with these arguments, one a
// line.
const mainArgs = "PHONE_PKG_TEST_ARGS"

func TestMain(m *testing.M) {
	if args := os.Getenv(mainArgs); args != "" {
		os.Args = append(os.Args[:1], strings.Split(args, "\n")...)
		main()
		return
	}
	os.Exit(m.Run())
}

// phonePkg runs phone-pkg with args: what it wrote to stdout and stderr,
// and its exit status.
func phonePkg(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), mainArgs+"="+strings.Join(args, "\n"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return stdout.String(), stderr.String(), exit.ExitCode()
	case err != nil:
		t.Fatal(err)
	}
	return stdout.String(), stderr.String(), 0
}

const staff = "staff-token"

// agreementV is version v of a store's developer agreement.
func agreementV(v string) appstore.Agreement {
	sum := sha256.Sum256([]byte("The developer agreement, version " + v))
	return appstore.Agreement{ID: "kario-store", Version: v, SHA256: hex.EncodeToString(sum[:]), URL: "https://store.example/agreement/" + v}
}

// testStore is the store backend's own code (appstore, which
// phone-storesrv runs), with agreement in force (nil: none), required of
// developers at once. answered, when not nil, runs on what it answers to
// GET /v1/agreement, before phone-pkg reads it: what phone-pkg reads.
func testStore(t *testing.T, agreement *appstore.Agreement, answered func(*appstore.Server, []byte) []byte) (*appstore.Server, *httptest.Server) {
	t.Helper()
	root, err := pkg.DevStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root.Name = "store"
	srv := appstore.New(t.TempDir(), root, staff)
	if agreement != nil {
		if err := srv.SetAgreement(agreement, 0); err != nil {
			t.Fatal(err)
		}
	}
	routes := srv.Routes()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if answered == nil || r.URL.Path != "/v1/agreement" {
			routes.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, r)
		w.WriteHeader(rec.Code)
		_, _ = w.Write(answered(srv, rec.Body.Bytes()))
	}))
	t.Cleanup(ts.Close)
	return srv, ts
}

// asStaff sends the staff's request and decodes the answer into out.
func asStaff(t *testing.T, ts *httptest.Server, method, path string, out any) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+staff)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("%s %s: %d", method, path, res.StatusCode)
	}
	if out != nil {
		_ = json.NewDecoder(res.Body).Decode(out)
	}
}

// accepted is what the staff read of the developers' acceptances.
type accepted struct {
	Developers []struct {
		Name       string
		Accepted   *bool
		Agreements []appstore.Acceptance
	}
}

// developer is a developer's key and certificate files, the key made by
// phone-pkg keygen, and the flags register takes for them.
func developer(t *testing.T, ts *httptest.Server, name, number string) (key, cert string, flags []string) {
	t.Helper()
	dir := t.TempDir()
	key, cert = filepath.Join(dir, "dev.key"), filepath.Join(dir, "dev.cert")
	if out, errs, code := phonePkg(t, "keygen", "-key", key); code != 0 {
		t.Fatalf("keygen: %d %s%s", code, out, errs)
	}
	return key, cert, []string{"register", "-store", ts.URL, "-key", key, "-name", name, "-kind", "company", "-number", number, "-cert", cert}
}

// phone-pkg register -accept-agreement prints the developer agreement the
// store has in force and accepts that version with the registration,
// signed with the key file's key; the store keeps the acceptance, and once
// the staff verified the developer it takes their upload, though the
// agreement's transition is over. A developer registering without the flag
// is told, in one line, how to accept it, and the store refuses their
// upload until they do.
func TestRegisterAcceptingAgreement(t *testing.T) {
	v1 := agreementV("1")
	_, ts := testStore(t, &v1, nil)
	aliceKey, aliceCert, alice := developer(t, ts, "Alice Developer", "91110108MA01ABCD2H")
	bobKey, bobCert, bob := developer(t, ts, "Bob Developer", "91310000MA1FL0000N")
	var in struct{ Due string }
	res, err := http.Get(ts.URL + "/v1/agreement")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(res.Body).Decode(&in); err != nil || in.Due == "" {
		t.Fatalf("the agreement in force: %v %+v", err, in)
	}
	res.Body.Close()
	about := "developer agreement kario-store version 1: https://store.example/agreement/1\nthe SHA-256 of its text: " + v1.SHA256 +
		"\nrequired of developers who submit or change products from " + in.Due + "\n"
	pending := func(name string) string {
		return "registered " + name + ": pending  (run register again once the store has verified you)\n"
	}

	out, errs, code := phonePkg(t, append(alice, "-accept-agreement")...)
	if code != 0 || !strings.HasPrefix(out, about+pending("Alice Developer")+"Alice Developer accepted the developer agreement kario-store version 1 at 20") ||
		strings.Count(out, "\n") != 5 || errs != "" {
		t.Fatalf("register -accept-agreement: %d\n%s%s", code, out, errs)
	}
	hint := "the store requires developer agreement kario-store version 1 (https://store.example/agreement/1) of developers who submit or change products from " +
		in.Due + ": read it, then accept it: kario accept -store " + ts.URL + " -key " + bobKey + ` -name "Bob Developer" 1 (or phone-pkg register -accept-agreement)` + "\n"
	if out, errs, code := phonePkg(t, bob...); code != 0 || out != pending("Bob Developer")+hint || errs != "" {
		t.Fatalf("register without -accept-agreement: %d\n%s%s", code, out, errs)
	}

	var st accepted
	asStaff(t, ts, "GET", "/v1/admin/agreement", &st)
	if len(st.Developers) != 2 || st.Developers[0].Name != "Alice Developer" || st.Developers[0].Accepted == nil || !*st.Developers[0].Accepted ||
		len(st.Developers[0].Agreements) != 1 || st.Developers[1].Accepted == nil || *st.Developers[1].Accepted {
		t.Fatalf("what the store keeps: %+v", st)
	}
	got := st.Developers[0].Agreements[0]
	key, err := storedev.ReadKey(aliceKey)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := time.Parse(time.RFC3339, got.At)
	sig, _ := b64.DecodeString(got.Signature)
	if got.ID != v1.ID || got.Version != v1.Version || got.SHA256 != v1.SHA256 ||
		!ed25519.Verify(key.Public().(ed25519.PublicKey), []byte(pkg.AgreementMsg("Alice Developer", at.Unix(), v1.ID, v1.Version, v1.SHA256)), sig) {
		t.Fatalf("Alice's acceptance: %+v", got)
	}

	for _, name := range []string{"Alice Developer", "Bob Developer"} {
		asStaff(t, ts, "POST", "/v1/admin/developers/"+url.PathEscape(name), nil)
	}
	if out, errs, code := phonePkg(t, alice...); code != 0 || out != "verified; certificate from store store in "+aliceCert+"\n" || errs != "" {
		t.Fatalf("Alice registers again once verified: %d\n%s%s", code, out, errs)
	}
	if out, errs, code := phonePkg(t, bob...); code != 0 || out != "verified; certificate from store store in "+bobCert+"\n"+hint || errs != "" {
		t.Fatalf("Bob registers again once verified: %d\n%s%s", code, out, errs)
	}

	upload := func(key, cert, app string) (string, string, int) {
		t.Helper()
		dir := t.TempDir()
		manifest, _ := json.Marshal(map[string]string{"id": app, "name": "To-do", "version": "1.0", "exec": "phone-app-x"})
		if os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0o644) != nil || os.WriteFile(filepath.Join(dir, "phone-app-x"), []byte("#!/bin/sh\n"), 0o755) != nil {
			t.Fatal("cannot write the app")
		}
		file := filepath.Join(t.TempDir(), "app.phoneapp")
		if out, errs, code := phonePkg(t, "build", "-key", key, "-cert", cert, "-o", file, dir); code != 0 {
			t.Fatalf("build %s: %d %s%s", app, code, out, errs)
		}
		return phonePkg(t, "submit", "-store", ts.URL, file)
	}
	if out, errs, code := upload(aliceKey, aliceCert, "org.example.alice"); code != 0 || out != "org.example.alice 1.0: pending_review\n" || errs != "" {
		t.Fatalf("Alice's upload: %d\n%s%s", code, out, errs)
	}
	if out, errs, code := upload(bobKey, bobCert, "org.example.bob"); code != 1 || out != "" ||
		!strings.HasPrefix(errs, "phone-pkg: store: developer agreement: accept kario-store version 1 (https://store.example/agreement/1, SHA-256 "+v1.SHA256+")") {
		t.Fatalf("Bob's upload: %d\n%s%s", code, out, errs)
	}
}

// At a store that asks for no developer agreement phone-pkg register
// -accept-agreement registers nobody and says why; without the flag it
// registers as it always did, saying nothing of an agreement.
func TestRegisterAcceptingNoAgreement(t *testing.T) {
	_, ts := testStore(t, nil, nil)
	_, _, carol := developer(t, ts, "Carol", "91110108MA01ABCD2H")
	if out, errs, code := phonePkg(t, append(carol, "-accept-agreement")...); code != 1 || out != "" ||
		errs != "phone-pkg: -accept-agreement: the store asks for no developer agreement: register without it\n" {
		t.Fatalf("register -accept-agreement: %d\n%s%s", code, out, errs)
	}
	var st accepted
	if asStaff(t, ts, "GET", "/v1/admin/agreement", &st); len(st.Developers) != 0 {
		t.Fatalf("registered: %+v", st)
	}
	if out, errs, code := phonePkg(t, carol...); code != 0 || out != "registered Carol: pending  (run register again once the store has verified you)\n" || errs != "" {
		t.Fatalf("register: %d\n%s%s", code, out, errs)
	}
}

// When the store's agreement changes between phone-pkg reading it and
// registering (another version comes into force, or what it read had
// another digest), the store refuses the acceptance and registers nobody;
// phone-pkg says which is in force and that nothing was taken.
func TestRegisterAgreementChanged(t *testing.T) {
	v1, v2 := agreementV("1"), agreementV("2")
	for name, c := range map[string]struct {
		answered func(*appstore.Server, []byte) []byte
		read     string
		inForce  appstore.Agreement
	}{
		"another version": {func(srv *appstore.Server, answer []byte) []byte {
			if err := srv.SetAgreement(&v2, 0); err != nil {
				t.Error(err)
			}
			return answer
		}, v1.SHA256, v2},
		"another digest": {func(_ *appstore.Server, answer []byte) []byte {
			return bytes.ReplaceAll(answer, []byte(v1.SHA256), []byte(v2.SHA256))
		}, v2.SHA256, v1},
	} {
		t.Run(name, func(t *testing.T) {
			_, ts := testStore(t, &v1, c.answered)
			_, _, dave := developer(t, ts, "Dave", "91110108MA01ABCD2H")
			out, errs, code := phonePkg(t, append(dave, "-accept-agreement")...)
			refused := "phone-pkg: store: the developer agreement in force is kario-store version " + c.inForce.Version + " (" + c.inForce.URL + ", SHA-256 " + c.inForce.SHA256 +
				"); not kario-store version 1 with SHA-256 " + c.read + ", which it gave before: the agreement changed since, the store took nothing: read the one in force, then accept it\n"
			if code != 1 || !strings.HasPrefix(out, "developer agreement kario-store version 1: https://store.example/agreement/1\nthe SHA-256 of its text: "+c.read+"\n") ||
				strings.Count(out, "\n") != 3 || errs != refused {
				t.Fatalf("register -accept-agreement: %d\n%s%s\nwant:\n%s", code, out, errs, refused)
			}
			var st accepted
			if asStaff(t, ts, "GET", "/v1/admin/agreement", &st); len(st.Developers) != 0 {
				t.Fatalf("registered: %+v", st)
			}
		})
	}
}
