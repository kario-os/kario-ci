package shell

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// The on-screen keypad (10-keyboard-interaction-model.md §2.1): on a phone
// whose SKU has a touchscreen and that has no keys that type, the keypad
// the Shell draws under a field with the focus. Its keys are pressed as a
// keypad's or a keyboard's own would be: the input method, multi-tap and
// the fields take them as they are.

// The keypad's layouts. A text field, an e-mail or web address and a
// password get the full keyboard (qwertyRows); a number field the 9-key
// pad's digits, a phone number's with * and # (0 held is +), a date's or a
// time's with ↓ ↑, which step the part being edited. Where the user
// prefers the 9-key pad (soft_keypad_t9) text gets the 9-key pad, an
// address the same under a row of addressKeys, a password the digits (as
// the 9-key pad types digits into one). What a number or phone field
// takes besides (its Accept) gets keys of its own: a number's beside 0
// where a phone number's * and # are, the rest in a row above.
const (
	keypadText     = "text"
	keypadAddress  = "address"
	keypadDigits   = "digits"
	keypadPhone    = "phone"
	keypadDate     = "date"
	keypadQwerty   = "qwerty"
	keypadEmail    = "email"
	keypadURL      = "url"
	keypadPassword = "password"
)

// qwertyLayout: layout is the full keyboard's.
func qwertyLayout(layout string) bool {
	return layout == keypadQwerty || layout == keypadEmail || layout == keypadURL || layout == keypadPassword
}

// addressKeys type themselves, each in one press: what the 9-key pad has
// only behind 1 or the symbol table.
var addressKeys = []string{"@", ".", "-", "_", ".com"}

// maxAccept: the characters of a field's Accept past these get no key.
const maxAccept = 4

// The full keyboard's pages, top row first: the letters, the second row
// half a key in as on a keyboard; the digits with the marks a keyboard
// has behind Shift (the others are in the symbol table).
var (
	qwertyLetters = []string{"qwertyuiop", "asdfghjkl", "zxcvbnm"}
	qwertyMarks   = []string{"1234567890", "@#$_&-+()/", `*"':;!?`}
)

// The full keyboard's keys that type nothing themselves: Shift, the page
// of digits and marks and back to the letters, and the space bar's id
// (an id is one word).
const (
	keyShift   = "shift"
	keyMarks   = "marks"
	keyLetters = "letters"
	keySpace   = "space"
)

// softKeypad is the keypad's state.
type softKeypad struct {
	// hidden is the field Back put the keypad away for (keypadField's
	// owner): it stays away until the field is tapped or the focus leaves.
	hidden string
	// shown is the layout last drawn, to log when it changes.
	shown string
	// sim, none: a selftest stands in for a SKU with a touchscreen, or
	// for one without (SetTouchSKU, SetNoTouchSKU).
	sim, none bool
	// field is the field the keyboard is for (focusedKeypad's owner);
	// marks: its page of digits and marks shows, not the letters.
	field string
	marks bool
	// own is the phone's own keypad while the input method has the full
	// keyboard's instead (keypadIME), "" when it has the phone's.
	own ime.Keypad
	// full: the key typed last was a full keyboard's beside the phone's
	// own 9-key pad (Key.Full, typedOn).
	full bool
	// chr is the key last held, chrs how many times in a row: its
	// variants in turn, as a keyboard's key with Chr held.
	chr  string
	chrs int
	// erase: Backspace held (keypadDown); now: the clock its repeats go
	// by (nil: time.Now).
	erase keypadErase
	now   func() time.Time
}

// keypadErase is Backspace held: touch n came down on it at at, which
// pressed it, and it repeats at next (zero: no more); presses counts the
// Backspaces, words those that deleted a word.
type keypadErase struct {
	n              int
	at, next       time.Time
	presses, words int
	timer          *time.Timer
}

// keypadField is the field the keypad would type into: the focused input
// or web page field of the page on top with nothing over it, its layout
// and a name for it; "" when there is none or it would not take the keys.
func (c *Core) keypadField() (layout, owner string) {
	if len(c.overlays) > 0 || c.keylock || c.sensedCall() {
		return "", ""
	}
	return c.focusedKeypad()
}

