package appstore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/storedev"
)

// devFiles writes dev's key and certificate as phone-pkg keygen and
// register do, and gives the flags that name them.
func devFiles(t *testing.T, dev pkg.Developer) []string {
	t.Helper()
	dir := t.TempDir()
	key, cert := filepath.Join(dir, "dev.key"), filepath.Join(dir, "dev.cert")
	raw, _ := json.Marshal(dev.Cert)
	if os.WriteFile(key, []byte(b64.EncodeToString(dev.Key.Seed())+"\n"), 0o600) != nil || os.WriteFile(cert, raw, 0o644) != nil {
		t.Fatal("cannot write the developer's files")
	}
	return []string{"-key", key, "-cert", cert}
}

// kario notices (package storedev) against the store: the app's developer
// sets (twice at once: the store takes a signature once), shows and
// clears its notice URL; the store refuses a plain http URL and another
// developer. The log lists a notice delivered and one still tried, from
// -since on and as JSON; verify takes a notice the store posted and
// refuses it changed or under another store's root. Once the staff retire
// the licence key that signed it, verify passes it without the store's
// revocation list, saying the keys were not checked, and refuses it with
// the list revocations saved; another store's list is refused.
func TestNoticesCommand(t *testing.T) {
	f := newBuyFixture(t)
	alice := devFiles(t, f.dev)
	bob := devFiles(t, developer(t, f.ts, "Bob", "91310000MA1FL0000N"))
	var errs bytes.Buffer
	run := func(who []string, stdin string, words ...string) (string, error) {
		t.Helper()
		n := 1
		if words[0] == "url" {
			n = 2
		}
		args := append(append(slices.Clone(words[:n]), who...), words[n:]...)
		var out bytes.Buffer
		errs.Reset()
		err := storedev.NoticesCommand("kario notices", args, f.ts.URL, "$KARIO_STORE", strings.NewReader(stdin), &out, &errs)
		return out.String(), err
	}
	none := paidApp + ": no notice URL: its notices are in the log only (kario notices log)\n"
	if out, err := run(alice, "", "url", "show", paidApp); err != nil || out != none {
		t.Fatalf("show without a URL: %v %q", err, out)
	}
	if _, err := run(alice, "", "url", "set", paidApp, "http://dev.example.com/n"); err == nil || err.Error() != "store: a notice URL is https, with a host" {
		t.Fatalf("a plain http URL: %v", err)
	}
	if _, err := run(bob, "", "url", "set", paidApp, "https://bob.example.com/n"); err == nil || !strings.HasPrefix(err.Error(),
		`store: only the app's developer sets where its notices go (as "Bob": the store keeps an app's notice URL for its verified developer`) {
		t.Fatalf("another developer's app: %v", err)
	}
	if _, err := run(bob, "", "url", "show", paidApp); err == nil || !strings.HasPrefix(err.Error(), `store: only the app's developer reads where its notices go (as "Bob"`) {
		t.Fatalf("another developer reads it: %v", err)
	}
	sink := newNoticeSink(t)
	u := sink.ts.URL + "/kario/notices"
	for range 2 {
		if out, err := run(alice, "", "url", "set", paidApp, u); err != nil || out != paidApp+": notices go to "+u+"\n" {
			t.Fatalf("set: %v %q", err, out)
		}
	}
	if out, err := run(alice, "", "url", "show", paidApp); err != nil || out != paidApp+": notices go to "+u+"\n" {
		t.Fatalf("show: %v %q", err, out)
	}

	phone := f.phone("alice@kario.test")
	gold, _ := f.verifier().Receipt([]byte(phone.buy(t, "gold", 1, 1200, "").Receipt))
	f.pass(sink.ts.Client())
	sink.mu.Lock()
	sink.fail = []int{500}
	sink.mu.Unlock()
	gems, _ := f.verifier().Receipt([]byte(phone.buy(t, "gems", 1, 100, "").Receipt))
	f.pass(sink.ts.Client())
	at := func(d time.Duration) string { return f.clock.Add(d).Format(time.DateTime) }
	header := "SEQ TIME APP TYPE PRODUCT TRANSACTION STATUS TRIES NEXT TRY / DELIVERED ERROR"
	delivered := fmt.Sprintf("1 %s %s purchased gold %s delivered 1 %s -", at(0), paidApp, gold.Transaction, at(0))
	pending := fmt.Sprintf("2 %s %s purchased gems %s pending 1 %s HTTP 500", at(0), paidApp, gems.Transaction, at(time.Minute))
	table := func(out string) []string {
		var rows []string
		for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
			rows = append(rows, strings.Join(strings.Fields(l), " "))
		}
		return rows
	}
	next := "next: 2 (kario notices log -since 2 lists the notices after these)"
	if out, err := run(alice, "", "log"); err != nil || !slices.Equal(table(out), []string{header, delivered, pending, next}) {
		t.Fatalf("log: %v\n%s", err, out)
	}
	if out, err := run(alice, "", "log", "-since", "1"); err != nil || !slices.Equal(table(out), []string{header, pending, next}) {
		t.Fatalf("log -since 1: %v\n%s", err, out)
	}
	if out, err := run(alice, "", "log", "-since", "2"); err != nil || out != "no notices after 2\n" {
		t.Fatalf("log -since 2: %v %q", err, out)
	}
	out, err := run(alice, "", "log", "-json")
	var l licence.NoticeLog
	if err != nil || json.Unmarshal([]byte(out), &l) != nil || l.Next != 2 || len(l.Notices) != 2 || l.Notices[0].Notice != sink.bodies()[0] ||
		l.Notices[0].Status != "delivered" || l.Notices[1].Status != "pending" || l.Notices[1].Error != "HTTP 500" || l.Notices[1].Retry != f.clock.Add(time.Minute).Unix() {
		t.Fatalf("log -json: %v\n%s", err, out)
	}
	if out, err := run(bob, "", "log"); err != nil || out != "no notices after 0\n" {
		t.Fatalf("another developer's log: %v %q", err, out)
	}

	dir := t.TempDir()
	root := filepath.Join(dir, "store.pub")
	notice := filepath.Join(dir, "notice.json")
	var record map[string]any
	if os.WriteFile(root, []byte(PublicText(f.srv.store)), 0o644) != nil || os.WriteFile(notice, []byte(sink.bodies()[0]+"\n"), 0o644) != nil ||
		json.Unmarshal([]byte(sink.bodies()[0]), &record) != nil {
		t.Fatal("cannot write the root and the notice")
	}
	verified := fmt.Sprintf("the notice verifies: signed for store \"store\", purchased %s of %s\n", gold.Transaction, paidApp)
	if out, err := run(nil, "", "verify", "-root", root, notice); err != nil || !strings.HasPrefix(out, verified) || !strings.Contains(out, "\n  \"product\": \"gold\",\n") {
		t.Fatalf("verify: %v\n%s", err, out)
	}
	if out, err := run(nil, sink.bodies()[0], "verify", "-root", dir); err != nil || !strings.HasPrefix(out, verified) {
		t.Fatalf("verify from stdin, the roots in a directory: %v\n%s", err, out)
	}
	body, _ := record["body"].(string)
	if record["body"] = strings.Replace(body, `"product":"gold"`, `"product":"gems"`, 1); record["body"] == body {
		t.Fatalf("the notice's body was not changed: %s", body)
	}
	changed, _ := json.Marshal(record)
	if _, err := run(nil, string(changed), "verify", "-root", root, "-"); err == nil || !strings.HasPrefix(err.Error(), "the notice does not verify: ") {
		t.Fatalf("a changed notice: %v", err)
	}
	other, err := pkg.DevStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if os.WriteFile(root, []byte(other.Keys().String()), 0o644) != nil {
		t.Fatal("cannot write the other root")
	}
	if _, err := run(nil, "", "verify", "-root", root, notice); err == nil || !strings.HasPrefix(err.Error(), "the notice does not verify: ") {
		t.Fatalf("under another store's root: %v", err)
	}

	if out, err := run(alice, "", "url", "clear", paidApp); err != nil ||
		out != paidApp+": no notice URL: the store sends no more notices, those not delivered yet included; they stay in the log (kario notices log)\n" {
		t.Fatalf("clear: %v %q", err, out)
	}
	if out, err := run(alice, "", "url", "show", paidApp); err != nil || out != none {
		t.Fatalf("show once cleared: %v %q", err, out)
	}
	notSent := fmt.Sprintf("2 %s %s purchased gems %s not sent 1 - HTTP 500", at(0), paidApp, gems.Transaction)
	if out, err := run(alice, "", "log", "-since", "1"); err != nil || !slices.Equal(table(out), []string{header, notSent, next}) {
		t.Fatalf("log once cleared: %v\n%s", err, out)
	}
	if _, err := run(alice, "", "url", "set", paidApp, ""); err == nil || err.Error() != "kario notices url clear takes the notice URL away" {
		t.Fatalf("set to nothing: %v", err)
	}

	if os.WriteFile(root, []byte(PublicText(f.srv.store)), 0o644) != nil {
		t.Fatal("cannot write the root")
	}
	list := filepath.Join(dir, "revocations.json")
	if out, err := run(nil, "", "revocations", "-root", root, "-out", list); err != nil || out != "store \"store\"'s revocation list saved in "+list+": 0 licence keys retired\n" {
		t.Fatalf("revocations: %v %q", err, out)
	}
	if out, err := run(nil, "", "verify", "-root", root, "-revocations", list, notice); err != nil || !strings.HasPrefix(out, verified) || errs.Len() != 0 {
		t.Fatalf("verify with a list retiring nothing: %v %q\n%s", err, errs.String(), out)
	}
	n, err := f.verifier().Notice([]byte(sink.bodies()[0]))
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := licence.Parse([]byte(sink.bodies()[0]))
	var res struct{ Retired string }
	if code := call(t, "POST", f.ts.URL+"/v1/admin/licence-key/retire", token, map[string]any{"at": n.Time, "reason": "leaked"}, &res); code != 200 || res.Retired != rec.Key {
		t.Fatalf("retire the key that signed the notice (%s): %d %+v", rec.Key, code, res)
	}
	if out, err := run(nil, "", "verify", "-root", root, notice); err != nil || !strings.HasPrefix(out, verified) ||
		errs.String() != "kario notices: warning: the licence keys the store retired were not checked: save its revocation list with kario notices revocations and give it with -revocations\n" {
		t.Fatalf("verify without the list: %v %q\n%s", err, errs.String(), out)
	}
	retired := rec.Key + " from " + time.Unix(n.Time, 0).Format(time.DateTime) + ": leaked"
	if out, err := run(nil, "", "verify", "-root", root, "-revocations", list, notice); err != nil || !strings.HasPrefix(out, verified) {
		t.Fatalf("verify with the list saved before the key was retired: %v\n%s", err, out)
	}
	if out, err := run(nil, "", "revocations", "-root", root, "-out", list); err != nil || out != "store \"store\"'s revocation list saved in "+list+": 1 licence key retired\n  "+retired+"\n" {
		t.Fatalf("revocations once the key is retired: %v %q", err, out)
	}
	if out, err := run(nil, "", "verify", "-root", root, "-revocations", list, notice); err == nil || out != "" ||
		err.Error() != "the notice does not verify: signed with a licence key the store took back ("+retired+"), and the notice is dated from then on" {
		t.Fatalf("verify with the list: %v %q", err, out)
	}
	otherRoot, otherList := filepath.Join(dir, "dev.pub"), filepath.Join(dir, "other.json")
	rv, err := other.SignRevocations(pkg.Revocations{Issued: 1, Revoked: []pkg.Revoked{}})
	raw, _ := json.Marshal(rv)
	if err != nil || os.WriteFile(otherRoot, []byte(other.Keys().String()), 0o644) != nil || os.WriteFile(otherList, raw, 0o644) != nil {
		t.Fatal("cannot write the other store's root and list")
	}
	if _, err := run(nil, "", "verify", "-root", root, "-revocations", otherList, notice); err == nil ||
		err.Error() != "the revocation list "+otherList+" does not verify: it is the list of a store the root given does not name" {
		t.Fatalf("verify with another store's list: %v", err)
	}
	if _, err := run(nil, "", "revocations", "-root", otherRoot, "-out", otherList); err == nil ||
		err.Error() != "the revocation list "+f.ts.URL+" sent does not verify, so it was not saved: it is the list of a store the root given does not name" {
		t.Fatalf("revocations under another store's root: %v", err)
	}
	if saved, _ := os.ReadFile(otherList); !bytes.Equal(saved, raw) {
		t.Fatalf("a list refused replaced the file: %s", saved)
	}
}
