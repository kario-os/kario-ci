package appstore

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/licence"
)

// Payments is the licensed payment institution the store takes money
// through (a business agreement: docs/07 §8); SimPayments stands in for it.
// Statuses are licence.OrderPending, OrderPaid and OrderClosed. The store
// calls it without holding its lock, several orders at once, and may ask
// about an order again after a stop between asking and recording the
// answer (Server.Reconcile).
type Payments interface {
	// Create opens a payment of amount fen for order: code is what the
	// payer's phone scans, until expires.
	Create(order string, amount int64, subject string) (code string, expires time.Time, err error)
	// Status of an order never opened is OrderClosed.
	Status(order string) (string, error)
	// Close cancels an unpaid payment and says its status after: one
	// paid in the meantime stays paid, one never opened is closed.
	Close(order string) (string, error)
	// Refund gives amount of a paid order back; asked again for the same
	// order it gives nothing more and says nil.
	Refund(order string, amount int64) error
	// Environment is licence.Production, or licence.Sandbox for money
	// that is not real.
	Environment() string
}

// Renewals is a payment institution that renews subscriptions: as the
// payer pays a first period they agree that later periods are taken
// without them (WeChat Pay's and Alipay's deduction contracts), and the
// store charges each next period through that agreement. A Payments
// without it, or a payer who did not agree, has subscriptions end with
// their period. The store calls it as it calls Payments.
type Renewals interface {
	// CreateRenewable opens a payment as Create does that also asks the
	// payer to agree to periods of periodDays being taken from then on.
	CreateRenewable(order string, amount int64, subject string, periodDays int) (code string, expires time.Time, err error)
	// Agreement is the agreement the payer of the paid order gave, ""
	// for none.
	Agreement(order string) (string, error)
	// Charge takes amount for the renewal order through agreement: its
	// status after, OrderPaid, or OrderClosed when refused (no money, the
	// agreement ended). Asked again for the same order it takes nothing
	// more and says the same.
	Charge(agreement, order string, amount int64, subject string) (string, error)
	// EndAgreement ends agreement: nothing more is taken through it.
	// Ending one that ended says nil.
	EndAgreement(agreement string) error
}

// SimPayments is the simulated payment institution of tests, the
// simulated store and the selftest: a payment is paid when Pay says so
// before its code expires, a payer paying a renewable one agrees to its
// renewals, which are paid unless FailRenewals says otherwise (through any
// agreement it gave and did not end, one before a restart too), refunds
// are recorded, and nothing else outlives the process.
type SimPayments struct {
	// Clock is the time (default time.Now).
	Clock     func() time.Time
	mu        sync.Mutex
	status    map[string]string
	amount    map[string]int64
	expires   map[string]time.Time
	refunded  map[string]int64
	renewable map[string]bool
	agreed    map[string]string
	ended     map[string]bool
	fail      bool
	last      string
}

const (
	simPayTTL    = 15 * time.Minute
	simAgreement = "kario-simagreement:"
)

func NewSimPayments() *SimPayments {
	return &SimPayments{status: map[string]string{}, amount: map[string]int64{}, expires: map[string]time.Time{}, refunded: map[string]int64{},
		renewable: map[string]bool{}, agreed: map[string]string{}, ended: map[string]bool{}}
}

var (
	errNoPayment      = errors.New("no such payment")
	errPaymentExpired = errors.New("the payment code has expired")
)

func (p *SimPayments) now() time.Time {
	if p.Clock != nil {
		return p.Clock()
	}
	return time.Now()
}

func (p *SimPayments) Create(order string, amount int64, _ string) (string, time.Time, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	exp := p.now().Add(simPayTTL)
	p.status[order], p.amount[order], p.expires[order], p.last = licence.OrderPending, amount, exp, order
	return "kario-simpay:" + order, exp, nil
}

func (p *SimPayments) Status(order string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.status[order]
	switch {
	case !ok:
		return licence.OrderClosed, nil
	case st == licence.OrderPending && p.now().After(p.expires[order]):
		p.status[order] = licence.OrderClosed
		return licence.OrderClosed, nil
	}
	return st, nil
}

func (p *SimPayments) Close(order string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status[order] == licence.OrderPending {
		p.status[order] = licence.OrderClosed
	}
	st, ok := p.status[order]
	if !ok {
		return licence.OrderClosed, nil
	}
	return st, nil
}

func (p *SimPayments) Refund(order string, amount int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.status[order] != licence.OrderPaid:
		return errors.New("the payment was not made")
	case amount > p.amount[order]:
		return errors.New("more back than was paid")
	}
	p.refunded[order] = max(p.refunded[order], amount)
	return nil
}

func (p *SimPayments) Environment() string { return licence.Sandbox }

// Pay is the payer's phone paying order ("" for the last one opened).
func (p *SimPayments) Pay(order string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if order == "" {
		order = p.last
	}
	switch {
	case p.status[order] != licence.OrderPending:
		return errNoPayment
	case p.now().After(p.expires[order]):
		return errPaymentExpired
	}
	p.status[order] = licence.OrderPaid
	if p.renewable[order] {
		p.agreed[order] = simAgreement + order
	}
	return nil
}

func (p *SimPayments) CreateRenewable(order string, amount int64, subject string, _ int) (string, time.Time, error) {
	code, exp, err := p.Create(order, amount, subject)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.renewable[order] = true
	return code, exp, err
}

func (p *SimPayments) Agreement(order string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.agreed[order], nil
}

func (p *SimPayments) Charge(agreement, order string, amount int64, _ string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if st, ok := p.status[order]; ok {
		return st, nil
	}
	st := licence.OrderPaid
	if p.fail || p.ended[agreement] || !strings.HasPrefix(agreement, simAgreement) {
		st = licence.OrderClosed
	}
	p.status[order], p.amount[order] = st, amount
	return st, nil
}

func (p *SimPayments) EndAgreement(agreement string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ended[agreement] = true
	return nil
}

// FailRenewals has the renewals charged from now on refused (the payer's
// money ran out) or paid again.
func (p *SimPayments) FailRenewals(fail bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail = fail
}

// AgreementEnded: the store ended agreement.
func (p *SimPayments) AgreementEnded(agreement string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ended[agreement]
}

func (p *SimPayments) lastOrder() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

// Refunded is how much of order went back.
func (p *SimPayments) Refunded(order string) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.refunded[order]
}