// focusedKeypad is keypadField's field and layout, whatever is over the
// page; none for a text field where the 9-key pad is preferred and the
// input method is a keyboard's.
func (c *Core) focusedKeypad() (layout, owner string) {
	a := c.current()
	if a == nil {
		return "", ""
	}
	v := a.top()
	if v == nil {
		return "", ""
	}
	n := v.focused()
	if n == nil {
		return "", ""
	}
	field, keyboard := 0, n.Keyboard
	switch {
	case n.Kind == ui.KindWeb:
		wv := c.webviews[webKey(a, v, n)]
		if wv == nil || wv.edit == "" {
			return "", ""
		}
		field, keyboard = wv.field, wv.edit
		layout = map[string]string{"password": keypadPassword, "number": keypadDigits, "tel": keypadPhone}[wv.edit]
	case n.Kind != ui.KindInput:
		return "", ""
	case dateField(n.Keyboard):
		layout = keypadDate
	case n.Keyboard == ui.KeyboardPhone:
		layout = keypadPhone
	case n.Keyboard == ui.KeyboardNumber:
		layout = keypadDigits
	case n.Secret:
		layout = keypadPassword
	}
	t9 := c.settings.SoftKeypadT9
	switch {
	case layout == keypadPassword && t9:
		layout = keypadDigits
	case layout != "":
	case t9 && c.ownKeypad() != ime.T9Pad:
		return "", ""
	case t9 && c.addressField(v, n):
		layout = keypadAddress
	case t9:
		layout = keypadText
	case keyboard == ui.KeyboardURL:
		layout = keypadURL
	case keyboard == ui.KeyboardEmail:
		layout = keypadEmail
	default:
		layout = keypadQwerty
	}
	return layout, fieldOwner(v, n, field)
}

// accepted are the keys layout gets for what the focused field takes
// besides (its Accept): a number's or a password's, a phone number's but
// for its * # +; each character once, the first maxAccept that are not a
// digit, a space or a control.
func (c *Core) accepted(layout string) []string {
	if layout != keypadDigits && layout != keypadPhone {
		return nil
	}
	a := c.current()
	if a == nil || a.top() == nil {
		return nil
	}
	n := a.top().focused()
	if n == nil || n.Kind != ui.KindInput {
		return nil
	}
	var keys []string
	for _, r := range n.Accept {
		switch k := string(r); {
		case len(keys) == maxAccept:
			return keys
		case unicode.IsDigit(r) || unicode.IsSpace(r) || !unicode.IsGraphic(r) || slices.Contains(keys, k):
		case layout == keypadPhone && strings.ContainsRune("*#+", r):
		default:
			keys = append(keys, k)
		}
	}
	return keys
}

// typeless: the phone has no keys that type, only a touchscreen and
// buttons; a keyboard with an OK key that is connected (a Bluetooth one)
// types, and puts the keypad away.
func (c *Core) typeless() bool {
	in := c.inputs
	return in.sim || in.n > 0 && in.kbd == 0
}

// touchSKU: the SKU's display has a touchscreen (sku.json's touch). A
// keyboard phone's has none, so it never shows the keypad, whatever its
// renderer takes or the selftest stands in for with buttons-only.
func (c *Core) touchSKU() bool { return c.keypad.sim || c.cfg.SKU.Touch && !c.keypad.none }

// SetTouchSKU stands in for a SKU with a touchscreen (selftest); false
// goes back to the SKU's own.
func (c *Core) SetTouchSKU(on bool) { c.keypad.sim, c.keypad.none = on, false }

// SetNoTouchSKU stands in for a SKU without a touchscreen (selftest);
// SetTouchSKU(false) goes back to the SKU's own.
func (c *Core) SetNoTouchSKU() { c.keypad.sim, c.keypad.none = false, true }

