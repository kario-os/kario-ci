package appstore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
)

// noticeSink is a developer's HTTPS server taking notices: it answers the
// first tries with fail's codes (a redirect's to /elsewhere), then 200,
// and keeps every body it got, in order.
type noticeSink struct {
	ts   *httptest.Server
	mu   sync.Mutex
	fail []int
	got  []string
}

func newNoticeSink(t *testing.T, fail ...int) *noticeSink {
	t.Helper()
	k := &noticeSink{fail: fail}
	k.ts = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		k.mu.Lock()
		defer k.mu.Unlock()
		k.got = append(k.got, string(raw))
		switch {
		case r.Method != "POST" || r.Header.Get("Content-Type") != "application/json":
			w.WriteHeader(400)
		case len(k.fail) > 0:
			if k.fail[0]/100 == 3 {
				w.Header().Set("Location", "/elsewhere")
			}
			w.WriteHeader(k.fail[0])
			k.fail = k.fail[1:]
		}
	}))
	t.Cleanup(k.ts.Close)
	return k
}

func (k *noticeSink) bodies() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.got)
}

// postNoticeURL sends body as name's request to set app's notice URL,
// the headers signed at now over signed (nil: the body).
func (f *buyFixture) postNoticeURL(t *testing.T, app, name string, dev pkg.Developer, now int64, body, signed []byte) int {
	t.Helper()
	if signed == nil {
		signed = body
	}
	req, _ := http.NewRequest("POST", f.ts.URL+"/v1/developer/notice-url?app="+app, bytes.NewReader(body))
	req.Header.Set("X-Developer", name)
	req.Header.Set("X-Time", strconv.FormatInt(now, 10))
	req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(dev.Key, []byte(licence.NoticeURLMsg(name, now, app, signed)))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func noticeURLBody(u string) []byte {
	raw, _ := json.Marshal(map[string]string{"url": u})
	return raw
}

// setNoticeURL has Alice post the paid app's notices to u.
func (f *buyFixture) setNoticeURL(t *testing.T, u string) {
	t.Helper()
	if code := f.postNoticeURL(t, paidApp, "Alice", f.dev, time.Now().Unix(), noticeURLBody(u), nil); code != 200 {
		t.Fatalf("notice URL %s: %d", u, code)
	}
}

// noticeItem is a notice in the developer's log.
type noticeItem struct {
	Seq       int64
	Notice    string
	App       string
	Status    string
	Tries     int
	Retry     int64
	Delivered int64
	Error     string
}

// notices is Alice's log, and its JSON as it came.
func (f *buyFixture) notices(t *testing.T) ([]noticeItem, string) {
	t.Helper()
	var raw json.RawMessage
	if code := f.devGet(t, "/v1/iap/notices?since=0", licence.NoticesMsg, &raw); code != 200 {
		t.Fatalf("notices: %d", code)
	}
	var out struct{ Notices []noticeItem }
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Notices, string(raw)
}

// verified checks each body as a notice signed for the store.
func (f *buyFixture) verified(t *testing.T, bodies []string) []*licence.Notice {
	t.Helper()
	var out []*licence.Notice
	for _, b := range bodies {
		n, err := f.verifier().Notice([]byte(b))
		if err != nil || n.Store != "store" || n.Environment != licence.Sandbox {
			t.Fatalf("a notice that does not verify: %v, %+v\n%s", err, n, b)
		}
		out = append(out, n)
	}
	return out
}

// pass is one run of the notices' goroutine, posting with client.
func (f *buyFixture) pass(client *http.Client) {
	f.srv.deliverNotices(context.Background(), client)
}

// waitDelivered waits until s took the notices seqs as posted.
func waitDelivered(t *testing.T, s *Server, seqs ...int64) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		s.mu.Lock()
		left := slices.DeleteFunc(slices.Clone(seqs), func(seq int64) bool {
			i := slices.IndexFunc(s.buy.Notices, func(n notice) bool { return n.Seq == seq })
			return i >= 0 && s.buy.Notices[i].Status == noticeDelivered
		})
		s.mu.Unlock()
		if len(left) == 0 {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("notices %v not posted", left)
		}
	}
}

