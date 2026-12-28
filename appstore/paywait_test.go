package appstore

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/licence"
)

// gatedPayments is the simulated institution taking as long as the test
// says: while it is held, every call waits at the gate. It counts the
// calls, and says on entered each one that starts.
type gatedPayments struct {
	*SimPayments
	mu      sync.Mutex
	gate    chan struct{}
	calls   map[string]int
	entered chan string
}

func gatePayments(t *testing.T, f *buyFixture) *gatedPayments {
	g := &gatedPayments{SimPayments: f.pay, calls: map[string]int{}, entered: make(chan string, 100)}
	f.srv.Payments = g
	t.Cleanup(g.release)
	return g
}

func (g *gatedPayments) hold() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for len(g.entered) > 0 {
		<-g.entered
	}
	if g.gate == nil {
		g.gate = make(chan struct{})
	}
}

func (g *gatedPayments) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gate != nil {
		close(g.gate)
		g.gate = nil
	}
}

func (g *gatedPayments) wait(call string) {
	g.mu.Lock()
	g.calls[call]++
	gate := g.gate
	g.mu.Unlock()
	select {
	case g.entered <- call:
	default:
	}
	if gate != nil {
		<-gate
	}
}

func (g *gatedPayments) count(call string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[call]
}

// started waits until the store asks the institution (want: which call,
// "" any).
func (g *gatedPayments) started(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-g.entered:
		if want != "" && got != want {
			t.Fatalf("the institution was asked %s, want %s", got, want)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("the institution was not asked (%s)", want)
	}
}

func (g *gatedPayments) Create(order string, amount int64, subject string) (string, time.Time, error) {
	g.wait("create")
	return g.SimPayments.Create(order, amount, subject)
}

func (g *gatedPayments) Status(order string) (string, error) {
	g.wait("status")
	return g.SimPayments.Status(order)
}

func (g *gatedPayments) Close(order string) (string, error) {
	g.wait("close")
	return g.SimPayments.Close(order)
}

func (g *gatedPayments) Refund(order string, amount int64) error {
	g.wait("refund")
	return g.SimPayments.Refund(order, amount)
}

const freeApp = "org.example.free"

// answerTime bounds a request that need not wait for the institution.
const answerTime = 10 * time.Second

type answer struct {
	code int
	body []byte
	err  error
}

// send is a request of the phone (auth: the staff's token instead) in a
// goroutine of its own, answered on ch.
func (p *phone) send(ch chan<- answer, method, path, auth string, body any) {
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, p.f.ts.URL+path, r)
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	} else {
		p.as(req)
	}
	go func() {
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			ch <- answer{err: err}
			return
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		ch <- answer{res.StatusCode, raw, err}
	}()
}

// answers collects up to n answers from ch within d.
func answers(t *testing.T, ch <-chan answer, n int, d time.Duration) []answer {
	t.Helper()
	var out []answer
	end := time.After(d)
	for len(out) < n {
		select {
		case a := <-ch:
			if a.err != nil {
				t.Error(a.err)
			}
			out = append(out, a)
		case <-end:
			return out
		}
	}
	return out
}

func codes(as []answer) []int {
	out := make([]int, len(as))
	for i, a := range as {
		out[i] = a.code
	}
	return out
}

// answersWhile checks that the catalogue, a download, the products and
// the revocations answer in answerTime while the institution is asked.
func (f *buyFixture) answersWhile(t *testing.T, what string) {
	t.Helper()
	client := &http.Client{Timeout: answerTime}
	for _, path := range []string{"/v1/catalog", "/v1/packages/" + freeApp + "/1.0", "/v1/store/products?app=" + paidApp, "/v1/revocations"} {
		res, err := client.Get(f.ts.URL + path)
		if err != nil {
			t.Errorf("GET %s while %s: %v", path, what, err)
			continue
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Errorf("GET %s while %s: %d", path, what, res.StatusCode)
		}
	}
}

// ordersOf counts the phone's orders of a product, whatever their state.
func (f *buyFixture) ordersOf(p *phone, product string) int {
	f.srv.mu.Lock()
	defer f.srv.mu.Unlock()
	n := 0
	for _, o := range f.srv.buy.Orders {
		if o.Device == p.id && o.Product == product {
			n++
		}
	}
	return n
}

