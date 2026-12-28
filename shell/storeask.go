package shell

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/family"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

// Ask to buy (19-core-apps.md §1.2): in minor mode a purchase (a paid
// app, an in-app product, a subscription) waits for a parent. The child
// asks on the system's page; store.buy answers pending (Reason parent,
// Order the request's ID), Settings' notice and Settings › Minor mode ›
// Purchase requests show the request, and there a parent approves it
// with the parental PIN (then the purchase page and the payment, as for
// any purchase of the account that asked) or declines it. Declined, or
// unanswered after askFor, it ends: the app hears so as store.update
// (declined or expired) until it finishes it by the order. Purchases that
// keep the month's spending within the parent's monthly limit (minor.json)
// need no asking. Turning minor mode off declines the requests waiting.
//
// With a parent's account linked (family.go), the requests also go to the
// parent's page, where the parent answers from their own phone
// (family_ask.go): approved there, the request is paid on this phone
// through the same purchase and payment pages, without the parental PIN;
// declined there, it ends as a decline here does. The first answer wins:
// the other is refused, saying who answered first.

// askFor: how long a request waits for a parent; at most maxAsks wait.
// askPrefix starts a request's ID, which no store's order ID does.
const (
	askFor    = 72 * time.Hour
	maxAsks   = 20
	askPrefix = "ask-"
)

// minorMonthChoices are the monthly limits a parent picks from, in fen.
var minorMonthChoices = []int64{1000, 3000, 5000, 10000, 20000}

// buyAsk is a purchase waiting for a parent: Asker the app that asked,
// the others the buyItem it would buy for Account; Asked when (storeNow).
// Device is the parent's binding the request went to, for their page;
// Approved the parent who approved it there, after which it is paid
// without the parental PIN; Refused: an answer from there did not check
// out, and only a parent on the phone answers it.
type buyAsk struct {
	ID        string          `json:"id"`
	Account   string          `json:"account"`
	Asker     string          `json:"asker"`
	App       string          `json:"app"`
	Name      string          `json:"name"`
	Developer string          `json:"developer,omitempty"`
	Product   licence.Product `json:"product"`
	Quantity  int             `json:"quantity"`
	Ref       string          `json:"ref,omitempty"`
	Asked     int64           `json:"asked"`
	Device    string          `json:"device,omitempty"`
	Approved  string          `json:"approved,omitempty"`
	Refused   bool            `json:"refused,omitempty"`
}

func (a buyAsk) total() int64 { return a.Product.Price * int64(max(a.Quantity, 1)) }

func (a buyAsk) until() int64 { return a.Asked + int64(askFor/time.Second) }

// title is what the request buys, as the store app's lists say it.
func (a buyAsk) title() string {
	switch {
	case a.Product.ID != "" && a.Quantity > 1:
		return fmt.Sprintf("%s · %s ×%d", a.Name, a.Product.Title, a.Quantity)
	case a.Product.ID != "":
		return a.Name + " · " + a.Product.Title
	}
	return a.Name
}

// order is store.buy's pending answer for the request.
func (a buyAsk) order() *licence.Order {
	return &licence.Order{ID: a.ID, Status: licence.OrderPending, App: a.App, Product: a.Product.ID, Price: a.total(), Expires: a.until()}
}

func (a buyAsk) view() ui.StoreOrder {
	return ui.StoreOrder{Order: a.ID, App: a.App, Product: a.Product.ID, Title: a.title(), Price: a.total(), Expires: a.until(),
		Status: licence.OrderPending, Reason: ui.StoreReasonParent}
}

// pendingReason is why store.buy's pending order is not paid yet.
func pendingReason(order string) string {
	if strings.HasPrefix(order, askPrefix) {
		return ui.StoreReasonParent
	}
	return ui.StoreReasonPayment
}

func (c *Core) buyMonth() string { return c.now().In(chinaZone).Format("2006-01") }

