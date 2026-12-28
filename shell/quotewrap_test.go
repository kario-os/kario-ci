package shell

import (
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
)

// quotedFill is a text that, quoted between label and end, makes a line
// two cells too wide for w, though it fits on a line of its own.
func quotedFill(label, end string, w int) string {
	n := w - cv.StringWidth(label) - cv.StringWidth(end) + 2
	return strings.Repeat("\u5bbd", n/2) + strings.Repeat("x", n%2)
}

// checkWrapsWhole checks a line quoting text, label before it and end
// after it, too wide for a line of screen: on rows of its own from the
// label's start, text whole, none of them starting inside it (none but
// the first starts with its first character; a row of the screen outside
// the line may).
func checkWrapsWhole(t *testing.T, screen, label, text, end string) {
	t.Helper()
	start := []rune(strings.TrimRightFunc(label, unicode.IsPunct))
	if len(start) == 0 {
		start = []rune(label)
	}
	rows := quotedRows(screen, string(start[:min(2, len(start))]), text+end)
	if joined := nospace(strings.Join(rows, "")); len(rows) < 2 || !strings.HasPrefix(joined, nospace(label)) || strings.Contains(joined, "…") {
		t.Errorf("the line %q quoting %q drawn as %q, want it wrapped, the text whole:\n%s", label+text+end, text, rows, screen)
	}
	r := []rune(text)
	for _, row := range rows[min(1, len(rows)):] {
		if strings.HasPrefix(row, string(r[0])) {
			t.Errorf("a row starts inside the quoted %q: %q:\n%s", text, row, screen)
		}
	}
}

// quotesText reports whether f says where in its lines (quotes) or its
// warning (warn_spans) it quotes text.
func quotesText(f *FrameOverlay, text string) bool {
	in := func(line string, spans [][2]int) bool {
		r := []rune(line)
		return slices.ContainsFunc(spans, func(s [2]int) bool {
			return s[0] >= 0 && s[0] < s[1] && s[1] <= len(r) && string(r[s[0]:s[1]]) == text
		})
	}
	return in(f.Warn, f.WarnSpans) || slices.ContainsFunc(f.Quotes, func(q FrameQuote) bool {
		return q.Line >= 0 && q.Line < len(f.Lines) && in(f.Lines[q.Line], q.Spans)
	})
}

// The purchase page's lines quoting the app's or the store's text (what is
// bought, the developer) wrap before the system's words where they are
// too wide for a line, the text whole: before, each was cut short to stay
// on one line. The frame tells the pixel renderers where the texts are.
func TestPurchasePageWrapsBeforeTheSystemsWords(t *testing.T) {
	c := textCore(t)
	a := c.appByID("com.test.a")
	app := licence.Product{Kind: licence.KindApp, Price: 100}
	for _, tc := range []struct {
		line string // "\x00" where the text goes
		item func(text string) buyItem
	}{
		{tr.T("Buy “%s”", "\x00"), func(s string) buyItem {
			return buyItem{asker: a, name: s, developer: "Example", product: app, quantity: 1}
		}},
		{tr.T("Buy “%s” · “%s” ×%d", "Game", "\x00", 3), func(s string) buyItem {
			return buyItem{asker: a, name: "Game", developer: "Example", product: licence.Product{ID: "gems", Title: s, Kind: licence.KindConsumable, Price: 100}, quantity: 3}
		}},
		{tr.T("Developer: “%s”", "\x00"), func(s string) buyItem {
			return buyItem{asker: a, name: "Game", developer: s, product: app, quantity: 1}
		}},
	} {
		label, end, _ := strings.Cut(tc.line, "\x00")
		text := quotedFill(label, end, c.cfg.W-6) // the page's text column (authOverlay.render)
		prompt, quotes := purchasePrompt(tc.item(text), "alice@kario.test")
		c.confirmStore(a, prompt, quotes, func() string { return "" }, func(ui.KeyProof, error) {})
		o, ok := overlayOf[*authOverlay](c)
		if !ok {
			t.Fatal("no purchase page")
		}
		checkWrapsWhole(t, c.Render().Plain(), label, text, end)
		if f := o.frame(c); !quotesText(f, text) {
			t.Errorf("%q: the frame's lines %q, quotes %+v, want them to say where it is", text, f.Lines, f.Quotes)
		}
		c.popOverlay(o)
	}
}

