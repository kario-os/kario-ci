package shell

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

var keypadForm = ui.Screen{ID: "form", Title: "Form", Body: []ui.Node{
	{Kind: ui.KindInput, ID: "name", Placeholder: "Name"},
	{Kind: ui.KindInput, ID: "time", Placeholder: "Time", Keyboard: ui.KeyboardNumber},
	{Kind: ui.KindInput, ID: "tel", Placeholder: "Number", Keyboard: ui.KeyboardPhone},
	{Kind: ui.KindInput, ID: "day", Placeholder: "Day", Keyboard: ui.KeyboardDate},
	{Kind: ui.KindInput, ID: "pin", Placeholder: "PIN", Secret: true},
	{Kind: ui.KindInput, ID: "mail", Placeholder: "E-mail", Keyboard: ui.KeyboardEmail},
	{Kind: ui.KindInput, ID: "site", Placeholder: "Web address", Keyboard: ui.KeyboardURL},
	{Kind: ui.KindItem, ID: "save", Title: "Save", Actions: []ui.Action{{ID: "save", Label: "Save", Primary: true}}},
}}

// acceptForm's fields take more than the digits (Node.Accept): the alarm's
// time, an amount, numbers with commas between them, one taking more than
// the keypad has keys for, and two whose keypads have no such keys.
var acceptForm = ui.Screen{ID: "accept", Title: "Accept", Body: []ui.Node{
	{Kind: ui.KindInput, ID: "alarm", Placeholder: "Time or +minutes", Keyboard: ui.KeyboardNumber, Accept: "+:"},
	{Kind: ui.KindInput, ID: "amount", Placeholder: "Amount", Keyboard: ui.KeyboardNumber, Accept: "."},
	{Kind: ui.KindInput, ID: "to", Placeholder: "Numbers", Keyboard: ui.KeyboardPhone, Accept: "+*,#"},
	{Kind: ui.KindInput, ID: "many", Placeholder: "Many", Keyboard: ui.KeyboardNumber, Accept: "7 +\t+:\u0007.,-x"},
	{Kind: ui.KindInput, ID: "text", Placeholder: "Text", Accept: "+"},
	{Kind: ui.KindInput, ID: "day", Placeholder: "Day", Keyboard: ui.KeyboardDate, Accept: "+"},
}}

// phoneKeypad is a whole phone's keypad in sku.json: its buttons and
// whatever keyboard is connected, no keys of its own to type with.
const phoneKeypad = "hid"

// fajitaSKU is the OnePlus 6T's sku.json (oneplus-fajita-t9) as tools/sku.py
// writes it, without its id as the developer machine simulates one: a
// touchscreen, and no keys of its own that type.
var fajitaSKU = SKU{Device: "bar-t9", Width: 1080, Height: 2180, Scale: 4.5, Keypad: phoneKeypad, Touch: true}

// keypadRig is a touchRig on a phone like the OnePlus 6T with no keyboard
// connected: a touchscreen and keys that do not type, the 9-key input
// method; the form is on screen over the list.
func keypadRig(t *testing.T) *touchRig {
	t.Helper()
	return keypadRigOn(t, fajitaSKU)
}

// keypadRigOn is keypadRig on SKU s.
func keypadRigOn(t *testing.T, s SKU) *touchRig {
	t.Helper()
	r := newTouchRig(t, "touch")
	_ = r.c.onLoop(func() error { r.c.cfg.SKU = s; return nil })
	r.device("touchscreen", "fts_ts", true, false)
	r.device("keyboard", "gpio-keys", true, false)
	_ = r.c.onLoop(func() error { r.c.SetKeypad("t9"); return nil })
	r.push(keypadForm)
	return r
}

// preferT9 is Settings › 9-key pad on screen (soft_keypad_t9) on or off.
func (r *touchRig) preferT9(on bool) {
	r.t.Helper()
	if err := r.c.onLoop(func() error { return r.c.settingsSet(ui.SettingSoftKeypadT9, map[bool]float64{true: 1}[on]) }); err != nil {
		r.t.Fatal(err)
	}
}

// device: the renderer says an input device came or went.
func (r *touchRig) device(kind, name string, added, ok bool) {
	r.t.Helper()
	b, _ := json.Marshal(map[string]any{"t": "input", "kind": kind, "name": name, "added": added, "ok": ok})
	if _, err := r.out.Write(append(b, '\n')); err != nil {
		r.t.Fatal(err)
	}
	r.idle()
}

// keypad is the on-screen keypad of the frame drawn now, nil without one.
func (r *touchRig) keypad() *FrameKeypad {
	var k *FrameKeypad
	dev, _ := DeviceByID("bar-t9")
	_ = r.c.onLoop(func() error { k = r.c.Frame(dev).Keypad; return nil })
	return k
}

func (r *touchRig) layout() string {
	var l string
	_ = r.c.onLoop(func() error { l = r.c.keypadLayout(); return nil })
	return l
}

