package shell

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// The browser's digits (14-tui-route-and-app-framework.md §5): its page
// screen has actions on the keypad's digits, which scroll, zoom, open the
// address bar and find while the page's focus is in no text field.

var webDigitsPage = ui.Screen{ID: "page", Title: "Page", Actions: []ui.Action{
	{ID: "pagetop", Label: "Top of the page", Key: "1"}, {ID: "pagedown", Label: "Down a screen", Key: "8"},
	{ID: "reload", Label: "Reload", Key: "*"}, {ID: "find", Label: "Find in page", Key: "#"},
}, Body: []ui.Node{{Kind: ui.KindWeb, ID: "web", Src: "https://example.com/"}}}

// On a phone with a 9-key pad of its own (ref-t9, ref-flip) the digits are
// the app's shortcuts while the page's focus is on a link, held ones too
// (the pad says a held key once), and none goes to the page; in a field
// they type, a number field's as they are and a text field's through the
// input method (abc's letters), and the app gets none; out of the field
// they are its shortcuts again.
func TestWebPageDigitsAreTheAppsOutsideAField(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webFieldRigWith(t, keypadRigOn(t, SKU{Device: "bar-t9", Keypad: "t9"}), webDigitsPage)
	const page = `"url":"https://example.com/","title":"Long"`
	const link = `{` + page + `,"focus":"More","link":"https://example.com/more"}`
	none := func(what string) {
		t.Helper()
		for _, m := range r.sent() {
			if strings.Contains(m, `"t":"key"`) || strings.Contains(m, `"t":"value"`) {
				t.Fatalf("%s: the Shell sent the page %s", what, m)
			}
		}
	}
	r.said(link)
	r.sent()
	for _, c := range []struct{ key, action string }{{"8", "web pagedown"}, {"1", "web pagetop"}, {"*", "web reload"}, {"#", "web find"}} {
		r.do(func() { r.c.Key(Runes(c.key)) })
		r.action(c.action)
		none(c.key + " on a link")
	}
	r.do(func() { r.c.Key(LongRunes("8")) })
	r.action("web pagedown")
	none("8 held on a link")

	r.said(`{` + page + `,"focus":"Code","edit":"number","value":"","value_seq":0}`)
	r.sent()
	r.do(func() {
		r.c.Key(Runes("8"))
		r.c.Key(Runes("1"))
	})
	if texts, _ := r.typed(); !slices.Equal(texts, []string{"8", "81"}) {
		t.Fatalf("8, then 1 in a number field: the Shell set %q, want 8 and 81", texts)
	}
	r.noAction()

	r.said(`{` + page + `,"focus":"Message","edit":"text","value":"","value_seq":2}`)
	r.do(func() { r.c.SetIMEMode(string(ime.Lower)) })
	r.sent()
	r.do(func() {
		r.c.Key(Runes("2"))
		r.c.Key(Runes("3"))
	})
	if texts, _ := r.typed(); !slices.Equal(texts, []string{"a"}) {
		t.Fatalf("2, then 3 in a text field in abc: the Shell set %q, want a, d pending", texts)
	}
	r.noAction()

	r.said(link)
	r.sent()
	r.do(func() { r.c.Key(Runes("8")) })
	r.action("web pagedown")
	none("8 on a link after the field")
}

// The app's scroll (web.control's: the browser's digits) goes to the
// page's phone-webview; one to where the system names none is refused,
// and nothing goes. Before, the Shell had no scroll.
func TestWebControlScroll(t *testing.T) {
	if !alone(t) {
		return
	}
	r := webKeysRig(t)
	control := func(to string) (err error) {
		_ = r.c.onLoop(func() error {
			err = r.c.webControl(r.a, ui.WebControlArgs{Screen: "page", Node: "web", Op: ui.WebScroll, Text: to})
			return nil
		})
		return err
	}
	for _, to := range []string{ui.ScrollDown, ui.ScrollUp, ui.ScrollTop, ui.ScrollBottom} {
		if err := control(to); err != nil {
			t.Fatalf("scroll %s: %v", to, err)
		}
		r.sent("scroll "+to, `{"op":"scroll","t":"control","text":"`+to+`","value":0,"view":1}`)
	}
	if err := control("sideways"); err == nil {
		t.Error("a scroll sideways was taken")
	}
	r.sent("a scroll sideways")
}

// An app learns from its environment the keys the phone types with
// outside a text field: a 9-key pad's (ref-t9, ref-flip) or a keyboard's
// (ref-qwerty); none on a touchscreen phone (the 6T: its keypad on screen
// comes up for a text field alone). The browser's page menu shows its
// digits by it. Before, an app could not tell.
func TestAppsKnowTheKeypad(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{})
	r.c.SetKeypad(string(ime.T9Pad))
	a := r.launch(probeID)
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", a.proc.Pid))
	if err != nil {
		t.Fatal(err)
	}
	if want := ui.EnvKeypad + "=" + ui.KeypadT9; !slices.Contains(strings.Split(string(raw), "\x00"), want) {
		t.Fatalf("the app's environment on a 9-key phone has no %s", want)
	}
	r.c.kill(a)
	r.ended(a, 5*time.Second)

	r.c.SetKeypad(string(ime.QWERTY))
	if got, want := r.c.keypadEnv(), []string{ui.EnvKeypad + "=" + ui.KeypadQwerty}; !slices.Equal(got, want) {
		t.Errorf("on a keyboard phone: %q, want %q", got, want)
	}
	r.c.cfg.SKU.Touch = true
	if got := r.c.keypadEnv(); got != nil {
		t.Errorf("on a touchscreen phone: %q, want none", got)
	}
}