// monthSpent is what the month's purchases in minor mode spent (China's
// calendar, as the store's limits count), and its orders still open.
func (c *Core) monthSpent() int64 {
	st, month := c.buyState(), c.buyMonth()
	var sum int64
	for day, fen := range st.Spent {
		if strings.HasPrefix(day, month) {
			sum += fen
		}
	}
	for _, o := range st.Open {
		if time.Unix(o.Ordered, 0).In(chinaZone).Format("2006-01") == month {
			sum += o.Price
		}
	}
	return sum
}

// monthFree: the parent set a monthly limit that the month's spending
// with total stays within, so the purchase needs no asking.
func (c *Core) monthFree(total int64) bool {
	limit := c.minor().MonthLimit
	return limit > 0 && c.monthSpent()+total <= limit
}

func (c *Core) askByID(id string) *buyAsk {
	p := c.minor()
	if i := slices.IndexFunc(p.Asks, func(a buyAsk) bool { return a.ID == id }); i >= 0 {
		return &p.Asks[i]
	}
	return nil
}

// askParent is a minor's purchase of it for user past what needs no
// asking: the system's page asks whether to ask a parent, and done gets
// the request as a pending order (ui.ErrCancelled for Back). The same
// thing asked for already answers that request.
func (c *Core) askParent(it buyItem, user string, done func(*licence.Order, error)) {
	p := c.minor()
	if i := slices.IndexFunc(p.Asks, func(a buyAsk) bool {
		return a.Account == user && a.App == it.app && a.Product.ID == it.product.ID
	}); i >= 0 {
		c.showToast(tr.T("Asked already: a parent can answer until %s", c.askWhen(p.Asks[i].until())))
		done(p.Asks[i].order(), nil)
		return
	}
	if len(p.Asks) >= maxAsks {
		done(nil, errors.New(tr.T("Too many purchases wait for a parent: a parent answers them in Settings › Minor mode › Purchase requests")))
		return
	}
	a := buyAsk{Account: user, Asker: it.asker.M.ID, App: it.app, Name: it.name, Developer: it.developer, Product: it.product,
		Quantity: it.quantity, Ref: it.ref}
	lines := []string{tr.T("Ask a parent?"), fmt.Sprintf("“%s” · %s", a.title(), licence.Yuan(a.total()))}
	if limit := p.MonthLimit; limit > 0 {
		lines = append(lines, tr.T("This goes past the %s a month a parent allowed without asking.", licence.Yuan(limit)))
	}
	parent := c.familyManagedBy()
	if parent == "" {
		lines = append(lines, tr.T("A parent approves or declines it on this phone with the parental PIN, from the notice or in Settings › Minor mode › Purchase requests. Unanswered, it ends after %d hours.", int(askFor/time.Hour)))
	} else {
		lines = append(lines, tr.T("%s approves or declines it from their phone, or a parent on this phone with the parental PIN, from the notice or in Settings › Minor mode › Purchase requests. Unanswered, it ends after %d hours.", parent, int(askFor/time.Hour)))
	}
	c.pushOverlay(&confirmOverlay{text: strings.Join(lines, "\n"), yes: tr.T("Ask"),
		onYes: func() {
			a.ID, a.Asked = askPrefix+randomHex(), c.storeNow()
			p := c.minor()
			p.Asks = append(p.Asks, a)
			c.saveMinor()
			c.askNotify(a)
			c.log.Printf("store: %s asks a parent for %s %s (%s)", a.Asker, a.App, a.Product.ID, a.ID)
			if parent := c.familyManagedBy(); parent != "" {
				c.familyDue()
				c.showToast(tr.T("Asked: %s answers from their phone, or a parent on this phone", parent))
			} else {
				c.showToast(tr.T("Asked: a parent answers on this phone"))
			}
			done(a.order(), nil)
		},
		onNo: func() { done(nil, errors.New(ui.ErrCancelled)) }})
}

// askWhen is a time as the request's texts say it: the time of day
// today, else the date with it.
func (c *Core) askWhen(unix int64) string {
	t := time.Unix(unix, 0).In(c.zone())
	if day(t) == day(c.now().In(c.zone())) {
		return c.clockText(t)
	}
	return dateText(t) + " " + c.clockText(t)
}