// key is a tap (or a long press) on the keypad's key id.
func (r *touchRig) key(id string, long bool) {
	r.t.Helper()
	r.drawn()
	h := TouchHit{Area: "keypad", Key: id}
	r.say("down", 120, 400, &h)
	if long {
		r.idle()
		_ = r.c.onLoop(func() error { r.c.touchHeld(r.c.touch.n); return nil })
	}
	r.say("up", 120, 400, nil)
	r.idle()
}

func (r *touchRig) keys(ids ...string) {
	for _, id := range ids {
		r.key(id, false)
	}
}

func (r *touchRig) value(id string) string {
	var s string
	_ = r.c.onLoop(func() error { s = r.c.current().top().inputs[id]; return nil })
	return s
}

// focusOn taps the form's node i.
func (r *touchRig) focusOn(i int) {
	r.t.Helper()
	r.drawn()
	r.tap(120, 60, r.row(i))
	r.idle()
}

// The keypad shows under a field with the focus on a phone whose SKU has a
// touchscreen, whose renderer takes touches and that has no keys that
// type; a keyboard with an OK key connected puts it away; it is not there
// without a field, under a menu or where nothing said which keys the phone
// has (a terminal). Text, addresses and passwords get the full keyboard,
// or where the 9-key pad is preferred the 9-key pad, whatever the input
// method's keypad; numbers the 9-key pad's digits either way.
func TestSoftKeypadShowsOnATypelessPhone(t *testing.T) {
	if !alone(t) {
		return
	}
	plain := newTouchRig(t, "touch")
	_ = plain.c.onLoop(func() error { plain.c.cfg.SKU = fajitaSKU; return nil })
	plain.push(keypadForm)
	if k := plain.keypad(); k != nil {
		t.Fatal("a keypad where no device was reported")
	}
	nontouch := newTouchRig(t)
	_ = nontouch.c.onLoop(func() error { nontouch.c.cfg.SKU = fajitaSKU; return nil })
	nontouch.device("keyboard", "gpio-keys", true, false)
	nontouch.push(keypadForm)
	if k := nontouch.keypad(); k != nil {
		t.Fatal("a keypad on a renderer that takes no touches")
	}

	r := keypadRig(t)
	if got := r.focus(); got != "name" {
		t.Fatalf("the focus on %q", got)
	}
	if got := r.layout(); got != keypadQwerty {
		t.Fatalf("under a text field the keypad is %q", got)
	}
	r.preferT9(true)
	k := r.keypad()
	if k == nil || len(k.Rows) != 4 {
		t.Fatalf("the keypad under a text field: %+v", k)
	}
	if got, want := k.Rows[0][1], (FrameKey{ID: "2", Label: "2", Sub: "abc"}); got != want {
		t.Errorf("2 is %+v, want %+v", got, want)
	}
	if got := k.Rows[3][3]; got.ID != KeyEnter || got.Style != "ok" || got.Label == "" {
		t.Errorf("OK is %+v", got)
	}
	if got := k.Rows[3][2]; got.ID != "#" || got.Sub != ime.New(ime.T9Pad).Indicator() {
		t.Errorf("# is %+v, want the input method's mode under it", got)
	}
	ids := ""
	for _, row := range k.Rows {
		for _, key := range row {
			ids += key.ID + " "
		}
	}
	if want := "1 2 3 backspace 4 5 6 left 7 8 9 right * 0 # enter "; ids != want {
		t.Errorf("the keys are %q, want %q", ids, want)
	}

	r.device("keyboard", "bt-kbd", true, true)
	if k := r.keypad(); k != nil {
		t.Fatal("a keypad with a keyboard connected")
	}
	r.device("keyboard", "bt-kbd", false, true)
	if r.layout() != keypadText {
		t.Fatal("no keypad once the keyboard went")
	}

	for i, want := range []string{keypadText, keypadDigits, keypadPhone, keypadDate, keypadDigits, keypadAddress, keypadAddress, ""} {
		r.focusOn(i)
		if got := r.layout(); got != want {
			t.Errorf("on %s the keypad is %q, want %q", keypadForm.Body[i].ID, got, want)
		}
	}
	r.focusOn(2)
	if row := r.keypad().Rows[3]; row[0].ID != "*" || row[1].Sub != "+" || row[2].ID != "#" {
		t.Errorf("a phone number's bottom row: %+v", row)
	}
	r.focusOn(1)
	if row := r.keypad().Rows[3]; row[0].ID != "" || row[2].ID != "" {
		t.Errorf("a number's bottom row: %+v", row)
	}
	r.focusOn(3)
	if row := r.keypad().Rows[3]; row[0].ID != KeyDown || row[2].ID != KeyUp {
		t.Errorf("a date's bottom row: %+v", row)
	}

	r.focusOn(0)
	r.key("*", false)
	until(t, r.c, "the symbols", func() bool { return len(r.c.overlays) > 0 })
	if k := r.keypad(); k != nil {
		t.Fatal("a keypad over the symbols")
	}
	r.tap(120, 10, TouchHit{Area: "outside"})
	until(t, r.c, "the symbols closed", func() bool { return len(r.c.overlays) == 0 })
	if got := r.layout(); got != keypadText {
		t.Fatalf("the symbols closed, the keypad is %q", got)
	}

	_ = r.c.onLoop(func() error { r.c.SetKeypad("qwerty"); return nil })
	if got := r.layout(); got != "" {
		t.Errorf("a 9-key pad for a keyboard's input method: %q", got)
	}
	r.focusOn(1)
	if got := r.layout(); got != keypadDigits {
		t.Errorf("a number field with a keyboard's input method: %q", got)
	}

	r.preferT9(false)
	for i, want := range []string{keypadQwerty, keypadDigits, keypadPhone, keypadDate, keypadPassword, keypadEmail, keypadURL, ""} {
		r.focusOn(i)
		if got := r.layout(); got != want {
			t.Errorf("the full keyboard preferred, on %s the keypad is %q, want %q", keypadForm.Body[i].ID, got, want)
		}
	}
	_ = r.c.onLoop(func() error { r.c.SetKeypad("t9"); return nil })
	r.focusOn(0)
	if got := r.layout(); got != keypadQwerty {
		t.Errorf("with the 9-key input method a text field's keypad is %q", got)
	}
}