// Only the app's developer sets where its notices go, an https URL, with
// a request taken once; the URL is kept with the store's state. Without
// one, notices go to the log only and are not queued; taking it away
// takes the queued ones off the queue.
func TestNoticeURL(t *testing.T) {
	f := newBuyFixture(t)
	bob := developer(t, f.ts, "Bob", "91310000MA1FL0000N")
	now := time.Now().Unix()
	good := noticeURLBody("https://dev.example.com/kario/notices")
	for name, c := range map[string]struct {
		who          string
		dev          pkg.Developer
		body, signed []byte
		want         int
	}{
		"plain http":          {"Alice", f.dev, noticeURLBody("http://dev.example.com/n"), nil, 422},
		"with a password":     {"Alice", f.dev, noticeURLBody("https://a:b@dev.example.com/n"), nil, 422},
		"another developer":   {"Bob", bob, good, nil, 403},
		"signed another body": {"Alice", f.dev, good, noticeURLBody("https://elsewhere.example.com/"), 403},
		"not JSON":            {"Alice", f.dev, []byte("https://dev.example.com/"), nil, 400},
	} {
		if code := f.postNoticeURL(t, paidApp, c.who, c.dev, now, c.body, c.signed); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	if code := f.postNoticeURL(t, paidApp, "Alice", f.dev, now, good, nil); code != 200 {
		t.Fatalf("set: %d", code)
	}
	if code := f.postNoticeURL(t, paidApp, "Alice", f.dev, now, good, nil); code != 409 {
		t.Fatalf("the same request again: %d", code)
	}
	if u := New(f.srv.dir, f.srv.store, token).buy.NoticeURLs[paidApp]; u != "https://dev.example.com/kario/notices" {
		t.Fatalf("after a restart the notice URL is %q", u)
	}

	alice := f.phone("alice@kario.test")
	alice.buy(t, "gold", 1, 1200, "")
	if n := f.srv.buy.Notices[0]; n.Status != noticePending || n.Next != f.clock.Unix() {
		t.Fatalf("the purchase's notice: %+v", n)
	}
	f.setNoticeURL(t, "")
	alice.buy(t, "gems", 1, 100, "")
	if _, ok := f.srv.buy.NoticeURLs[paidApp]; ok {
		t.Fatal("the notice URL is kept once taken away")
	}
	for _, n := range f.srv.buy.Notices {
		if n.Status != "" {
			t.Errorf("without a notice URL, notice %d is %q", n.Seq, n.Status)
		}
	}
	if log, _ := f.notices(t); len(log) != 2 {
		t.Fatalf("the log has %d notices", len(log))
	}
}

// The app's developer reads where its notices go, the request signed for
// that app; another developer does not.
func TestNoticeURLRead(t *testing.T) {
	f := newBuyFixture(t)
	path := "/v1/developer/notice-url?app=" + paidApp
	read := func(app string) (int, licence.NoticeURL) {
		t.Helper()
		var a licence.NoticeURL
		code := f.devGet(t, path, func(name string, t int64) string { return licence.NoticeURLReadMsg(name, t, app) }, &a)
		return code, a
	}
	if code, a := read(paidApp); code != 200 || a != (licence.NoticeURL{App: paidApp}) {
		t.Fatalf("without a URL: %d %+v", code, a)
	}
	f.setNoticeURL(t, "https://dev.example.com/kario/notices")
	if code, a := read(paidApp); code != 200 || a != (licence.NoticeURL{App: paidApp, URL: "https://dev.example.com/kario/notices"}) {
		t.Fatalf("once set: %d %+v", code, a)
	}
	if code, _ := read("org.example.other"); code != 403 {
		t.Fatalf("signed for another app: %d", code)
	}
	bob := developer(t, f.ts, "Bob", "91310000MA1FL0000N")
	now := time.Now().Unix()
	req, _ := http.NewRequest("GET", f.ts.URL+path, nil)
	req.Header.Set("X-Developer", "Bob")
	req.Header.Set("X-Time", strconv.FormatInt(now, 10))
	req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(bob.Key, []byte(licence.NoticeURLReadMsg("Bob", now, paidApp)))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("another developer: %d", res.StatusCode)
	}
}

