package appstore

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

// The store reviews the products a developer sets (33-app-guidelines.md
// §2.4) before they count, by itself and at once: each by
// licence.Product.Check, its price among the store's tiers (priceTier),
// and its text by the rules the app review holds a manifest's text to: no
// advertising taken away for a price (an app with no advertising has none
// to sell off, §4; adsOff), no service of the advertising and tracking
// list (adscan), no word System in a title (the purchase page is the
// system's), and translations in the languages the system offers other
// than the app's own. A language of the app's listing that a product has
// no title in is a warning. A list the review refuses is answered with
// all it found (licence.ProductsRefusal); a list it takes raising a
// subscription's price keeps a notice for each account with one in force
// (noticeRaises).

// The body of a request setting products, and how many products an app
// has.
const (
	maxProductsBody = 512 << 10
	maxProducts     = 100
)

// tiers is the store's prices, said to a developer whose price is not one.
const tiers = "free, whole yuan from ¥1 to ¥1,000, ¥10 steps to ¥10,000, ¥100 steps to ¥100,000"

// priceTier is whether fen is one of the store's prices (tiers).
func priceTier(fen int64) bool {
	y := fen / 100
	switch {
	case fen == 0:
		return true
	case fen < 0 || fen%100 != 0 || fen > licence.MaxPrice:
		return false
	case y <= 1000:
		return true
	case y <= 10000:
		return y%10 == 0
	}
	return y%100 == 0
}

// adsOff are the words selling advertising off, in lower case, in each
// language the system offers: Chinese anywhere, the others as whole
// words (phraseIn).
var adsOff = []string{
	"\u53bb\u5e7f\u544a", "\u53bb\u9664\u5e7f\u544a", "\u514d\u5e7f\u544a", "\u65e0\u5e7f\u544a",
	"\u5173\u95ed\u5e7f\u544a", "\u79fb\u9664\u5e7f\u544a", "\u53bb\u6389\u5e7f\u544a", "\u8df3\u8fc7\u5e7f\u544a",
	"\u53bb\u5ee3\u544a", "\u53bb\u9664\u5ee3\u544a", "\u514d\u5ee3\u544a", "\u7121\u5ee3\u544a",
	"\u95dc\u9589\u5ee3\u544a", "\u79fb\u9664\u5ee3\u544a", "\u53bb\u6389\u5ee3\u544a", "\u8df3\u904e\u5ee3\u544a",
	"no ads", "no more ads", "without ads", "ad-free", "ad free", "ads-free", "adfree",
	"remove ads", "removes ads", "remove the ads", "hide ads", "disable ads", "skip ads",
	"no advertising", "advertising-free", "remove advertising", "no adverts", "remove adverts",
	"sin anuncios", "quitar anuncios", "quita los anuncios", "quitar los anuncios", "eliminar anuncios",
	"elimina los anuncios", "eliminar los anuncios", "sin publicidad", "quitar publicidad",
	"quitar la publicidad", "eliminar publicidad", "eliminar la publicidad",
}

// phraseIn is the first of phrases in text, in any case: one in the Latin
// alphabet as whole words, one in Chinese anywhere (written without
// spaces); "" for none.
func phraseIn(text string, phrases []string) string {
	text = strings.ToLower(text)
	for _, p := range phrases {
		if p[0] >= utf8.RuneSelf {
			if strings.Contains(text, p) {
				return p
			}
			continue
		}
		for i := 0; ; {
			j := strings.Index(text[i:], p)
			if j < 0 {
				break
			}
			start, end := i+j, i+j+len(p)
			before, _ := utf8.DecodeLastRuneInString(text[:start])
			after, _ := utf8.DecodeRuneInString(text[end:])
			if !wordRune(before) && !wordRune(after) {
				return p
			}
			i = start + 1
		}
	}
	return ""
}

