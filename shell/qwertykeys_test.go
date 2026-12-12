package shell

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// ids are the keys of a row, a gap as "_".
func ids(row []FrameKey) string {
	var out []string
	for _, k := range row {
		out = append(out, map[bool]string{true: "_", false: k.ID}[k.ID == ""])
	}
	return strings.Join(out, " ")
}

// candidates are the input method's, drawn above the keypad.
func (r *touchRig) candidates() []string {
	var out []string
	dev, _ := DeviceByID("bar-t9")
	_ = r.c.onLoop(func() error {
		if f := r.c.Frame(dev); len(f.IME) > 0 && f.Keypad != nil {
			out = f.IME[len(f.IME)-1].Items
		}
		return nil
	})
	return out
}

// share is a key's part of its row's width, in keys.
func share(k FrameKey) float64 { return map[bool]float64{true: k.W, false: 1}[k.W > 0] }

// The full keyboard is ten keys wide in every row: the letters, the second
// row half a key in, Shift and Backspace beside the third, then the 123
// page's key, the layout's own keys, ← and → about the space bar, the full
// stop and OK. No key that types is narrower than a letter: 24 of the
// 6T's 240 pixels, 6.8 mm. Text has the input method's mode and a comma,
// an e-mail address @ and _, a web address / and .com, a password a comma;
// the 123 page has the digits and a keyboard's marks, the symbol table
// where Shift was.
func TestQwertyKeypadRows(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	check := func(field string) [][]FrameKey {
		t.Helper()
		k := r.keypad()
		if k == nil || len(k.Rows) != 4 {
			t.Fatalf("%s: the keypad %+v", field, k)
		}
		for i, row := range k.Rows {
			sum := 0.0
			for _, key := range row {
				sum += share(key)
				if key.ID != "" && share(key) < 1 {
					t.Errorf("%s: %+v is narrower than a letter", field, key)
				}
			}
			if sum != 10 {
				t.Errorf("%s: row %d is %v keys wide: %+v", field, i, sum, row)
			}
		}
		return k.Rows
	}
	rows := check("name")
	for i, want := range []string{"q w e r t y u i o p", "_ a s d f g h j k l _", "shift z x c v b n m backspace",
		"marks ime , left space right . enter"} {
		if got := ids(rows[i]); got != want {
			t.Errorf("text, row %d: %q, want %q", i, got, want)
		}
	}
	if k := rows[3][1]; k.Label != ime.New(ime.QWERTY).Indicator() || k.Style != "fn" {
		t.Errorf("the input method's key %+v", k)
	}
	if k := rows[3][7]; k.ID != KeyEnter || k.Style != "ok" || k.Label != tr.T("OK") {
		t.Errorf("OK is %+v", k)
	}
	if k := rows[2][0]; k.Label != "⇧" || k.Style != "fn" || k.W != 1.5 {
		t.Errorf("Shift is %+v", k)
	}
	for field, want := range map[int]string{5: "marks @ _ left space right . enter", 6: "marks / .com left space right . enter",
		4: "marks , left space right . enter"} {
		r.focusOn(field)
		if got := ids(check(keypadForm.Body[field].ID)[3]); got != want {
			t.Errorf("%s, the bottom row: %q, want %q", keypadForm.Body[field].ID, got, want)
		}
	}
	r.focusOn(0)
	r.key(keyMarks, false)
	rows = check("name, the 123 page")
	for i, want := range []string{"1 2 3 4 5 6 7 8 9 0", "@ # $ _ & - + ( ) /", "sym * \" ' : ; ! ? backspace",
		"letters ime , left space right . enter"} {
		if got := ids(rows[i]); got != want {
			t.Errorf("the 123 page, row %d: %q, want %q", i, got, want)
		}
	}
	r.focusOn(1)
	r.focusOn(0)
	if got := ids(r.keypad().Rows[0]); got != "q w e r t y u i o p" {
		t.Errorf("back on the field, the keyboard has %q: the field starts on the letters", got)
	}
}