// A purchase of the app and of a product kept, and the product's refund,
// reach the developer's HTTPS server, posted by the store's own goroutine:
// kario-store-notice/1 records that verify with the store's root alone,
// naming the buyer as the receipts do, the product's refund after its
// purchase.
func TestNoticesPosted(t *testing.T) {
	f := newBuyFixture(t)
	sink := newNoticeSink(t)
	f.srv.NoticeHTTP = sink.ts.Client()
	f.setNoticeURL(t, sink.ts.URL+"/kario/notices")
	stop := f.srv.StartNotices()
	t.Cleanup(stop)
	alice := f.phone("alice@kario.test")
	app, err := f.verifier().Licence([]byte(alice.buy(t, "", 1, 600, "").Licence))
	if err != nil {
		t.Fatal(err)
	}
	rc, err := f.verifier().Receipt([]byte(alice.buy(t, "gold", 1, 1200, "").Receipt))
	if err != nil {
		t.Fatal(err)
	}
	if st := alice.refund(t, rc.Transaction); st != licence.RefundDone {
		t.Fatalf("refund: %s", st)
	}
	waitDelivered(t, f.srv, 1, 2, 3)
	stop()

	bodies := sink.bodies()
	if len(bodies) != 3 {
		t.Fatalf("the developer's server got %d notices, want 3", len(bodies))
	}
	var order []string
	for _, n := range f.verified(t, bodies) {
		if n.User != rc.User || n.App != paidApp {
			t.Errorf("notice %s names %s of %s, the receipt %s", n.ID, n.User, n.App, rc.User)
		}
		switch {
		case n.Transaction == app.Transaction && n.Type == licence.NoticePurchased && n.Kind == licence.KindApp && n.Product == "":
			order = append(order, "app")
		case n.Transaction == rc.Transaction && n.Kind == licence.KindNonConsumable && n.Product == "gold":
			order = append(order, n.Type)
		default:
			t.Errorf("an unexpected notice: %+v", n)
		}
	}
	product := slices.DeleteFunc(order, func(s string) bool { return s == "app" })
	if !slices.Equal(product, []string{licence.NoticePurchased, licence.NoticeRefunded}) {
		t.Errorf("the product's notices came as %v", product)
	}
	log, _ := f.notices(t)
	for _, n := range log {
		if n.Status != noticeDelivered || n.Tries != 1 || n.Delivered != f.clock.Unix() {
			t.Errorf("in the log: %+v", n)
		}
	}
}

// No notice names the account: not its name, nor the store's own ID of
// it, whatever was bought or happened.
func TestNoticeNamesNoAccount(t *testing.T) {
	f := newBuyFixture(t)
	name := "alice.private@kario.test"
	alice := f.phone(name)
	alice.buy(t, "", 1, 600, "")
	alice.buy(t, "gems", 2, 200, "")
	rc, _ := f.verifier().Receipt([]byte(alice.buy(t, "pro", 1, 1500, "").Receipt))
	f.clock = f.clock.Add(31 * 24 * time.Hour)
	f.pass(nil)
	if code := call(t, "POST", f.ts.URL+"/v1/admin/refunds/"+rc.Transaction, token, map[string]string{}, nil); code != 200 {
		t.Fatalf("staff refund: %d", code)
	}
	account := f.srv.buy.Txns[rc.Transaction].Account
	log, raw := f.notices(t)
	if len(log) != 5 {
		t.Fatalf("%d notices, want 5 (3 bought, 1 ended, 1 refunded)", len(log))
	}
	for _, n := range log {
		v, err := f.verifier().Notice([]byte(n.Notice))
		if err != nil || v.User != rc.User {
			t.Fatalf("notice %d: %+v, %v", n.Seq, v, err)
		}
	}
	for _, s := range []string{name, "alice", account} {
		if strings.Contains(raw, s) {
			t.Errorf("the notices name the account (%q):\n%s", s, raw)
		}
	}
}

