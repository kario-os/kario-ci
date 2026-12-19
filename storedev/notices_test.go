package storedev

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
)

// The notice requests are signed as the store checks them; the log is
// read page after page to its end; a URL the store took already in that
// second is signed again; an older store's missing requests are said so.
func TestNoticesClient(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	var log []licence.LoggedNotice
	for seq := range int64(5) {
		log = append(log, licence.LoggedNotice{Seq: seq + 1, Notice: "r", App: app, Status: "delivered", Tries: 1})
	}
	var pages, posts, missing atomic.Int32
	var conflict atomic.Bool
	var kept atomic.Value
	kept.Store("")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		tm, _ := strconv.ParseInt(r.Header.Get("X-Time"), 10, 64)
		sig, _ := b64.DecodeString(r.Header.Get("X-Signature"))
		msg := licence.NoticeURLReadMsg("Ex ample", tm, r.URL.Query().Get("app"))
		switch {
		case r.URL.Path == "/v1/iap/notices":
			msg = licence.NoticesMsg("Ex ample", tm)
		case r.Method == "POST":
			msg = licence.NoticeURLMsg("Ex ample", tm, r.URL.Query().Get("app"), body)
		}
		if r.Header.Get("X-Developer") != "Ex%20ample" || !ed25519.Verify(pub, []byte(msg), sig) {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error": "bad signature"}`))
			return
		}
		if code := int(missing.Load()); code != 0 && r.URL.Path == noticeURLPath {
			w.WriteHeader(code)
			return
		}
		switch {
		case r.URL.Path == "/v1/iap/notices":
			pages.Add(1)
			since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
			page := licence.NoticeLog{Notices: []licence.LoggedNotice{}, Next: since}
			for _, n := range log {
				if n.Seq > since && len(page.Notices) < 2 {
					page.Notices, page.Next = append(page.Notices, n), n.Seq
				}
			}
			_ = json.NewEncoder(w).Encode(page)
		case r.Method == "POST":
			posts.Add(1)
			if conflict.CompareAndSwap(true, false) {
				w.WriteHeader(409)
				_, _ = w.Write([]byte(`{"error": "this request was sent already: sign it again"}`))
				return
			}
			var req struct{ URL string }
			_ = json.Unmarshal(body, &req)
			kept.Store(req.URL)
			_ = json.NewEncoder(w).Encode(licence.NoticeURL{App: app, URL: req.URL})
		default:
			_ = json.NewEncoder(w).Encode(licence.NoticeURL{App: app, URL: kept.Load().(string)})
		}
	}))
	defer ts.Close()
	c := &Client{Store: ts.URL, Dev: Developer{Name: "Ex ample", Key: key}}

	if l, err := c.Notices(0); err != nil || len(l.Notices) != 5 || l.Notices[4].Seq != 5 || l.Next != 5 || pages.Load() != 4 {
		t.Fatalf("the whole log: %+v %v, %d pages asked for", l, err, pages.Load())
	}
	if l, err := c.Notices(3); err != nil || len(l.Notices) != 2 || l.Notices[0].Seq != 4 || l.Next != 5 {
		t.Fatalf("since 3: %+v %v", l, err)
	}
	if l, err := c.Notices(5); err != nil || l.Notices == nil || len(l.Notices) != 0 || l.Next != 5 {
		t.Fatalf("since the last: %+v %v", l, err)
	}
	conflict.Store(true)
	if u, err := c.SetNoticeURL(app, "https://dev.example.com/n"); err != nil || u != "https://dev.example.com/n" || posts.Load() != 2 {
		t.Fatalf("set, taken already: %q %v, %d requests", u, err, posts.Load())
	}
	if u, err := c.NoticeURL(app); err != nil || u != "https://dev.example.com/n" {
		t.Fatalf("show: %q %v", u, err)
	}
	missing.Store(405)
	if _, err := c.NoticeURL(app); !errors.Is(err, ErrNoticeURLUnread) || !strings.Contains(err.Error(), "(GET /v1/developer/notice-url?app=com.example.gems: ") {
		t.Fatalf("show at a store that does not say: %v", err)
	}
	missing.Store(404)
	if _, err := c.SetNoticeURL(app, ""); !errors.Is(err, ErrNoNoticeURL) {
		t.Fatalf("clear at a store without notice URLs: %v", err)
	}
	if _, err := (&Client{Store: ts.URL, Dev: Developer{Name: "Ex ample", Key: ed25519.NewKeyFromSeed(make([]byte, 32))}}).Notices(0); err == nil ||
		!strings.Contains(err.Error(), "the store knows \"Ex ample\" with another key") {
		t.Fatalf("another key: %v", err)
	}
}

