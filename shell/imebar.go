package shell

import (
	"fmt"
	"sync/atomic"
	"unicode"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// The input method is system UI like the trusted dialogs: keys reach it before
// any app, and apps only receive committed text. Secret fields bypass it.

func (c *Core) SetKeypad(k string) {
	c.ime.SetKeypad(ime.Keypad(k))
	c.keypad.own, c.keypad.full = "", false
}

// SetIMEMode sets the mode as the user does, with the focused field the
// input method's already: after the English an address field forces, not
// before it, which the field's first frame or key would put back.
func (c *Core) SetIMEMode(m string) {
	c.imeTarget()
	c.ime.SetMode(ime.Mode(m))
}

// imeTarget returns the focused text input that the IME may compose into.
func (c *Core) imeTarget() (*View, *ui.Node) {
	if len(c.overlays) > 0 {
		return nil, nil
	}
	v := c.current().top()
	if v == nil {
		return nil, nil
	}
	n := v.focused()
	if n == nil {
		return nil, nil
	}
	field := 0
	switch {
	case n.Kind == ui.KindWeb:
		wv, ok := c.webField(v, n)
		if !ok {
			return nil, nil
		}
		field = wv.field
	case n.Kind != ui.KindInput || n.Secret || numericField(n.Keyboard):
		return nil, nil
	}
	owner := fieldOwner(v, n, field)
	if c.keypad.full {
		// The full keyboard's keys are the field's as soon as it has focus,
		// before the status bar (inputMode) says which the input method has:
		// a frame switches them only after its status bar.
		c.keypadLayout()
	}
	if c.imeOwner != owner {
		c.ime.Preload()
		c.ime.Cancel()
		c.imeOwner = owner
		// A field-forced mode (email or url -> English) lasts only while that
		// field has focus.
		if c.imeSaved != "" {
			c.ime.SetMode(c.imeSaved)
			c.imeSaved = ""
		}
		if c.addressField(v, n) && c.ime.Mode() != ime.En {
			c.imeSaved = c.ime.Mode()
			c.ime.SetMode(ime.En)
		}
	}
	return v, n
}

// addressField: field n of v (a page's focused field in web node n)
// takes an e-mail or web address.
func (c *Core) addressField(v *View, n *ui.Node) bool {
	keyboard := n.Keyboard
	if n.Kind == ui.KindWeb {
		wv, ok := c.webField(v, n)
		if !ok {
			return false
		}
		keyboard = wv.edit
	}
	return keyboard == ui.KeyboardEmail || keyboard == ui.KeyboardURL
}

// keyPick names a tap on a candidate (Key.pick): no key of a keypad's.
const keyPick = "imepick"

// imeCell is an item of a candidate row as the renderer drew it: the row,
// from the top, and the item in it.
type imeCell struct{ row, item int }

var imeKeyNames = map[string]string{
	KeyBackspace: "backspace", KeyEnter: "enter", KeyEsc: "esc", KeyLeft: "left",
	KeyRight: "right", KeyUp: "up", KeyDown: "down", KeyIME: "ime", KeySym: "sym",
}

// imeKey routes a key through the IME; false means normal handling applies.
func (c *Core) imeKey(k Key) bool {
	v, n := c.imeTarget()
	if n == nil {
		return false
	}
	insert := func(s string) { v.insertText(n.ID, s) }
	address := c.addressField(v, n)
	defer c.openSymbolsIfWanted(v, n)
	if k.pick != nil {
		_, text := c.ime.Handle(ime.Key{Name: "pick", Row: k.pick.row, Item: k.pick.item, Before: v.textBefore(n), Address: address})
		insert(text)
		return true
	}
	if k.Name == KeyRunes {
		capsOff := c.capsOff
		c.capsOff = false
		if n.Kind == ui.KindInput && !c.ime.Composing() {
			if _, _, sel := v.edit(n.ID).selection(); sel {
				v.deleteText(n.ID, -1, false)
			}
		}
		if k.Literal {
			insert(c.flushIME(v, n))
			insert(string(k.Runes))
			return true
		}
		if k.Chr > 0 {
			insert(c.flushIME(v, n))
			if c.typeChr(v, n, k) {
				return true
			}
		}
		for i, r := range k.Runes {
			if r > 127 {
				insert(c.flushIME(v, n))
				insert(string(r))
				continue
			}
			if unicode.IsLetter(r) {
				switch {
				case i == 0 && capsOff:
					r = unicode.ToLower(r)
				case c.autoCap(v, n):
					r = unicode.ToUpper(r)
				}
			}
			handled, text := c.ime.Handle(ime.Key{Name: "rune", Rune: r, Long: k.Long, Before: v.textBefore(n), Address: address})
			insert(text)
			if !handled {
				insert(string(r))
			}
		}
		return true
	}
	name, ok := imeKeyNames[k.Name]
	if !ok {
		return false
	}
	if k.Ctrl {
		// A word at a time is the field's (editKey), not the candidates':
		// the input method takes it as a key it has no use for, so it does
		// nothing while a word is being composed (as Fn + ← → do), and the
		// suggestions after a commit close and let it by.
		name = "ctrl+" + name
	}
	handled, text := c.ime.Handle(ime.Key{Name: name, Before: v.textBefore(n), Address: address})
	insert(text)
	return handled
}

// flushIME ends a composition for text that does not go through the input
// method (an accented letter): what it had goes in first, as committed, each
// part as OK takes its highlighted candidate (a pinyin phrase matched in
// parts leaves the rest composing after the first).
func (c *Core) flushIME(v *View, n *ui.Node) string {
	text := ""
	for range maxFlushCommits {
		if !c.ime.Composing() {
			break
		}
		_, s := c.ime.Handle(ime.Key{Name: "enter", Before: v.textBefore(n) + text})
		text += s
	}
	c.ime.Cancel()
	return text
}

// maxFlushCommits bounds flushIME's commits; each takes at least a syllable,
// or turns the 9-key pad's spelling row into its choice.
const maxFlushCommits = 64

// commitIME puts what the focused field is composing into it before a soft
// key, the options menu or a tap elsewhere acts on the page, or a finger's
// tap reaches a web page (webNodeKey), or a drag the page takes
// (webFingerTakes): the action reads the field's text, and the
// composition would be lost with the field's focus. A page's field
// gets it after the text the page last said it holds, as with a key
// (webEditKey): its script may have changed it since.
func (c *Core) commitIME() {
	v, n := c.imeTarget()
	if n == nil || !c.imeComposing(v, n) {
		return
	}
	if wv, ok := c.webField(v, n); ok {
		v.inputs[n.ID] = wv.value
	}
	v.insertText(n.ID, c.flushIME(v, n))
	c.webPushValue(v, n)
}

// autoCap: the next letter typed into field n is a capital, as in Nokia's
// sentence case (Abc): on a keyboard in English, at the start of the field
// or of a sentence (after . ! ?), not in an email or web address. The
// 9-key pad's Abc mode does this in the input method.
func (c *Core) autoCap(v *View, n *ui.Node) bool {
	return c.ime.Keypad() == ime.QWERTY && c.ime.Mode() == ime.En && !c.ime.Composing() && n.Kind == ui.KindInput &&
		n.Keyboard != "email" && n.Keyboard != "url" && ime.SentenceStart(v.textBefore(n))
}

// shiftKey takes Shift's new mode from the renderer. Tapped where a capital
// is due anyway (autoCap), it makes the next letter small instead, as
// Shift steps Abc to abc on Nokia's phones; tapped twice it locks capitals.
func (c *Core) shiftKey(mode string) {
	switch mode {
	case fnOnce:
		v, n := c.imeTarget()
		c.capsOff = n != nil && c.autoCap(v, n)
	case fnLock:
		c.capsOff = false
	case "":
		if c.shiftMode == fnLock {
			c.capsOff = false
		}
	}
	c.shiftMode = mode
}

// imeTick commits a pending multi-tap letter after its timeout; a page's
// field gets it after the text the page last said it holds, as with
// commitIME.
func (c *Core) imeTick() {
	if v, n := c.imeTarget(); n != nil {
		if t := c.ime.Tick(); t != "" {
			if wv, ok := c.webField(v, n); ok {
				v.inputs[n.ID] = wv.value
			}
			v.insertText(n.ID, t)
			c.webPushValue(v, n)
		}
	}
}

func (c *Core) imeComposing(v *View, n *ui.Node) bool {
	return c.ime.Composing() && c.imeOwns(v, n)
}

// imeAssocPicks: the association row is up under field n of v and OK takes
// its highlighted word instead of doing the field's action: on the 9-key
// pad at once (S60's way, 16 §2), on a keyboard after ← or →.
func (c *Core) imeAssocPicks(v *View, n *ui.Node) bool {
	rows := c.ime.Rows()
	return !c.ime.Composing() && c.ime.Active() && len(rows) > 0 && rows[len(rows)-1].Active && c.imeOwns(v, n)
}

func (c *Core) imeOwns(v *View, n *ui.Node) bool {
	field := 0
	if wv, ok := c.webField(v, n); ok {
		field = wv.field
	}
	return c.imeOwner == fieldOwner(v, n, field)
}

// viewSerials numbers the pages (View.serial).
var viewSerials atomic.Uint64

// fieldOwner names field n of page v (field: a web page's field in web
// node n) for the input method and the on-screen keypad, which start
// afresh on another field: by the page's serial, not its address, which
// a page opened after it went may get.
func fieldOwner(v *View, n *ui.Node, field int) string {
	return fmt.Sprintf("%d/%s/%d", v.serial, n.ID, field)
}

func (c *Core) drawIME(can *cv.Canvas) {
	if _, n := c.imeTarget(); n == nil || !c.ime.Active() {
		return
	}
	rows := c.ime.Rows()
	W, H := c.cfg.W, c.cfg.H
	y0 := H - 1 - len(rows)
	for i, r := range rows {
		y := y0 + i
		base := st(colFG, colMenu)
		can.Fill(0, y, W, 1, base)
		labels := make([]string, len(r.Items))
		ws := make([]int, len(r.Items))
		for j, item := range r.Items {
			labels[j] = item
			if r.Numbered {
				labels[j] = fmt.Sprintf("%d%s", j+1, item)
			}
			ws[j] = cv.StringWidth(labels[j])
		}
		start, end := imeSpan(ws, r.Sel, W-2)
		if start > 0 {
			can.Text(0, y, "‹", st(colDim, colMenu), 1)
		}
		x := 1
		for j := start; j < end; j++ {
			s := base
			switch {
			case j == r.Sel && r.Active:
				s = bold(st(colFG, colMenuSel))
			case j == r.Sel:
				s = st(colAccent, colMenu)
			}
			label := cv.Truncate(labels[j], W-2-x)
			w := cv.StringWidth(label)
			can.Text(x, y, label, s, w)
			x += w + 1
		}
		if r.More || end < len(r.Items) {
			can.Text(W-2, y, "›", st(colDim, colMenu), 1)
		}
	}
}

// imeSpan is which of a candidate row's cells, ws columns wide and one
// apart, the bar shows from column 1 to room, start to end: from the
// first, those that fit. Where the one at sel is not among them, the row
// is cut at its start (‹ in column 0) as little as shows it, so the
// highlighted candidate is always on the bar, Nokia's way; one wider than
// the bar shows alone.
func imeSpan(ws []int, sel, room int) (start, end int) {
	fit := func(from int) int {
		x, i := 1, from
		for ; i < len(ws) && x+ws[i] <= room; i++ {
			x += ws[i] + 1
		}
		return i
	}
	end = fit(0)
	if sel < end || sel >= len(ws) {
		return 0, end
	}
	start = sel
	for k := 1; k < sel; k++ {
		if fit(k) > sel {
			start = k
			break
		}
	}
	return start, max(fit(start), start+1)
}
