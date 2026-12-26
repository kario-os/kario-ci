package storedev

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
)

const app = "com.example.gems"

// gems are the products gemsTOML and gemsJSON have.
func gems() []licence.Product {
	return []licence.Product{
		{App: app, Kind: licence.KindApp, Price: 600},
		{App: app, ID: "gems_100", Kind: licence.KindConsumable, Title: "100 \u5b9d\u77f3", Description: "Say \"hi\"\tto # them", Price: 100,
			Locales: map[string]licence.ProductText{"en": {Title: "100 gems"}, "zh-Hant": {Title: "100 \u5bf6\u77f3", Description: `C:\gems`}}},
		{App: app, ID: "pro", Kind: licence.KindSubscription, Title: "Pro", Price: 1_500, Period: 30,
			Locales: map[string]licence.ProductText{"es": {Title: "Pro", Description: "Todo"}}},
	}
}

const gemsTOML = "\ufeff# The gems sample's products\r\n" + `app = "com.example.gems"   # whose

[[products]]
kind = "app"
price = 600

[[products]]
id = "gems_100"
kind = 'consumable'
title = "100 \u5b9d\u77f3"
description = "Say \"hi\"\tto # them"  # a comment
price = +100
locales.en.title = "100 gems"

  [ products . locales . "zh-Hant" ]
  title = "100 \U00005bf6\u77f3"
  description = 'C:\gems'

[[products]]
app = "com.example.gems"
id = "pro"
kind = "subscription"
title = "Pro"
price = 1_500
period_days = 30

[products.locales.es]
title = "Pro"
description = "Todo"
`

func TestReadTOML(t *testing.T) {
	ps, err := ReadProducts("products.toml", []byte(gemsTOML), app)
	if err != nil || !reflect.DeepEqual(ps, gems()) {
		t.Fatalf("%v\n%+v\nwant %+v", err, ps, gems())
	}
}

func TestReadTOMLErrors(t *testing.T) {
	product := "[[products]]\nid = \"g\"\n"
	for _, c := range []struct{ in, want string }{
		{"app = \"x\"\n", "products.toml is x's products, not " + app + "'s"},
		{"app = \"" + app + "\"\n", "has no products"},
		{"kind = \"app\"\n", "line 1: kind: before the first [[products]]"},
		{"[[product]]\n", "line 1: [product]: a products file has [[products]] tables"},
		{"[products]\n", "line 1: [products]: a products file has"},
		{"[products.locales.en]\n", "line 1: [products.locales.en] comes after the [[products]]"},
		{product + "tittle = \"G\"\n", "line 3: tittle: a product has id, kind"},
		{product + "id = \"h\"\n", "line 3: id is set twice"},
		{product + "price = 6.00\n", "line 3: price: 6.00 is not a whole number (a price is a whole number of fen: 600 is \u00a56.00)"},
		{product + "price = \"600\"\n", "line 3: price: a whole number of fen"},
		{product + "price = 0600\n", "does not start with 0"},
		{product + "price = 1__000\n", "a value is a string in quotes or a whole number"},
		{product + "price = 99999999999999999999\n", "too large"},
		{product + "price = true\n", "a value is a string in quotes or a whole number"},
		{product + "price =\n", "no value"},
		{product + "title = \"G\" \"H\"\n", "line 3: title: something after the value"},
		{product + "title = \"G\n", "not closed on its line"},
		{product + "title = \"\"\"G\"\"\"\n", "no multi-line strings"},
		{product + "title = \"\\x41\"\n", `\x is not an escape`},
		{product + "title = \"\\uD800\"\n", "is not a character"},
		{product + "title = \"a\x01\"\n", "a control character"},
		{product + "title = 5\n", "line 3: title: a string in quotes"},
		{product + "title\n", "a line is key = value"},
		{product + "= 5\n", "a key is letters"},
		{product + "locales.en = \"G\"\n", "locales.en: a product has"},
		{product + "locales.en.name = \"G\"\n", "name: a product's text in a language is its title and description"},
		{product + "locales.en.title = \"G\"\n[products.locales.en]\n", "line 4: [products.locales.en]: this product's en text is set already"},
		{product + "[products.locales.en]\n[products.locales.en]\n", "line 4: [products.locales.en]: this product's en text is set already"},
		{product + "[products.locales.en]\nprice = 5\n", "line 4: price: a product's text in a language"},
		{product + "app = \"org.other\"\n", "product 1 (\"g\") is org.other's"},
		{"[[products]] x\n", "a table header is"},
		{"\xff\n", "not UTF-8"},
	} {
		if _, err := ReadProducts("products.toml", []byte(c.in), app); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.in, err, c.want)
		}
	}
}

func TestReadJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteJSON(&buf, app, gems()); err != nil {
		t.Fatal(err)
	}
	if ps, err := ReadProducts("p.JSON", buf.Bytes(), app); err != nil || !reflect.DeepEqual(ps, gems()) {
		t.Fatalf("%v %+v\n%s", err, ps, buf.Bytes())
	}
	list := `[{"kind": "app", "price": 600}, {"id": "g", "kind": "consumable", "title": "G", "price": 100}]`
	if ps, err := ReadProducts("p.json", []byte(list), app); err != nil || len(ps) != 2 || ps[1].App != app || ps[1].Title != "G" {
		t.Fatalf("the list alone: %v %+v", err, ps)
	}
	for _, c := range []struct{ name, in, want string }{
		{"p.json", `{"products": [{"kind": "app", "prize": 600}]}`, `unknown field "prize"`},
		{"p.json", `{"products": []}`, "has no products"},
		{"p.json", `{"app": "org.other", "products": [{"kind": "app"}]}`, "is org.other's products"},
		{"p.json", `[{"kind": "app"}] []`, "more after the products"},
		{"p.json", `{"products": [{"kind": "app", "price": 6.5}]}`, "p.json: json: cannot unmarshal number 6.5"},
		{"p.yaml", `{}`, "a products file is .toml or .json"},
	} {
		if _, err := ReadProducts(c.name, []byte(c.in), app); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s: %v, want %q", c.name, c.in, err, c.want)
		}
	}
}

// What list -toml and -json write, set reads back as it was.
func TestWriteReadsBack(t *testing.T) {
	ps := gems()
	ps[1].Locales[`we"ird`] = licence.ProductText{Title: "a\\b\x7f"}
	var buf bytes.Buffer
	if err := WriteTOML(&buf, app, ps); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadProducts("p.toml", buf.Bytes(), app); err != nil || !reflect.DeepEqual(got, ps) {
		t.Fatalf("%v\n%s", err, buf.Bytes())
	}
	if !strings.Contains(buf.String(), "price = 1500  # \u00a515.00\n") || !strings.Contains(buf.String(), "\n[products.locales.zh-Hant]\n") {
		t.Fatalf("written:\n%s", buf.Bytes())
	}
}

