package ui

// The store's purchases (docs/07 §8, 22-developer-api.md §4.13). An app
// with the purchase permission lists its products, buys one on the
// system's purchase page and lists what the Kario account signed in bought
// that is still in force; the store app (install) syncs the account's
// licences, buys paid apps, has the system sign a paid app's download and
// asks for refunds; Settings (system) lists the account's phones and takes
// one off them. Mini-programs pay through their host (pay.*), not here.
// An app opens the store app's Subscriptions page at its own subscription
// (manage), where the user cancels or resumes its renewal (the store app:
// renew).
const (
	CapStoreProducts  = "store.products"
	CapStoreBuy       = "store.buy"
	CapStorePurchases = "store.purchases"
	CapStoreFinish    = "store.finish"
	CapStoreManage    = "store.manage"
	CapStoreSync      = "store.sync"
	CapStoreBuyApp    = "store.buyapp"
	CapStoreRefund    = "store.refund"
	CapStoreRenew     = "store.renew"
	CapStoreDownload  = "store.download"
	CapStoreDevices   = "store.devices"
)

// EventStoreUpdate (a StorePurchase) is a purchase of the app paid after
// its store.buy answered StorePending: the user left the payment page and
// paid later, or a parent approved it and paid; or a subscription's
// renewal (a new Transaction of the same Original), its end (Status
// StoreExpired, no receipt), or its price going up (Status StorePrice, no
// receipt, Rise saying how); or the end of a purchase that waited for a
// parent unpaid (Status StoreDeclined or StoreExpired, Reason
// StoreReasonParent, the Order store.buy answered, no transaction or
// receipt). Only an update without a Status is a purchase to deliver. An
// app that runs gets it at once, one that does not at its next start,
// again at every start until it calls store.finish with the transaction
// (a consumable once delivered, any other kind once it took note; the
// Order for an update without one).
const EventStoreUpdate = "store.update"

// StorePending is the Status of a purchase not paid yet, Reason saying
// why. StoreExpired is that of a subscription that ended: its period, or
// its grace, ran out without a renewal, or it was refunded; and of a
// purchase that waited for a parent whom no one answered in time.
// StoreDeclined: a parent declined that purchase. StorePrice is that of a
// subscription whose price goes up: it renews at the old price until the
// Rise's From.
const (
	StorePending  = "pending"
	StoreExpired  = "expired"
	StoreDeclined = "declined"
	StorePrice    = "price"
)

// The Reason of a purchase or order StorePending: StoreReasonPayment, the
// user left its payment page unpaid, and its order stays open at the
// store until it expires or is paid; StoreReasonParent, in minor mode it
// waits for a parent (19-core-apps.md §1.2), who approves it on this
// phone with the parental PIN and then pays it as any purchase is paid,
// or declines it, or leaves it unanswered until it expires.
const (
	StoreReasonPayment = "payment"
	StoreReasonParent  = "parent"
)

// StoreManageLink starts the store app's argument that opens its
// Subscriptions page at an app's subscription: StoreManageLink + app, or
// + app + "/" + product.
const StoreManageLink = "subscriptions:"

// StoreManageArgs names the app's subscription store.manage opens the
// Subscriptions page at (none: the app's first).
type StoreManageArgs struct {
	Product string `json:"product,omitempty"`
}

// StoreRenewArgs turns the renewal of the account's subscription whose
// first transaction is Original off (it ends with the period paid) or on
// again before it ended (store.renew, which answers the StoreState).
type StoreRenewArgs struct {
	Original string `json:"original"`
	Renew    bool   `json:"renew"`
}

// StoreProductsArgs names the products store.products describes (none:
// all the app's).
type StoreProductsArgs struct {
	IDs []string `json:"ids,omitempty"`
}

// StoreProduct is one of the app's products as the store sells it: Title
// and Description in the phone's language when the developer gave one,
// Price in fen, PriceText as the phone shows it ("¥6.00"); a
// subscription runs PeriodDays a purchase, and Renews: the store renews it at the end of
// each period until the user cancels it (the purchase page says so).
type StoreProduct struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // nonconsumable | consumable | subscription
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Price       int64  `json:"price"`
	PriceText   string `json:"price_text"`
	PeriodDays  int    `json:"period_days,omitempty"`
	Renews      bool   `json:"renews,omitempty"`
}