// A keyboard phone's SKU has no touchscreen, and the keypad is never
// shown on it: not on a renderer that takes touches, with no key that
// types reported and buttons-only standing in for a phone of buttons only,
// on any field, one that takes more than the digits too, the full
// keyboard or the 9-key pad preferred. Its frames are, byte for byte,
// those it draws with its keyboard connected, which never had one; its
// input method keeps the keypad it has, its settings have no 9-key pad
// switch; a touch on a key presses nothing and Back goes back.
func TestSoftKeypadNeverOnAKeyboardSKU(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, k := range []struct {
		name, device string
		sku          SKU
	}{
		// tools/sku.py's sku.json of the keyboard phones, without the id
		// (keypadRigOn), and the developer machine's --device without one.
		{"kario-t9-sd460-2g", "bar-t9", SKU{Device: "bar-t9", Keypad: "t9-v1"}},
		{"kario-qwerty-sd662-4g", "bar-qwerty", SKU{Device: "bar-qwerty", Keypad: "qwerty-v1"}},
		{"ref-flip-qcm6490-4g", "bar-t9", SKU{Device: "bar-t9", Keypad: "t9-fp-v1", Lid: "Lid"}},
		{"--device communicator", "communicator", SKU{}},
		{"--device bar-t9", "bar-t9", SKU{}},
	} {
		t.Run(k.name, func(t *testing.T) {
			r := keypadRigOn(t, k.sku)
			dev, _ := DeviceByID(k.device)
			r.push(acceptForm)
			for _, f := range []struct {
				form             ui.Screen
				field, key, back string
			}{{acceptForm, "alarm", "+", "Form"}, {keypadForm, "time", "5", "List"}} {
				for _, t9 := range []bool{false, true} {
					r.preferT9(t9)
					for i, n := range f.form.Body {
						r.focusOn(i)
						var kbd, typeless []byte
						var pad ime.Keypad
						_ = r.c.onLoop(func() error {
							r.c.booted = time.Now().Add(-bootDuration)
							r.c.SetButtonsOnly(false)
							r.c.inputChanged("keyboard", "matrix-keypad", true, true)
							kbd, _ = json.Marshal(r.c.Frame(dev))
							r.c.inputChanged("keyboard", "matrix-keypad", false, true)
							r.c.SetButtonsOnly(true)
							typeless, _ = json.Marshal(r.c.Frame(dev))
							pad = r.c.ime.Keypad()
							return nil
						})
						if string(typeless) != string(kbd) || strings.Contains(string(typeless), `"keypad"`) {
							t.Fatalf("on %s, buttons only: %s\nwith its keyboard: %s", n.ID, typeless, kbd)
						}
						if got := r.layout(); got != "" || pad != ime.T9Pad {
							t.Fatalf("on %s the keypad is %q, the input method's %q", n.ID, got, pad)
						}
					}
				}
				r.preferT9(false)
				r.focusOn(slices.IndexFunc(f.form.Body, func(n ui.Node) bool { return n.ID == f.field }))
				r.key(f.key, false)
				if got := r.value(f.field); got != "" {
					t.Fatalf("a tap on the keypad's %s typed %q", f.key, got)
				}
				if f.field == "time" {
					r.focusOn(0)
					r.keys("a", keySpace)
					if got := r.value("name"); got != "" {
						t.Fatalf("taps on the full keyboard's a and space typed %q", got)
					}
				}
				_ = r.c.onLoop(func() error { r.c.Press(Named(KeyEsc)); return nil })
				until(t, r.c, "back on "+f.back, func() bool { return title(r.a) == f.back })
			}
			var shown map[string]any
			_ = r.c.onLoop(func() error { shown = r.c.settingsGet(); return nil })
			if _, ok := shown[ui.SettingSoftKeypadT9]; ok {
				t.Fatal("settings.get names the 9-key pad switch")
			}
		})
	}
	r := keypadRigOn(t, fajitaSKU)
	if got := r.layout(); got != keypadQwerty {
		t.Fatalf("on the 6T's SKU the keypad is %q", got)
	}
	var shown map[string]any
	_ = r.c.onLoop(func() error { shown = r.c.settingsGet(); return nil })
	if on, ok := shown[ui.SettingSoftKeypadT9]; !ok || on != false {
		t.Fatalf("on the 6T's SKU settings.get has the 9-key pad switch %v (%v)", on, ok)
	}
}