// A developer's server that fails twice gets the notice on the third try,
// a minute and then two minutes later, the same record each time; the
// refund's notice of the same purchase waits for it.
func TestNoticeRetried(t *testing.T) {
	f := newBuyFixture(t)
	sink := newNoticeSink(t, 500, 503)
	client := sink.ts.Client()
	f.setNoticeURL(t, sink.ts.URL+"/n")
	alice := f.phone("alice@kario.test")
	rc, _ := f.verifier().Receipt([]byte(alice.buy(t, "gold", 1, 1200, "").Receipt))
	tries := func(want int) {
		t.Helper()
		if got := len(sink.bodies()); got != want {
			t.Fatalf("at %s the developer's server got %d tries, want %d", f.clock.Format(time.TimeOnly), got, want)
		}
	}
	f.pass(client)
	tries(1)
	if st := alice.refund(t, rc.Transaction); st != licence.RefundDone {
		t.Fatalf("refund: %s", st)
	}
	f.pass(client)
	tries(1)
	f.clock = f.clock.Add(time.Minute)
	f.pass(client)
	tries(2)
	f.clock = f.clock.Add(time.Minute)
	f.pass(client)
	tries(2)
	f.clock = f.clock.Add(time.Minute)
	f.pass(client)
	tries(4)

	bodies := sink.bodies()
	ns := f.verified(t, bodies)
	if bodies[0] != bodies[1] || bodies[1] != bodies[2] || ns[0].Type != licence.NoticePurchased {
		t.Errorf("the tries of the purchase's notice differ:\n%s", strings.Join(bodies[:3], "\n"))
	}
	if ns[3].Type != licence.NoticeRefunded || ns[3].Transaction != ns[0].Transaction || ns[3].ID == ns[0].ID {
		t.Errorf("the last notice: %+v", ns[3])
	}
	log, _ := f.notices(t)
	if len(log) != 2 || log[0].Status != noticeDelivered || log[0].Tries != 3 || log[0].Error != "" || log[1].Status != noticeDelivered || log[1].Tries != 1 {
		t.Fatalf("the log: %+v", log)
	}
}

// A notice no try got through for NoticeRetry is given up at its end,
// after tries a growing wait apart, and stays in the log.
func TestNoticeGivenUp(t *testing.T) {
	f := newBuyFixture(t)
	sink := newNoticeSink(t, slices.Repeat([]int{500}, 100)...)
	f.setNoticeURL(t, sink.ts.URL+"/n")
	f.phone("alice@kario.test").buy(t, "gems", 1, 100, "")
	made := f.clock
	var waits []time.Duration
	for range 100 {
		f.pass(sink.ts.Client())
		n := f.srv.buy.Notices[0]
		if n.Status != noticePending {
			break
		}
		waits = append(waits, time.Unix(n.Next, 0).Sub(f.clock))
		f.clock = time.Unix(n.Next, 0)
	}
	n := f.srv.buy.Notices[0]
	if n.Status != noticeFailed || f.clock.Sub(made) != NoticeRetry || n.Tries != len(sink.bodies()) || n.Error != "HTTP 500" {
		t.Fatalf("after %v: %+v, %d tries", f.clock.Sub(made), n, len(sink.bodies()))
	}
	if len(waits) < 10 || waits[0] != time.Minute || waits[1] != 2*time.Minute || slices.Max(waits) != noticeMaxWait {
		t.Errorf("waits between tries: %v", waits)
	}
	if log, _ := f.notices(t); len(log) != 1 || log[0].Status != noticeFailed {
		t.Fatalf("the log: %+v", log)
	}
}