func wordRune(r rune) bool {
	return r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

// appEntry is the app as the catalogue lists it, else its newest version
// waiting for the review: its languages.
func (s *Server) appEntry(app string) Entry {
	if e, ok := s.catalog[app]; ok {
		return e
	}
	var e Entry
	for _, p := range s.pending {
		if p.ID == app && (e.ID == "" || newer(p.Version, e.Version)) {
			e = p.Entry
		}
	}
	return e
}

// reviewProducts reviews app's products ps, e being the app (its
// languages): the problems refuse the list, the warnings do not.
func reviewProducts(app string, e Entry, ps []licence.Product) (problems, warnings []licence.ProductProblem) {
	base := cmp.Or(e.Lang, i18n.DefaultLang)
	var listed []string
	for _, l := range slices.Sorted(maps.Keys(e.Locales)) {
		if l != base && e.Locales[l].Name != "" {
			listed = append(listed, l)
		}
	}
	seen := map[string]bool{}
	for _, p := range ps {
		problem := func(field, format string, args ...any) {
			problems = append(problems, licence.ProductProblem{Product: p.ID, Kind: p.Kind, Field: field, Message: fmt.Sprintf(format, args...)})
		}
		if err := p.Check(); err != nil {
			problem("", "%v", err)
		}
		switch {
		case p.App != app:
			problem("app", "names the app %q, not %q", p.App, app)
		case seen[p.ID]:
			problem("id", "is in the list twice")
		}
		seen[p.ID] = true
		if p.Price >= 0 && p.Price <= licence.MaxPrice && !priceTier(p.Price) {
			hint := ""
			if p.Price < 100 {
				hint = fmt.Sprintf(" (a price is in fen: ¥%d is %d)", p.Price, p.Price*100)
			}
			problem("price", "%s is not one of the store's prices, which are %s%s", licence.Yuan(p.Price), tiers, hint)
		}
		if _, ok := p.Locales[base]; ok {
			problem("locales."+base, "is the app's own language (its manifest's \"lang\"), which the title and description are in")
		}
		texts := [][2]string{{"title", p.Title}, {"description", p.Description}}
		for _, l := range slices.Sorted(maps.Keys(p.Locales)) {
			texts = append(texts, [2]string{"locales." + l + ".title", p.Locales[l].Title}, [2]string{"locales." + l + ".description", p.Locales[l].Description})
		}
		for _, t := range texts {
			field, text := t[0], t[1]
			if text == "" {
				continue
			}
			if w := phraseIn(text, adsOff); w != "" {
				problem(field, "sells advertising off (%q): an app on Kario has no advertising to remove (%s)", w, adscan.Section)
			}
			for _, f := range adscan.Default().File(field, []byte(text)) {
				if f.Kind != adscan.KindUnscanned {
					problem(field, "names an advertising or tracking service, which Kario does not allow (%s): %s", adscan.Section, f.Match)
					break
				}
			}
			if strings.HasSuffix(field, "title") && ui.HasSystemWord(text) {
				problem(field, "has the word System, which only the system's own dialogs have")
			}
		}
		if p.Kind == licence.KindApp {
			continue
		}
		var untitled []string
		for _, l := range listed {
			if p.Locales[l].Title != "" {
				continue
			}
			shown := base
			for _, c := range i18n.Chain(l) {
				if c == base || p.Locales[c].Title != "" {
					shown = c
					break
				}
			}
			untitled = append(untitled, l+" (shown in "+shown+")")
		}
		if len(untitled) > 0 {
			warnings = append(warnings, licence.ProductProblem{Product: p.ID, Kind: p.Kind, Field: "locales",
				Message: "no title in " + strings.Join(untitled, ", ") + ", which the app's listing has"})
		}
	}
	return problems, warnings
}

// devProducts is an app's products as the store keeps them, for its
// developer (signed, licence.ProductsListMsg), with what the review warns
// of and what it would refuse now (a list set before its rules).
func (s *Server) devProducts(w http.ResponseWriter, r *http.Request) {
	app := r.URL.Query().Get("app")
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.buyReady(w) {
		return
	}
	d, err := s.devAuth(r, func(name string, t int64) string { return licence.ProductsListMsg(name, t, app) })
	if err != nil {
		Fail(w, 403, err)
		return
	}
	if d.Status != "verified" || !s.ownsApp(d, app) {
		Fail(w, 403, errors.New("only the app's developer reads its products here"))
		return
	}
	out := licence.ProductsAnswer{Products: s.buy.Products[app]}
	if out.Products == nil {
		out.Products = []licence.Product{}
	}
	problems, warnings := reviewProducts(app, s.appEntry(app), out.Products)
	for _, p := range problems {
		p.Message = "the review would refuse it now: " + p.Message
		warnings = append(warnings, p)
	}
	out.Warnings = warnings
	WriteJSON(w, 200, out)
}

// refusalText sums up a review's problems in a line.
func refusalText(problems []licence.ProductProblem) string {
	s := problems[0].String()
	if len(problems) > 1 {
		s += fmt.Sprintf(" (and %d more)", len(problems)-1)
	}
	return s
}

// priceNotice tells an account that the price of its subscription
// Original went up, from Old fen for OldPeriod days to New for NewPeriod,
// At; Until is when what it paid runs out, Seen when a phone of the
// account said it showed the notice (pricerise.go).
type priceNotice struct {
	ID        string `json:"id"`
	Account   string `json:"account"`
	Original  string `json:"original,omitempty"`
	App       string `json:"app"`
	Product   string `json:"product"`
	Title     string `json:"title"`
	Old       int64  `json:"old"`
	New       int64  `json:"new"`
	OldPeriod int    `json:"old_period_days"`
	NewPeriod int    `json:"new_period_days"`
	Until     int64  `json:"until"`
	At        int64  `json:"at"`
	Seen      int64  `json:"seen,omitempty"`
}

// raised is whether the subscription costs more from old to p: a period,
// or a day.
func raised(old, p licence.Product) bool {
	return old.Kind == licence.KindSubscription && p.Kind == licence.KindSubscription &&
		(p.Price > old.Price || p.Price*int64(old.Period) > old.Price*int64(p.Period))
}

// noticeRaises keeps a priceNotice for each account with a subscription
// of app's in force whose price ps raise, and is what it raised; the
// accounts' phones are pushed to sync.
func (s *Server) noticeRaises(app string, ps []licence.Product, now time.Time) []licence.PriceRaise {
	var out []licence.PriceRaise
	noticed := map[string]bool{}
	for _, p := range ps {
		old, ok := s.productOf(app, p.ID)
		if !ok || !raised(old, p) {
			continue
		}
		until, original := map[string]int64{}, map[string]string{}
		for _, t := range s.buy.Txns {
			if t.App == app && t.Product == p.ID && t.Kind == licence.KindSubscription && t.Refunded == 0 && t.Expires > max(now.Unix(), until[t.Account]) {
				until[t.Account], original[t.Account] = t.Expires, t.Original
			}
		}
		for _, account := range slices.Sorted(maps.Keys(until)) {
			s.buy.PriceNotices = append(s.buy.PriceNotices, priceNotice{ID: newID("pn"), Account: account, Original: original[account], App: app,
				Product: p.ID, Title: p.Title, Old: old.Price, New: p.Price, OldPeriod: old.Period, NewPeriod: p.Period, Until: until[account], At: now.Unix()})
			noticed[account] = true
		}
		out = append(out, licence.PriceRaise{Product: p.ID, Old: old.Price, New: p.Price, OldPeriod: old.Period, NewPeriod: p.Period, Subscribers: len(until)})
		log.Printf("products of %s: %s up from %s for %d days to %s for %d days, %d subscribers noticed",
			app, p.ID, licence.Yuan(old.Price), old.Period, licence.Yuan(p.Price), p.Period, len(until))
	}
	if n := len(s.buy.PriceNotices) - maxNotices; n > 0 {
		s.buy.PriceNotices = slices.Delete(s.buy.PriceNotices, 0, n)
	}
	for _, account := range slices.Sorted(maps.Keys(noticed)) {
		s.pushAccount(account, "", now)
	}
	return out
}