func askNotifID(id string) string { return ui.NotifPurchaseAsk + ":" + id }

// askNotify is the request's notice in Settings' name; opened, it shows
// Settings › Minor mode › Purchase requests.
func (c *Core) askNotify(a buyAsk) {
	s := c.appByID(healthApp)
	if s == nil {
		return
	}
	from := a.Name
	if asker := c.appByID(a.Asker); asker != nil {
		from = asker.M.Name
	}
	n := ui.Notification{ID: askNotifID(a.ID), Title: tr.T("A purchase waits for a parent"),
		Body: tr.T("“%s” asks to buy “%s” for %s. A parent approves or declines it with the parental PIN by %s.",
			from, a.title(), licence.Yuan(a.total()), c.askWhen(a.until()))}
	if parent := c.familyManagedBy(); parent != "" {
		n.Body = tr.T("“%s” asks to buy “%s” for %s. %s answers from their phone, or a parent here with the parental PIN, by %s.",
			from, a.title(), licence.Yuan(a.total()), parent, c.askWhen(a.until()))
	}
	c.addNotifArg(s, n, "minor")
}

// askApprovedNotify replaces the request's notice once a parent approved
// it from their phone: it is to be paid here.
func (c *Core) askApprovedNotify(a buyAsk) {
	if s := c.appByID(healthApp); s != nil {
		c.addNotifArg(s, ui.Notification{ID: askNotifID(a.ID), Title: tr.T("A parent approved a purchase"),
			Body: tr.T("%s approved buying “%s” for %s from their phone. Pay for it in Settings › Minor mode › Purchase requests by %s; the parental PIN is not needed.",
				a.Approved, a.title(), licence.Yuan(a.total()), c.askWhen(a.until()))}, "minor")
	}
}

func (c *Core) dropAskNotif(id string) {
	if s := c.appByID(healthApp); s != nil && c.locDropNotif(s, askNotifID(id)) && c.sys != nil {
		c.refreshSystemTop()
	}
}

// answerAsk is a parent's answer to the request id from Settings:
// approved, the parental PIN, then the purchase as any other, done once it
// ended (the request stays when it was cancelled or failed); declined,
// the parental PIN unless one counts (parentGate), and the request ends.
// One a parent approved from their phone is paid without the PIN, and
// declines no more. Before the first unlock, with the purchases not read,
// it is refused.
func (c *Core) answerAsk(id string, approve bool, done func(error)) {
	if c.cred.locked {
		done(errCredentialLocked())
		return
	}
	a := c.askByID(id)
	if a == nil {
		done(c.askGone(id))
		return
	}
	approvedThere := func(a *buyAsk) error {
		return errors.New(tr.T("%s approved it from their phone already; only paying for it is left", a.Approved))
	}
	if !approve {
		if a.Approved != "" {
			done(approvedThere(a))
			return
		}
		c.parentGate(tr.T("A parent's PIN is needed to decline a purchase."), func() {
			a := c.askByID(id)
			if a != nil && a.Approved != "" {
				done(approvedThere(a))
				return
			}
			if a != nil {
				c.endAsk(*a, ui.StoreDeclined)
			}
			done(nil)
		}, done)
		return
	}
	if _, _, _, err := c.askReady(*a); err != nil {
		done(err)
		return
	}
	if a.Approved != "" {
		c.payAsk(id, done)
		return
	}
	c.askParentPIN("verify", tr.T("A parent's PIN approves buying “%s” for %s.", a.title(), licence.Yuan(a.total())), func(err error) {
		if err != nil {
			done(err)
			return
		}
		if c.fg != nil && c.fg.M.ID == appSettings {
			c.parental.openUntil = time.Now().Add(parentOpenFor)
		}
		c.payAsk(id, done)
	})
}