// keypadLayout is the layout the keypad shows, "" when it is not shown:
// on a SKU with a touchscreen, a typeless phone and a renderer that takes
// touches, for the field with the focus unless Back put it away there.
// The input method has the keys of the keyboard the field gets (shown or
// not); a field of its own starts on the letters.
func (c *Core) keypadLayout() string {
	if !c.touchSKU() || !c.typeless() || c.gui == nil || !c.gui.info.Has("touch") {
		c.keypadIME(c.keyboardLayout())
		return ""
	}
	layout, owner := c.focusedKeypad()
	c.keypadIME(layout)
	if owner != c.keypad.field {
		c.keypad.field, c.keypad.marks = owner, false
		if qwertyLayout(layout) {
			c.shiftKey("")
		}
	}
	if len(c.overlays) > 0 || c.keylock || c.sensedCall() {
		layout, owner = "", ""
	}
	if owner != c.keypad.hidden {
		c.keypad.hidden = ""
	}
	if layout == "" || owner == c.keypad.hidden {
		return ""
	}
	return layout
}

// ownKeypad is the phone's own keypad, whichever the input method has.
func (c *Core) ownKeypad() ime.Keypad {
	if c.keypad.own != "" {
		return c.keypad.own
	}
	return c.ime.Keypad()
}

// keypadEnv is an app's ui.EnvKeypad (appKeypad), none for "".
func (c *Core) keypadEnv() []string {
	k := c.appKeypad()
	c.inputs.keypad = k
	if k == "" {
		return nil
	}
	return []string{ui.EnvKeypad + "=" + k}
}

// keypadIME gives the input method the full keyboard's keys for one of
// its layouts, else the phone's own back; the mode goes along as near as
// the other keypad has one (strokes and multi-tap are the 9-key pad's).
func (c *Core) keypadIME(layout string) {
	own := c.ownKeypad()
	want := own
	if qwertyLayout(layout) {
		want = ime.QWERTY
	}
	if c.ime.Keypad() == want {
		return
	}
	mode, saved := c.ime.Mode(), c.imeSaved
	c.ime.SetKeypad(want)
	if m := keypadMode(mode, want); m != ime.Zh {
		c.ime.SetMode(m)
	}
	if saved != "" {
		c.imeSaved = keypadMode(saved, want)
	}
	c.keypad.own = ""
	if want != own {
		c.keypad.own = own
	}
	c.log.Printf("keypad: the input method takes the %s keys", want)
}

// keyboardLayout is the full keyboard's layout while one beside the
// phone's own 9-key pad typed last (keypad.full) and a field has the
// focus: the input method takes its keys there as on a keyboard phone.
// Elsewhere ("") the phone's own keys' go on, so the menus, hints and
// setup steps of the 9-key pad stay the phone's.
func (c *Core) keyboardLayout() string {
	if !c.keypad.full {
		return ""
	}
	if _, owner := c.focusedKeypad(); owner == "" {
		return ""
	}
	return keypadQwerty
}

// typedOn: k types (a character, the input method's key) on a full
// keyboard beside the phone's own 9-key pad or on the phone's own keys
// (Key.Full); the input method has the keys of the one typed on last.
func (c *Core) typedOn(k Key) {
	if k.Name != KeyRunes && k.Name != KeyIME || !k.Full && !c.keypad.full {
		return
	}
	c.keyboardTyped(k.Full)
}

// keyboardTyped switches the input method to the full keyboard beside the
// phone's 9-key pad (full) or back to the pad. What the other was
// composing goes into the field first, as OK takes it (flushIME), its
// suggestions closing: a word half typed on the pad is not lost when a
// key of the keyboard comes, nor would the keyboard's letters read the
// pad's digits (or the pad's digits pick the keyboard's candidates).
func (c *Core) keyboardTyped(full bool) {
	if full != c.keypad.full {
		c.commitIME()
		c.keypad.full = full
	}
	c.keypadLayout()
}

// keyboardGone: an input device went; the input method goes back to the
// phone's own keys once no keyboard that types is left on USB or
// Bluetooth.
func (c *Core) keyboardGone() {
	if !c.keypad.full {
		return
	}
	for _, d := range c.inputs.byID {
		if d.types && externalBus(d.bus) {
			return
		}
	}
	c.keyboardTyped(false)
}

