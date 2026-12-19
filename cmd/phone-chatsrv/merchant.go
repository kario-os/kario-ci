package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/examples/chat-sample/bot"
	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/pay/merchant"
	"github.com/kario-os/kario/statefile"
)

// The demo merchant: the coffee shop of the chat sample's shop page
// (bot.Menu), whose server this is. It makes its orders and signs them as
// kpay1 order strings (pay/merchant) with a key of its own, made at its
// first start in --merchant-dir and kept nowhere else. Before each order it
// registers the key's public half where the pay sample's simulated server
// reads the merchants it knows (--merchant-registry), as a merchant
// registers its key with its payment provider; the pay sample pays no
// order of a merchant it does not know.
//
//	POST /v1/orders  {app, item}  ->  {order, out_trade_no, amount}
//
// app is who may hand the order over (pay.Order's App), item one of
// bot.Menu's; the price is the shop's.

const (
	merchantKeyFile = "merchant.key"
	// orderLife: how long an order can be paid.
	orderLife = 15 * time.Minute
)

// registration is the shop's entry in the registry file, under its mchid.
type registration struct {
	Name string `json:"name"`
	Key  string `json:"key"` // the Ed25519 public key, base64
}

type shop struct {
	key      ed25519.PrivateKey
	registry string
	mu       sync.Mutex // the registry file's writes
}

func openShop(dir, registry string) (*shop, error) {
	key, err := merchantKey(filepath.Join(dir, merchantKeyFile))
	if err != nil {
		return nil, err
	}
	return &shop{key: key, registry: registry}, nil
}

// merchantKey is the key kept at path (its Ed25519 seed, base64), made
// there when there is none. A file that holds no key is kept as
// <path>.damaged and a new key made; one that cannot be read is an error.
func merchantKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err == nil && len(seed) == ed25519.SeedSize {
			return ed25519.NewKeyFromSeed(seed), nil
		}
		if err := os.Rename(path, path+".damaged"); err != nil {
			return nil, err
		}
		log.Printf("%s holds no merchant key: kept as %s.damaged, a new key made", path, filepath.Base(path))
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	if err := statefile.Write(path, []byte(base64.StdEncoding.EncodeToString(seed)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// register puts the shop's entry in the registry file, beside the other
// merchants there, unless it is there already. The file is read by the
// pay sample under its own uid: anyone may read a public key.
func (sh *shop) register() error {
	if sh.registry == "" {
		return nil
	}
	entry := registration{Name: bot.ShopName, Key: base64.StdEncoding.EncodeToString(sh.key.Public().(ed25519.PublicKey))}
	all := map[string]registration{}
	if raw, err := os.ReadFile(sh.registry); err == nil {
		if json.Unmarshal(raw, &all) != nil || all == nil {
			all = map[string]registration{}
		}
	}
	if all[bot.ShopMchid] == entry {
		return nil
	}
	all[bot.ShopMchid] = entry
	raw, _ := json.MarshalIndent(all, "", "  ")
	return statefile.Write(sh.registry, append(raw, '\n'), 0o644)
}

var errNoItem = errors.New("no such item")

// order is a signed order string for item, made out to app.
func (sh *shop) order(app, item string, now time.Time) (string, pay.Order, error) {
	it, ok := bot.MenuItem(item)
	if !ok {
		return "", pay.Order{}, fmt.Errorf("%w: %q", errNoItem, item)
	}
	sh.mu.Lock()
	err := sh.register()
	sh.mu.Unlock()
	if err != nil {
		return "", pay.Order{}, fmt.Errorf("register with the payment app: %w", err)
	}
	// Random order numbers: a counter would start over with the process
	// and give a number the merchant used before.
	id := make([]byte, 13)
	_, _ = rand.Read(id)
	o := pay.Order{Mchid: bot.ShopMchid, Merchant: bot.ShopName, App: app, PrepayID: "pp" + hex.EncodeToString(id[:8]),
		OutTradeNo: "CAFE" + strings.ToUpper(hex.EncodeToString(id[8:])), Amount: it.Price, Description: it.Name,
		Timestamp: now.Unix(), Expire: now.Add(orderLife).Unix()}
	s, err := merchant.SignOrder(sh.key, o)
	if err != nil {
		return "", pay.Order{}, fmt.Errorf("%w: %v", pay.ErrFormat, err)
	}
	return s, o, nil
}

func (s *server) orders(w http.ResponseWriter, r *http.Request) {
	var q struct {
		App  string `json:"app"`
		Item string `json:"item"`
	}
	if !decode(w, r, &q) {
		return
	}
	if s.shop == nil {
		http.Error(w, "this server takes no orders: it has no merchant key (--merchant-dir)", http.StatusServiceUnavailable)
		return
	}
	order, o, err := s.shop.order(q.App, q.Item, time.Now())
	switch {
	case errors.Is(err, errNoItem) || errors.Is(err, pay.ErrFormat):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		log.Printf("order for %s: %v", q.App, err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	log.Printf("order %s for %s: %s, %d cents", o.OutTradeNo, o.App, o.Description, o.Amount)
	_ = json.NewEncoder(w).Encode(map[string]any{"order": order, "out_trade_no": o.OutTradeNo, "amount": o.Amount})
}