// A payment institution may take seconds to answer: the store does not
// hold its lock meanwhile, and the catalogue and the downloads answer
// while an order is opened, asked about and refunded. They waited for the
// institution's answer until 2026-12-15.
func TestStoreAnswersWhilePaymentsWait(t *testing.T) {
	f := newBuyFixture(t)
	f.publish(t, freeApp, false)
	g := gatePayments(t, f)
	alice := f.phone("alice@kario.test")
	one := func(ch <-chan answer, out any) int {
		t.Helper()
		got := answers(t, ch, 1, 30*time.Second)
		if len(got) == 0 {
			t.Fatal("no answer once the institution answered")
		}
		_ = json.Unmarshal(got[0].body, out)
		return got[0].code
	}
	ch := make(chan answer, 1)

	g.hold()
	alice.send(ch, "POST", "/v1/store/orders", "", alice.orderRequest("gold", 1, 1200, ""))
	g.started(t, "create")
	f.answersWhile(t, "an order is opened")
	g.release()
	var o licence.Order
	if code := one(ch, &o); code != 200 || o.Status != licence.OrderPending || o.PayCode != "kario-simpay:"+o.ID {
		t.Fatalf("order: %d %+v", code, o)
	}

	if err := f.pay.Pay(o.ID); err != nil {
		t.Fatal(err)
	}
	g.hold()
	alice.send(ch, "GET", "/v1/store/orders/"+o.ID, "", nil)
	g.started(t, "status")
	f.answersWhile(t, "an order is asked about")
	g.release()
	if code := one(ch, &o); code != 200 || o.Status != licence.OrderPaid {
		t.Fatalf("paid order: %d %+v", code, o)
	}
	rc, err := f.verifier().Receipt([]byte(o.Receipt))
	if err != nil {
		t.Fatal(err)
	}

	g.hold()
	alice.send(ch, "POST", "/v1/store/refunds", "", licence.RefundRequest{Transaction: rc.Transaction})
	g.started(t, "refund")
	f.answersWhile(t, "a refund is made")
	g.release()
	var res struct{ Status string }
	if code := one(ch, &res); code != 200 || res.Status != licence.RefundDone || f.pay.Refunded(o.ID) != 1200 {
		t.Fatalf("refund: %d %+v, %d fen back", code, res, f.pay.Refunded(o.ID))
	}
}

// Duplicates at once while the institution is slow: the same order sent
// n times makes one order, and the others are answered without waiting;
// orders of the app by n statements at once make one order, the others
// told one is being made; a refund asked for n times at once by the phone
// and once by the staff is made once.
func TestDuplicateOrdersAndRefunds(t *testing.T) {
	f := newBuyFixture(t)
	g := gatePayments(t, f)
	alice := f.phone("alice@kario.test")
	const n = 8
	ch := make(chan answer, 2*n)
	burst := func(what string, reqs []licence.OrderRequest, call string) licence.Order {
		t.Helper()
		g.hold()
		for _, r := range reqs {
			alice.send(ch, "POST", "/v1/store/orders", "", r)
		}
		g.started(t, call)
		early := answers(t, ch, len(reqs)-1, answerTime)
		if len(early) != len(reqs)-1 {
			t.Errorf("%s: %d of %d answered while the first waited for the institution", what, len(early), len(reqs)-1)
		}
		g.release()
		all := append(early, answers(t, ch, len(reqs)-len(early), 30*time.Second)...)
		var o licence.Order
		ok, refused := 0, 0
		for _, a := range all {
			switch a.code {
			case 200:
				ok++
				_ = json.Unmarshal(a.body, &o)
			case 409:
				refused++
			}
		}
		if ok != 1 || refused != len(reqs)-1 {
			t.Errorf("%s: answered %v, want one 200 and 409s", what, codes(all))
		}
		return o
	}

	same := alice.orderRequest("gold", 1, 1200, "")
	gold := burst("the same order n times", slices.Repeat([]licence.OrderRequest{same}, n), "create")
	if c, k := g.count("create"), f.ordersOf(alice, "gold"); c != 1 || k != 1 {
		t.Errorf("the same order n times: %d payments opened, %d orders", c, k)
	}

	var reqs []licence.OrderRequest
	for range n {
		reqs = append(reqs, alice.orderRequest("", 1, 600, ""))
	}
	app := burst("the app by n statements", reqs, "")
	if c, k := g.count("create"), f.ordersOf(alice, ""); c != 2 || k != 1 || app.Status != licence.OrderPending {
		t.Errorf("the app by n statements: %d payments opened in all, %d orders of it, %+v", c, k, app)
	}

	if err := f.pay.Pay(gold.ID); err != nil {
		t.Fatal(err)
	}
	var paid licence.Order
	if code := alice.do(t, "GET", "/v1/store/orders/"+gold.ID, nil, nil, &paid); code != 200 || paid.Status != licence.OrderPaid {
		t.Fatalf("paid: %d %+v", code, paid)
	}
	rc, err := f.verifier().Receipt([]byte(paid.Receipt))
	if err != nil {
		t.Fatal(err)
	}
	g.hold()
	for range n {
		alice.send(ch, "POST", "/v1/store/refunds", "", licence.RefundRequest{Transaction: rc.Transaction})
	}
	alice.send(ch, "POST", "/v1/admin/refunds/"+rc.Transaction, token, map[string]string{})
	g.started(t, "refund")
	g.release()
	all := answers(t, ch, n+1, 30*time.Second)
	for _, a := range all {
		var res struct{ Status string }
		_ = json.Unmarshal(a.body, &res)
		if a.code != 200 || res.Status != licence.RefundDone {
			t.Errorf("a refund asked for at once: %d %s", a.code, a.body)
		}
	}
	if c, back := g.count("refund"), f.pay.Refunded(gold.ID); len(all) != n+1 || c != 1 || back != 1200 {
		t.Errorf("refunds asked for %d times at once: %d answered, %d refunds, %d fen back", n+1, len(all), c, back)
	}
	f.srv.mu.Lock()
	notices := 0
	for _, nt := range f.srv.buy.Notices {
		if v, err := f.verifier().Notice([]byte(nt.Record)); err == nil && v.Type == licence.NoticeRefunded && v.Transaction == rc.Transaction {
			notices++
		}
	}
	f.srv.mu.Unlock()
	if notices != 1 {
		t.Errorf("%d refund notices for one refund", notices)
	}
}
