// Package storedev is the developer's side of an app's products and
// notices at the store (22-developer-api.md §4.13, 33-app-guidelines.md
// §2.4 and §2.5): the products file, in JSON or TOML, listing and setting
// the products, setting and reading the notice URL and reading the
// notice log, signed with the developer's key (phone-pkg keygen's,
// certified by phone-pkg register), and verifying a notice against the
// store's root and its revocation list; for kario products and notices
// and phone-pkg products and notices. Also registering with the store and
// accepting its developer agreement (33-app-guidelines.md §4.4,
// agreement.go), for phone-pkg register and kario accept.
package storedev

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
)

var b64 = base64.StdEncoding

// Developer is who signs: the name the store knows and the key.
type Developer struct {
	Name string
	Key  ed25519.PrivateKey
}

// ReadKey reads a phone-pkg key file (the Ed25519 seed in base64).
func ReadKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := b64.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is not a phone-pkg key", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ReadDeveloper reads the key and the certificate the store gave for it
// (its name; name, when not "", instead of the certificate).
func ReadDeveloper(keyFile, certFile, name string) (Developer, error) {
	key, err := ReadKey(keyFile)
	if err != nil {
		return Developer{}, fmt.Errorf("the developer's key: %w", err)
	}
	if name != "" {
		return Developer{Name: name, Key: key}, nil
	}
	raw, err := os.ReadFile(certFile)
	if err != nil {
		return Developer{}, fmt.Errorf("the developer's certificate, which phone-pkg register writes once the store verified you: %w", err)
	}
	var c pkg.DevCert
	if err := json.Unmarshal(raw, &c); err != nil || c.Name == "" {
		return Developer{}, fmt.Errorf("%s is not a developer certificate", certFile)
	}
	if c.Pub != b64.EncodeToString(key.Public().(ed25519.PublicKey)) {
		return Developer{}, fmt.Errorf("%s certifies another key than %s", certFile, keyFile)
	}
	return Developer{Name: c.Name, Key: key}, nil
}

// Client lists and sets apps' products and notice URLs and reads the
// notice log at the store Store (its URL) as Dev, and fetches the store's
// revocation list.
type Client struct {
	Store string
	Dev   Developer
	// HTTP is nil for one that gives up after a minute.
	HTTP *http.Client
}

// Refused is the store's review refusing the products.
type Refused struct{ licence.ProductsRefusal }

func (e *Refused) Error() string {
	var b strings.Builder
	b.WriteString("the store refused the products:")
	for _, p := range e.Problems {
		b.WriteString("\n  " + p.String())
	}
	if len(e.Problems) == 0 {
		b.WriteString(" " + e.ProductsRefusal.Error)
	}
	return b.String()
}

// ErrNoProducts is a store that sells no products (an older one).
var ErrNoProducts = errors.New("the store takes no products")

// Products is app's products as the store keeps them, with its review's
// warnings; from a store without the developer's list (an older one), the
// products it sells, no warnings.
func (c *Client) Products(app string) (licence.ProductsAnswer, error) {
	var a licence.ProductsAnswer
	now := time.Now().Unix()
	err := c.do("GET", "/v1/developer/products?app="+url.QueryEscape(app), nil, now,
		licence.ProductsListMsg(c.Dev.Name, now, app), &a)
	if errors.As(err, new(errMissing)) {
		a = licence.ProductsAnswer{}
		err = c.do("GET", "/v1/store/products?app="+url.QueryEscape(app), nil, 0, "", &a.Products)
	}
	return a, missing(err, ErrNoProducts)
}

// SetProducts sets app's products to ps: the store's answer, or a
// *Refused.
func (c *Client) SetProducts(app string, ps []licence.Product) (licence.ProductsAnswer, error) {
	body, err := json.Marshal(map[string]any{"products": ps})
	if err != nil {
		return licence.ProductsAnswer{}, err
	}
	var a licence.ProductsAnswer
	err = c.post("/v1/developer/products?app="+url.QueryEscape(app), body,
		func(t int64) string { return licence.ProductsMsg(c.Dev.Name, t, app, body) }, &a)
	return a, missing(err, ErrNoProducts)
}

// post sends body signed over msg(the time), signed again in the next
// second when the store took that signature already (the same body sent
// in the same second).
func (c *Client) post(path string, body []byte, msg func(t int64) string, out any) error {
	for again := true; ; again = false {
		now := time.Now().Unix()
		err := c.do("POST", path, body, now, msg(now), out)
		var sent errSentAlready
		if !again || !errors.As(err, &sent) {
			return err
		}
		time.Sleep(time.Until(time.Unix(now+1, 0)))
	}
}

// errSentAlready is the store refusing a request it took already.
type errSentAlready struct{ error }

// errMissing is a store without the request (an older one): the request
// and what the store said.
type errMissing struct{ request string }

func (e errMissing) Error() string { return e.request }

