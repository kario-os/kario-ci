package shell

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// overlayRows is the text screen of the overlays up, row by row.
func overlayRows(c *Core) []string {
	can := cv.New(c.cfg.W, c.cfg.H, cv.Style{})
	for _, o := range c.overlays {
		o.render(c, can)
	}
	return strings.Split(can.Plain(), "\n")
}

// rowCells is a row of overlayRows a rune a column, the right half of a
// wide glyph a 0, at least w long.
func rowCells(row string, w int) []rune {
	var cells []rune
	for _, r := range row {
		cells = append(cells, r)
		if cv.RuneWidth(r) == 2 {
			cells = append(cells, 0)
		}
	}
	for len(cells) < w {
		cells = append(cells, ' ')
	}
	return cells
}

// stillLocked is the anti-theft lock's note when the account still holds
// the phone.
func stillLocked() string {
	return tr.T("Still locked to %s: send a code there, or remove the phone on the account's page", "l***t@kario.test")
}

// On a screen too short for it, a system dialog's body (the anti-theft
// lock still locked, a payment a finger confirms on a phone without a
// TEE, a Bluetooth code's) shows its first rows with a bar inside the
// box's right edge, its thumb at the top; ↓ scrolls it a row a press, the
// first at once though the dialog has only just come up, until its last
// row shows, the thumb at the bottom, every row of its paragraphs reached;
// ↓ then is the dialog's again, and ↑ goes back. All but the body's rows
// stay as they were. A digit typed goes into the code wherever the body
// is scrolled, and the scroll stays; the dialog's own answer (Back, OK)
// is as ever. Where the body fits it is drawn as before, with no bar, and
// ↓ is the dialog's. Before, the rows past its room were drawn over the
// note and the footer.
func TestDialogBodyTooTallScrollsWithTheArrowKeys(t *testing.T) {
	// The anti-theft lock's body fits 24 rows in the default language (the
	// last check); in Spanish it does not.
	t.Setenv("PHONE_LANG", "")
	c := textCore(t)
	c.theft.rec = &theftRecord{Email: "l***t@kario.test"}
	var cancelled bool
	var sent string
	theft := &theftOverlay{note: stillLocked()}
	theftLines, _, _ := theft.lines(c)
	pay := &authOverlay{app: c.appByID("com.test.a"), prompt: "Pay 36.00", bio: true, bioAsk: c.fingerTouchText(), bioStore: c.keyStoreText(),
		started: time.Now(), cancel: func() { cancelled = true }, submit: func(string) {}}
	code := newCodeOverlay("Kario Buds", "", func(s string) { sent = s })
	_, codeLines := code.lines()
	if pay.bioStore == "" {
		t.Fatal("no word on the key store without a TEE")
	}
	for _, tc := range []struct {
		name   string
		o      overlay
		top    int
		paras  []string
		typed  func() string
		answer func() error
	}{
		{"the anti-theft lock", theft, 4, theftLines, func() string { return theft.digits }, func() error {
			c.Key(Named(KeyBackspace))
			if theft.digits != "" {
				return fmt.Errorf("Backspace left %q", theft.digits)
			}
			return nil
		}},
		{"a payment", pay, 3, append([]string{pay.prompt}, pay.bioLines()...), func() string { return pay.pin }, func() error {
			c.Key(Named(KeyEsc))
			if !cancelled {
				return fmt.Errorf("Back did not cancel it")
			}
			return nil
		}},
		{"a Bluetooth code", code, 4, codeLines, func() string { return code.code }, func() error {
			c.Key(Named(KeyEnter))
			if sent != "4" {
				return fmt.Errorf("OK sent %q", sent)
			}
			return nil
		}},
	} {
		c.cfg.H = 16
		W := c.cfg.W
		c.pushOverlay(tc.o)
		first := overlayRows(c)
		s := &c.dialogScroll
		lines, shown := s.text.Lines, s.text.Shown
		if s.o != tc.o || shown < 1 || shown >= lines {
			t.Fatalf("%s: %d of %d rows show:\n%s", tc.name, shown, lines, strings.Join(first, "\n"))
		}
		body := make([]string, lines)
		for at := 0; ; at++ {
			rows := overlayRows(c)
			for i, row := range rows {
				if i >= tc.top && i < tc.top+shown {
					continue
				}
				if row != first[i] {
					t.Fatalf("%s scrolled %d: row %d is %q, not %q as at the top", tc.name, at, i, row, first[i])
				}
			}
			pos := int(float64(at) / float64(lines-shown) * float64(shown-1))
			for i := range shown {
				r := rowCells(rows[tc.top+i], W)
				bar := r[W-2]
				if i == pos && bar != '┃' || i != pos && bar != '│' {
					t.Fatalf("%s scrolled %d: %q at the end of row %d, the more-sign's thumb at %d:\n%s", tc.name, at, bar, tc.top+i, pos, strings.Join(rows, "\n"))
				}
				text := strings.TrimSpace(strings.ReplaceAll(string(r[1:W-2]), "\x00", ""))
				if body[at+i] != "" && body[at+i] != text {
					t.Fatalf("%s scrolled %d: row %d of the body is %q, before %q", tc.name, at, at+i, text, body[at+i])
				}
				body[at+i] = text
			}
			if at == lines-shown {
				break
			}
			c.Key(Named(KeyDown))
			if s.at != at+1 {
				t.Fatalf("%s scrolled %d: ↓ took it to %d", tc.name, at, s.at)
			}
		}
		// Rows wrap Chinese with no space between them, English at one.
		read := strings.Join(strings.Fields(strings.Join(body, "")), "")
		for _, p := range tc.paras {
			if !strings.Contains(read, strings.Join(strings.Fields(p), "")) {
				t.Errorf("%s: %q not read whole, scrolled to the end:\n%s", tc.name, p, strings.Join(body, "\n"))
			}
		}
		c.Key(Named(KeyDown))
		if s.at != lines-shown {
			t.Fatalf("%s: ↓ at the end took it to %d", tc.name, s.at)
		}
		c.overlayShown[tc.o] = time.Now().Add(-time.Second)
		c.Key(Runes("4"))
		if got := tc.typed(); got != "4" || s.at != lines-shown {
			t.Fatalf("%s: 4 typed at the end: %q, scrolled %d", tc.name, got, s.at)
		}
		c.Key(Named(KeyUp))
		if s.at != lines-shown-1 {
			t.Fatalf("%s: ↑ at the end took it to %d", tc.name, s.at)
		}
		menu := &menuOverlay{entries: []menuEntry{{label: "Settings"}}}
		c.pushOverlay(menu)
		overlayRows(c)
		c.popOverlay(menu)
		if rows := overlayRows(c); s.at != 0 || strings.Join(rows[tc.top:tc.top+shown], "\n") != strings.Join(first[tc.top:tc.top+shown], "\n") {
			t.Fatalf("%s: uncovered, scrolled %d:\n%s", tc.name, s.at, strings.Join(rows, "\n"))
		}
		c.overlayShown[tc.o] = time.Now().Add(-time.Second)
		if err := tc.answer(); err != nil {
			t.Fatalf("%s, scrolled: %v", tc.name, err)
		}
		if c.topOverlay() == tc.o {
			c.popOverlay(tc.o)
		}
		if s.o != nil {
			t.Fatalf("%s: its scroll stays with it gone", tc.name)
		}
	}

	c.cfg.H = 24
	theft = &theftOverlay{note: stillLocked()}
	c.pushOverlay(theft)
	before := overlayRows(c)
	c.Key(Named(KeyDown))
	if after := overlayRows(c); c.dialogScroll.at != 0 || strings.Join(after, "\n") != strings.Join(before, "\n") ||
		strings.ContainsAny(strings.Join(after, ""), "┃│") {
		t.Fatalf("a body that fits moved or has a bar:\n%s", strings.Join(after, "\n"))
	}
}

