package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/appstore"
	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
)

// kario notices against the store backend: the notice URL of an app
// waiting for review set, kept across the store's restart, shown and
// cleared, a plain http URL and someone else's app refused in the store's
// words; the log of a developer with no sales; a notice signed as the
// store signs them verified against its root, from a file and from
// stdin, and refused once changed. Once the store retires the licence key
// that signed it, the notice verifies without the store's revocation
// list, with a warning, and not with the list kario notices revocations
// saved; the list changed is refused.
func TestNoticesAtStore(t *testing.T) {
	st := newTestStore(t)
	if s, err := st.release(t, newTestProject(t), 100); err != nil || s.Status != "pending_review" {
		t.Fatalf("release: %+v %v", s, err)
	}
	const app = "com.example.my_app"
	var errs bytes.Buffer
	run := func(stdin string, words ...string) (string, error) {
		t.Helper()
		args := slices.Clone(words)
		if words[0] != "verify" && words[0] != "revocations" {
			n := 1
			if words[0] == "url" {
				n = 2
			}
			args = append(append(slices.Clone(words[:n]), "-store", st.ts.URL, "-key", st.o.key, "-cert", st.o.cert), words[n:]...)
		}
		var out bytes.Buffer
		errs.Reset()
		err := noticesCommand(args, strings.NewReader(stdin), &out, &errs)
		return out.String(), err
	}
	none := app + ": no notice URL: its notices are in the log only (kario notices log)\n"
	if out, err := run("", "url", "show", app); err != nil || out != none {
		t.Fatalf("show: %v %q", err, out)
	}
	if _, err := run("", "url", "set", app, "http://dev.example.com/kario/notices"); err == nil || err.Error() != "store: a notice URL is https, with a host" {
		t.Fatalf("a plain http URL: %v", err)
	}
	const u = "https://dev.example.com/kario/notices"
	if out, err := run("", "url", "set", app, u); err != nil || out != app+": notices go to "+u+"\n" {
		t.Fatalf("set: %v %q", err, out)
	}
	st.restart(t, nil)
	if out, err := run("", "url", "show", app); err != nil || out != app+": notices go to "+u+"\n" {
		t.Fatalf("show after the store's restart: %v %q", err, out)
	}
	if _, err := run("", "url", "set", "com.example.other", u); err == nil ||
		!strings.Contains(err.Error(), `store: only the app's developer sets where its notices go (as "Example": the store keeps an app's notice URL for its verified developer`) {
		t.Fatalf("another's app: %v", err)
	}
	if out, err := run("", "url", "clear", app); err != nil || !strings.HasPrefix(out, app+": no notice URL: the store sends no more notices") {
		t.Fatalf("clear: %v %q", err, out)
	}
	if out, err := run("", "url", "show", app); err != nil || out != none {
		t.Fatalf("show once cleared: %v %q", err, out)
	}
	if out, err := run("", "log"); err != nil || out != "no notices after 0\n" {
		t.Fatalf("log: %v %q", err, out)
	}

	pub, key, _ := ed25519.GenerateKey(nil)
	now := time.Now()
	cert, err := licence.Certify(st.root.Key, st.root.Name, pub, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := (&licence.Signer{Key: key, Cert: cert}).Sign(licence.FormatNotice, licence.Notice{ID: "n1", Type: licence.NoticePurchased, App: app,
		Product: "gems_100", Kind: licence.KindConsumable, Transaction: "t1", User: "u1", Time: now.Unix(), Environment: licence.Sandbox}, now)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root, notice := filepath.Join(dir, "store.pub"), filepath.Join(t.TempDir(), "notice.json")
	if os.WriteFile(root, []byte(appstore.PublicText(st.root)), 0o644) != nil || os.WriteFile(notice, raw, 0o644) != nil {
		t.Fatal("cannot write the root and the notice")
	}
	verified := "the notice verifies: signed for store \"store\", purchased t1 of " + app + "\n{\n  \"id\": \"n1\",\n"
	if out, err := run("", "verify", "-root", root, notice); err != nil || !strings.HasPrefix(out, verified) || !strings.Contains(out, "\"product\": \"gems_100\"") {
		t.Fatalf("verify: %v\n%s", err, out)
	}
	if out, err := run(string(raw), "verify", "-root", dir); err != nil || !strings.HasPrefix(out, verified) {
		t.Fatalf("verify from stdin: %v\n%s", err, out)
	}
	var record map[string]any
	_ = json.Unmarshal(raw, &record)
	body, _ := record["body"].(string)
	if record["body"] = strings.Replace(body, `"transaction":"t1"`, `"transaction":"t2"`, 1); record["body"] == body {
		t.Fatalf("the notice's body was not changed: %s", body)
	}
	changed, _ := json.Marshal(record)
	if _, err := run(string(changed), "verify", "-root", root); err == nil || !strings.HasPrefix(err.Error(), "the notice does not verify: ") {
		t.Fatalf("a changed notice: %v", err)
	}
	if _, err := run("", "verify", "-root", t.TempDir(), notice); err == nil || !strings.Contains(err.Error(), "has no store's root (<store>.pub)") {
		t.Fatalf("a directory without a root: %v", err)
	}

	t.Setenv("KARIO_STORE", st.ts.URL)
	list := filepath.Join(dir, "revocations.json")
	if out, err := run("", "revocations", "-root", root, "-out", list); err != nil || out != "store \"store\"'s revocation list saved in "+list+": 0 licence keys retired\n" {
		t.Fatalf("revocations: %v %q", err, out)
	}
	if os.WriteFile(filepath.Join(st.dir, "licence.key"), []byte(base64.StdEncoding.EncodeToString(key.Seed())+"\n"), 0o600) != nil {
		t.Fatal("cannot give the store the notice's licence key")
	}
	var res struct{ Retired string }
	if code := st.post(t, "/v1/admin/licence-key/retire", staff, map[string]any{"at": now.Unix(), "reason": "leaked"}, &res); code != 200 || res.Retired != keyset.ID(pub) {
		t.Fatalf("retire the notice's licence key: %d %+v", code, res)
	}
	if out, err := run("", "verify", "-root", root, notice); err != nil || !strings.HasPrefix(out, verified) ||
		errs.String() != "kario notices: warning: the licence keys the store retired were not checked: save its revocation list with kario notices revocations and give it with -revocations\n" {
		t.Fatalf("verify without the list: %v %q\n%s", err, errs.String(), out)
	}
	retired := keyset.ID(pub) + " from " + now.Format(time.DateTime) + ": leaked"
	if out, err := run("", "revocations", "-root", root, "-out", list); err != nil || out != "store \"store\"'s revocation list saved in "+list+": 1 licence key retired\n  "+retired+"\n" {
		t.Fatalf("revocations once the key is retired: %v %q", err, out)
	}
	if out, err := run(string(raw), "verify", "-root", dir, "-revocations", list); err == nil || out != "" ||
		err.Error() != "the notice does not verify: signed with a licence key the store took back ("+retired+"), and the notice is dated from then on" {
		t.Fatalf("verify with the list: %v %q", err, out)
	}
	var moved map[string]any
	saved, _ := os.ReadFile(list)
	if json.Unmarshal(saved, &moved) != nil {
		t.Fatalf("the saved list: %s", saved)
	}
	moved["keys"] = []pkg.RetiredKey{{Key: keyset.ID(pub), At: now.Unix() + 3600, Reason: "leaked"}}
	movedList := filepath.Join(t.TempDir(), "revocations.json")
	if raw, _ := json.Marshal(moved); os.WriteFile(movedList, raw, 0o644) != nil {
		t.Fatal("cannot write the changed list")
	}
	if _, err := run("", "verify", "-root", root, "-revocations", movedList, notice); err == nil ||
		!strings.HasPrefix(err.Error(), "the revocation list "+movedList+" does not verify: the revocation list's retired keys are not signed by the store") {
		t.Fatalf("verify with the list changed: %v", err)
	}
	t.Setenv("HOME", t.TempDir())
	if _, err := run("", "verify", notice); err == nil || !strings.Contains(err.Error(), filepath.Join(".local", "state", "phone-sim", "state", "factory", "stores")) {
		t.Fatalf("no simulated store's root: %v", err)
	}

	var sink bytes.Buffer
	t.Setenv("KARIO_STORE", "")
	if err := noticesCommand([]string{"log", "-key", st.o.key, "-cert", st.o.cert}, nil, &sink, &sink); err == nil || !strings.Contains(err.Error(), "$KARIO_STORE") {
		t.Fatalf("no store: %v", err)
	}
	if err := noticesCommand([]string{"url", "set", app}, nil, &sink, &sink); err == nil || !strings.HasPrefix(err.Error(), "usage: kario notices url set") {
		t.Fatalf("set without a URL: %v", err)
	}
	if err := noticesCommand([]string{"urls"}, nil, &sink, &sink); err == nil || !strings.HasPrefix(err.Error(), "usage: kario notices url set") {
		t.Fatalf("a wrong command: %v", err)
	}
}