// Its keys are pressed as the keypad's: digits into a number field, + by
// 0 held into a phone number's, Backspace and ← → there; multi-tap and
// pinyin through the input method into a text field where the 9-key pad
// is preferred, # its next mode, # held its digits.
func TestSoftKeypadTypes(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.preferT9(true)

	r.focusOn(1)
	r.keys("0", "7", "3", "0")
	if got := r.value("time"); got != "0730" {
		t.Fatalf("the time is %q", got)
	}
	r.keys("left", "backspace")
	if got := r.value("time"); got != "070" {
		t.Fatalf("← and Backspace: %q", got)
	}
	r.keys("*", "#")
	if got := r.value("time"); got != "070" {
		t.Fatalf("keys a number's keypad does not have typed: %q", got)
	}

	r.focusOn(2)
	r.key("0", true)
	r.keys("4", "4", "*", "#")
	if got := r.value("tel"); got != "+44*#" {
		t.Fatalf("the number is %q", got)
	}

	r.focusOn(0)
	r.keys("#", "#", "#")
	if got := r.keypad().Rows[3][2].Sub; got != "Abc" {
		t.Fatalf("after # three times the mode is %q", got)
	}
	if got := r.keypad().Rows[1][0].Sub; got != "GHI" {
		t.Errorf("4's letters in Abc: %q", got)
	}
	r.keys("4", "4", "right", "4", "4", "4", "right")
	if got := r.value("name"); got != "Hi" {
		t.Fatalf("multi-tap typed %q", got)
	}
	r.keys("#", "#", "#")
	r.keys("9", "4", "6", "6", "4")
	var cands bool
	dev, _ := DeviceByID("bar-t9")
	_ = r.c.onLoop(func() error { f := r.c.Frame(dev); cands = len(f.IME) > 0 && f.Keypad != nil; return nil })
	if !cands {
		t.Fatal("no candidates above the keypad")
	}
	r.key(KeyEnter, false)
	before := r.value("name")
	got, ok := strings.CutPrefix(before, "Hi")
	for _, c := range got {
		ok = ok && unicode.Is(unicode.Han, c)
	}
	if !ok || got == "" {
		t.Fatalf("pinyin 94664 and OK typed %q", before)
	}
	r.key("#", true)
	r.keys("5")
	if got := r.value("name"); got != before+"5" {
		t.Fatalf("# held, then 5: %q", got)
	}
}

// A field that takes more than the digits (its Accept) gets a key for
// each, labelled with what it types: a number's beside 0, left then right,
// where a phone number's * and # are, the others from the left of a row
// above; a phone number's keypad has * # + already. Each character once,
// four at most, none for a digit, a space or a control; a text field's
// keypad (the 9-key pad preferred) and a date's get none. The layouts are
// the same.
func TestSoftKeypadAcceptedKeys(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.preferT9(true)
	r.push(acceptForm)
	pad := "1 2 3 backspace / 4 5 6 left / 7 8 9 right / "
	for i, want := range []struct{ layout, keys string }{
		{keypadDigits, pad + "+ 0 : enter /"},
		{keypadDigits, pad + ". 0 _ enter /"},
		{keypadPhone, ", _ _ _ / " + pad + "* 0 # enter /"},
		{keypadDigits, ". , _ _ / " + pad + "+ 0 : enter /"},
		{keypadText, pad + "* 0 # enter /"},
		{keypadDate, pad + "down 0 up enter /"},
	} {
		r.focusOn(i)
		var keys []string
		for _, row := range r.keypad().Rows {
			for _, k := range row {
				if k.Style == "" && k.Label != k.ID {
					t.Errorf("on %s the key %+v", acceptForm.Body[i].ID, k)
				}
				keys = append(keys, cmp.Or(k.ID, "_"))
			}
			keys = append(keys, "/")
		}
		if got := strings.Join(keys, " "); got != want.keys || r.layout() != want.layout {
			t.Errorf("on %s the keypad is %q: %q, want %q: %q", acceptForm.Body[i].ID, r.layout(), got, want.layout, want.keys)
		}
	}
}