// missing is err, as lacking when the store does not have the request.
func missing(err, lacking error) error {
	var m errMissing
	if errors.As(err, &m) {
		return fmt.Errorf("%w (%s)", lacking, m.request)
	}
	return err
}

// do sends a request, signed over msg at t when msg is not "", and decodes
// the answer into out.
func (c *Client) do(method, path string, body []byte, t int64, msg string, out any) error {
	req, err := http.NewRequest(method, strings.TrimSuffix(c.Store, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil || msg != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if msg != "" {
		req.Header.Set("X-Developer", url.PathEscape(c.Dev.Name))
		req.Header.Set("X-Time", strconv.FormatInt(t, 10))
		req.Header.Set("X-Signature", b64.EncodeToString(ed25519.Sign(c.Dev.Key, []byte(msg))))
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: time.Minute}
	}
	res, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	var refusal licence.ProductsRefusal
	_ = json.Unmarshal(answer, &refusal)
	why := refusal.Error
	if why == "" {
		why = strings.TrimSpace(string(answer))
	}
	switch res.StatusCode {
	case http.StatusOK:
		if err := json.Unmarshal(answer, out); err != nil {
			return fmt.Errorf("store: %w", err)
		}
		return nil
	case http.StatusUnprocessableEntity:
		if len(refusal.Problems) > 0 {
			return &Refused{refusal}
		}
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return errMissing{fmt.Sprintf("%s %s: %s", method, path, why)}
	case http.StatusConflict:
		return errSentAlready{fmt.Errorf("store: %s", why)}
	case http.StatusForbidden:
		return fmt.Errorf("store: %s%s", why, c.hint(why, path))
	}
	return fmt.Errorf("store: %s", why)
}

// hint is what to do about the store refusing the developer the request
// at path.
func (c *Client) hint(why, path string) string {
	switch {
	case strings.Contains(why, "current time"):
		return " (this computer's clock is more than 5 minutes off the store's)"
	case strings.Contains(why, "no such developer"):
		return fmt.Sprintf(" (%q: is this the store phone-pkg register verified you at?)", c.Dev.Name)
	case strings.Contains(why, "bad signature"):
		return fmt.Sprintf(" (the store knows %q with another key: is the key the one phone-pkg register sent?)", c.Dev.Name)
	case strings.Contains(why, "developer") && strings.HasPrefix(path, noticeURLPath):
		return fmt.Sprintf(" (as %q: the store keeps an app's notice URL for its verified developer once it has a version of the app, published or waiting for review)", c.Dev.Name)
	case strings.Contains(why, "developer"):
		return fmt.Sprintf(" (as %q: the store takes an app's products from its verified developer once it has a version of the app, published or waiting for review)", c.Dev.Name)
	}
	return ""
}

// Print writes products for a person: a line each, its translations
// under it.
func Print(w io.Writer, ps []licence.Product) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, p := range ps {
		id, price := p.ID, licence.Yuan(p.Price)
		if p.Kind == licence.KindApp {
			id = "(the app)"
		}
		if p.Period > 0 {
			price += fmt.Sprintf(" / %d days", p.Period)
		}
		if p.Title == "" {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", id, p.Kind, price)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", id, p.Kind, price, p.Title)
		}
		for _, l := range slices.Sorted(maps.Keys(p.Locales)) {
			fmt.Fprintf(tw, "\t\t%s\t%s\n", l, p.Locales[l].Title)
		}
	}
	return tw.Flush()
}

// Report writes what the store answered to products set: how many, those
// taken off sale, subscriptions whose price went up, and its warnings.
func Report(w io.Writer, app string, a licence.ProductsAnswer) {
	word := "products"
	if len(a.Products) == 1 {
		word = "product"
	}
	fmt.Fprintf(w, "%s: %d %s set\n", app, len(a.Products), word)
	for _, id := range a.Removed {
		if id == "" {
			fmt.Fprintln(w, "  the app's own price taken off: a paid app without one is not offered")
			continue
		}
		fmt.Fprintf(w, "  %s taken off sale\n", id)
	}
	for _, r := range a.Raised {
		noticed := "no subscriber has it in force"
		if r.Subscribers > 0 {
			noticed = fmt.Sprintf("the store sends a notice of it to each of the %d subscribers who have it in force; their renewals stay at the old price until 7 days after a phone of theirs showed it", r.Subscribers)
		}
		fmt.Fprintf(w, "  %s up from %s for %d days to %s for %d days: %s\n",
			r.Product, licence.Yuan(r.Old), r.OldPeriod, licence.Yuan(r.New), r.NewPeriod, noticed)
	}
	for _, p := range a.Warnings {
		fmt.Fprintf(w, "  warning: %s\n", p)
	}
	if a.Warning != "" {
		fmt.Fprintf(w, "  warning: %s\n", a.Warning)
	}
}