func writeDeveloper(t *testing.T, name string, pub ed25519.PublicKey, key ed25519.PrivateKey) (string, string) {
	t.Helper()
	dir := t.TempDir()
	keyFile, certFile := filepath.Join(dir, "dev.key"), filepath.Join(dir, "dev.cert")
	cert, _ := json.Marshal(pkg.DevCert{Name: name, Pub: b64.EncodeToString(pub), Store: "store", Sig: "x"})
	if err := os.WriteFile(keyFile, []byte(b64.EncodeToString(key.Seed())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certFile, cert, 0o644); err != nil {
		t.Fatal(err)
	}
	return keyFile, certFile
}

func TestReadDeveloper(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	keyFile, certFile := writeDeveloper(t, "Example", pub, key)
	if d, err := ReadDeveloper(keyFile, certFile, ""); err != nil || d.Name != "Example" || !d.Key.Equal(key) {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err := ReadDeveloper(keyFile, filepath.Join(t.TempDir(), "none"), "Other"); err != nil || d.Name != "Other" {
		t.Fatalf("-name: %+v %v", d, err)
	}
	other, _, _ := ed25519.GenerateKey(nil)
	_, otherCert := writeDeveloper(t, "Example", other, key)
	if _, err := ReadDeveloper(keyFile, otherCert, ""); err == nil || !strings.Contains(err.Error(), "certifies another key") {
		t.Fatalf("another key's certificate: %v", err)
	}
	if _, err := ReadDeveloper(keyFile, filepath.Join(t.TempDir(), "none"), ""); err == nil || !strings.Contains(err.Error(), "phone-pkg register") {
		t.Fatalf("no certificate: %v", err)
	}
	if _, err := ReadDeveloper(certFile, certFile, ""); err == nil || !strings.Contains(err.Error(), "is not a phone-pkg key") {
		t.Fatalf("not a key: %v", err)
	}
}

// The client's requests are signed as the store checks them, and what the
// store says no to comes out with what to do about it.
func TestClient(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	var status atomic.Int32
	var answer atomic.Value
	var sets atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/store/products" {
			_, _ = w.Write([]byte(`[{"app": "com.example.gems", "kind": "app", "price": 600}]`))
			return
		}
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(r.Body)
		tm, _ := strconv.ParseInt(r.Header.Get("X-Time"), 10, 64)
		msg := licence.ProductsListMsg("Ex ample", tm, app)
		if r.Method == "POST" {
			msg = licence.ProductsMsg("Ex ample", tm, app, body.Bytes())
			sets.Add(1)
		}
		sig, _ := b64.DecodeString(r.Header.Get("X-Signature"))
		if r.Header.Get("X-Developer") != "Ex%20ample" || !ed25519.Verify(pub, []byte(msg), sig) {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error": "bad signature"}`))
			return
		}
		code := int(status.Load())
		if code == 409 {
			status.Store(200)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"error": "this request was sent already: sign it again"}`))
			return
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(answer.Load().(string)))
	}))
	defer ts.Close()
	c := &Client{Store: ts.URL + "/", Dev: Developer{Name: "Ex ample", Key: key}}
	set := func(code int, body string) (licence.ProductsAnswer, error) {
		status.Store(int32(code))
		answer.Store(body)
		return c.SetProducts(app, gems())
	}

	if a, err := set(200, `{"products": [], "removed": ["gold"]}`); err != nil || len(a.Removed) != 1 {
		t.Fatalf("set: %+v %v", a, err)
	}
	_, err := set(422, `{"error": "gems_100 (title): no", "problems": [{"product": "gems_100", "field": "title", "message": "no"}, {"product": "", "kind": "app", "field": "price", "message": "off the tiers"}]}`)
	var refused *Refused
	if !errors.As(err, &refused) || err.Error() != "the store refused the products:\n  gems_100 (title): no\n  the app's price (price): off the tiers" {
		t.Fatalf("refused: %v", err)
	}
	n := sets.Load()
	if a, err := set(409, `{"products": []}`); err != nil || sets.Load() != n+2 || a.Products == nil {
		t.Fatalf("sent in the same second again: %v, %d requests", err, sets.Load()-n)
	}
	for _, e := range []struct {
		code       int
		body, want string
	}{
		{403, `{"error": "sign the request with the current time"}`, "clock is more than 5 minutes off"},
		{403, `{"error": "no such developer"}`, `"Ex ample": is this the store phone-pkg register verified you at?`},
		{403, `{"error": "only the app's developer sets its products"}`, "from its verified developer"},
		{413, `{"error": "the products are over 512 KiB"}`, "store: the products are over 512 KiB"},
		{500, "oops", "store: oops"},
		{405, "Method Not Allowed", "the store takes no products"},
	} {
		if _, err := set(e.code, e.body); err == nil || !strings.Contains(err.Error(), e.want) {
			t.Errorf("%d %s: %v, want %q", e.code, e.body, err, e.want)
		}
	}
	if _, err := (&Client{Store: ts.URL, Dev: Developer{Name: "Ex ample", Key: ed25519.NewKeyFromSeed(make([]byte, 32))}}).SetProducts(app, gems()); err == nil ||
		!strings.Contains(err.Error(), "the store knows \"Ex ample\" with another key") {
		t.Fatalf("another key: %v", err)
	}

	status.Store(200)
	answer.Store(`{"products": [{"app": "com.example.gems", "kind": "app", "price": 600}], "warnings": [{"product": "g", "message": "w"}]}`)
	if a, err := c.Products(app); err != nil || len(a.Products) != 1 || len(a.Warnings) != 1 {
		t.Fatalf("list: %+v %v", a, err)
	}
	status.Store(405)
	if a, err := c.Products(app); err != nil || len(a.Products) != 1 || a.Products[0].Price != 600 || a.Warnings != nil {
		t.Fatalf("list from a store without the developer's: %+v %v", a, err)
	}
}

// The store's warning that the developer agreement in force is not
// accepted yet is printed with the review's.
func TestReportAgreementWarning(t *testing.T) {
	var b strings.Builder
	Report(&b, app, licence.ProductsAnswer{
		Products: []licence.Product{{App: app, Kind: licence.KindApp, Price: 600}},
		Warning:  "developer agreement: accept kario-dev version 2 by 2027-01-17",
	})
	if want := app + ": 1 product set\n  warning: developer agreement: accept kario-dev version 2 by 2027-01-17\n"; b.String() != want {
		t.Fatalf("report:\n%s\nwant:\n%s", b.String(), want)
	}
}