// The account-phones page's lines quoting the store's text (the phone's
// name, its device ID) wrap before the system's words where they are too
// wide for a line, the text whole: before, each was cut short to stay on
// one line. The frame tells the pixel renderers where the texts are.
func TestDevicesPageWrapsBeforeTheSystemsWords(t *testing.T) {
	c := textCore(t)
	a := c.appByID("com.test.a")
	for _, tc := range []struct {
		line   string // "\x00" where the text goes
		device func(text string) licence.AccountDevice
	}{
		{tr.T("Phone: “%s”", "\x00"), func(s string) licence.AccountDevice { return licence.AccountDevice{ID: "PH-222222222222", Name: s} }},
		{tr.T("Device ID: %s", "\x00"), func(s string) licence.AccountDevice { return licence.AccountDevice{ID: s, Name: "Old phone"} }},
	} {
		label, end, _ := strings.Cut(tc.line, "\x00")
		text := quotedFill(label, end, c.cfg.W-6) // the page's text column (authOverlay.render)
		prompt, quotes := devicePrompt("alice@kario.test", "PH-111111111111", tc.device(text), false)
		c.confirmStore(a, prompt, quotes, func() string { return "" }, func(ui.KeyProof, error) {})
		o, ok := overlayOf[*authOverlay](c)
		if !ok {
			t.Fatal("no page")
		}
		checkWrapsWhole(t, c.Render().Plain(), label, text, end)
		if f := o.frame(c); !quotesText(f, text) {
			t.Errorf("%q: the frame's lines %q, quotes %+v, want them to say where it is", text, f.Lines, f.Quotes)
		}
		c.popOverlay(o)
	}
}

