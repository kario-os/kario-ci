package shell

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

// store.products and the purchase page show a product in the phone's
// language: the developer's translation where there is one on the
// language's way to the app's own, the app's own language's text where
// the way reaches it first.
func TestStoreProductsInThePhonesLanguage(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	r := newPushRig(t)
	c := r.c
	r.app.M.Lang = i18n.SimplifiedChinese
	r.routes = map[string]http.HandlerFunc{
		"GET /v1/store/products": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode([]licence.Product{{App: pushRigApp, ID: "gems", Kind: licence.KindConsumable,
				Title: "100 \u5b9d\u77f3", Description: "\u95ea\u4eae", Price: 600,
				Locales: map[string]licence.ProductText{"en": {Title: "100 gems", Description: "Shiny"}}}})
		},
	}
	for _, tc := range []struct{ lang, title, desc string }{
		{i18n.English, "100 gems", "Shiny"},
		{i18n.SimplifiedChinese, "100 \u5b9d\u77f3", "\u95ea\u4eae"},
		{"zh-Hant", "100 \u5b9d\u77f3", "\u95ea\u4eae"},
	} {
		i18n.SetLang(tc.lang)
		var got []ui.StoreProduct
		done := false
		c.storeCap(r.app, ui.Msg{Cap: ui.CapStoreProducts, Args: json.RawMessage(`{}`)}, func(v any, err error) {
			if err != nil {
				t.Errorf("%s: %v", tc.lang, err)
			}
			got, _ = v.([]ui.StoreProduct)
			done = true
		})
		r.pump("the products", func() bool { return done })
		if len(got) != 1 || got[0].Title != tc.title || got[0].Description != tc.desc || got[0].PriceText != "\u00a56.00" {
			t.Errorf("%s: %+v, want %q %q", tc.lang, got, tc.title, tc.desc)
		}
	}

	i18n.SetLang(i18n.English)
	c.storeCap(r.app, ui.Msg{Cap: ui.CapStoreBuy, Args: json.RawMessage(`{"product":"gems"}`)}, func(any, error) {})
	r.pump("the purchase page", func() bool { _, ok := overlayOf[*authOverlay](c); return ok })
	o, _ := overlayOf[*authOverlay](c)
	if page := strings.Join(o.frame(c).Lines, "\n"); !strings.Contains(page, "\u201c100 gems\u201d") || strings.Contains(page, "\u5b9d") {
		t.Errorf("the purchase page in English:\n%s", page)
	}
	c.popOverlay(o)
}