// The accepted keys type themselves in one tap, held or not: the alarm's
// +10 and 7:30, an amount's 12.5 (a keyboard's Fn layer, which has 0 on
// the full stop, leaving its . as it is), two numbers with a comma between
// them; a key the field's keypad lacks types nothing.
func TestSoftKeypadTypesAcceptedKeys(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.push(acceptForm)
	r.focusOn(0)
	r.keys("+", "1", "0")
	if got := r.value("alarm"); got != "+10" {
		t.Fatalf("the alarm's time is %q", got)
	}
	r.keys("backspace", "backspace", "backspace", "7")
	r.key(":", true)
	r.keys("3", "0")
	if got := r.value("alarm"); got != "7:30" {
		t.Fatalf("the alarm's time is %q, : held", got)
	}

	_ = r.c.onLoop(func() error { r.c.SetFnLayer(testFnLayer); return nil })
	r.focusOn(1)
	r.keys("1", "2", ".", "5", "+", ":")
	if got := r.value("amount"); got != "12.5" {
		t.Fatalf("the amount is %q", got)
	}

	r.focusOn(2)
	r.key("0", true)
	r.keys("4", "4", ",", "1", "0")
	if got := r.value("to"); got != "+44,10" {
		t.Fatalf("the numbers are %q", got)
	}
	r.focusOn(3)
	r.keys("-", "x", " ")
	r.focusOn(4)
	r.keys("+")
	if got := r.value("many") + r.value("text"); got != "" {
		t.Fatalf("keys their keypads lack typed %q", got)
	}
}

// Where the 9-key pad is preferred, an e-mail or web address's keypad is
// the 9-key pad under a row of @ . - _ .com, each key labelled with what
// it types: in one touch, held or not, after the word or letter being
// composed; * says it opens the symbol table. A text field's keypad has
// no such keys.
func TestSoftKeypadAddress(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.preferT9(true)
	r.focusOn(5)
	k := r.keypad()
	if r.layout() != keypadAddress || k == nil || len(k.Rows) != 5 {
		t.Fatalf("the keypad under an e-mail field: %q %+v", r.layout(), k)
	}
	var top []string
	for _, key := range k.Rows[0] {
		if key.Label != key.ID || key.Sub != "" {
			t.Errorf("an address key %+v", key)
		}
		top = append(top, key.ID)
	}
	if got := strings.Join(top, " "); got != "@ . - _ .com" {
		t.Errorf("the address keys are %q", got)
	}
	if got := k.Rows[4][0]; got.ID != "*" || got.Sub != tr.T("Symbols") {
		t.Errorf("* is %+v", got)
	}
	if got := k.Rows[1][1]; got.ID != "2" || got.Sub != "abc" {
		t.Errorf("2 is %+v", got)
	}

	r.keys("4", "6", "6", "3")
	r.key("@", false)
	word := r.value("mail")
	if !regexp.MustCompile(`^[a-z]{4}@$`).MatchString(word) {
		t.Fatalf("4663 then @ typed %q", word)
	}
	r.keys("#", "#")
	if got := r.keypad().Rows[4][2].Sub; got != "abc" {
		t.Fatalf("after # twice the mode is %q", got)
	}
	r.keys("5", "5")
	r.key(".com", true)
	r.keys("-", "_", ".")
	if got := r.value("mail"); got != word+"k.com-_." {
		t.Fatalf("the address is %q", got)
	}

	r.focusOn(6)
	if got := r.layout(); got != keypadAddress {
		t.Fatalf("under a web address the keypad is %q", got)
	}
	r.focusOn(0)
	r.keys("@", ".com")
	if got := r.value("name"); got != "" || len(r.keypad().Rows) != 4 {
		t.Fatalf("a text field's keypad typed %q", got)
	}
	r.key("*", false)
	if got := r.keypad(); got != nil || len(r.c.overlays) == 0 {
		t.Fatal("* opened no symbol table")
	}
}