// StoreBuyArgs buys Quantity (a consumable's; default 1) of Product; Ref
// is the developer's own reference (up to 64 bytes), written into the
// receipt as it is.
type StoreBuyArgs struct {
	Product  string `json:"product"`
	Quantity int    `json:"quantity,omitempty"`
	Ref      string `json:"ref,omitempty"`
}

// StorePurchase is a purchase in force: Receipt is the store's signed
// receipt (kario-receipt/1, a JSON text) for the app's server to check,
// the other fields what it says. store.buy answers one with Status
// StorePending, Reason, Order and no receipt when the user left the
// payment page unpaid (a payment made before the order expires comes as
// EventStoreUpdate), or when in minor mode it waits for a parent (Order
// is then the request's; approved and paid, it comes as EventStoreUpdate,
// and so does its end unpaid). A subscription's period ends at Expires;
// Renews: the store renews it then; Grace: until when it stays in force
// past Expires while that renewal is late or failed.
type StorePurchase struct {
	Receipt     string     `json:"receipt"`
	Transaction string     `json:"transaction"`
	Original    string     `json:"original"`
	Product     string     `json:"product"`
	Kind        string     `json:"kind"`
	Quantity    int        `json:"quantity"`
	Ref         string     `json:"ref,omitempty"`
	Purchased   int64      `json:"purchased"`
	Expires     int64      `json:"expires,omitempty"`
	Renews      bool       `json:"renews,omitempty"`
	Grace       int64      `json:"grace,omitempty"`
	Environment string     `json:"environment"` // production | sandbox
	Status      string     `json:"status,omitempty"`
	Order       string     `json:"order,omitempty"`
	Reason      string     `json:"reason,omitempty"` // payment | parent
	Rise        *StoreRise `json:"rise,omitempty"`
}

// StoreRise is a subscription's price going up, as the store told the
// account: from Old fen every OldPeriodDays, what it pays now, to New
// every NewPeriodDays from From, its first renewal at the new price (at
// least 7 days after the account's phone showed the rise; one that does
// not renew by itself ends before); At: when the developer raised it.
type StoreRise struct {
	Old           int64 `json:"old"`
	New           int64 `json:"new"`
	OldPeriodDays int   `json:"old_period_days"`
	NewPeriodDays int   `json:"new_period_days"`
	From          int64 `json:"from"`
	At            int64 `json:"at"`
}

// StoreFinishArgs says the app delivered a consumable (one never finished
// is refunded after 3 days), or took note of an EventStoreUpdate (one
// without a transaction by its Order).
type StoreFinishArgs struct {
	Transaction string `json:"transaction"`
}

// StoreSyncArgs: Offline answers from what the phone kept, without asking
// the store.
type StoreSyncArgs struct {
	Offline bool `json:"offline,omitempty"`
}

// StoreState is what the Kario account signed in owns on this phone
// (store.sync): Account masked; Grant the phone's grant, a record the store
// asks for with a paid app's package; Until when the grant runs out unless
// the phone syncs again; Problem why the last sync failed; Open the orders
// left unpaid on the payment page and the purchases waiting for a parent,
// Lapsed those of the last week that expired, were closed or were
// declined unpaid; Subscriptions the account's, as the last sync said.
type StoreState struct {
	Account       string              `json:"account,omitempty"`
	Grant         string              `json:"grant,omitempty"`
	Until         int64               `json:"until,omitempty"`
	Owned         []StoreOwned        `json:"owned"`
	Problem       string              `json:"problem,omitempty"`
	Open          []StoreOrder        `json:"open,omitempty"`
	Lapsed        []StoreOrder        `json:"lapsed,omitempty"`
	Subscriptions []StoreSubscription `json:"subscriptions,omitempty"`
}

// StoreSubscription is one of the account's subscriptions: an app's
// product (Title, at Price fen every PeriodDays), whose first transaction
// is Original and latest Transaction, that period ending at Expires.
// Renews: the store renews it then; it stays in force until Grace while
// that renewal fails, the first failure at Failed. Cancelled: when the
// user turned the renewal off (it ends at Expires; resumed until then);
// Ended: when it ended. Rise: its price goes up.
type StoreSubscription struct {
	App         string     `json:"app"`
	Product     string     `json:"product"`
	Title       string     `json:"title"`
	Original    string     `json:"original"`
	Transaction string     `json:"transaction"`
	Price       int64      `json:"price"`
	PeriodDays  int        `json:"period_days"`
	Expires     int64      `json:"expires"`
	Renews      bool       `json:"renews,omitempty"`
	Grace       int64      `json:"grace,omitempty"`
	Failed      int64      `json:"failed,omitempty"`
	Cancelled   int64      `json:"cancelled,omitempty"`
	Ended       int64      `json:"ended,omitempty"`
	Rise        *StoreRise `json:"rise,omitempty"`
}