// keypadMode is input method mode m as keypad k's input method has it.
func keypadMode(m ime.Mode, k ime.Keypad) ime.Mode {
	switch {
	case m == ime.Stroke:
		return ime.Zh
	case k == ime.QWERTY && m != ime.Zh:
		return ime.En
	}
	return m
}

// keypadBack: Back with the keypad on screen puts it away, the field
// keeping the focus; the next Back goes back.
func (c *Core) keypadBack() bool {
	if c.keypadLayout() == "" {
		return false
	}
	_, c.keypad.hidden = c.keypadField()
	return true
}

// keypadRows are a layout's keys, top first: the full keyboard's
// (qwertyRows), or the 9-key pad with the keys beside it that the fields
// need (Backspace, ← →, OK); a gap's id is "". In a text field * says what
// a tap on it does now: it opens the symbol table, or steps to the next
// match or pinyin reading of what is being composed; nothing where it does
// nothing or types * (123). The focused field's accepted keys go left,
// then right of a number's 0, the others from the left of the row above.
func (c *Core) keypadRows(layout string) [][]FrameKey {
	if qwertyLayout(layout) {
		return c.qwertyRows(layout)
	}
	sub := map[string]string{}
	if layout == keypadText || layout == keypadAddress {
		sub = t9Letters(c.ime.Mode())
		sub["#"] = c.ime.Indicator()
		switch c.ime.Star() {
		case ime.StarSymbols:
			sub["*"] = tr.T("Symbols")
		case ime.StarNext:
			sub["*"] = tr.T("Next")
		case ime.StarPinyin:
			sub["*"] = tr.T("Next pinyin")
		}
	}
	if layout == keypadPhone {
		sub["0"] = "+"
	}
	digit := func(d string) FrameKey { return FrameKey{ID: d, Label: d, Sub: sub[d]} }
	fn := func(id, label string) FrameKey { return FrameKey{ID: id, Label: label, Style: "fn"} }
	rows := [][]FrameKey{
		{digit("1"), digit("2"), digit("3"), fn(KeyBackspace, "⌫")},
		{digit("4"), digit("5"), digit("6"), fn(KeyLeft, "←")},
		{digit("7"), digit("8"), digit("9"), fn(KeyRight, "→")},
		{digit("*"), digit("0"), digit("#"), {ID: KeyEnter, Label: tr.T("OK"), Style: "ok"}},
	}
	extra := c.accepted(layout)
	switch layout {
	case keypadAddress:
		var top []FrameKey
		for _, k := range addressKeys {
			top = append(top, FrameKey{ID: k, Label: k})
		}
		rows = append([][]FrameKey{top}, rows...)
	case keypadDigits:
		rows[3][0], rows[3][2] = FrameKey{}, FrameKey{}
		for i := 0; i < 2 && len(extra) > 0; i++ {
			rows[3][2*i], extra = FrameKey{ID: extra[0], Label: extra[0]}, extra[1:]
		}
	case keypadDate:
		rows[3][0], rows[3][2] = fn(KeyDown, "↓"), fn(KeyUp, "↑")
	}
	if len(extra) > 0 {
		top := make([]FrameKey, max(len(rows[0]), len(extra)))
		for i, k := range extra {
			top[i] = FrameKey{ID: k, Label: k}
		}
		rows = append([][]FrameKey{top}, rows...)
	}
	return rows
}