// verify takes the licence keys the store retired from its revocation
// list, fetched unsigned and saved once it verifies against the store's
// root: a notice signed with one from its retirement on verifies without
// the list and not with it, one dated before verifies with a warning. A
// changed list, another store's and an impostor's are refused, the one
// saved before kept; a list of another store than the notice's is too,
// whatever keys it names.
func TestNoticesRetired(t *testing.T) {
	_, rootKey, _ := ed25519.GenerateKey(nil)
	store := &pkg.Store{Name: "store", Key: rootKey}
	roots := store.Roots()
	pub, key, _ := ed25519.GenerateKey(nil)
	now := time.Now()
	cert, err := licence.Certify(rootKey, store.Name, pub, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	notice := func(at time.Time) []byte {
		t.Helper()
		raw, err := (&licence.Signer{Key: key, Cert: cert}).Sign(licence.FormatNotice, licence.Notice{ID: "n1", Type: licence.NoticePurchased, App: app,
			Product: "gems_100", Kind: licence.KindConsumable, Transaction: "t1", User: "u1", Time: at.Unix(), Environment: licence.Sandbox}, at)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	retired := pkg.RetiredKey{Key: keyset.ID(pub), At: now.Add(-time.Minute).Unix(), Reason: "leaked"}
	before, after := notice(time.Unix(retired.At-1, 0)), notice(time.Unix(retired.At, 0))
	sign := func(s *pkg.Store, keys ...pkg.RetiredKey) []byte {
		t.Helper()
		l, err := s.SignRevocations(pkg.Revocations{Issued: 1, Revoked: []pkg.Revoked{}, Keys: keys})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(l)
		return raw
	}
	var served atomic.Value
	served.Store(sign(store, retired))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/revocations" || r.Header.Get("X-Signature") != "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(served.Load().([]byte))
	}))
	defer ts.Close()
	c := &Client{Store: ts.URL}
	dir := t.TempDir()
	path := filepath.Join(dir, "revocations.json")
	var out strings.Builder
	key1 := retired.Key + " from " + time.Unix(retired.At, 0).Format(time.DateTime) + ": leaked"
	if err := SaveRevocations(&out, c, roots, path); err != nil || out.String() != "store \"store\"'s revocation list saved in "+path+": 1 licence key retired\n  "+key1+"\n" {
		t.Fatalf("save: %v %q", err, out.String())
	}
	list, err := ReadRevocations(path, roots)
	if err != nil || len(list.Keys) != 1 || list.Keys[0] != retired {
		t.Fatalf("read: %+v %v", list, err)
	}

	if w, err := VerifyNotice(io.Discard, after, roots, nil); err != nil || w != nil {
		t.Fatalf("without the list: %v %q", err, w)
	}
	out.Reset()
	if _, err := VerifyNotice(&out, after, roots, list); !errors.Is(err, licence.ErrRetired) || out.Len() != 0 ||
		err.Error() != "the notice does not verify: signed with a licence key the store took back ("+key1+"), and the notice is dated from then on" {
		t.Fatalf("with the list: %v %q", err, out.String())
	}
	if w, err := VerifyNotice(&out, before, roots, list); err != nil || !strings.HasPrefix(out.String(), "the notice verifies: ") || len(w) != 1 ||
		!strings.HasPrefix(w[0], "the notice is signed with a licence key the store took back ("+key1+") and dated before") ||
		!strings.HasSuffix(w[0], "the store confirms transaction t1 (GET /v1/iap/transactions/t1)") {
		t.Fatalf("dated before: %v %q\n%s", err, w, out.String())
	}

	var changed map[string]any
	_ = json.Unmarshal(sign(store, retired), &changed)
	changed["keys"] = []pkg.RetiredKey{{Key: retired.Key, At: retired.At + 3600, Reason: retired.Reason}}
	raw, _ := json.Marshal(changed)
	served.Store(raw)
	if err := SaveRevocations(io.Discard, c, roots, path); err == nil ||
		!strings.HasPrefix(err.Error(), "the revocation list "+ts.URL+" sent does not verify, so it was not saved: the revocation list's retired keys are not signed by the store") {
		t.Fatalf("a changed list fetched: %v", err)
	}
	if l, err := ReadRevocations(path, roots); err != nil || len(l.Keys) != 1 || l.Keys[0] != retired {
		t.Fatalf("the list saved before: %+v %v", l, err)
	}
	changedPath := filepath.Join(dir, "changed.json")
	if os.WriteFile(changedPath, raw, 0o644) != nil {
		t.Fatal("cannot write the changed list")
	}
	if _, err := ReadRevocations(changedPath, roots); err == nil ||
		!strings.HasPrefix(err.Error(), "the revocation list "+changedPath+" does not verify: the revocation list's retired keys are not signed by the store") {
		t.Fatalf("a changed list read: %v", err)
	}

	_, otherKey, _ := ed25519.GenerateKey(nil)
	other := &pkg.Store{Name: "other", Key: otherKey}
	served.Store(sign(other))
	if err := SaveRevocations(io.Discard, c, roots, path); err == nil || !strings.HasSuffix(err.Error(), "so it was not saved: it is the list of a store the root given does not name") {
		t.Fatalf("another store's list fetched: %v", err)
	}
	served.Store(sign(&pkg.Store{Name: "store", Key: otherKey}))
	if err := SaveRevocations(io.Discard, c, roots, path); err == nil || !strings.Contains(err.Error(), "so it was not saved: revocation list is not signed by the store") {
		t.Fatalf("an impostor's list fetched: %v", err)
	}
	otherPath := filepath.Join(dir, "other.json")
	if os.WriteFile(otherPath, sign(other, retired), 0o644) != nil {
		t.Fatal("cannot write the other store's list")
	}
	if _, err := ReadRevocations(otherPath, roots); err == nil ||
		err.Error() != "the revocation list "+otherPath+" does not verify: it is the list of a store the root given does not name" {
		t.Fatalf("another store's list read: %v", err)
	}
	both := pkg.Roots{store.Name: store.Keys(), other.Name: other.Keys()}
	l, err := ReadRevocations(otherPath, both)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyNotice(io.Discard, after, both, l); err == nil || err.Error() != `the revocation list is store "other"'s, the notice is signed for store "store"` {
		t.Fatalf("another store's list for the notice: %v", err)
	}
	if _, err := (&Client{Store: ts.URL + "/nowhere"}).Revocations(); err == nil || !strings.HasPrefix(err.Error(), "the store's revocation list: GET /v1/revocations: 404") {
		t.Fatalf("a store without the list: %v", err)
	}
}

// The log for a person: what is not known a dash, a notice made without
// a URL not sent.
func TestPrintNotices(t *testing.T) {
	var b strings.Builder
	err := PrintNotices(&b, []licence.LoggedNotice{
		{Seq: 7, Notice: "not a record", App: app, Status: "failed", Tries: 21, Error: "could not connect"},
		{Seq: 8, Notice: "{}"},
	})
	var rows []string
	for _, l := range strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n") {
		rows = append(rows, strings.Join(strings.Fields(l), " "))
	}
	if want := []string{"SEQ TIME APP TYPE PRODUCT TRANSACTION STATUS TRIES NEXT TRY / DELIVERED ERROR",
		"7 - " + app + " - - - failed 21 - could not connect", "8 - - - - - not sent 0 - -"}; err != nil || !slices.Equal(rows, want) {
		t.Fatalf("%v\n%s", err, b.String())
	}
}