// Pinyin on the full keyboard: the letters compose, the candidates show
// above the keypad, → steps to the next and the space bar puts it in;
// the comma is Chinese, a digit of the 123 page goes in as typed after
// what is composed, Backspace deletes. The input method's key steps to
// English, where the space bar puts the word in with a space.
func TestQwertyKeypadTypesPinyin(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	var pad, own ime.Keypad
	var mode ime.Mode
	state := func() {
		_ = r.c.onLoop(func() error { pad, own, mode = r.c.ime.Keypad(), r.c.ownKeypad(), r.c.ime.Mode(); return nil })
	}
	state()
	if pad != ime.QWERTY || own != ime.T9Pad || mode != ime.Zh {
		t.Fatalf("under a text field the input method has the %s keys in %s, the phone's own %s", pad, mode, own)
	}
	// Li Ming as a dawn and as a name, and the full-width comma.
	const dawn, name, comma = "\u9ece\u660e", "\u674e\u660e", "\uff0c"
	r.keys("l", "i", "m", "i", "n", "g")
	if cands := r.candidates(); len(cands) < 2 || cands[0] != dawn || cands[1] != name {
		t.Fatalf("liming: the candidates above the keypad are %q", cands)
	}
	r.keys(KeyRight, keySpace)
	if got := r.value("name"); got != name {
		t.Fatalf("liming, → and the space bar typed %q", got)
	}
	r.keys(",", "w", "a", "n", "g")
	first := ""
	if cands := r.candidates(); len(cands) > 0 {
		first = cands[0]
	}
	r.key(keyMarks, false)
	r.keys("2", "0")
	if got := r.value("name"); got != name+comma+first+"20" {
		t.Fatalf("a comma, wang (first %q), then 2 and 0 typed %q", first, got)
	}
	r.keys(KeyBackspace, keyLetters, KeyIME)
	state()
	if mode != ime.En || r.keypad().Rows[3][1].Label != r.c.ime.Indicator() {
		t.Fatalf("after the input method's key the mode is %s, its key %+v", mode, r.keypad().Rows[3][1])
	}
	r.keys("o", "k", keySpace)
	if got := r.value("name"); got != name+comma+first+"2ok " {
		t.Fatalf("in English, ok and the space bar typed %q", got)
	}
}

// The keyboard is the input method's only while a field of its own has
// the focus: a number field's 9-key pad has the phone's own back, and so
// do a page without a field and the idle screen; the mode goes along.
func TestQwertyKeypadLendsTheInputMethod(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	pad := func() (ime.Keypad, ime.Mode) {
		var p ime.Keypad
		var m ime.Mode
		r.drawn()
		_ = r.c.onLoop(func() error { p, m = r.c.ime.Keypad(), r.c.ime.Mode(); return nil })
		return p, m
	}
	if p, m := pad(); p != ime.QWERTY || m != ime.Zh {
		t.Fatalf("on the name: %s %s", p, m)
	}
	r.key(KeyIME, false)
	r.focusOn(1)
	if p, m := pad(); p != ime.T9Pad || m != ime.En {
		t.Fatalf("on the time, after English on the keyboard: %s %s", p, m)
	}
	r.focusOn(7)
	if p, _ := pad(); p != ime.T9Pad {
		t.Fatalf("on the button: %s", p)
	}
	r.focusOn(0)
	if p, m := pad(); p != ime.QWERTY || m != ime.En {
		t.Fatalf("back on the name: %s %s", p, m)
	}
	r.preferT9(true)
	if p, _ := pad(); p != ime.T9Pad || r.layout() != keypadText {
		t.Fatalf("the 9-key pad preferred: the input method's %s, the keypad %q", p, r.layout())
	}
}

// An e-mail address on the full keyboard: no capital is due, @ and the
// full stop are keys of its own, the 123 page's digits go in after the
// letters as typed, OK puts the last word in, and the address is what was
// tapped.
func TestQwertyKeypadTypesAnEmail(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.focusOn(5)
	if got := r.keypad().Rows[0][0].Label; got != "q" {
		t.Fatalf("q shows as %q in an e-mail address", got)
	}
	r.keys("l", "i", keyMarks, "2", "0", keyLetters, "@", "k", "a", "r", "i", "o", ".", "c", "n", KeyEnter)
	if got := r.value("mail"); got != "li20@kario.cn" {
		t.Fatalf("the address is %q", got)
	}
	r.focusOn(6)
	r.keys("k", "a", "r", "i", "o", ".com", "/", "a", KeyEnter)
	if got := r.value("site"); got != "kario.com/a" {
		t.Fatalf("the web address is %q", got)
	}
}