// A device's realm on the code screen wraps before the system's words
// where its line is too wide, the realm whole; one too wide for a line is
// cut in its middle, so one ending like one of the screen's own lines
// starts no row with it. Before, the realm was cut short to stay on one
// line. The frame tells the pixel renderers where it is (warn_spans) and
// what to keep where they draw it on one line (warn_keep).
func TestBluetoothCodeRealmWrapsBeforeTheSystemsWords(t *testing.T) {
	c := textCore(t)
	label, end, _ := strings.Cut(tr.T("In that device's own words: “%s”", "\x00"), "\x00")
	realm := quotedFill(label, end, c.cfg.W-6) // the screen's text column (codeOverlay.render)
	o := newCodeOverlay("Car kit", realm, func(string) {})
	can := cv.New(c.cfg.W, c.cfg.H, cv.Style{})
	o.render(c, can)
	checkWrapsWhole(t, can.Plain(), label, realm, end)
	if f := o.frame(c); !quotesText(f, realm) || f.WarnKeep == nil || *f.WarnKeep != utf8.RuneCountInString(end) {
		t.Errorf("the frame's warning %q, spans %v, keeping %v, want it to quote %q and keep %q", f.Warn, f.WarnSpans, f.WarnKeep, realm, end)
	}
	own := tr.T("Digits and the letters A–Z; capitals count.")
	o = newCodeOverlay("Car kit", strings.Repeat("\u5bbd", 6)+own, func(string) {})
	can = cv.New(c.cfg.W, c.cfg.H, cv.Style{})
	o.render(c, can)
	start, n := string([]rune(own)[:4]), 0
	for _, row := range strings.Split(can.Plain(), "\n") {
		if strings.HasPrefix(strings.Trim(row, "║ "), start) {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d rows start %q, want the screen's own only:\n%s", n, start, can.Plain())
	}
}

// The store's payment page names what is paid for whole: too wide for a
// line, its line wraps before the name, never inside it; before, it was
// wrapped as any text is, inside the name. The frame tells the pixel
// renderers where the name is, and puts the system's sentence on paying
// in the footer, which they wrap.
func TestStorePayPageLineWrapsWhole(t *testing.T) {
	c := textCore(t)
	label, end, _ := strings.Cut(tr.T("Pay %s for “%s”", licence.Yuan(600), "\x00"), "\x00")
	name := quotedFill(label, end, c.cfg.W-6) // the page's text column (payCodeOverlay.render)
	o := &payCodeOverlay{name: name, total: 600, code: "kario-simpay:o1", until: "12:15", cancel: func() {}}
	can := cv.New(c.cfg.W, c.cfg.H, cv.Style{})
	o.render(c, can)
	checkWrapsWhole(t, can.Plain(), label, name, end)
	says := tr.T("Scan the code with the phone that pays; this page closes once it is paid, and Back leaves the order open until %s", "12:15")
	if f := o.frame(c); !quotesText(f, name) || len(f.Footer) == 0 || f.Footer[0] != says || slices.Contains(f.Lines, says) {
		t.Errorf("the frame's lines %q, quotes %+v, footer %q, want it to quote %q and %q in the footer", f.Lines, f.Quotes, f.Footer, name, says)
	}
}

// The photo picker's and the share sheet's lines naming the app (and what
// it asks for) wrap before the system's words where they are too wide for
// a line, the names whole; before, the line was cut at the screen's edge.
// The frame tells the pixel renderers where the names are.
func TestPickerLinesWrapWhole(t *testing.T) {
	c := textCore(t)
	w := c.cfg.W - 2 // the line under the grid (pickerOverlay.render)
	long := func(name string) *App { return &App{M: &Manifest{ID: "com.test.long", Name: name}} }
	a := c.appByID("com.test.a")
	for _, id := range []string{"com.test.h1", "com.test.h2"} {
		c.apps = append(c.apps, &App{M: &Manifest{ID: id, Name: id, Intents: []IntentDecl{{Action: "quokka"}}}})
	}
	for _, tc := range []struct {
		line string // "\x00" where the text goes
		open func(text string) overlay
	}{
		{tr.T("Only the chosen one goes to “%s”", "\x00"), func(s string) overlay {
			return &pickerOverlay{app: long(s), done: func(*mediaItem) {}}
		}},
		{tr.T("“%s” shares %s", "\x00", tr.T("a piece of text")), func(s string) overlay {
			return &shareOverlay{from: long(s), what: tr.T("a piece of text"), targets: []*App{a}, done: func(*App) {}}
		}},
		{tr.T("“%s” asks to %s", a.M.Name, "\x00"), func(s string) overlay {
			c.invokeIntent(a, "", ui.IntentArgs{Action: "quokka", What: s}, func(any, error) {})
			o, ok := overlayOf[*shareOverlay](c)
			if !ok {
				return nil
			}
			c.popOverlay(o)
			return o
		}},
	} {
		label, end, _ := strings.Cut(tc.line, "\x00")
		text := quotedFill(label, end, w)
		o := tc.open(text)
		if o == nil {
			t.Fatalf("%q: no picker", tc.line)
		}
		can := cv.New(c.cfg.W, c.cfg.H, cv.Style{})
		o.render(c, can)
		checkWrapsWhole(t, can.Plain(), label, text, end)
		if f := o.frame(c); !quotesText(f, text) {
			t.Errorf("%q: the frame's lines %q, quotes %+v, want them to say where it is", text, f.Lines, f.Quotes)
		}
	}
}

// The chooser of the app that opens a page's link names the page whole:
// too wide for a line, its line wraps before the system's words; before,
// it was cut at the screen's edge. The frame tells the pixel renderers
// where the page's name is.
func TestLinkChooserLineWrapsWhole(t *testing.T) {
	s := newLinkShell(t)
	s.c.cfg.W, s.c.cfg.H = 40, 24
	s.c.apps = append(s.c.apps, &App{M: &Manifest{ID: "com.example.bank", Name: "Bank", Links: []string{"examplepay:"}}, running: true, ready: true, out: make(chan outbound, 64)})
	label, end, _ := strings.Cut(tr.T("%s wants to open a link", tr.T("“%s” › %s", s.page.M.Name, "\x00")), "\x00")
	var page, text string
	for k := 1; k < 64 && cv.StringWidth(label+text+end) < s.c.cfg.W; k++ {
		page = "https://" + strings.Repeat("q", k) + ".example/"
		text = webPageName(pageOrigin(page))
	}
	s.moved(page)
	s.c.setForeground(s.page)
	s.blocked("examplepay:y")
	o, ok := overlayOf[*shareOverlay](s.c)
	if !ok {
		t.Fatalf("no chooser: %+v", s.c.overlays)
	}
	can := cv.New(s.c.cfg.W, s.c.cfg.H, cv.Style{})
	o.render(s.c, can)
	checkWrapsWhole(t, can.Plain(), label, text, end)
	if f := o.frame(s.c); !quotesText(f, text) {
		t.Errorf("%q: the frame's lines %q, quotes %+v, want them to say where it is", text, f.Lines, f.Quotes)
	}
}

// The NFC reader sheet's line naming the app wraps before the system's
// words where it is too wide, the name whole; before, it was cut at the
// sheet's edge. The frame tells the pixel renderers where the name is.
func TestNFCReaderLineWrapsWhole(t *testing.T) {
	c := textCore(t)
	for _, kept := range []bool{false, true} {
		line := tr.T("For “%s”", "\x00")
		if kept {
			line = tr.T("“%s” is reading it", "\x00")
		}
		label, end, _ := strings.Cut(line, "\x00")
		name := quotedFill(label, end, c.cfg.W-8) // the sheet's text column (readerOverlay.render)
		o := &readerOverlay{app: &App{M: &Manifest{ID: "com.test.long", Name: name}}, kept: kept}
		can := cv.New(c.cfg.W, c.cfg.H, cv.Style{})
		o.render(c, can)
		checkWrapsWhole(t, can.Plain(), label, name, end)
		if f := o.frame(c); !quotesText(f, name) {
			t.Errorf("%q: the frame's lines %q, quotes %+v, want them to say where it is", name, f.Lines, f.Quotes)
		}
	}
}