// A page opened after one has gone may get its address, and its fields are
// others all the same to the input method. Opened again, the account's
// sign-in started its e-mail field in pinyin, as the 9-key pad was left,
// not in English, and # went on to strokes, not to Abc (r102's pixel
// selftest, once in some 25 runs). Here the page opened again is put at
// the address of the first, as the allocator may.
func TestSoftKeypadFieldOfAPageAtAnAddressGone(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.preferT9(true)
	mail := ui.Screen{ID: "acctcode", Title: "Account", Body: []ui.Node{
		{Kind: ui.KindInput, ID: "user", Placeholder: "E-mail address", Keyboard: ui.KeyboardEmail},
	}}
	// The time field takes digits, as the sign-in's code does: the input
	// method keeps the e-mail field as the last it typed into.
	r.focusOn(1)
	var at *View
	open := func() {
		t.Helper()
		_ = r.c.onLoop(func() error {
			v := r.a.page(mail)
			if at == nil {
				at = v
			} else {
				*at = *v
			}
			r.a.stack = append(r.a.stack, at)
			return nil
		})
		r.drawn()
	}

	open()
	var m ime.Mode
	_ = r.c.onLoop(func() error { m = r.c.ime.Mode(); return nil })
	if m != ime.En {
		t.Fatalf("in the e-mail field the mode is %q", m)
	}
	r.send(ui.Msg{T: ui.MsgPop})
	until(t, r.c, "the form", func() bool { return title(r.a) == "Form" })
	r.drawn()
	_ = r.c.onLoop(func() error { r.c.SetKeypad("t9"); return nil })
	open()
	r.key("#", false)
	if got := r.keypad().Rows[4][2].Sub; got != "Abc" {
		t.Fatalf("opened again at the address of the one before: after # the mode is %q, want Abc", got)
	}
}

// * says what a tap on it does now, in the frame as composing starts and
// ends: Symbols with nothing composed and while a multi-tap letter waits
// (* puts it in and opens the symbol table); the next pinyin reading
// while pinyin has several; the next word while one is composed, and
// Symbols again once it went in; nothing amid strokes, where * does
// nothing, and in 123, where it types *. The address keypad's the same.
func TestSoftKeypadStarSaysWhatItDoes(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.preferT9(true)
	star := func(want, when string) {
		t.Helper()
		k := r.keypad()
		if k == nil {
			t.Fatalf("%s: no keypad", when)
		}
		key := k.Rows[len(k.Rows)-1][0]
		if key.ID != "*" || key.Sub != want {
			t.Errorf("%s: * is %+v, want %q under it", when, key, want)
		}
	}
	symbols := tr.T("Symbols")
	star(symbols, "nothing composed")
	r.keys("6", "4")
	star(tr.T("Next pinyin"), "pinyin 64")
	r.key("*", false)
	star(tr.T("Next pinyin"), "pinyin 64, the next reading")
	r.keys("backspace", "backspace")
	star(symbols, "64 deleted")
	r.key("#", false)
	r.keys("2", "5")
	star("", "strokes 25")
	r.keys("backspace", "backspace", "#")
	r.keys("4", "6", "6", "3")
	star(tr.T("Next"), "English 4663")
	word := ""
	_ = r.c.onLoop(func() error { word = r.c.ime.Preedit(); return nil })
	r.key("*", false)
	star(tr.T("Next"), "English 4663, the next word")
	overlays := 0
	_ = r.c.onLoop(func() error { overlays = len(r.c.overlays); return nil })
	if got := r.value("name"); got != "" || overlays > 0 {
		t.Fatalf("* while composing typed %q or opened the symbols", got)
	}
	r.key(KeyEnter, false)
	if got := r.value("name"); got == "" || got == word {
		t.Fatalf("after * and OK the field holds %q (the first word %q)", got, word)
	}
	star(symbols, "the word in")
	r.key("#", false)
	r.key("4", false)
	star(symbols, "a multi-tap letter waiting")
	r.key("#", true)
	star("", "123")

	r.focusOn(5)
	star(symbols, "an e-mail address, nothing composed")
	r.keys("4", "6")
	star(tr.T("Next"), "an e-mail address, 46")
	r.key(KeyEnter, false)
	star(symbols, "an e-mail address, the word in")
}

// Back puts the keypad away, the field keeping the focus; the next Back
// goes back. A tap on the field brings it back, and so does the focus
// coming back to it.
func TestSoftKeypadBack(t *testing.T) {
	if !alone(t) {
		return
	}
	r := keypadRig(t)
	r.focusOn(1)
	back := func() {
		r.drawn()
		r.tap(120, 26, TouchHit{Area: "title"})
		r.idle()
	}
	back()
	if got := r.layout(); got != "" {
		t.Fatalf("after Back the keypad is %q", got)
	}
	if got := title(r.a); got != "Form" || r.focus() != "time" {
		t.Fatalf("Back with the keypad up left the field: on %q, the focus on %q", got, r.focus())
	}
	r.key("5", false)
	if got := r.value("time"); got != "" {
		t.Fatalf("a key of the keypad put away typed %q", got)
	}
	r.focusOn(1)
	if got := r.layout(); got != keypadDigits {
		t.Fatalf("tapped, the field's keypad is %q", got)
	}
	back()
	press := func(k string) {
		_ = r.c.onLoop(func() error { r.c.Press(Named(k)); return nil })
		r.drawn()
	}
	press(KeyDown)
	if got := r.focus(); got != "tel" || r.layout() != keypadPhone {
		t.Fatalf("down: the focus on %q, the keypad %q", got, r.layout())
	}
	press(KeyUp)
	if got := r.layout(); got != keypadDigits {
		t.Fatalf("the focus back on the field, its keypad is %q", got)
	}
	back()
	back()
	until(t, r.c, "back on the list", func() bool { return title(r.a) == "List" })
}

