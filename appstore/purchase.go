package appstore

import (
	"cmp"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// Paid apps and in-app purchases (docs/07 §8). A developer sets an app's
// products and prices; a phone orders one with the statement the user
// confirmed on the system's purchase page, signed by the device's
// keystore; the store opens a payment with the payment institution
// (Payments), and once it is paid issues the licence and the receipt,
// signed with its licence key, which its root certifies for 90 days at a
// time. A phone syncs its account's licences, revocations and grant; a
// refund within 48 hours of an app or a product kept is made by itself,
// once an app and five times a year an account, other refunds wait for the
// staff. A paid app's package goes only to a phone of the account with its
// licence, which signs the request. The account lists its phones and takes
// one off them, which takes that phone's grant back at its next sync.
// After a purchase or a refund the account's other phones are pushed to
// sync (licence.Push). The staff retire a licence key that leaked: it goes
// on the revocation list and a new key signs from then on.
//
// The payment institution may take seconds to answer: the store asks it
// without holding s.mu (outside), the order or transaction kept as being
// asked meanwhile (creating, refunding) and settled with the answer, so
// that the catalogue and the downloads do not wait for it.

// orderCreating is an order whose payment the institution is opening: in
// purchases.json only, the phone is told it is pending.
const orderCreating = "creating"

// buyState is kept in purchases.json beside state.json. PushSeq counts
// each account's changes its phones were pushed for; Retired are the
// licence keys taken back; NoticeURLs are where each app's developer has
// its notices posted (notify.go). Subs are the subscriptions by their first
// transaction; EndAgreements the renewal agreements left to end with the
// payment institution; CloseRenewals the renewal orders let go while
// being charged (their subscription ended or was bought again by hand),
// and the orders by hand still open when a renewal of their subscription
// was recorded, left to close with it, each since when.
type buyState struct {
	// Secret keys the buyers' names for developers (Receipt.User).
	Secret        string                       `json:"secret"`
	Products      map[string][]licence.Product `json:"products"`
	Orders        map[string]*order            `json:"orders"`
	Txns          map[string]*txn              `json:"transactions"`
	Subs          map[string]*subscription     `json:"subscriptions,omitempty"`
	EndAgreements []string                     `json:"end_agreements,omitempty"`
	CloseRenewals map[string]int64             `json:"close_renewals,omitempty"`
	Devices       map[string][]buyDevice       `json:"devices"`
	Removed       map[string][]removedDevice   `json:"removed,omitempty"`
	Notices       []notice                     `json:"notices"`
	Seq           int64                        `json:"seq"`
	PushSeq       map[string]int64             `json:"push_seq,omitempty"`
	Retired       []retiredKey                 `json:"retired_keys,omitempty"`
	NoticeURLs    map[string]string            `json:"notice_urls,omitempty"`
	// PriceNotices tell subscribers their subscription's price went up.
	PriceNotices []priceNotice `json:"price_notices,omitempty"`
}

// retiredKey is a licence key taken back, and when it went on the
// revocation list (Unix milliseconds, as the list's other times).
type retiredKey struct {
	pkg.RetiredKey
	Listed int64 `json:"listed"`
}

// order is what a phone ordered, or a renewal the store charges (Renewal,
// the subscription's first transaction; no device). Renew: the buyer
// agreed to the subscription's renewals; Agreement is the one the payment
// institution says they gave, or the one a renewal is charged through.
// Unanswered: when the institution first left a renewal's charge, or the
// close of an order let go, unanswered. Why: an order by hand a renewal
// let go, closed or refunded, says so (licence.Order.Why).
type order struct {
	ID         string `json:"id"`
	Account    string `json:"account"`
	Device     string `json:"device"`
	App        string `json:"app"`
	Product    string `json:"product,omitempty"`
	Kind       string `json:"kind"`
	Quantity   int    `json:"quantity"`
	Ref        string `json:"ref,omitempty"`
	Price      int64  `json:"price"`
	Minor      bool   `json:"minor,omitempty"`
	Created    int64  `json:"created"`
	Expires    int64  `json:"expires,omitempty"`
	Status     string `json:"status"`
	PayCode    string `json:"pay_code,omitempty"`
	Txn        string `json:"transaction,omitempty"`
	Renew      bool   `json:"renew,omitempty"`
	Renewal    string `json:"renewal,omitempty"`
	Agreement  string `json:"agreement,omitempty"`
	Unanswered int64  `json:"unanswered,omitempty"`
	Why        string `json:"why,omitempty"`
}

// txn is a paid order: its licence (not a consumable's) and receipt (not
// an app's) as signed. ByRule: refunded by the rules, which count it;
// Refunding: when the institution was asked to refund it, until it said;
// Ended: a subscription's end was noticed (notify.go, renew.go).
// Grace: until when a subscription the store renews stays in force while
// the renewal fails, as signed.
type txn struct {
	ID            string `json:"id"`
	Original      string `json:"original"`
	Order         string `json:"order"`
	Account       string `json:"account"`
	Developer     string `json:"developer"`
	App           string `json:"app"`
	Product       string `json:"product,omitempty"`
	Kind          string `json:"kind"`
	Quantity      int    `json:"quantity"`
	Price         int64  `json:"price"`
	Purchased     int64  `json:"purchased"`
	Expires       int64  `json:"expires,omitempty"`
	Grace         int64  `json:"grace,omitempty"`
	User          string `json:"user,omitempty"`
	Licence       string `json:"licence,omitempty"`
	LicenceRecord string `json:"licence_record,omitempty"`
	Receipt       string `json:"receipt,omitempty"`
	Finished      bool   `json:"finished,omitempty"`
	Refunded      int64  `json:"refunded,omitempty"`
	Refunding     int64  `json:"refunding,omitempty"`
	ByRule        bool   `json:"by_rule,omitempty"`
	Review        string `json:"review,omitempty"`
	Ended         bool   `json:"ended,omitempty"`
}

// buyDevice is one of an account's phones; Push is its push token on the
// system channel licence.StoreIdentity, as its last sync gave it.
type buyDevice struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Name  string `json:"name,omitempty"`
	Added int64  `json:"added"`
	Seen  int64  `json:"seen"`
	Push  string `json:"push,omitempty"`
}

// removedDevice is a phone taken off the account's phones: its syncs do
// not put it back, a purchase on it or its own confirmed request does.
type removedDevice struct {
	ID      string `json:"id"`
	Removed int64  `json:"removed"`
}

// maxRemoved is how many phones taken off an account are remembered.
const maxRemoved = 50

// notice is one of a developer's notices and its delivery to the app's
// notice URL (notify.go): Chain is the transaction a subscription was
// first bought in, whose notices go in order; Status is "" when the app
// had no notice URL, Next when the next try is due.
type notice struct {
	Seq       int64  `json:"seq"`
	Developer string `json:"developer"`
	Record    string `json:"record"`
	App       string `json:"app,omitempty"`
	Chain     string `json:"chain,omitempty"`
	Created   int64  `json:"created,omitempty"`
	Status    string `json:"status,omitempty"`
	Tries     int    `json:"tries,omitempty"`
	Next      int64  `json:"next,omitempty"`
	Delivered int64  `json:"delivered,omitempty"`
	Error     string `json:"error,omitempty"`
}

// maxNotices is how many notices the developers' log keeps, besides those
// still queued.
const maxNotices = 10000

var chinaTime = time.FixedZone("CST", 8*3600)

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func (s *Server) now() time.Time {
	if s.Clock != nil {
		return s.Clock()
	}
	return time.Now()
}

func (s *Server) buyPath() string { return filepath.Join(s.dir, "purchases.json") }