// The queue is in the store's state: a store stopped after a failed try
// goes on with it when it starts again, and the developer gets the same
// notice.
func TestNoticesResumeAfterRestart(t *testing.T) {
	f := newBuyFixture(t)
	sink := newNoticeSink(t, 503)
	f.setNoticeURL(t, sink.ts.URL+"/n")
	f.phone("alice@kario.test").buy(t, "gold", 1, 1200, "")
	f.pass(sink.ts.Client())
	if n := f.srv.buy.Notices[0]; n.Status != noticePending || n.Tries != 1 {
		t.Fatalf("after the failed try: %+v", n)
	}

	f.clock = f.clock.Add(time.Minute)
	again := New(f.srv.dir, f.srv.store, token)
	again.Clock, again.NoticeHTTP = f.srv.Clock, sink.ts.Client()
	stop := again.StartNotices()
	t.Cleanup(stop)
	waitDelivered(t, again, 1)
	stop()
	bodies := sink.bodies()
	if len(bodies) != 2 || bodies[0] != bodies[1] {
		t.Fatalf("the developer's server got %d tries:\n%s", len(bodies), strings.Join(bodies, "\n"))
	}
	if n := again.buy.Notices[0]; n.Tries != 2 {
		t.Fatalf("after the restart: %+v", n)
	}
}

// A subscription renewed by hand ends once, at the end of its last
// period: the expired notice names that period's transaction and the
// first, and comes once.
func TestSubscriptionEndNoticed(t *testing.T) {
	f := newBuyFixture(t)
	sink := newNoticeSink(t)
	client := sink.ts.Client()
	f.setNoticeURL(t, sink.ts.URL+"/n")
	alice := f.phone("alice@kario.test")
	first, _ := f.verifier().Receipt([]byte(alice.buy(t, "pro", 1, 1500, "").Receipt))
	f.clock = f.clock.Add(10 * 24 * time.Hour)
	second, _ := f.verifier().Receipt([]byte(alice.buy(t, "pro", 1, 1500, "").Receipt))
	f.pass(client)
	f.clock = time.Unix(first.Expires, 0).Add(time.Hour)
	f.pass(client)
	if n := len(sink.bodies()); n != 2 {
		t.Fatalf("%d notices before the end, want 2", n)
	}
	f.clock = time.Unix(second.Expires, 0)
	f.pass(client)
	f.pass(client)
	ns := f.verified(t, sink.bodies())
	if len(ns) != 3 || ns[0].Type != licence.NoticePurchased || ns[1].Type != licence.NoticeRenewed {
		t.Fatalf("%d notices: %+v", len(ns), ns)
	}
	if e := ns[2]; e.Type != licence.NoticeExpired || e.Transaction != second.Transaction || e.Original != first.Transaction || e.Expires != second.Expires {
		t.Fatalf("the end: %+v", e)
	}
}

// The store's own client posts to public addresses only, follows no
// redirect and checks the certificate; the log says why a try failed in
// the developer's terms.
func TestNoticeClientRefuses(t *testing.T) {
	f := newBuyFixture(t)
	sink := newNoticeSink(t, 307)
	roots := x509.NewCertPool()
	roots.AddCert(sink.ts.Certificate())
	f.setNoticeURL(t, sink.ts.URL+"/n")
	f.phone("alice@kario.test").buy(t, "gems", 1, 100, "")
	for i, c := range []struct {
		client *http.Client
		error  string
		got    int
	}{
		{NewNoticeClient(roots, false), "not a public address", 0},
		{NewNoticeClient(roots, true), "HTTP 307", 1},
		{NewNoticeClient(nil, true), "its TLS certificate is not trusted", 1},
		{NewNoticeClient(roots, true), "", 2},
	} {
		f.pass(c.client)
		n := f.srv.buy.Notices[0]
		if n.Tries != i+1 || n.Error != c.error || len(sink.bodies()) != c.got {
			t.Fatalf("try %d: %+v, the server got %d", i+1, n, len(sink.bodies()))
		}
		f.clock = time.Unix(n.Next, 0)
	}
	if n := f.srv.buy.Notices[0]; n.Status != noticeDelivered {
		t.Fatalf("the last try: %+v", n)
	}
}