// With a pixel renderer that draws "scrolled", a dialog's frame says how
// far its body is scrolled, from 0, and ↑ and ↓ go by the renderer's word
// on the frames of this dialog: before it, or with only its word on an
// earlier frame (another dialog's), they are the dialog's own; once it
// says the body has 9 lines, 3 showing, ↓ scrolls it, the first press at
// once though the dialog has just come up, to 6 at most, then is the
// dialog's again; a digit goes into the code and the scroll stays; a word
// that the body shows whole puts it back at 0. A permission dialog whose
// body shows whole moves its choice with ↓ as ever. A menu's frame has no
// "scrolled". A renderer without "scrolled" gets none, and its word is
// not taken.
func TestDialogScrollGoesByThePixelRenderersWord(t *testing.T) {
	dev, _ := DeviceByID("bar-qwerty")
	for _, features := range [][]string{{"scrolled"}, nil} {
		r := newTouchRig(t, features...)
		c := r.c
		what := fmt.Sprintf("features %q", features)
		say := func(n int, lines, shown int) {
			t.Helper()
			if _, err := fmt.Fprintf(r.out, `{"t":"layout","n":%d,"dialog":{"lines":%d,"shown":%d}}`+"\n", n, lines, shown); err != nil {
				t.Fatal(err)
			}
			r.idle()
		}
		onLoop := func(f func()) { _ = c.onLoop(func() error { f(); return nil }) }
		frame := func() (f *FrameOverlay) {
			onLoop(func() { f = c.Frame(dev).Overlay })
			return f
		}
		scrolled := func() int {
			t.Helper()
			var at int
			var f *FrameOverlay
			onLoop(func() { f, at = c.Frame(dev).Overlay, c.dialogScroll.at })
			switch {
			case f == nil:
				t.Fatalf("%s: no overlay in the frame", what)
			case features == nil && f.Scrolled != nil:
				t.Fatalf("%s: the frame says it is scrolled %d", what, *f.Scrolled)
			case features == nil:
				return at
			case f.Scrolled == nil:
				t.Fatalf("%s: the frame does not say how far its body is scrolled", what)
			}
			return *f.Scrolled
		}
		push := func() (n int) {
			onLoop(func() {
				_ = c.gui.Push()
				n = c.gui.frames
			})
			return n
		}
		press := func(k Key) { onLoop(func() { c.Key(k) }) }
		theft := &theftOverlay{}
		onLoop(func() {
			c.theft.rec = &theftRecord{Email: "l***t@kario.test"}
			c.pushOverlay(theft)
		})
		n := push()
		if got := scrolled(); got != 0 {
			t.Fatalf("%s: a dialog just up scrolled %d", what, got)
		}
		say(n-1, 9, 3)
		press(Named(KeyDown))
		if got := scrolled(); got != 0 {
			t.Fatalf("%s: ↓ by the word on frame %d, before the dialog's %d: scrolled %d", what, n-1, n, got)
		}
		say(n, 9, 3)
		want := 0
		for range 7 {
			press(Named(KeyDown))
			if features != nil {
				want = min(want+1, 6)
			}
			if got := scrolled(); got != want {
				t.Fatalf("%s: ↓ scrolled it to %d, not %d", what, got, want)
			}
		}
		onLoop(func() { c.overlayShown[theft] = time.Now().Add(-time.Second) })
		press(Runes("4"))
		var digits string
		onLoop(func() { digits = theft.digits })
		if got := scrolled(); digits != "4" || got != want {
			t.Fatalf("%s: 4 typed: %q, scrolled %d", what, digits, got)
		}
		say(push(), 9, 9)
		if got := scrolled(); got != 0 {
			t.Fatalf("%s: the body shows whole, scrolled %d", what, got)
		}
		perm := &permOverlay{app: r.a, perms: []string{ui.PermCamera}, yes: true, decide: func(bool) {}}
		onLoop(func() {
			c.popOverlay(theft)
			c.pushOverlay(perm)
		})
		say(push(), 2, 2)
		press(Named(KeyDown))
		var allow bool
		onLoop(func() { allow = perm.yes })
		if got := scrolled(); allow || got != 0 {
			t.Fatalf("%s: ↓ on a permission dialog that fits: allow %v, scrolled %d", what, allow, got)
		}
		menu := &menuOverlay{entries: []menuEntry{{label: "Settings"}}}
		onLoop(func() { c.pushOverlay(menu) })
		if f := frame(); f == nil || f.Kind != "menu" || f.Scrolled != nil {
			t.Fatalf("%s: a menu's frame %+v", what, f)
		}
	}
}