// askReady is the purchase the request a stands for, with the account and
// the store it goes to, or why it cannot be bought now: another account is
// signed in, the app that asked is gone, or minor mode's limits.
func (c *Core) askReady(a buyAsk) (buyItem, string, string, error) {
	user, base, err := c.storeAccount()
	asker := c.appByID(a.Asker)
	switch {
	case err != nil:
	case user != a.Account:
		err = errors.New(tr.T("%s asked for it: sign in to that Kario account to buy it", maskAccount(a.Account)))
	case c.buy.paying:
		err = errors.New(tr.T("Another purchase is under way"))
	case asker == nil:
		err = errors.New(tr.T("The app that asked is no longer on this phone"))
	default:
		err = c.minorSpend(a.total())
	}
	if err != nil {
		return buyItem{}, "", "", err
	}
	return buyItem{asker: asker, app: a.App, name: a.Name, developer: a.Developer, product: a.Product, quantity: max(a.Quantity, 1),
		ref: a.Ref, ask: a.ID}, user, base, nil
}

// askGone says why the request id waits no more.
func (c *Core) askGone(id string) error {
	lapsed := c.buyState().Lapsed
	if i := slices.IndexFunc(lapsed, func(o buyOrder) bool { return o.ID == id && o.By != "" }); i >= 0 {
		return errors.New(tr.T("%s declined it from their phone already", lapsed[i].By))
	}
	return errors.New(tr.T("This purchase request has ended"))
}

// payAsk buys what the approved request id asked for; while it does, an
// answer from the parent's phone waits (familyPurchasesWaiting).
func (c *Core) payAsk(id string, done func(error)) {
	a := c.askByID(id)
	if a == nil {
		done(c.askGone(id))
		return
	}
	ask := *a
	it, user, base, err := c.askReady(ask)
	if err != nil {
		done(err)
		return
	}
	c.buy.paying, c.buy.paysAsk = true, id
	c.confirmPurchase(it, user, base, true, func(o *licence.Order, err error) {
		c.buy.paying, c.buy.paysAsk = false, ""
		if err != nil {
			c.log.Printf("store: request %s not bought: %v", ask.ID, err)
			done(err)
			return
		}
		c.askBought(ask, o)
		done(nil)
	})
}

// askBought ends the request a, approved and ordered: paid, its app
// hears of the purchase; left on the payment page, the order stays open
// (leaveOrder) and its app hears once it is paid or lapsed.
func (c *Core) askBought(a buyAsk, o *licence.Order) {
	p := c.minor()
	p.Asks = slices.DeleteFunc(p.Asks, func(x buyAsk) bool { return x.ID == a.ID })
	c.saveMinor()
	c.dropAskNotif(a.ID)
	c.familyPurchaseEnded(a.ID, family.PurchaseBought)
	c.log.Printf("store: request %s approved, order %s %s", a.ID, o.ID, o.Status)
	if o.Status != licence.OrderPaid || o.Receipt == "" {
		return
	}
	rc, err := c.licenceVerifier().Receipt([]byte(o.Receipt))
	if err != nil {
		return
	}
	st := c.buyState()
	st.Updates = append(st.Updates, buyUpdate{Account: a.Account, App: a.App, Transaction: rc.Transaction, Receipt: o.Receipt, Order: a.ID})
	c.saveBuy()
	if app := c.appByID(a.App); app != nil {
		c.sendStoreUpdates(app, rc.Transaction)
	}
}

// endAsk ends the request a unpaid (status ui.StoreDeclined or
// ui.StoreExpired): it lapses, and the app it was for hears so.
func (c *Core) endAsk(a buyAsk, status string) { c.endAskBy(a, status, "") }

// endAskBy is endAsk for a request the parent by declined from their
// phone ("" for an end on the phone). Before the first unlock its lapse
// waits for storeOpened.
func (c *Core) endAskBy(a buyAsk, status, by string) {
	p := c.minor()
	p.Asks = slices.DeleteFunc(p.Asks, func(x buyAsk) bool { return x.ID == a.ID })
	c.saveMinor()
	c.dropAskNotif(a.ID)
	c.familyPurchaseEnded(a.ID, map[string]string{ui.StoreDeclined: family.PurchaseDeclined, ui.StoreExpired: family.PurchaseExpired}[status])
	if c.cred.locked {
		c.log.Printf("store: request %s %s, kept at the first unlock", a.ID, status)
		c.buy.ended = append(c.buy.ended, endedAsk{ask: a, status: status, by: by, at: c.now().Unix()})
		return
	}
	c.askLapsed(a, status, by, c.now().Unix())
}