// qwertyRows are the full keyboard, ten keys wide: its page's three rows,
// Shift (on the digits' page the symbol table) and Backspace beside the
// last, then the other page's key, the layout's own keys (in text the
// input method's mode and a comma, in an e-mail address @ and _, in a web
// address / and .com), ← and → about the space bar, the full stop and OK.
// A letter shows what it types now: a capital after Shift, or where one
// is due.
func (c *Core) qwertyRows(layout string) [][]FrameKey {
	caps := c.keypadCaps()
	key := func(s string) FrameKey {
		if caps {
			return FrameKey{ID: s, Label: strings.ToUpper(s)}
		}
		return FrameKey{ID: s, Label: s}
	}
	fn := func(id, label string, w float64) FrameKey { return FrameKey{ID: id, Label: label, Style: "fn", W: w} }
	page, other := qwertyLetters, fn(keyMarks, "123", 1.25)
	first := fn(keyShift, "⇧", 1.5)
	switch {
	case c.keypad.marks:
		page, other, first = qwertyMarks, fn(keyLetters, "ABC", 1.25), fn(KeySym, "#+=", 1.5)
	case c.shiftMode == fnLock:
		first.Label, first.Style = "⇪", "on"
	case caps:
		first.Style = "on"
	}
	var rows [][]FrameKey
	for i, keys := range page {
		var row []FrameKey
		for _, r := range keys {
			row = append(row, key(string(r)))
		}
		switch {
		case i == 2:
			row = append(append([]FrameKey{first}, row...), fn(KeyBackspace, "⌫", 1.5))
		case len(row) < 10:
			half := FrameKey{W: float64(10-len(row)) / 2}
			row = append(append([]FrameKey{half}, row...), half)
		}
		rows = append(rows, row)
	}
	bottom := []FrameKey{other}
	switch layout {
	case keypadQwerty:
		bottom = append(bottom, fn(KeyIME, c.ime.Indicator(), 0), key(","))
	case keypadEmail:
		bottom = append(bottom, key("@"), key("_"))
	case keypadURL:
		bottom = append(bottom, key("/"), FrameKey{ID: ".com", Label: ".com", W: 1.5})
	case keypadPassword:
		bottom = append(bottom, key(","))
	}
	bottom = append(bottom, fn(KeyLeft, "←", 0))
	space := 10.0
	for _, k := range bottom {
		space -= max(k.W, 1)
	}
	ok := FrameKey{ID: KeyEnter, Label: tr.T("OK"), Style: "ok", W: 1.25}
	bottom = append(bottom, FrameKey{ID: keySpace, Label: "␣", W: space - 2 - ok.W}, fn(KeyRight, "→", 0), key("."), ok)
	return append(rows, bottom)
}

// keypadCaps: the full keyboard's next letter is a capital: Shift locked,
// or tapped and not where a capital was due anyway (capsOff), or a
// capital due in the field (autoCap).
func (c *Core) keypadCaps() bool {
	switch c.shiftMode {
	case fnLock:
		return true
	case fnOnce:
		return !c.capsOff
	}
	v, n := c.imeTarget()
	return n != nil && c.autoCap(v, n)
}

// t9Letters is what each key of the 9-key pad types in an input method's
// mode, shown under its digit.
func t9Letters(m ime.Mode) map[string]string {
	switch m {
	case ime.Num:
		return map[string]string{}
	case ime.Stroke:
		s := map[string]string{"6": "?"}
		for _, d := range "12345" {
			s[string(d)] = ime.StrokeGlyphs(string(d))
		}
		return s
	}
	s := map[string]string{"1": ".,?!", "2": "abc", "3": "def", "4": "ghi", "5": "jkl", "6": "mno", "7": "pqrs", "8": "tuv", "9": "wxyz", "0": "␣"}
	if m == ime.Abc || m == ime.Upper {
		for k, v := range s {
			s[k] = strings.ToUpper(v)
		}
	}
	return s
}

// frameKeypad is the keypad for the frame, nil when it is not shown.
func (c *Core) frameKeypad() *FrameKeypad {
	layout := c.keypadLayout()
	if layout != c.keypad.shown {
		c.keypad.shown = layout
		c.log.Printf("keypad: %q", layout)
	}
	if layout == "" {
		return nil
	}
	return &FrameKeypad{Rows: c.keypadRows(layout)}
}

// keypadKey is the layout of the keypad on screen and whether it has key
// id.
func (c *Core) keypadKey(id string) (string, bool) {
	layout := c.keypadLayout()
	if layout == "" || id == "" {
		return layout, false
	}
	for _, row := range c.keypadRows(layout) {
		for _, k := range row {
			if k.ID == id {
				return layout, true
			}
		}
	}
	return layout, false
}