// The address keypad as phone-paint lays it out: its five keys in a row
// above the 9-key pad's four, all across the screen, OK just above the
// soft keys; a touch on @ or .com types it.
func TestSoftKeypadAddressOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	form := ui.Screen{ID: "form", Title: "Form", Body: []ui.Node{keypadForm.Body[5]}}
	r, step, _ := appSteps(t, form, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	step("buttons-only", "on")
	step("keypad", "t9")
	step("sku-touch", "on")
	step("setting", ui.SettingSoftKeypadT9+" 1")
	step("soft-keypad", "address")
	step("imemode", "abc")
	for _, k := range []string{"2", "@", "3", ".com"} {
		step("touch", "tap key "+k)
	}
	if got := r.C.current().top().inputs["mail"]; got != "a@d.com" {
		t.Fatalf("the address is %q", got)
	}
	w, h := r.touchSize()
	keys := r.C.layout.Keys
	if len(keys) != 21 {
		t.Fatalf("the address keypad has %d keys laid out: %+v", len(keys), keys)
	}
	for i, k := range keys[:5] {
		if k.ID != addressKeys[i] || k.Y != keys[0].Y || k.W != keys[0].W || k.Y+k.H > keys[5].Y || k.X < 0 || k.X+k.W > w {
			t.Errorf("address key %d at %+v (the next row at %v, the frame %v wide)", i, k, keys[5].Y, w)
		}
	}
	if last := keys[len(keys)-1]; last.ID != KeyEnter || last.Y+last.H > h-20 || last.Y+last.H < h-30 {
		t.Fatalf("OK at %+v, not just above the soft keys (the frame %v high)", last, h)
	}
}

// The alarm's keypad as phone-paint lays it out: + and : in the bottom
// row, left and right of 0, as wide as it; a touch on them types them.
func TestSoftKeypadAcceptedKeysOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	form := ui.Screen{ID: "form", Title: "Form", Body: []ui.Node{acceptForm.Body[0]}}
	r, step, _ := appSteps(t, form, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	step("buttons-only", "on")
	step("keypad", "t9")
	step("sku-touch", "on")
	step("soft-keypad", "digits")
	for _, k := range []string{"+", "1", "0", "backspace", "backspace", "backspace", "7", ":", "3", "0"} {
		step("touch", "tap key "+k)
	}
	if got := r.C.current().top().inputs["alarm"]; got != "7:30" {
		t.Fatalf("the time is %q", got)
	}
	keys := r.C.layout.Keys
	if len(keys) != 16 {
		t.Fatalf("the alarm's keypad has %d keys laid out: %+v", len(keys), keys)
	}
	plus, zero, colon := keys[12], keys[13], keys[14]
	if plus.ID != "+" || zero.ID != "0" || colon.ID != ":" || plus.Y != zero.Y || colon.Y != zero.Y ||
		plus.W != zero.W || colon.W != zero.W || plus.X+plus.W > zero.X || zero.X+zero.W > colon.X {
		t.Fatalf("the bottom row: %+v %+v %+v", plus, zero, colon)
	}
}

// in-view passes once the row shows whole in the body as the renderer
// laid it out, and says where it is when not: the line above the field
// with the focus shows over the on-screen keypad, one far above is
// scrolled away and the one below is under the keypad. A row that is the
// text goes before one that holds it.
func TestInViewStep(t *testing.T) {
	if !alone(t) {
		return
	}
	form := ui.Screen{ID: "form", Title: "Form"}
	for i := 1; i <= 8; i++ {
		form.Body = append(form.Body, ui.Node{Kind: ui.KindText, Text: fmt.Sprintf("Line %d", i)})
	}
	form.Body[0].Text = "Line 1: the E-mail"
	form.Body = append(form.Body, keypadForm.Body[5], ui.Node{Kind: ui.KindText, Text: "Below the field", Style: ui.StyleWarn})
	r, step, _ := appSteps(t, form, prebuilt.Paint(t), "--headless", "--snap-dir", t.TempDir())
	step("in-view", "Below the field")
	step("buttons-only", "on")
	step("keypad", "t9")
	step("sku-touch", "on")
	step("setting", ui.SettingSoftKeypadT9+" 1")
	step("soft-keypad", "address")
	step("in-view", "E-mail")
	step("in-view", "Line 8 3000")
	for _, row := range []string{"Below the field", "Line 1", "Nothing"} {
		if err := r.step("in-view", row+" 300"); err == nil {
			t.Errorf("%q in view", row)
		} else {
			t.Log(err)
		}
	}
}

// keypadSteps is the selftest's runner on phone-paint as built here
// (touchSteps) with the form on screen (appSteps).
func keypadSteps(t *testing.T) (*Runner, func(cmd, arg string)) {
	t.Helper()
	paint := prebuilt.Paint(t)
	form := keypadForm
	form.Body = append([]ui.Node{form.Body[1]}, form.Body[0])
	r, step, _ := appSteps(t, form, paint, "--headless", "--snap-dir", t.TempDir())
	return r, step
}