// endedAsk is a request that ended at the Unix time at, before the first
// unlock.
type endedAsk struct {
	ask        buyAsk
	status, by string
	at         int64
}

// askLapsed keeps the request a, ended at the Unix time at, as lapsed, and
// the app it was for hears so.
func (c *Core) askLapsed(a buyAsk, status, by string, at int64) {
	st := c.buyState()
	cut := c.now().Add(-lapsedShown).Unix()
	st.Lapsed = append(slices.DeleteFunc(st.Lapsed, func(l buyOrder) bool { return l.Ended < cut }),
		buyOrder{ID: a.ID, Account: a.Account, App: a.App, Product: a.Product.ID, Kind: a.Product.Kind, Title: a.title(),
			Price: a.total(), Expires: a.until(), Status: status, Ended: at, Reason: ui.StoreReasonParent, By: by})
	if a.Product.ID != "" {
		st.Updates = append(st.Updates, buyUpdate{Account: a.Account, App: a.App, Status: status, Order: a.ID, Product: a.Product.ID,
			Kind: a.Product.Kind, Quantity: a.Quantity, Ref: a.Ref, Ended: at, Reason: ui.StoreReasonParent})
	}
	c.saveBuy()
	c.log.Printf("store: request %s for %s %s %s", a.ID, a.App, a.Product.ID, status)
	if app := c.appByID(a.App); app != nil && a.Product.ID != "" {
		c.sendStoreUpdates(app, a.ID)
	}
}

// endAsks ends every request waiting with status.
func (c *Core) endAsks(status string) {
	for _, a := range slices.Clone(c.minor().Asks) {
		c.endAsk(a, status)
	}
}

// askTick ends the requests no parent answered in time, by storeNow from
// the first unlock.
func (c *Core) askTick() {
	asks := c.minor().Asks
	if len(asks) == 0 || c.cred.locked {
		return
	}
	now := c.storeNow()
	for _, a := range slices.Clone(asks) {
		if now >= a.until() {
			c.endAsk(a, ui.StoreExpired)
		}
	}
}

// setMonthLimit is the parent's monthly limit, one of minorMonthChoices
// or 0 for none (every purchase asks).
func (c *Core) setMonthLimit(fen int64, done func(error)) {
	switch {
	case !c.minorOn():
		done(errors.New(tr.T("Minor mode is off")))
		return
	case fen != 0 && !slices.Contains(minorMonthChoices, fen):
		done(errors.New(tr.T("Not one of the limits offered")))
		return
	}
	c.parentGate(tr.T("A parent's PIN is needed to change minor mode."), func() {
		c.minor().MonthLimit = fen
		c.saveMinor()
		c.log.Printf("minor mode: purchases up to %d fen a month need no asking", fen)
		done(nil)
	}, done)
}

// asksView is settings.get's minor "asks": the requests waiting, oldest
// first; "approved" the parent who approved one from their phone,
// "remote" the parent whose page has one waiting.
func (c *Core) asksView() []map[string]any {
	out := []map[string]any{}
	rec := c.family().file.Bound
	for _, a := range c.minor().Asks {
		from := a.Name
		if asker := c.appByID(a.Asker); asker != nil {
			from = asker.M.Name
		}
		v := map[string]any{"id": a.ID, "title": a.title(), "price": a.total(), "from": from,
			"account": maskAccount(a.Account), "asked": c.askWhen(a.Asked), "until": c.askWhen(a.until())}
		switch {
		case a.Approved != "":
			v["approved"] = a.Approved
		case rec != nil && a.Device == rec.Device && !a.Refused:
			v["remote"] = rec.Parent
		}
		out = append(out, v)
	}
	return out
}