// loadPurchases reads purchases.json; one that does not read stops the
// purchases rather than be written over.
func (s *Server) loadPurchases() {
	s.nonces, s.inflight, s.ordering, s.toldUnasked = map[string]int64{}, map[string]chan struct{}{}, map[string]bool{}, map[string]bool{}
	if raw, err := os.ReadFile(s.buyPath()); err == nil {
		if err := json.Unmarshal(raw, &s.buy); err != nil {
			s.buyErr = fmt.Errorf("purchases.json: %w", err)
			log.Printf("purchases stopped: %v", s.buyErr)
			return
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		s.buyErr = err
		log.Printf("purchases stopped: %v", err)
		return
	}
	if s.buy.Secret == "" {
		s.buy.Secret = newID("") + newID("")
	}
	if s.buy.Products == nil {
		s.buy.Products = map[string][]licence.Product{}
	}
	if s.buy.Orders == nil {
		s.buy.Orders = map[string]*order{}
	}
	if s.buy.Txns == nil {
		s.buy.Txns = map[string]*txn{}
	}
	if s.buy.Devices == nil {
		s.buy.Devices = map[string][]buyDevice{}
	}
	if s.buy.Removed == nil {
		s.buy.Removed = map[string][]removedDevice{}
	}
	if s.buy.PushSeq == nil {
		s.buy.PushSeq = map[string]int64{}
	}
	if s.buy.NoticeURLs == nil {
		s.buy.NoticeURLs = map[string]string{}
	}
	if s.buy.Subs == nil {
		s.buy.Subs = map[string]*subscription{}
	}
	if s.buy.CloseRenewals == nil {
		s.buy.CloseRenewals = map[string]int64{}
	}
	s.trackSubscriptions(s.now())
}

func (s *Server) saveBuy() {
	raw, _ := json.MarshalIndent(s.buy, "", "  ")
	if err := WriteAtomic(s.buyPath(), raw); err != nil {
		log.Printf("purchases not saved: %v", err)
	}
}

func (s *Server) buyReady(w http.ResponseWriter) bool {
	if s.buyErr != nil {
		Fail(w, 500, errors.New("purchases are stopped"))
		return false
	}
	return true
}

// licenceKey is the key that signs licences and receipts, made on first
// use (licence.key, the seed in base64).
func (s *Server) licenceKey() (ed25519.PrivateKey, error) {
	path := filepath.Join(s.dir, "licence.key")
	raw, err := os.ReadFile(path)
	if err == nil {
		seed, err := b64.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("%s: not a key", path)
		}
		return ed25519.NewKeyFromSeed(seed), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := WriteAtomic(path, []byte(b64.EncodeToString(key.Seed())+"\n")); err != nil {
		return nil, err
	}
	return key, nil
}

// licenceSigner is the licence key with a certificate covering now: the
// root certifies it again for 90 days once fewer than 30 are left.
func (s *Server) licenceSigner(now time.Time) (*licence.Signer, error) {
	if s.signer != nil {
		if from, until, err := s.signer.Window(); err == nil && !now.Before(from) && until.Sub(now) > 30*24*time.Hour {
			return s.signer, nil
		}
	}
	key, err := s.licenceKey()
	if err != nil {
		return nil, err
	}
	cert, err := licence.Certify(s.store.Key, s.store.Name, key.Public().(ed25519.PublicKey), now.Add(-time.Hour), now.Add(licence.MaxKeyWindow-time.Hour))
	if err != nil {
		return nil, err
	}
	s.signer = &licence.Signer{Key: key, Cert: cert}
	return s.signer, nil
}

// retiredKeys are the licence keys taken back, as licence.Verifier takes
// them.
func (s *Server) retiredKeys() map[string]int64 {
	m := map[string]int64{}
	for _, k := range s.buy.Retired {
		m[k.Key] = k.At
	}
	return m
}

// retireKey takes the licence key back (it leaked) from "at" (Unix, not
// after now; default now) on: it goes on the revocation list, and a new
// key signs from now. What it signed before "at" still counts, so "at" is
// when it was last known safe.
func (s *Server) retireKey(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	var req struct {
		At     int64  `json:"at"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		Fail(w, 400, errors.New("send the time and the reason"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	now := s.now()
	at := cmp.Or(req.At, now.Unix())
	if at <= 0 || at > now.Unix() {
		Fail(w, 400, errors.New("a key is retired from a time not after now"))
		return
	}
	old, err := s.licenceKey()
	if err != nil {
		Fail(w, 500, err)
		return
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err == nil {
		err = WriteAtomic(filepath.Join(s.dir, "licence.key"), []byte(b64.EncodeToString(key.Seed())+"\n"))
	}
	if err != nil {
		Fail(w, 500, err)
		return
	}
	id := keyset.ID(old.Public().(ed25519.PublicKey))
	reason := strings.TrimSpace(req.Reason)
	s.buy.Retired = append(s.buy.Retired, retiredKey{RetiredKey: pkg.RetiredKey{Key: id, At: at, Reason: reason[:min(len(reason), 200)]}, Listed: s.nextAt()})
	s.signer = nil
	s.saveBuy()
	log.Printf("licence key %s retired from %d", id, at)
	s.audit(r, "retire-licence-key", id)
	WriteJSON(w, 200, map[string]any{"retired": id, "at": at})
}

// pushAccount has the account's phones but except (the one that asked,
// which syncs by itself) sync now: a licence.Push with the account's next
// sequence number to each phone's token, sent off the store's lock.
func (s *Server) pushAccount(account, except string, now time.Time) {
	s.buy.PushSeq[account]++
	seq := s.buy.PushSeq[account]
	var tokens []string
	for _, d := range s.buy.Devices[account] {
		if d.ID != except && d.Push != "" {
			tokens = append(tokens, d.Push)
		}
	}
	if s.Push == nil || len(tokens) == 0 {
		return
	}
	signer, err := s.licenceSigner(now)
	var rec []byte
	if err == nil {
		rec, err = signer.Sign(licence.FormatPush, licence.Push{T: licence.PushSync, Seq: seq}, now)
	}
	if err != nil {
		log.Printf("push %d not signed: %v", seq, err)
		return
	}
	send := s.Push
	go func() {
		for _, tok := range tokens {
			if err := send(tok, string(rec)); err != nil {
				log.Printf("push %d to a phone: %v", seq, err)
			}
		}
	}()
}

func (s *Server) environment() string {
	if s.Payments == nil {
		return licence.Sandbox
	}
	return s.Payments.Environment()
}

// buyer is a request's account: id what the store numbers it by (from
// its secret: no account service's ID in a licence), name the account's,
// device the phone the account service vouched for ("" for none).
type buyer struct{ id, name, device string }

func (s *Server) accountOf(r *http.Request) (buyer, error) {
	if s.Accounts == nil {
		return buyer{}, errors.New("this store has no accounts")
	}
	a, err := s.Accounts.Account(r)
	if err == nil && a.Key == "" {
		err = errNoAccount
	}
	if err != nil {
		return buyer{}, err
	}
	m := hmac.New(sha256.New, []byte(s.buy.Secret))
	m.Write([]byte(a.Key))
	return buyer{id: "a" + hex.EncodeToString(m.Sum(nil))[:24], name: a.Name, device: a.Device}, nil
}

// on: device, whose statement the request carries, is the phone the
// account service vouched for.
func (b buyer) on(device string) error {
	if b.device != "" && b.device != device {
		return errors.New("the account's assertion is for another phone")
	}
	return nil
}

// ownID: without the keystore's root a device ID is its key's.
func ownID(id, pub string) bool {
	k, err := b64.DecodeString(pub)
	return err == nil && len(k) == ed25519.PublicKeySize && keystore.DeviceIDFor(k) == id
}

func verifyB64(pub string, msg []byte, sig string) bool {
	k, err1 := b64.DecodeString(pub)
	s, err2 := b64.DecodeString(sig)
	return err1 == nil && err2 == nil && len(k) == ed25519.PublicKeySize && ed25519.Verify(k, msg, s)
}

// attested checks the phone's statement in licence.HeaderDevice: the
// keystore's attestation for the store identity over a nonce made (when
// reads its time) within NonceWindow of the store's clock, against
// DeviceRoots or, without them, its own device key, whose ID it names
// (keystore.VerifyStatement).
func (s *Server) attested(r *http.Request, when func(nonce string) (int64, error)) (*ui.Attestation, error) {
	a, err := keystore.VerifyStatement(s.DeviceRoots, r.Header.Get(licence.HeaderDevice), licence.StoreIdentity)
	if errors.Is(err, keystore.ErrNoStatement) {
		return nil, errors.New("the phone did not say which it is")
	}
	if err != nil {
		return nil, fmt.Errorf("the phone's statement: %w", err)
	}
	at, err := when(a.Nonce)
	if err != nil {
		return nil, fmt.Errorf("the phone's statement: %w", err)
	}
	if d := s.now().Unix() - at; d > int64(licence.NonceWindow/time.Second) || -d > int64(licence.NonceWindow/time.Second) {
		return nil, errors.New("the phone's statement is stale: check its clock")
	}
	return a, nil
}

// deviceOf is the phone a request comes from, by its statement over a
// recent licence.DeviceNonce, which the store takes once (the nonce, which
// a sync's answer echoes).
func (s *Server) deviceOf(r *http.Request) (id, key, nonce string, err error) {
	a, err := s.attested(r, func(nonce string) (int64, error) { return licence.NonceTime(nonce), nil })
	if err == nil && len(a.Nonce) > licence.MaxDeviceNonce {
		err = errors.New("the phone's statement: its nonce is too long")
	}
	if err != nil {
		return "", "", "", err
	}
	seen := "device:" + a.Nonce
	if s.nonces[seen] != 0 {
		return "", "", "", errors.New("the phone's statement was sent already")
	}
	s.remember(seen, s.now())
	return a.DeviceID, a.DevicePub, a.Nonce, nil
}

// deviceName is the name the phone gives itself (licence.HeaderDeviceName),
// "" for none or one that is no plain line of text.
func deviceName(r *http.Request) string {
	name, err := url.PathUnescape(r.Header.Get(licence.HeaderDeviceName))
	name = strings.TrimSpace(name)
	if err != nil || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 || utf8.RuneCountInString(name) > licence.MaxDeviceName {
		return ""
	}
	return name
}

// remember keeps a nonce the store took, for twice NonceWindow: a request
// or a statement is taken once.
func (s *Server) remember(nonce string, now time.Time) {
	for n, t := range s.nonces {
		if now.Unix()-t > 2*int64(licence.NonceWindow/time.Second) {
			delete(s.nonces, n)
		}
	}
	s.nonces[nonce] = now.Unix()
}

// checkConfirm checks the device signed the statement after the user
// confirmed it with the purchase key: the whole chain against DeviceRoots,
// or without them the key's certificate by the device key the proof names.
func (s *Server) checkConfirm(p *ui.KeyProof, prompt, payload string) error {
	if s.DeviceRoots != nil {
		return keystore.VerifyConfirm(s.DeviceRoots, p, licence.StoreIdentity, licence.PurchaseKey, prompt, payload)
	}
	switch {
	case p.Alg != "":
		return errors.New("only Ed25519 keys without the keystore's root")
	case p.AppID != licence.StoreIdentity || p.KeyAlias != licence.PurchaseKey || !p.UserAuth:
		return errors.New("not the purchase key")
	case !ownID(p.DeviceID, p.DevicePub):
		return errors.New("the device ID is not its key's")
	case keystore.CheckPrompt(prompt) != nil:
		return keystore.ErrPromptBar
	case p.Digest != keystore.ConfirmDigestAlg("", licence.StoreIdentity, licence.PurchaseKey, prompt, payload):
		return errors.New("signed content differs from the order")
	}
	cert := keystore.AppKeyCertMsgAlg(p.DeviceID, p.AppID, p.KeyAlias, "", true, p.AppPub)
	if p.Bio {
		cert = keystore.AppKeyCertMsgBio(p.DeviceID, p.AppID, p.KeyAlias, "", p.AppPub)
	}
	if !verifyB64(p.DevicePub, cert, p.AppKeyCert) || !verifyB64(p.AppPub, []byte(p.Digest), p.Sig) {
		return errors.New("signature invalid")
	}
	return nil
}

// registerDevice puts a phone among the account's (at most MaxDevices),
// called name (none: as it was). One taken off them goes back on only
// when the user confirmed it there (readd: a purchase on it, its own
// request).
func (s *Server) registerDevice(account, id, key, name string, now int64, readd bool) error {
	if id == "" || key == "" {
		return errors.New("the phone did not say which it is")
	}
	if !readd && s.removedAt(account, id) != 0 {
		return errors.New("this phone was taken off the account's phones")
	}
	devs := s.buy.Devices[account]
	i := slices.IndexFunc(devs, func(d buyDevice) bool { return d.ID == id })
	if i < 0 && len(devs) >= licence.MaxDevices {
		return fmt.Errorf("this account's purchases are on %d phones already: take one off in Settings on a phone", licence.MaxDevices)
	}
	if readd {
		if s.buy.Removed[account] = slices.DeleteFunc(s.buy.Removed[account], func(d removedDevice) bool { return d.ID == id }); len(s.buy.Removed[account]) == 0 {
			delete(s.buy.Removed, account)
		}
	}
	if i < 0 {
		s.buy.Devices[account] = append(devs, buyDevice{ID: id, Key: key, Name: name, Added: now, Seen: now})
		return nil
	}
	devs[i].Seen, devs[i].Key = now, key
	if name != "" {
		devs[i].Name = name
	}
	return nil
}

// removedAt is when the phone was taken off the account's phones, 0 for
// one that was not.
func (s *Server) removedAt(account, id string) int64 {
	for _, d := range s.buy.Removed[account] {
		if d.ID == id {
			return d.Removed
		}
	}
	return 0
}

func (s *Server) deviceList(account, asking string) licence.DeviceList {
	out := licence.DeviceList{Devices: []licence.AccountDevice{}, Max: licence.MaxDevices, Removed: s.removedAt(account, asking) != 0}
	for _, d := range s.buy.Devices[account] {
		out.Devices = append(out.Devices, licence.AccountDevice{ID: d.ID, Name: d.Name, Added: d.Added, Seen: d.Seen})
	}
	return out
}

// listDevices is the account's phones, for a phone (one of them or not).
func (s *Server) listDevices(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	acct, err := s.accountOf(r)
	if err != nil {
		Fail(w, 401, err)
		return
	}
	dev, _, _, err := s.deviceOf(r)
	if err == nil {
		err = acct.on(dev)
	}
	if err != nil {
		Fail(w, 403, err)
		return
	}
	WriteJSON(w, 200, s.deviceList(acct.id, dev))
}

// changeDevices takes a phone off the account's phones (DELETE
// /v1/store/devices/{id}) or puts the phone that asks back on (POST
// /v1/store/devices), as the user confirmed on a phone with the purchase
// key (a phone of the account or not: a sixth makes room). The answer is
// the list.
func (s *Server) changeDevices(w http.ResponseWriter, r *http.Request) {
	var req licence.DeviceChangeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil {
		Fail(w, 400, errors.New("not a change of the account's phones"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	acct, err := s.accountOf(r)
	if err != nil {
		Fail(w, 401, err)
		return
	}
	account := acct.id
	now := s.now()
	ch, err := licence.ParseDeviceChange(req.Change)
	if err != nil {
		Fail(w, 400, err)
		return
	}
	var proof ui.KeyProof
	if err := json.Unmarshal(req.Proof, &proof); err != nil {
		Fail(w, 400, errors.New("the change has no confirmation"))
		return
	}
	want := licence.DeviceAdd
	if r.Method == http.MethodDelete {
		want = licence.DeviceRemove
	}
	switch d := now.Unix() - ch.Time; {
	case ch.Account != acct.name:
		Fail(w, 403, errors.New("the change is for another account"))
		return
	case ch.Action != want || want == licence.DeviceRemove && ch.Device != r.PathValue("id") || want == licence.DeviceAdd && ch.Device != proof.DeviceID:
		Fail(w, 400, errors.New("the change is for another phone or action"))
		return
	case d > int64(licence.NonceWindow/time.Second) || -d > int64(licence.NonceWindow/time.Second):
		Fail(w, 400, errors.New("the change is stale: check the phone's clock"))
		return
	case s.nonces[ch.Nonce] != 0:
		Fail(w, 409, errors.New("the change was sent already"))
		return
	}
	if err := s.checkConfirm(&proof, req.Prompt, req.Change); err != nil {
		Fail(w, 403, fmt.Errorf("the confirmation does not verify: %w", err))
		return
	}
	if err := acct.on(proof.DeviceID); err != nil {
		Fail(w, 403, err)
		return
	}
	s.remember(ch.Nonce, now)
	if want == licence.DeviceAdd {
		if err := s.registerDevice(account, proof.DeviceID, proof.DevicePub, deviceName(r), now.Unix(), true); err != nil {
			Fail(w, 409, err)
			return
		}
		log.Printf("phone %s put back on account %s", ch.Device, account)
	} else {
		devs := s.buy.Devices[account]
		i := slices.IndexFunc(devs, func(d buyDevice) bool { return d.ID == ch.Device })
		if i < 0 {
			Fail(w, 404, errors.New("no such phone among the account's"))
			return
		}
		s.buy.Devices[account] = slices.Delete(devs, i, i+1)
		gone := append(s.buy.Removed[account], removedDevice{ID: ch.Device, Removed: now.Unix()})
		s.buy.Removed[account] = gone[max(0, len(gone)-maxRemoved):]
		log.Printf("phone %s taken off account %s", ch.Device, account)
	}
	s.saveBuy()
	WriteJSON(w, 200, s.deviceList(account, proof.DeviceID))
}

func (s *Server) grant(account, device, key string, now time.Time) (string, error) {
	signer, err := s.licenceSigner(now)
	if err != nil {
		return "", err
	}
	rec, err := signer.Sign(licence.FormatDevice, licence.Device{Account: account, Device: device, DeviceKey: key,
		Issued: now.Unix(), Until: now.Unix() + licence.GrantDays*86400}, now)
	return string(rec), err
}

func (s *Server) deviceKey(account, device string) string {
	for _, d := range s.buy.Devices[account] {
		if d.ID == device {
			return d.Key
		}
	}
	return ""
}

func (s *Server) productOf(app, id string) (licence.Product, bool) {
	for _, p := range s.buy.Products[app] {
		if p.ID == id {
			return p, true
		}
	}
	return licence.Product{}, false
}

// appPrice is a paid app's price, 0 for one not priced yet.
func (s *Server) appPrice(app string) int64 {
	if p, ok := s.productOf(app, ""); ok {
		return p.Price
	}
	return 0
}

// owned is the account's purchase in force of an app or a product kept.
func (s *Server) owned(account, app, product string) *txn {
	for _, t := range s.buy.Txns {
		if t.Account == account && t.App == app && t.Product == product && t.Refunded == 0 &&
			(t.Kind == licence.KindApp || t.Kind == licence.KindNonConsumable) {
			return t
		}
	}
	return nil
}

// latestSubscription is the account's subscription to the product that
// runs longest, refunded ones aside.
func (s *Server) latestSubscription(account, app, product string) *txn {
	var best *txn
	for _, t := range s.buy.Txns {
		if t.Account == account && t.App == app && t.Product == product && t.Kind == licence.KindSubscription && t.Refunded == 0 &&
			(best == nil || t.Expires > best.Expires) {
			best = t
		}
	}
	return best
}

func dayOf(t time.Time) string { return t.In(chinaTime).Format("2006-01-02") }

// minorLimit: a minor's order is at most MinorOrderLimit, and their orders
// of the day (China's) at most MinorDayLimit.
func (s *Server) minorLimit(account string, total int64, now time.Time) error {
	if total > licence.MinorOrderLimit {
		return fmt.Errorf("over a minor's limit of %s an order", licence.Yuan(licence.MinorOrderLimit))
	}
	spent := int64(0)
	for _, o := range s.buy.Orders {
		live := o.Status == licence.OrderPaid || o.Status == orderCreating || o.Status == licence.OrderPending && o.Expires > now.Unix()
		if o.Account == account && o.Minor && live && dayOf(time.Unix(o.Created, 0)) == dayOf(now) {
			spent += o.Price
		}
	}
	if spent+total > licence.MinorDayLimit {
		return fmt.Errorf("over a minor's limit of %s a day", licence.Yuan(licence.MinorDayLimit))
	}
	return nil
}

func (s *Server) userFor(account, developer string) string {
	m := hmac.New(sha256.New, []byte(s.buy.Secret))
	m.Write([]byte(account + "\x00" + developer))
	return "u" + hex.EncodeToString(m.Sum(nil))[:24]
}

// notify makes the developer's notice of what happened to t (typ), the
// buyer named as the receipts name them (an app's, which has none, too).
func (s *Server) notify(t *txn, typ string, now time.Time) {
	signer, err := s.licenceSigner(now)
	if err != nil {
		log.Printf("notice for %s not signed: %v", t.ID, err)
		return
	}
	s.buy.Seq++
	n := licence.Notice{ID: "n" + strconv.FormatInt(s.buy.Seq, 10), Type: typ, App: t.App, Product: t.Product, Kind: t.Kind, Transaction: t.ID,
		Original: t.Original, User: s.userFor(t.Account, t.Developer), Expires: t.Expires, Time: now.Unix(), Environment: s.environment()}
	rec, err := signer.Sign(licence.FormatNotice, n, now)
	if err != nil {
		log.Printf("notice for %s not signed: %v", t.ID, err)
		return
	}
	s.queueNotice(notice{Seq: s.buy.Seq, Developer: t.Developer, Record: string(rec), App: t.App, Chain: t.Original, Created: now.Unix()})
}

// fulfil makes a paid order a transaction: a subscription bought again
// runs on from where the last ends (a renewal from the end of the period
// it renews, though charged during the grace), and keeps its first
// transaction. A purchase by hand replaces the subscription's agreement
// with its own, or none.
func (s *Server) fulfil(o *order, now time.Time) error {
	signer, err := s.licenceSigner(now)
	if err != nil {
		return err
	}
	t := &txn{ID: newID("t"), Order: o.ID, Account: o.Account, Developer: s.catalog[o.App].Developer, App: o.App, Product: o.Product,
		Kind: o.Kind, Quantity: o.Quantity, Price: o.Price, Purchased: now.Unix()}
	t.Original = t.ID
	period, agreement := 0, ""
	if o.Kind == licence.KindSubscription {
		p, _ := s.productOf(o.App, o.Product)
		period, agreement = max(p.Period, 1), o.Agreement
		from := now.Unix()
		if prev := s.latestSubscription(o.Account, o.App, o.Product); prev != nil {
			t.Original, from = prev.Original, max(from, prev.Expires)
			if o.Renewal != "" {
				from = prev.Expires
			}
		}
		t.Expires = from + int64(period)*86400
		if agreement != "" && s.renewals() != nil {
			t.Grace = t.Expires + int64(licence.Grace(period)/time.Second)
		}
	}
	if o.Kind != licence.KindConsumable {
		t.Licence = newID("l")
		rec, err := signer.Sign(licence.FormatLicence, licence.Licence{ID: t.Licence, Account: o.Account, App: o.App, Product: o.Product,
			Kind: o.Kind, Transaction: t.ID, Issued: t.Purchased, Expires: t.Expires, Grace: t.Grace}, now)
		if err != nil {
			return err
		}
		t.LicenceRecord = string(rec)
	}
	if o.Kind != licence.KindApp {
		t.User = s.userFor(o.Account, t.Developer)
		rec, err := signer.Sign(licence.FormatReceipt, licence.Receipt{Transaction: t.ID, Original: t.Original, App: o.App, Product: o.Product,
			Kind: o.Kind, Quantity: o.Quantity, User: t.User, Ref: o.Ref, Purchased: t.Purchased, Expires: t.Expires, Grace: t.Grace, Price: o.Price,
			Currency: licence.Currency, Environment: s.environment()}, now)
		if err != nil {
			return err
		}
		t.Receipt = string(rec)
	}
	typ := licence.NoticePurchased
	if t.Original != t.ID {
		typ = licence.NoticeRenewed
	}
	s.notify(t, typ, now)
	s.buy.Txns[t.ID] = t
	if o.Kind == licence.KindSubscription {
		s.subscribed(t, period, agreement, o.Renewal == "")
	}
	o.Status, o.Txn, o.PayCode = licence.OrderPaid, t.ID, ""
	log.Printf("order %s paid: %s %s %s, %s", o.ID, o.App, o.Kind, o.Product, licence.Yuan(o.Price))
	s.pushAccount(o.Account, o.Device, now)
	return nil
}

// outside runs f without s.mu, which the caller holds: what the caller
// read before may have changed when it returns.
func (s *Server) outside(f func()) {
	s.mu.Unlock()
	defer s.mu.Lock()
	f()
}

// begin marks id (an order or a transaction) as with the payment
// institution; end clears it and wakes those waiting for it.
func (s *Server) begin(id string) { s.inflight[id] = make(chan struct{}) }

func (s *Server) end(id string) {
	close(s.inflight[id])
	delete(s.inflight, id)
}

// payQuery is a question about a pending order to the payment
// institution: Close when closeIt (the phone closed it, or a new order of
// the same thing replaces it) or past its time, else Status; of one paid
// whose buyer agreed to renewals, the agreement too.
type payQuery struct {
	id        string
	closeIt   bool
	close     bool
	renew     bool
	st        string
	agreement string
	err       error
}

func queryFor(o *order, closeIt bool, now time.Time) *payQuery {
	return &payQuery{id: o.ID, closeIt: closeIt, close: closeIt || now.Unix() > o.Expires+60, renew: o.Renew}
}

// ask puts the questions to the institution, without s.mu.
func (s *Server) ask(qs []*payQuery) {
	if len(qs) == 0 {
		return
	}
	s.outside(func() {
		for _, q := range qs {
			if q.close {
				q.st, q.err = s.Payments.Close(q.id)
			} else {
				q.st, q.err = s.Payments.Status(q.id)
			}
			if q.err == nil && q.st == licence.OrderPaid && q.renew {
				q.agreement = s.renewalAgreement(q.id)
			}
		}
	})
}

// renewalAgreement is the agreement the payer of the paid order gave for its
// renewals, "" for none or one the institution did not say (the
// subscription then ends with its period); without s.mu.
func (s *Server) renewalAgreement(id string) string {
	rn := s.renewals()
	if rn == nil {
		return ""
	}
	a, err := rn.Agreement(id)
	if err != nil {
		log.Printf("order %s: its renewal agreement: %v", id, err)
	}
	return a
}

// settle is the institution's answer about a pending order: paid, it is
// fulfilled, or its money goes back when a renewal let it go (giveBack,
// s.mu let go meanwhile); past its time, expired; closed or expired once
// a renewal let it go, it says so (Why). One another request settled
// while the institution was asked stays as that left it.
func (s *Server) settle(q *payQuery, now time.Time) error {
	if q.err != nil {
		return fmt.Errorf("the payment service: %w", q.err)
	}
	o := s.buy.Orders[q.id]
	if o == nil || o.Status != licence.OrderPending {
		return nil
	}
	_, letGo := s.buy.CloseRenewals[o.ID]
	switch {
	case q.st == licence.OrderPaid && letGo:
		s.giveBack(o, q.agreement)
	case q.st == licence.OrderPaid:
		o.Agreement = q.agreement
		return s.fulfil(o, now)
	case q.st == licence.OrderClosed && !q.closeIt && now.Unix() > o.Expires:
		o.Status, o.PayCode = licence.OrderExpired, ""
	case q.st == licence.OrderClosed:
		o.Status, o.PayCode = licence.OrderClosed, ""
	}
	if letGo && q.st == licence.OrderClosed {
		o.Why = licence.OrderWhyRenewed
	}
	return nil
}

// refresh asks the payment institution about a pending order and settles
// the answer (s.mu is let go meanwhile).
func (s *Server) refresh(o *order, now time.Time, closeIt bool) error {
	if o.Status != licence.OrderPending || s.Payments == nil {
		return nil
	}
	q := queryFor(o, closeIt, now)
	s.ask([]*payQuery{q})
	return s.settle(q, now)
}

// refreshPending refreshes the account's pending orders (those the account
// left open on the payment page may have been paid since), and when
// product is not nil closes those of that app or product kept, which a
// new order of it replaces (s.mu is let go meanwhile).
func (s *Server) refreshPending(account string, product *licence.Product, now time.Time) error {
	if s.Payments == nil {
		return nil
	}
	var qs []*payQuery
	for _, id := range slices.Sorted(maps.Keys(s.buy.Orders)) {
		o := s.buy.Orders[id]
		if o.Account == account && o.Status == licence.OrderPending {
			qs = append(qs, queryFor(o, product != nil && o.App == product.App && o.Product == product.ID, now))
		}
	}
	s.ask(qs)
	var failed error
	for _, q := range qs {
		err := s.settle(q, now)
		switch {
		case err == nil:
		case q.closeIt && failed == nil:
			failed = err
		default:
			log.Printf("order %s: %v", q.id, err)
		}
	}
	return failed
}

// openPayment opens o's payment with the institution (asking the payer to
// agree to renewals of period days when o.Renew): o is kept creating
// while it is asked, without s.mu, so that a stop in between leaves it to
// Reconcile; one the institution refused is dropped.
func (s *Server) openPayment(o *order, title string, period int) error {
	o.Status = orderCreating
	s.buy.Orders[o.ID] = o
	s.begin(o.ID)
	s.saveBuy()
	var code string
	var exp time.Time
	var err error
	id, total, rn := o.ID, o.Price, s.renewals()
	if !o.Renew {
		rn = nil
	}
	s.outside(func() {
		if rn != nil {
			code, exp, err = rn.CreateRenewable(id, total, title, period)
		} else {
			code, exp, err = s.Payments.Create(id, total, title)
		}
	})
	s.end(o.ID)
	if err != nil {
		delete(s.buy.Orders, o.ID)
		s.saveBuy()
		return fmt.Errorf("the payment service: %w", err)
	}
	o.Status, o.PayCode, o.Expires = licence.OrderPending, code, exp.Unix()
	return nil
}

// Reconcile settles what a stop between asking the payment institution
// and recording its answer left in purchases.json: an order still
// creating is closed with it (nobody saw its code; one paid all the same
// is fulfilled, unless a renewal let it go: closeRenewals closes that
// one), a refund still refunding is made (Payments.Refund gives nothing
// twice). A store calls it once Payments is set; requests may be served
// meanwhile.
func (s *Server) Reconcile() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buyErr != nil || s.Payments == nil {
		return
	}
	now := s.now()
	for _, id := range slices.Sorted(maps.Keys(s.buy.Orders)) {
		o := s.buy.Orders[id]
		_, letGo := s.buy.CloseRenewals[id]
		if o == nil || o.Status != orderCreating || s.inflight[id] != nil || letGo {
			continue
		}
		s.begin(id)
		var st, agreement string
		var err error
		renew := o.Renew
		s.outside(func() {
			if st, err = s.Payments.Close(id); err == nil && st == licence.OrderPaid && renew {
				agreement = s.renewalAgreement(id)
			}
		})
		s.end(id)
		switch {
		case err != nil:
			log.Printf("order %s left creating: the payment service: %v", id, err)
		case st == licence.OrderPaid:
			o.Agreement = agreement
			if err := s.fulfil(o, now); err != nil {
				log.Printf("order %s paid, not fulfilled: %v", id, err)
			}
		default:
			o.Status, o.PayCode = licence.OrderClosed, ""
			log.Printf("order %s left creating: closed", id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(s.buy.Txns)) {
		t := s.buy.Txns[id]
		if t.Refunding == 0 || t.Refunded != 0 || s.inflight[id] != nil {
			continue
		}
		if err := s.doRefund(t, t.ByRule, "", now); err != nil {
			log.Printf("refund of %s left: %v", id, err)
		}
	}
	s.saveBuy()
}

func (s *Server) orderView(o *order, now time.Time) licence.Order {
	status := o.Status
	switch status {
	case orderCreating, orderRenewing:
		status = licence.OrderPending
	case orderRefunded:
		status = licence.OrderClosed
	}
	v := licence.Order{ID: o.ID, Status: status, App: o.App, Product: o.Product, Price: o.Price, PayCode: o.PayCode, Expires: o.Expires, Why: o.Why}
	if t := s.buy.Txns[o.Txn]; t != nil && t.Refunded == 0 {
		v.Licence, v.Receipt = t.LicenceRecord, t.Receipt
		if g, err := s.grant(o.Account, o.Device, s.deviceKey(o.Account, o.Device), now); err == nil {
			v.Grant = g
		}
	}
	return v
}

func (s *Server) createOrder(w http.ResponseWriter, r *http.Request) {
	var req licence.OrderRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil {
		Fail(w, 400, errors.New("not an order"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	acct, err := s.accountOf(r)
	if err != nil {
		Fail(w, 401, err)
		return
	}
	account := acct.id
	now := s.now()
	st, err := licence.ParseStatement(req.Statement)
	if err != nil {
		Fail(w, 400, err)
		return
	}
	switch d := now.Unix() - st.Time; {
	case st.Account != acct.name:
		Fail(w, 403, errors.New("the order is for another account"))
		return
	case d > int64(licence.NonceWindow/time.Second) || -d > int64(licence.NonceWindow/time.Second):
		Fail(w, 400, errors.New("the order is stale: check the phone's clock"))
		return
	case s.nonces[st.Nonce] != 0:
		Fail(w, 409, errors.New("the order was sent already"))
		return
	}
	var proof ui.KeyProof
	if err := json.Unmarshal(req.Proof, &proof); err != nil {
		Fail(w, 400, errors.New("the order has no confirmation"))
		return
	}
	if err := s.checkConfirm(&proof, req.Prompt, req.Statement); err != nil {
		Fail(w, 403, fmt.Errorf("the confirmation does not verify: %w", err))
		return
	}
	if err := acct.on(proof.DeviceID); err != nil {
		Fail(w, 403, err)
		return
	}
	s.remember(st.Nonce, now)
	e, ok := s.catalog[st.App]
	if !ok {
		Fail(w, 404, errors.New("no such app in the store"))
		return
	}
	p, ok := s.productOf(st.App, st.Product)
	kind, title := p.Kind, e.Name
	switch {
	case st.Product == "" && (!e.Paid || !ok || p.Price <= 0):
		Fail(w, 409, errors.New("the app is not sold"))
		return
	case st.Product != "" && (!ok || p.Kind == licence.KindApp || !slices.Contains(e.Permissions, ui.PermPurchase)):
		Fail(w, 404, errors.New("no such product"))
		return
	case st.Product != "":
		title += " · " + p.Title
	}
	total := p.Price * int64(st.Quantity)
	switch {
	case st.Quantity > 1 && kind != licence.KindConsumable:
		Fail(w, 400, errors.New("only a consumable is bought several at once"))
		return
	case st.Renew && kind != licence.KindSubscription:
		Fail(w, 400, errors.New("only a subscription renews"))
		return
	case st.Renew && st.Minor:
		Fail(w, 403, errors.New("a minor's subscription does not renew by itself"))
		return
	case st.Price != total:
		Fail(w, 409, fmt.Errorf("the price is %s now", licence.Yuan(total)))
		return
	case kind == licence.KindSubscription && s.renewing(account, st.App, st.Product):
		Fail(w, 409, errors.New("already subscribed: it renews by itself (the Store's Subscriptions page manages it)"))
		return
	}
	if kind == licence.KindApp || kind == licence.KindNonConsumable {
		key := account + "\x00" + st.App + "\x00" + st.Product
		if s.ordering[key] {
			Fail(w, 409, errors.New("an order of it is being made already"))
			return
		}
		s.ordering[key] = true
		defer delete(s.ordering, key)
		if err := s.refreshPending(account, &p, now); err != nil {
			Fail(w, 502, fmt.Errorf("the payment service: %w", err))
			return
		}
		if s.owned(account, st.App, st.Product) != nil {
			s.saveBuy()
			Fail(w, 409, errors.New("already bought: restore the purchases"))
			return
		}
		if again, ok := s.productOf(st.App, st.Product); !ok || !again.Same(p) || s.catalog[st.App].ID == "" {
			s.saveBuy()
			Fail(w, 409, errors.New("the product changed: try again"))
			return
		}
	}
	if err := s.registerDevice(account, proof.DeviceID, proof.DevicePub, deviceName(r), now.Unix(), true); err != nil {
		Fail(w, 409, err)
		return
	}
	if st.Minor {
		if err := s.minorLimit(account, total, now); err != nil {
			Fail(w, 403, err)
			return
		}
	}
	o := &order{ID: newID("o"), Account: account, Device: proof.DeviceID, App: st.App, Product: st.Product, Kind: kind,
		Quantity: st.Quantity, Ref: st.Ref, Price: total, Minor: st.Minor, Created: now.Unix(), Status: licence.OrderPending,
		Renew: st.Renew && total > 0 && s.renewals() != nil}
	switch {
	case total == 0:
		s.buy.Orders[o.ID] = o
		if err := s.fulfil(o, now); err != nil {
			Fail(w, 500, err)
			return
		}
	case s.Payments == nil:
		Fail(w, 503, errors.New("this store takes no payments"))
		return
	default:
		if err := s.openPayment(o, title, p.Period); err != nil {
			Fail(w, 502, err)
			return
		}
	}
	s.saveBuy()
	WriteJSON(w, 200, s.orderView(o, now))
}

func (s *Server) getOrder(w http.ResponseWriter, r *http.Request, closeIt bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	acct, err := s.accountOf(r)
	if err != nil {
		Fail(w, 401, err)
		return
	}
	o := s.buy.Orders[r.PathValue("id")]
	if o == nil || o.Account != acct.id {
		Fail(w, 404, errors.New("no such order"))
		return
	}
	if err := acct.on(o.Device); err != nil {
		Fail(w, 403, err)
		return
	}
	now := s.now()
	was := o.Status
	if err := s.refresh(o, now, closeIt); err != nil {
		Fail(w, 502, err)
		return
	}
	if o.Status != was {
		s.saveBuy()
	}
	WriteJSON(w, 200, s.orderView(o, now))
}

// sweepUnfinished refunds the account's consumables no app finished in
// UnfinishedDays, at the sync of the phone device (s.mu is let go
// meanwhile).
func (s *Server) sweepUnfinished(account, device string, now time.Time) {
	var due []string
	for id, t := range s.buy.Txns {
		if t.Account == account && t.Kind == licence.KindConsumable && !t.Finished && t.Refunded == 0 && s.inflight[id] == nil &&
			now.Unix()-t.Purchased >= licence.UnfinishedDays*86400 {
			due = append(due, id)
		}
	}
	slices.Sort(due)
	for _, id := range due {
		t := s.buy.Txns[id]
		if t.Finished || t.Refunded != 0 || s.inflight[id] != nil {
			continue
		}
		if err := s.doRefund(t, false, device, now); err != nil {
			log.Printf("unfinished %s not refunded: %v", t.ID, err)
			continue
		}
		log.Printf("unfinished %s refunded", t.ID)
	}
}

func (s *Server) syncLicences(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	acct, err := s.accountOf(r)
	if err != nil {
		Fail(w, 401, err)
		return
	}
	account := acct.id
	dev, key, nonce, err := s.deviceOf(r)
	if err == nil {
		err = acct.on(dev)
	}
	if err != nil {
		Fail(w, 403, err)
		return
	}
	now := s.now()
	signer, err := s.licenceSigner(now)
	if err != nil {
		Fail(w, 500, err)
		return
	}
	res := licence.SyncResponse{Licences: []string{}, Receipts: []string{}}
	if at := s.removedAt(account, dev); at != 0 {
		rec, err := signer.Sign(licence.FormatSync, licence.Sync{Account: account, Device: dev, Issued: now.Unix(), Removed: at, Nonce: nonce}, now)
		if err != nil {
			Fail(w, 500, err)
			return
		}
		res.Sync = string(rec)
		WriteJSON(w, 200, res)
		return
	}
	if err := s.registerDevice(account, dev, key, deviceName(r), now.Unix(), false); err != nil {
		Fail(w, 409, err)
		return
	}
	_ = s.refreshPending(account, nil, now)
	if tok := r.Header.Get(licence.HeaderPush); len(tok) <= 1024 {
		for i, d := range s.buy.Devices[account] {
			if d.ID == dev {
				s.buy.Devices[account][i].Push = tok
			}
		}
	}
	s.noteSeen(account, licence.Seen(nonce, r.Header.Get(licence.HeaderSeen)), now)
	s.sweepUnfinished(account, dev, now)
	s.renewDue(account, dev, now)
	var revoked []*txn
	for _, id := range slices.Sorted(maps.Keys(s.buy.Txns)) {
		t := s.buy.Txns[id]
		switch {
		case t.Account != account:
		case t.Refunded != 0:
			if t.Licence != "" {
				revoked = append(revoked, t)
			}
		default:
			if t.LicenceRecord != "" {
				res.Licences = append(res.Licences, t.LicenceRecord)
			}
			inForce := t.Kind == licence.KindNonConsumable || t.Kind == licence.KindSubscription && s.subUntil(t) > now.Unix() ||
				t.Kind == licence.KindConsumable && !t.Finished
			if t.Receipt != "" && inForce {
				res.Receipts = append(res.Receipts, t.Receipt)
			}
		}
	}
	if signer, err = s.licenceSigner(now); err != nil {
		Fail(w, 500, err)
		return
	}
	sy := licence.Sync{Account: account, Device: dev, Issued: now.Unix(), Seq: s.buy.PushSeq[account], Nonce: nonce}
	if res.Sync, res.More, err = signSync(signer, sy, s.syncItems(account, revoked, now), now); err != nil {
		Fail(w, 500, err)
		return
	}
	if res.Grant, err = s.grant(account, dev, key, now); err != nil {
		Fail(w, 500, err)
		return
	}
	s.saveBuy()
	WriteJSON(w, 200, res)
}

// syncItem is an entry of a sync answer's lists: a subscription, a price
// notice or a licence taken back.
type syncItem struct {
	sub     *licence.Subscription
	price   *licence.PriceNotice
	revoked string
}

// syncItems are the entries of the lists of the account's sync answer in
// the order they go into its records, so that a phone reading the first
// alone (one from before licence.Sync.More) has what counts most, and what
// licence.MaxSyncRecords leave out counts least: the subscriptions in
// force, the soonest end first (the phone reminds of a renewal 5 days
// before, and a cancelled one's end counts over its receipt), the price
// notices, the subscriptions that ended, the latest first (the phone tells
// their apps of the end), then the licences taken back, the latest refund
// first: a phone uses one only while it holds that licence from before the
// refund, to say it was refunded, and every sync's licences leave it out.
func (s *Server) syncItems(account string, revoked []*txn, now time.Time) []syncItem {
	var items, ended []syncItem
	for _, sub := range s.subscriptionsOf(account, now) {
		if sub.Ended != 0 {
			ended = append(ended, syncItem{sub: &sub})
		} else {
			items = append(items, syncItem{sub: &sub})
		}
	}
	for _, n := range s.pricesOf(account, now) {
		items = append(items, syncItem{price: &n})
	}
	items = append(items, ended...)
	slices.SortStableFunc(revoked, func(a, b *txn) int { return cmp.Compare(b.Refunded, a.Refunded) })
	for _, t := range revoked {
		items = append(items, syncItem{revoked: t.Licence})
	}
	return items
}

// withItems is sy listing items.
func withItems(sy licence.Sync, items []syncItem) licence.Sync {
	sy.Revoked, sy.Subscriptions, sy.Prices = nil, nil, nil
	for _, it := range items {
		switch {
		case it.sub != nil:
			sy.Subscriptions = append(sy.Subscriptions, *it.sub)
		case it.price != nil:
			sy.Prices = append(sy.Prices, *it.price)
		default:
			sy.Revoked = append(sy.Revoked, it.revoked)
		}
	}
	return sy
}

// fitting is how many of items, from the first, the record sy holds.
func fitting(signer *licence.Signer, sy licence.Sync, items []syncItem) int {
	fits := func(n int) bool {
		p := withItems(sy, items[:n])
		size, err := signer.Size(licence.FormatSync, p)
		return err == nil && size <= licence.MaxRecord && len(p.Subscriptions) <= licence.MaxSubscriptions && len(p.Prices) <= licence.MaxPriceNotices
	}
	if fits(len(items)) {
		return len(items)
	}
	return sort.Search(len(items), func(n int) bool { return !fits(n + 1) })
}

// signSync signs sy, the answer to a sync, listing items: as many as one
// record holds (licence.MaxRecord) in the first, the rest in the records
// after it (licence.Sync.More), at most licence.MaxSyncRecords in all;
// what does not fit in those, the end of items, is left out.
func signSync(signer *licence.Signer, sy licence.Sync, items []syncItem, now time.Time) (string, []string, error) {
	var parts [][]syncItem
	for len(parts) < licence.MaxSyncRecords {
		probe := sy
		if probe.Part = len(parts); probe.Part == 0 {
			probe.More = licence.MaxSyncRecords - 1
		}
		n := fitting(signer, probe, items)
		if n == 0 && len(parts) > 0 {
			break
		}
		parts, items = append(parts, items[:n]), items[n:]
		if len(items) == 0 {
			break
		}
	}
	if len(items) > 0 {
		log.Printf("a sync's answer: %d entries left out past %d records", len(items), licence.MaxSyncRecords)
	}
	recs := make([]string, len(parts))
	for i, part := range parts {
		p := withItems(sy, part)
		if i == 0 {
			p.More = len(parts) - 1
		} else {
			p.Part = i
		}
		rec, err := signer.Sign(licence.FormatSync, p, now)
		if err != nil {
			return "", nil, err
		}
		recs[i] = string(rec)
	}
	return recs[0], recs[1:], nil
}

// refundRule says why the store would not refund t by itself, nil when it
// does: an app or a product kept, within RefundWindow, an app once an
// account and RefundsPerYear a year.
func (s *Server) refundRule(t *txn, now time.Time) error {
	if t.Kind != licence.KindApp && t.Kind != licence.KindNonConsumable {
		return errors.New("only an app or a product kept is refunded at once")
	}
	if now.Sub(time.Unix(t.Purchased, 0)) > licence.RefundWindow {
		return errors.New("more than 48 hours after the purchase")
	}
	n := 0
	for _, o := range s.buy.Txns {
		if o == t || o.Account != t.Account || !o.ByRule {
			continue
		}
		if o.App == t.App {
			return errors.New("this app was refunded once already")
		}
		if now.Unix()-max(o.Refunded, o.Refunding) < 365*86400 {
			n++
		}
	}
	if n >= licence.RefundsPerYear {
		return fmt.Errorf("%d refunds in a year already", licence.RefundsPerYear)
	}
	return nil
}

// waitRefund waits, without s.mu, until no other request is refunding t,
// nor the store charging a renewal of t's subscription.
func (s *Server) waitRefund(t *txn) {
	for {
		ch := s.inflight[t.ID]
		if ch == nil && t.Kind == licence.KindSubscription {
			ch = s.inflight[subFlight(t.Original)]
		}
		if ch == nil {
			return
		}
		s.outside(func() { <-ch })
	}
}

// doRefund gives t's money back through the payment institution and takes
// its licence back. t is kept refunding while the institution is asked,
// without s.mu, so that a stop in between leaves it to Reconcile; the
// caller waited for any other refund of t (waitRefund). The account's
// phones but except are pushed to sync.
func (s *Server) doRefund(t *txn, byRule bool, except string, now time.Time) error {
	if t.Price > 0 {
		if s.Payments == nil {
			return errors.New("the payment service: this store takes no payments")
		}
		t.Refunding, t.ByRule = now.Unix(), byRule
		s.begin(t.ID)
		s.saveBuy()
		var err error
		order, price := t.Order, t.Price
		s.outside(func() { err = s.Payments.Refund(order, price) })
		s.end(t.ID)
		t.Refunding = 0
		if err != nil {
			t.ByRule = false
			s.saveBuy()
			return fmt.Errorf("the payment service: %w", err)
		}
	}
	t.Refunded, t.ByRule, t.Review = now.Unix(), byRule, ""
	s.notify(t, licence.NoticeRefunded, now)
	if sub := s.buy.Subs[t.Original]; t.Kind == licence.KindSubscription && sub != nil && sub.Txn == t.ID && sub.Ended == 0 {
		s.endSub(sub, t, now.Unix(), whyRefunded, now)
	}
	log.Printf("%s refunded (%s %s %s)", t.ID, t.App, t.Kind, t.Product)
	s.pushAccount(t.Account, except, now)
	return nil
}

func (s *Server) refund(w http.ResponseWriter, r *http.Request) {
	var req licence.RefundRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		Fail(w, 400, errors.New("name the transaction"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	acct, err := s.accountOf(r)
	if err != nil {
		Fail(w, 401, err)
		return
	}
	dev, _, _, err := s.deviceOf(r)
	if err == nil {
		err = acct.on(dev)
	}
	if err != nil {
		Fail(w, 403, err)
		return
	}
	t := s.buy.Txns[req.Transaction]
	if t == nil || t.Account != acct.id {
		Fail(w, 404, errors.New("no such purchase"))
		return
	}
	s.waitRefund(t)
	if t.Refunded != 0 {
		WriteJSON(w, 200, map[string]string{"status": licence.RefundDone})
		return
	}
	now := s.now()
	why := s.refundRule(t, now)
	if why == nil {
		if err := s.doRefund(t, true, dev, now); err != nil {
			Fail(w, 502, err)
			return
		}
		s.saveBuy()
		WriteJSON(w, 200, map[string]string{"status": licence.RefundDone})
		return
	}
	t.Review = why.Error()
	if reason := strings.TrimSpace(req.Reason); reason != "" {
		t.Review += ": " + reason[:min(len(reason), 200)]
	}
	s.saveBuy()
	WriteJSON(w, 200, map[string]string{"status": licence.RefundReview, "reason": why.Error()})
}

func (s *Server) finish(w http.ResponseWriter, r *http.Request) {
	var req licence.FinishRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		Fail(w, 400, errors.New("name the transaction"))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	acct, err := s.accountOf(r)
	if err != nil {
		Fail(w, 401, err)
		return
	}
	dev, _, _, err := s.deviceOf(r)
	if err == nil {
		err = acct.on(dev)
	}
	if err != nil {
		Fail(w, 403, err)
		return
	}
	t := s.buy.Txns[req.Transaction]
	if t != nil {
		s.waitRefund(t)
	}
	switch {
	case t == nil || t.Account != acct.id || t.Kind != licence.KindConsumable:
		Fail(w, 404, errors.New("no such consumable"))
		return
	case t.Refunded != 0:
		Fail(w, 409, errors.New("it was refunded"))
		return
	}
	if !t.Finished {
		t.Finished = true
		s.saveBuy()
	}
	WriteJSON(w, 200, map[string]bool{"finished": true})
}

func (s *Server) listProducts(w http.ResponseWriter, r *http.Request) {
	app := r.URL.Query().Get("app")
	var ids []string
	if v := r.URL.Query().Get("ids"); v != "" {
		ids = strings.Split(v, ",")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []licence.Product{}
	if _, ok := s.catalog[app]; ok {
		for _, p := range s.buy.Products[app] {
			if len(ids) == 0 || slices.Contains(ids, p.ID) {
				p.Renews = p.Kind == licence.KindSubscription && s.renewals() != nil
				out = append(out, p)
			}
		}
	}
	WriteJSON(w, 200, out)
}

// ownsApp: the developer published the app or submitted it.
func (s *Server) ownsApp(d *Developer, app string) bool {
	if e, ok := s.catalog[app]; ok {
		return e.Developer == d.Name
	}
	for _, p := range s.pending {
		if p.ID == app && p.Developer == d.Name {
			return true
		}
	}
	return false
}

// setProducts replaces an app's products: the app itself (a paid one's
// price) and its in-app products, signed by its developer over the body
// (ProductsMsg), once the review (reviewProducts) took them. A request is
// taken once: sent again within its time, it would undo a change made
// since.
func (s *Server) setProducts(w http.ResponseWriter, r *http.Request) {
	app := r.URL.Query().Get("app")
	var req struct {
		Products []licence.Product `json:"products"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxProductsBody+1))
	switch {
	case err != nil:
		Fail(w, 400, err)
		return
	case len(raw) > maxProductsBody:
		Fail(w, 413, fmt.Errorf("the products are over %d KiB", maxProductsBody>>10))
		return
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		Fail(w, 400, fmt.Errorf("not a list of products: %w", err))
		return
	}
	if len(req.Products) > maxProducts {
		Fail(w, 400, fmt.Errorf("%d products: an app has up to %d", len(req.Products), maxProducts))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	d, err := s.devAuth(r, func(name string, t int64) string { return licence.ProductsMsg(name, t, app, raw) })
	if err != nil {
		Fail(w, 403, err)
		return
	}
	if d.Status != "verified" || !s.ownsApp(d, app) {
		Fail(w, 403, errors.New("only the app's developer sets its products"))
		return
	}
	if err := s.agreementRefusal(d); err != nil {
		Fail(w, 403, err)
		return
	}
	once := "products:" + r.Header.Get("X-Signature")
	if s.nonces[once] != 0 {
		Fail(w, 409, errors.New("this request was sent already: sign it again"))
		return
	}
	problems, warnings := reviewProducts(app, s.appEntry(app), req.Products)
	if len(problems) > 0 {
		WriteJSON(w, 422, licence.ProductsRefusal{Error: refusalText(problems), Problems: problems})
		log.Printf("products of %s refused: %s", app, refusalText(problems))
		return
	}
	now := s.now()
	s.remember(once, now)
	out := licence.ProductsAnswer{Products: req.Products, Warnings: warnings, Raised: s.noticeRaises(app, req.Products, now)}
	if out.Products == nil {
		out.Products = []licence.Product{}
	}
	for _, old := range s.buy.Products[app] {
		if !slices.ContainsFunc(req.Products, func(p licence.Product) bool { return p.ID == old.ID }) {
			out.Removed = append(out.Removed, old.ID)
		}
	}
	for i := range req.Products {
		req.Products[i].Renews = false
	}

	s.buy.Products[app] = req.Products
	s.saveBuy()
	log.Printf("products of %s set by %s: %d, %d taken off sale, %d warnings", app, d.Name, len(req.Products), len(out.Removed), len(warnings))
	out.Warning = s.agreementWarning(d)
	WriteJSON(w, 200, out)
}

func (s *Server) lookupTxn(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.devAuth(r, func(name string, t int64) string { return licence.TransactionMsg(name, t, id) })
	if err != nil {
		Fail(w, 403, err)
		return
	}
	t := s.buy.Txns[id]
	if t == nil || t.Developer != d.Name || t.Receipt == "" {
		Fail(w, 404, errors.New("no such transaction"))
		return
	}
	now := s.now()
	status := "active"
	switch {
	case t.Refunded != 0:
		status = "refunded"
	case t.Finished:
		status = "finished"
	case t.Kind == licence.KindSubscription && s.subUntil(t) <= now.Unix():
		status = "expired"
	case t.Kind == licence.KindSubscription && t.Expires <= now.Unix():
		status = "grace"
	}
	out := map[string]any{"receipt": t.Receipt, "status": status, "refunded": t.Refunded}
	if sub := s.buy.Subs[t.Original]; t.Kind == licence.KindSubscription && sub != nil {
		out["subscription"] = s.subView(sub, now)
	}
	WriteJSON(w, 200, out)
}

func (s *Server) listNotices(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.devAuth(r, licence.NoticesMsg)
	if err != nil {
		Fail(w, 403, err)
		return
	}
	out := licence.NoticeLog{Notices: []licence.LoggedNotice{}, Next: since}
	for _, n := range s.buy.Notices {
		if n.Seq > since && n.Developer == d.Name && len(out.Notices) < 100 {
			out.Notices = append(out.Notices, licence.LoggedNotice{Seq: n.Seq, Notice: n.Record, App: n.App, Status: n.Status,
				Tries: n.Tries, Retry: n.Next, Delivered: n.Delivered, Error: n.Error})
			out.Next = n.Seq
		}
	}
	WriteJSON(w, 200, out)
}

// mayDownload: a paid app's package goes to a phone of the account with
// the app's licence and the phone's grant in force (licence.HeaderLicence
// and HeaderGrant, each record in base64), the request signed with the
// device key the grant names (HeaderDevice over licence.RequestNonce, taken
// once). 402: no purchase in force; 403: not that phone's request.
func (s *Server) mayDownload(r *http.Request, app string) (int, error) {
	v := licence.Verifier{Roots: s.store.Roots(), Retired: s.retiredKeys()}
	lraw, _ := b64.DecodeString(r.Header.Get(licence.HeaderLicence))
	graw, _ := b64.DecodeString(r.Header.Get(licence.HeaderGrant))
	l, err := v.Licence(lraw)
	if err != nil {
		return 402, fmt.Errorf("a paid app: buy it first (%w)", err)
	}
	t := s.buy.Txns[l.Transaction]
	switch {
	case l.App != app || l.Kind != licence.KindApp:
		return 402, errors.New("a paid app: the licence is for another")
	case t == nil || t.Refunded != 0 || t.Licence != l.ID:
		return 402, errors.New("a paid app: the purchase was refunded")
	}
	g, err := v.Device(graw)
	if err != nil {
		return 403, fmt.Errorf("a paid app: the phone's grant (%w)", err)
	}
	now := s.now()
	a, err := s.attested(r, func(nonce string) (int64, error) { return licence.RequestTime(nonce, r.Method, r.URL.Path) })
	switch {
	case err != nil:
		return 403, fmt.Errorf("a paid app: the request is not signed by the phone (%w)", err)
	case s.nonces[a.Nonce] != 0:
		return 403, errors.New("a paid app: the request was sent already")
	}
	s.remember(a.Nonce, now)
	switch {
	case a.DeviceID != g.Device || a.DevicePub != g.DeviceKey:
		return 403, errors.New("a paid app: the grant is another phone's")
	case g.Account != l.Account || g.Until < now.Unix():
		return 403, errors.New("a paid app: the grant is not the account's, or ran out")
	case s.deviceKey(g.Account, g.Device) != g.DeviceKey:
		return 403, errors.New("a paid app: the phone is not among the account's phones")
	}
	return 0, nil
}

func (s *Server) simPay(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	sp, ok := s.Payments.(*SimPayments)
	if !ok {
		Fail(w, 404, errors.New("not a simulated store"))
		return
	}
	id := r.PathValue("order")
	if id == "last" {
		id = sp.lastOrder()
	}
	if err := sp.Pay(id); err != nil {
		Fail(w, 404, err)
		return
	}
	// The institution tells the store at once, as a real one's callback.
	s.mu.Lock()
	defer s.mu.Unlock()
	if o := s.buy.Orders[id]; o != nil && s.buyErr == nil {
		if err := s.refresh(o, s.now(), false); err != nil {
			log.Printf("order %s paid, not fulfilled yet: %v", id, err)
		}
		s.saveBuy()
	}
	WriteJSON(w, 200, map[string]bool{"paid": true})
}

// staffRefund refunds a purchase whatever the rules (a refund left to the
// staff, a court's order).
func (s *Server) staffRefund(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	t := s.buy.Txns[r.PathValue("id")]
	if t == nil {
		Fail(w, 404, errors.New("no such purchase"))
		return
	}
	s.waitRefund(t)
	if t.Refunded == 0 {
		if err := s.doRefund(t, false, "", s.now()); err != nil {
			Fail(w, 502, err)
			return
		}
		s.saveBuy()
		if s.Audit != nil {
			s.Audit(r, "refund", t.ID)
		}
	}
	WriteJSON(w, 200, map[string]string{"status": licence.RefundDone})
}

func (s *Server) purchaseRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/store/products", s.listProducts)
	mux.HandleFunc("POST /v1/developer/products", s.setProducts)
	mux.HandleFunc("GET /v1/developer/products", s.devProducts)
	mux.HandleFunc("POST /v1/store/orders", s.createOrder)
	mux.HandleFunc("GET /v1/store/orders/{id}", func(w http.ResponseWriter, r *http.Request) { s.getOrder(w, r, false) })
	mux.HandleFunc("POST /v1/store/orders/{id}/close", func(w http.ResponseWriter, r *http.Request) { s.getOrder(w, r, true) })
	mux.HandleFunc("GET /v1/store/licences", s.syncLicences)
	mux.HandleFunc("GET /v1/store/devices", s.listDevices)
	mux.HandleFunc("POST /v1/store/devices", s.changeDevices)
	mux.HandleFunc("DELETE /v1/store/devices/{id}", s.changeDevices)
	mux.HandleFunc("POST /v1/store/refunds", s.refund)
	mux.HandleFunc("POST /v1/store/finish", s.finish)
	mux.HandleFunc("POST /v1/store/subscriptions", s.setRenewal)
	mux.HandleFunc("GET /v1/iap/transactions/{id}", s.lookupTxn)
	mux.HandleFunc("GET /v1/iap/notices", s.listNotices)
	mux.HandleFunc("POST /v1/developer/notice-url", s.setNoticeURL)
	mux.HandleFunc("GET /v1/developer/notice-url", s.noticeURL)
	mux.HandleFunc("POST /v1/sim/payments/{order}", s.simPay)
	mux.HandleFunc("POST /v1/admin/refunds/{id}", s.staffRefund)
	mux.HandleFunc("POST /v1/admin/licence-key/retire", s.retireKey)
}