// keypadPress is a touch on the keypad's key id, held or not: the key it
// is pressed; one of the 9-key pad's addressKeys, or .com, or of the
// field's accepted keys types its text, held or not. On the full keyboard a letter is a capital as it
// shows, a digit itself; held, a letter or mark types its variants in
// turn (é è ê ...), as with Chr held; Shift steps from off to once and to
// locked, held it locks. Backspace is pressed as the finger comes down
// and repeats while it is held (keypadDown). A key the keypad on screen
// no longer has (the frame touched is gone) presses nothing.
func (c *Core) keypadPress(id string, long bool, t touchState) {
	layout, found := c.keypadKey(id)
	if !found {
		return
	}
	if !long || id != c.keypad.chr {
		c.keypad.chr, c.keypad.chrs = "", 0
	}
	k := Key{Name: id, Long: long, At: t.at}
	rs := []rune(id)
	switch {
	case id == keyShift:
		next := map[string]string{"": fnOnce, fnOnce: fnLock}[c.shiftMode]
		if long {
			next = fnLock
		}
		c.keyFeedback()
		c.shiftKey(next)
		return
	case id == keyMarks || id == keyLetters:
		c.keyFeedback()
		c.keypad.marks = id == keyMarks
		return
	case id == keySpace:
		k = Key{Name: KeyRunes, Runes: []rune(" "), At: t.at}
	case id == ".com" || slices.Contains(addressKeys, id) && !qwertyLayout(layout) || slices.Contains(c.accepted(layout), id):
		k = Key{Name: KeyRunes, Runes: rs, Literal: true, At: t.at}
	case len(rs) == 1 && qwertyLayout(layout):
		letter := unicode.IsLetter(rs[0])
		if letter && c.keypadCaps() {
			rs[0] = unicode.ToUpper(rs[0])
		}
		// A digit types itself after what is composed, as it shows; a
		// keyboard's digit would pick that candidate instead.
		k = Key{Name: KeyRunes, Runes: rs, Literal: unicode.IsDigit(rs[0]), At: t.at}
		if long {
			c.keypad.chr = id
			c.keypad.chrs++
			k.Chr = c.keypad.chrs
		}
		c.Press(k)
		if letter && c.shiftMode == fnOnce {
			c.shiftKey("")
		}
		return
	case len(rs) == 1:
		k.Name, k.Runes = KeyRunes, rs
		if long && id == "0" && layout == keypadPhone {
			k.Runes, k.Long = []rune("+"), false
		}
	}
	c.Press(k)
}

// keypadDown is a finger coming down on the keypad (touch t). Backspace
// is pressed then, as a keyboard's is as it goes down, and repeats as a
// keyboard's held does (the renderer's repeat, paint/src/keygate.rs and
// kms.rs): after the repeat delay at the repeat rate of Settings ›
// Accessibility, a word at a time from the long press on, while the
// finger stays on the key and Backspace has something to delete
// (keypadRepeat). True then: the lift presses nothing more. The other
// keys are pressed as the finger lifts, or at the long press.
func (c *Core) keypadDown(t touchState) bool {
	if t.hit.Key != KeyBackspace {
		return false
	}
	if _, ok := c.keypadKey(KeyBackspace); !ok {
		return false
	}
	c.keypadPress(KeyBackspace, false, t)
	e := &c.keypad.erase
	if e.timer != nil {
		e.timer.Stop()
	}
	*e = keypadErase{n: t.n, at: t.at, presses: 1}
	if delay, period := c.keyRepeat(); period > 0 && !c.keypadEmpty() {
		c.keypadRepeatAt(t.at.Add(delay))
	}
	return true
}

// keyRepeat is the keys' repeat as Settings › Accessibility sets it: the
// delay before the first and the time between them (0: none).
func (c *Core) keyRepeat() (delay, period time.Duration) {
	a := c.settings.A11y
	ms := a.RepeatDelay
	if ms <= 0 {
		ms = ui.DefaultKeyRepeatDelay
	}
	if a.RepeatRate > 0 {
		period = time.Second / time.Duration(a.RepeatRate)
	}
	return time.Duration(ms) * time.Millisecond, period
}

// keypadNow is the time held Backspace's repeats go by.
func (c *Core) keypadNow() time.Time {
	if c.keypad.now != nil {
		return c.keypad.now()
	}
	return time.Now()
}