// appSteps is the selftest's runner on a renderer (args its own) with an
// app in front that the test plays: it answers the Shell's pings and has
// s on screen; show updates s (by its ID) to another.
func appSteps(t *testing.T, s ui.Screen, renderer string, args ...string) (r *Runner, step func(cmd, arg string), show func(ui.Screen)) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "apps", "test.form")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id":"test.form","name":"Form","exec":"none"}`), 0o644)
	run, err := os.MkdirTemp("", "keypad-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), RunDir: run, StateDir: filepath.Join(root, "state"), Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	sleep := exec.Command("sleep", "60")
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sleep.Process.Kill(); _ = sleep.Wait() })
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	app, shell := os.NewFile(uintptr(fds[0]), "app"), os.NewFile(uintptr(fds[1]), "shell")
	t.Cleanup(func() { app.Close() })
	c.Adopt([]Inherited{{ID: "test.form", Pid: sleep.Process.Pid, File: shell, Major: ui.ProtoMajor}})
	c.setForeground(c.appByID("test.form"))
	send := func(m ui.Msg) {
		b, _ := json.Marshal(m)
		_, _ = app.Write(append(b, '\n'))
	}
	go func() {
		rd := bufio.NewReader(app)
		for {
			line, err := rd.ReadBytes('\n')
			if err != nil {
				return
			}
			var m ui.Msg
			if json.Unmarshal(line, &m) == nil && m.T == ui.MsgPing {
				send(ui.Msg{T: ui.MsgPong, Value: m.Value})
			}
		}
	}()
	dev, _ := DeviceByID("bar-t9")
	g, err := StartGUI(c, renderer, dev, args...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	r = &Runner{C: c, GUI: g, Out: io.Discard, Scale: 1}
	step = func(cmd, arg string) {
		t.Helper()
		if err := r.step(cmd, arg); err != nil {
			t.Fatalf("%s %s: %v", cmd, arg, err)
		}
	}
	send(ui.Msg{T: ui.MsgPush, Screen: &s})
	step("at", "test.form/"+s.ID)
	return r, step, func(s ui.Screen) { send(ui.Msg{T: ui.MsgUpdate, Screen: &s}) }
}

// The keypad as phone-paint draws it: none for a SKU without a touchscreen,
// though the headless renderer takes touches; on one with a touchscreen its
// keys where the renderer laid them out, above the soft keys; a touch on
// one is that key pressed, on the gap beside 0 nothing (and in text, the
// 9-key pad preferred, multi-tap and pinyin); Back puts it away.
func TestSoftKeypadOnPhonePaint(t *testing.T) {
	if !alone(t) {
		return
	}
	r, step := keypadSteps(t)
	c := r.C
	value := func(id string) string { return c.current().top().inputs[id] }
	step("buttons-only", "on")
	step("keypad", "t9")
	step("soft-keypad", "none")
	step("sku-touch", "on")
	step("soft-keypad", "digits")
	for _, k := range []string{"0", "7", "3", "0"} {
		step("touch", "tap key "+k)
	}
	if got := value("time"); got != "0730" {
		t.Fatalf("the time is %q", got)
	}
	_, h := r.touchSize()
	keys := c.layout.Keys
	if len(keys) != 14 {
		t.Fatalf("the digits' keypad has %d keys laid out: %+v", len(keys), keys)
	}
	last := keys[len(keys)-1]
	if last.ID != KeyEnter || last.Y+last.H > h-20 || last.Y+last.H < h-30 {
		t.Fatalf("OK at %+v, not just above the soft keys (the frame %v high)", last, h)
	}
	gap := keys[len(keys)-2]
	step("touch", fmt.Sprintf("tap %.0f %.0f", gap.X-gap.W/2, gap.Y+gap.H/2))
	if got := value("time"); got != "0730" {
		t.Fatalf("the gap beside 0 typed: %q", got)
	}
	step("setting", ui.SettingSoftKeypadT9+" 1")
	step("touch", "tap row Name")
	step("soft-keypad", "text")
	for _, k := range []string{"#", "#", "#", "2", "3", "right", "#", "#", "#", "9", "4", "6", "6", "4"} {
		step("touch", "tap key "+k)
	}
	step("touch", "tap key enter")
	if got := value("name"); !regexp.MustCompile(`^Ad\p{Han}+$`).MatchString(got) {
		t.Fatalf("the name is %q", got)
	}
	step("touch", "tap 50% 26")
	step("soft-keypad", "text")
	step("touch", "tap 50% 26")
	step("soft-keypad", "none")
	step("at", "test.form/form")
	if _, err := r.gestureOf("tap key 5"); err == nil {
		t.Fatal("a key of the keypad put away was aimed at")
	}
}
