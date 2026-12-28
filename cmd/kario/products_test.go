package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/storedev"
)

const productsTOML = `app = "com.example.my_app"

[[products]]
kind = "app"
price = 600

[[products]]
id = "gems_100"
kind = "consumable"
title = "100 gems"
description = "Shiny"
price = 100

[products.locales.zh-Hans]
title = "100 \u5b9d\u77f3"

[[products]]
id = "pro"
kind = "subscription"
title = "Pro"
price = 1500
period_days = 30
`

// kario products against the store backend: set from a TOML file while
// the app waits for review, listed back as a person reads it and as a
// file that sets the same again; a title the review refuses comes back
// with what and where, the products staying; a subscription's price
// going up is said so.
func TestProductsAtStore(t *testing.T) {
	st := newTestStore(t)
	if s, err := st.release(t, newTestProject(t), 100); err != nil || s.Status != "pending_review" {
		t.Fatalf("release: %+v %v", s, err)
	}
	const app = "com.example.my_app"
	dir := t.TempDir()
	run := func(args ...string) (string, string, error) {
		t.Helper()
		var out, errs bytes.Buffer
		err := productsCommand(append(args[:1:1], append([]string{"-store", st.ts.URL, "-key", st.o.key, "-cert", st.o.cert}, args[1:]...)...), &out, &errs)
		return out.String(), errs.String(), err
	}
	write := func(name, text string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	file := write("products.toml", productsTOML)
	if out, _, err := run("set", app, file); err != nil || out != app+": 3 products set\n" {
		t.Fatalf("set: %v\n%s", err, out)
	}
	out, errs, err := run("list", app)
	var words []string
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		words = append(words, strings.Join(strings.Fields(l), " "))
	}
	if want := []string{"(the app) app \u00a56.00", "gems_100 consumable \u00a51.00 100 gems", "zh-Hans 100 \u5b9d\u77f3",
		"pro subscription \u00a515.00 / 30 days Pro"}; err != nil || errs != "" || !slices.Equal(words, want) || strings.Contains(out, " \n") {
		t.Fatalf("list: %v\n%s%s", err, out, errs)
	}
	asTOML, _, err := run("list", "-toml", app)
	if err != nil {
		t.Fatal(err)
	}
	if out, _, err := run("set", app, write("again.toml", asTOML)); err != nil || out != app+": 3 products set\n" {
		t.Fatalf("set again from list -toml: %v\n%s\n%s", err, out, asTOML)
	}
	asJSON, _, err := run("list", "-json", app)
	if err != nil || !strings.Contains(asJSON, "\"title\": \"100 \u5b9d\u77f3\"") {
		t.Fatalf("list -json: %v\n%s", err, asJSON)
	}

	_, _, err = run("set", app, write("ads.toml", strings.Replace(productsTOML, `title = "100 gems"`, `title = "100 gems, no ads"`, 1)))
	var refused *storedev.Refused
	if !errors.As(err, &refused) || !strings.HasPrefix(err.Error(), "the store refused the products:\n  gems_100 (title): sells advertising off (\"no ads\")") {
		t.Fatalf("a title selling ads off: %v", err)
	}
	if out, _, _ := run("list", app); !strings.Contains(out, "100 gems\n") {
		t.Fatalf("the products after the refusal:\n%s", out)
	}

	raised := strings.Replace(productsTOML, "price = 1500", "price = 1800", 1)
	raised = strings.Replace(raised, "[[products]]\nkind = \"app\"\nprice = 600\n\n", "", 1)
	if out, _, err := run("set", app, write("raised.toml", raised)); err != nil ||
		out != app+": 2 products set\n  the app's own price taken off: a paid app without one is not offered\n"+
			"  pro up from \u00a515.00 for 30 days to \u00a518.00 for 30 days: no subscriber has it in force\n" {
		t.Fatalf("a subscription's price up: %v\n%s", err, out)
	}

	if _, _, err := run("set", "com.example.other", write("other.json", `[{"kind": "app", "price": 600}]`)); err == nil ||
		!strings.Contains(err.Error(), "store: only the app's developer sets its products (as \"Example\"") {
		t.Fatalf("another's app: %v", err)
	}
	if _, _, err := run("set", app, write("wrong.toml", "[[products]]\nkind = \"app\"\nprice = 6.00\n")); err == nil ||
		!strings.Contains(err.Error(), "wrong.toml: line 3: price: 6.00 is not a whole number") {
		t.Fatalf("a price in yuan: %v", err)
	}
	old := httptest.NewServer(http.NotFoundHandler())
	defer old.Close()
	var sink bytes.Buffer
	if err := productsCommand([]string{"set", "-store", old.URL, "-key", st.o.key, "-cert", st.o.cert, app, file}, &sink, &sink); err == nil ||
		!strings.Contains(err.Error(), "the store takes no products") {
		t.Fatalf("a store without products: %v", err)
	}
	t.Setenv("KARIO_STORE", "")
	if err := productsCommand([]string{"list", app}, &sink, &sink); err == nil || !strings.Contains(err.Error(), "$KARIO_STORE") {
		t.Fatalf("no store: %v", err)
	}
	if err := productsCommand([]string{"set", "-toml", app, file}, &sink, &sink); err == nil || !strings.HasPrefix(err.Error(), "usage: kario products list") {
		t.Fatalf("set -toml: %v", err)
	}
}