// On phone-paint as built here, the anti-theft lock still locked at Large
// text's larger step on bar-qwerty (its note and footer leave its body a
// line or two): phone-paint says its body has more lines than show, and
// the selftest's ↓ scrolls it a line a press to its end, each frame
// saying how far, then no further; ↑ goes back. At the standard size the
// body shows whole, and phone-paint's word puts it back at the top.
// Before, phone-paint gave way, the body's last paragraphs never shown.
func TestDialogBodyScrollsOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	form := ui.Screen{ID: "form", Title: "Form", Body: []ui.Node{{Kind: ui.KindText, Text: "Form"}}}
	r, step, _ := appStepsOn(t, "bar-qwerty", form, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	c := r.C
	if !r.GUI.info.Has("scrolled") {
		t.Fatalf("phone-paint does not declare scrolled: %s", strings.Join(r.GUI.info.Features, " "))
	}
	step("setting", ui.SettingLargeText+" 2")
	c.theft.rec = &theftRecord{Email: "l***t@kario.test"}
	c.pushOverlay(&theftOverlay{note: stillLocked(), bad: true})
	s := &c.dialogScroll
	laid := func(what string) LayoutDialog {
		t.Helper()
		r.drawNow()
		if _, ok := r.waitFor(func(string) bool { return s.laidOf >= r.GUI.frames }, 30000); !ok {
			t.Fatalf("%s: phone-paint said nothing of the body of frame %d (its word is of %d)", what, r.GUI.frames, s.laidOf)
		}
		return s.laid
	}
	sent := func() int {
		t.Helper()
		r.drawNow()
		var f Frame
		if err := json.Unmarshal(r.GUI.last, &f); err != nil || f.Overlay == nil || f.Overlay.Scrolled == nil {
			t.Fatalf("the frame sent: %v, its overlay %+v", err, f.Overlay)
		}
		return *f.Overlay.Scrolled
	}
	d := laid("at the larger step")
	if d.Shown < 1 || d.Shown >= d.Lines {
		t.Fatalf("at the larger step %d of the body's %d lines show", d.Shown, d.Lines)
	}
	most := d.Lines - d.Shown
	for k := 1; k <= most+1; k++ {
		step("key", "down")
		if got := sent(); got != min(k, most) {
			t.Fatalf("↓ %d times: scrolled %d, its most %d", k, got, most)
		}
	}
	step("key", "up")
	if got := sent(); got != most-1 {
		t.Fatalf("↑ at the end: scrolled %d, not %d", got, most-1)
	}
	step("setting", ui.SettingLargeText+" 0")
	if d := laid("at the standard size"); d.Shown != d.Lines {
		t.Fatalf("at the standard size %d of the body's %d lines show", d.Shown, d.Lines)
	}
	if got := sent(); got != 0 {
		t.Fatalf("the body whole: scrolled %d", got)
	}
}