// Shift: in English a capital is due at the start of a text field, and
// the letters show it; tapped, Shift gives one capital (or, where one was
// due, one small letter); twice it locks capitals, shown ⇪, and a third
// time lets them go; held it locks. A password takes the letters as
// shown, past the input method.
func TestQwertyKeypadShift(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.key(KeyIME, false)
	label := func() string { return r.keypad().Rows[0][0].Label }
	shift := func() FrameKey { return r.keypad().Rows[2][0] }
	if label() != "Q" || shift().Style != "on" {
		t.Fatalf("at the start of a sentence q shows %q, Shift %+v", label(), shift())
	}
	r.key("h", false)
	if label() != "q" || shift().Style != "fn" {
		t.Fatalf("after the first letter q shows %q, Shift %+v", label(), shift())
	}
	r.keys("i", keyShift, "t", "o", keySpace, keyShift, keyShift)
	if label() != "Q" || shift().Label != "⇪" || shift().Style != "on" {
		t.Fatalf("Shift twice: q shows %q, Shift %+v", label(), shift())
	}
	r.keys("o", "k", keyShift)
	if label() != "q" || shift().Style != "fn" {
		t.Fatalf("Shift a third time: q shows %q, Shift %+v", label(), shift())
	}
	r.key(keySpace, false)
	if got := r.value("name"); got != "HiTo OK " {
		t.Fatalf("the name is %q", got)
	}
	r.key(keyShift, true)
	if shift().Label != "⇪" {
		t.Fatalf("Shift held: %+v", shift())
	}
	r.key(keyShift, false)

	r.focusOn(4)
	r.keys(keyShift, "a", "b", keyMarks, "1")
	if got := r.value("pin"); got != "Ab1" {
		t.Fatalf("the password is %q", got)
	}
}

// A letter held types its variants in turn, each replacing the one before
// (é, then è), as with Chr held; a tap after it types the letter again.
func TestQwertyKeypadLongPress(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.keys(KeyIME, keyShift, "c", "a", "f")
	r.key("e", true)
	if got := r.value("name"); got != "café" {
		t.Fatalf("caf, then e held: %q", got)
	}
	r.key("e", true)
	if got := r.value("name"); got != "cafè" {
		t.Fatalf("e held again: %q", got)
	}
	r.key("e", false)
	r.key(keySpace, false)
	if got := r.value("name"); !strings.HasPrefix(got, "cafèe") {
		t.Fatalf("then e tapped: %q", got)
	}
}

// The full keyboard as phone-paint lays it out on the 6T's 240 pixels:
// every key that types at least 24 wide (6 mm and more on its panel),
// the rows across the screen and OK just above the soft keys; taps on
// it type pinyin into the name and an address into the e-mail field.
func TestQwertyKeypadOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	form := ui.Screen{ID: "form", Title: "Form", Body: []ui.Node{keypadForm.Body[0], keypadForm.Body[5]}}
	r, step, _ := appSteps(t, form, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	step("buttons-only", "on")
	step("keypad", "t9")
	step("sku-touch", "on")
	step("soft-keypad", "qwerty")
	for _, k := range []string{"n", "i", "h", "a", "o", "space"} {
		step("touch", "tap key "+k)
	}
	if got := r.C.current().top().inputs["name"]; got != "\u4f60\u597d" {
		t.Fatalf("the name is %q", got)
	}
	w, h := r.touchSize()
	keys := r.C.layout.Keys
	if len(keys) != 36 || w != 240 {
		t.Fatalf("%d keys laid out on %v pixels: %+v", len(keys), w, keys)
	}
	for _, k := range keys {
		if k.W < 24-0.01 || k.X < 0 || k.X+k.W > w+0.01 {
			t.Errorf("key %+v: narrower than 24 or off the screen", k)
		}
	}
	if last := keys[len(keys)-1]; last.ID != KeyEnter || last.Y+last.H > h-20 || last.Y+last.H < h-30 || last.X+last.W < w-0.01 {
		t.Fatalf("OK at %+v, not at the right just above the soft keys (the frame %v × %v)", last, w, h)
	}
	step("touch", "tap row E-mail")
	step("soft-keypad", "email")
	for _, k := range []string{"a", "@", "b", ".", "c", "n", "enter"} {
		step("touch", "tap key "+k)
	}
	if got := r.C.current().top().inputs["mail"]; got != "a@b.cn" {
		t.Fatalf("the address is %q", got)
	}
}