// StoreOrder is an order left unpaid on the payment page (Reason
// StoreReasonPayment), or a purchase waiting for a parent (Reason
// StoreReasonParent, Order the request's): what it buys (an app, Product
// "", or one of its products) and for how much, open at the store, or
// waiting, until Expires; a lapsed one's Status says how it ended on
// Ended, and Why why the store let it go (licence.Order.Why).
type StoreOrder struct {
	Order   string `json:"order"`
	App     string `json:"app"`
	Product string `json:"product,omitempty"`
	Title   string `json:"title"`
	Price   int64  `json:"price"`
	Expires int64  `json:"expires"`
	Status  string `json:"status"` // pending | expired | closed | declined
	Ended   int64  `json:"ended,omitempty"`
	Why     string `json:"why,omitempty"`    // renewed | renewed_refunded
	Reason  string `json:"reason,omitempty"` // payment | parent
}

// StoreOwned is one licence: an app (Product "") or an in-app product kept
// or subscribed to. Refundable: within the time the store refunds by
// itself (its other rules it applies when asked). store.buyapp answers one
// with Status StorePending, Reason, Order and no licence when the user
// left the payment page unpaid, or when in minor mode it waits for a
// parent.
type StoreOwned struct {
	App         string `json:"app"`
	Product     string `json:"product,omitempty"`
	Kind        string `json:"kind"`
	Transaction string `json:"transaction"`
	Purchased   int64  `json:"purchased"`
	Expires     int64  `json:"expires,omitempty"`
	Refundable  bool   `json:"refundable,omitempty"`
	Licence     string `json:"licence"`
	Status      string `json:"status,omitempty"`
	Order       string `json:"order,omitempty"`
	Reason      string `json:"reason,omitempty"` // payment | parent
}

// StoreBuyAppArgs buys a paid app of the store's catalogue at the price
// the catalogue the system checked says.
type StoreBuyAppArgs struct {
	App string `json:"app"`
}

// StoreRefundArgs asks for a purchase's money back.
type StoreRefundArgs struct {
	Transaction string `json:"transaction"`
	Reason      string `json:"reason,omitempty"`
}

// StoreRefundRes: Status "refunded" (by the store's rules) or "review"
// (left to its staff, Reason saying why the rules did not).
type StoreRefundRes struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// StoreDownloadArgs names the GET of a paid app's package (store.download):
// App, and Path, the request URL's path (/v1/packages/<app>/<version>,
// after the store's own prefix if it has one).
type StoreDownloadArgs struct {
	App  string `json:"app"`
	Path string `json:"path"`
}

// StoreDownload is what that request carries: Headers, the account's
// licence for the app, this phone's grant and the phone's signature over
// the request, which the store takes once, within minutes.
type StoreDownload struct {
	Headers map[string]string `json:"headers"`
}

// StoreDevicesArgs: Remove takes the phone of that ID off the Kario
// account's phones, Add puts this phone on (one never synced, or taken
// off); either after the payment PIN on the system's page. Neither: the
// list.
type StoreDevicesArgs struct {
	Remove string `json:"remove,omitempty"`
	Add    bool   `json:"add,omitempty"`
}

// StoreDevices is the phones the Kario account's purchases are on (at most
// Max): Account masked, This this phone's device ID; Removed: this phone
// was taken off them, its paid apps stop and its syncs do not put it back.
type StoreDevices struct {
	Account string        `json:"account"`
	Devices []StoreDevice `json:"devices"`
	This    string        `json:"this"`
	Removed bool          `json:"removed,omitempty"`
	Max     int           `json:"max"`
}

// StoreDevice is one of them: the name it gives itself, when it was added
// and last synced; This: this phone.
type StoreDevice struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Added int64  `json:"added"`
	Seen  int64  `json:"seen"`
	This  bool   `json:"this,omitempty"`
}