// keypadRepeatAt has held Backspace repeat at due.
func (c *Core) keypadRepeatAt(due time.Time) {
	e := &c.keypad.erase
	if e.timer != nil {
		e.timer.Stop()
	}
	n := e.n
	e.next = due
	e.timer = time.AfterFunc(due.Sub(c.keypadNow()), func() { c.Post(func() { c.keypadRepeat(n) }) })
}

// keypadRepeat: held Backspace's repeat may be due for touch n. Behind
// (a busy loop) it repeats once, not in a burst, as the renderer does.
func (c *Core) keypadRepeat(n int) {
	e, t := &c.keypad.erase, &c.touch
	if e.n != n || e.next.IsZero() {
		return
	}
	now := c.keypadNow()
	_, period := c.keyRepeat()
	switch {
	case t.n != n || !t.down || !t.erase:
		c.keypadEraseStop("then the touch ended")
		return
	case now.Before(e.next):
		c.keypadRepeatAt(e.next)
		return
	case period <= 0:
		c.keypadEraseStop("then the repeat was turned off")
		return
	}
	if _, ok := c.keypadKey(KeyBackspace); !ok {
		c.keypadEraseStop("until the keypad went")
		return
	}
	if c.keypadEmpty() {
		c.keypadEraseStop("until the field was empty")
		return
	}
	long := e.next.Sub(e.at) >= c.touchLong()
	c.Key(Key{Name: KeyBackspace, Long: long, At: t.at})
	e.presses++
	if long {
		e.words++
	}
	if c.keypadEmpty() {
		c.keypadEraseStop("until the field was empty")
		return
	}
	next := e.next.Add(period)
	if !next.After(now) {
		next = now.Add(period)
	}
	c.keypadRepeatAt(next)
}

// keypadEmpty: Backspace has nothing left to delete in the field the
// keypad types into: nothing composed, no text before the caret and none
// selected; a date or time field holds none.
func (c *Core) keypadEmpty() bool {
	a := c.current()
	if a == nil || a.top() == nil {
		return true
	}
	v := a.top()
	n := v.focused()
	switch {
	case n == nil:
		return true
	case c.imeComposing(v, n):
		return false
	case n.Kind == ui.KindWeb:
		wv := c.webviews[webKey(a, v, n)]
		return wv == nil || wv.value == ""
	case n.Kind != ui.KindInput:
		return true
	case dateField(n.Keyboard):
		return v.inputs[n.ID] == "" && (v.dateEdit == nil || v.dateEdit.node != n.ID)
	}
	e := v.edit(n.ID)
	_, _, sel := e.selection()
	return e.caret == 0 && !sel
}

// keypadSlid: the finger holding Backspace is at (x, y). Off the key as
// the renderer laid it out, or past touchSlop where that layout has the
// key elsewhere or not at all, the repeat stops.
func (c *Core) keypadSlid(x, y float64) {
	t := &c.touch
	if c.keypad.erase.n != t.n {
		return
	}
	in := func(k LayoutKey, x, y float64) bool { return x >= k.X && x < k.X+k.W && y >= k.Y && y < k.Y+k.H }
	on := math.Hypot(x-t.x0, y-t.y0) < touchSlop
	if l := c.layout; l != nil {
		for _, k := range l.Keys {
			if k.ID == KeyBackspace && in(k, t.x0, t.y0) {
				on = in(k, x, y)
			}
		}
	}
	if !on {
		c.keypadEraseStop("then the finger left the key")
	}
}

// keypadEraseStop ends held Backspace's repeat, saying in the log what it
// did and why it stopped where it repeated.
func (c *Core) keypadEraseStop(why string) {
	e := &c.keypad.erase
	if e.timer != nil {
		e.timer.Stop()
	}
	if e.presses > 1 {
		c.log.Printf("touch: Backspace held on the keypad %d ms: pressed %d times, %d of them a word; %s",
			c.keypadNow().Sub(e.at).Milliseconds(), e.presses, e.words, why)
	}
	*e = keypadErase{}
}
