package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

// onKeypad builds the browser's screens for keypad k (ui.EnvKeypad) for
// the rest of t. No browser may be running: its loop reads keypad.
func onKeypad(t *testing.T, k string) {
	old := keypad
	keypad = func() string { return k }
	t.Cleanup(func() { keypad = old })
}

// keyed is the first of acts on key k, as the Shell finds the action of a
// key pressed (hidden ones too); nil none.
func keyed(acts []ui.Action, k string) *ui.Action {
	for i := range acts {
		if acts[i].Key == k {
			return &acts[i]
		}
	}
	return nil
}

// keysOnce: no two of acts share a key.
func keysOnce(t *testing.T, acts []ui.Action) {
	t.Helper()
	seen := map[string]string{}
	for _, a := range acts {
		if id, ok := seen[a.Key]; ok && a.Key != "" {
			t.Errorf("%s and %s are both on %q", id, a.ID, a.Key)
		}
		seen[a.Key] = a.ID
	}
}

// The page's digits (14 §5) on each keypad: on a 9-key pad (ref-t9,
// ref-flip) the menu shows them, the letters the actions had answering
// hidden; on a keyboard (ref-qwerty) and a touchscreen phone the menu
// shows the letters, the digits answering hidden. The scroll rows show
// their digits on each, last, and so does Reading mode its *. Reload has no
// digit: its row shows r on each, so a 9-key pad reaches it in the menu.
// While finding, # is the next match and Find in page keeps its letter
// alone. No two actions share a key. Before, the page had no digits.
func TestPageDigits(t *testing.T) {
	i18ntest.SetLang(t, "en")
	digit := map[string]string{"pagetop": "1", "pageup": "2", "zoomin": "3", "pages": "5", "pagebottom": "7",
		"pagedown": "8", "zoomout": "9", "address": "0", "reader": "*", "find": "#"}
	letter := map[string]string{"zoomin": "+", "pages": "w", "zoomout": "-", "address": "g", "find": "s"}
	for _, pad := range []string{ui.KeypadT9, ui.KeypadQwerty, ""} {
		t.Run("keypad="+pad, func(t *testing.T) {
			onKeypad(t, pad)
			b := &browser{}
			onPage(b, "https://a.example/")
			s := b.pageScreen()
			keysOnce(t, s.Actions)
			for id, d := range digit {
				a := keyed(s.Actions, d)
				if a == nil || a.ID != id {
					t.Errorf("%s: %+v, want %s", d, a, id)
					continue
				}
				if letter[id] == "" {
					if a.Hidden {
						t.Errorf("%s is hidden", id)
					}
					continue
				}
				o := keyed(s.Actions, letter[id])
				if o == nil || o.ID != id {
					t.Errorf("%s: %+v, want %s", letter[id], o, id)
					continue
				}
				shown, hidden := a, o
				if pad != ui.KeypadT9 {
					shown, hidden = o, a
				}
				if shown.Hidden || !hidden.Hidden {
					t.Errorf("%s shows %+v, hides %+v", id, shown, hidden)
				}
			}
			if a := actionOf(s, ui.WebReload); a == nil || a.Key != "r" || a.Hidden {
				t.Errorf("reload: %+v, want its row on r", a)
			}
			var rows []string
			for _, a := range s.Actions {
				if !a.Hidden {
					rows = append(rows, a.ID)
				}
			}
			if !slices.Equal(rows[len(rows)-4:], []string{"pagetop", "pageup", "pagedown", "pagebottom"}) {
				t.Errorf("the menu's rows: %q, want the scroll rows last", rows)
			}

			b.finding = "needle"
			s = b.pageScreen()
			keysOnce(t, s.Actions)
			for k, id := range map[string]string{"#": ui.WebFindNext, "n": ui.WebFindNext, "s": "find"} {
				if a := keyed(s.Actions, k); a == nil || a.ID != id {
					t.Errorf("while finding, %s: %+v, want %s", k, a, id)
				}
			}
		})
	}
}

// Each digit does its action on the page (the Shell sends the first
// action on the key pressed, 14 §5): 1, 2, 7 and 8 have the Shell scroll
// the page (web.control's scroll top, up, bottom, down), 3 and 9 zoom it a
// step in and out, 0 opens the address bar, 5 the list of pages, * the page
// in reading mode, # Find in page and, while finding, the next match; r
// reloads it.
func TestPageDigitActions(t *testing.T) {
	b, shell, msgs := running(t)
	on(b, func() { b.client = &http.Client{Transport: offline{}} })
	on(b, func() { b.start("open:https://a.example/") })
	s := pageWith(t, msgs, "the page not pushed", shows("p1"))
	press := func(k string) {
		t.Helper()
		a := keyed(s.Actions, k)
		if a == nil {
			t.Fatalf("nothing on %s: %+v", k, s.Actions)
		}
		act(b, "page", "p1", a.ID, nil)
	}
	// controlled is the next web.control the browser asks, answered.
	controlled := func(why string) ui.WebControlArgs {
		t.Helper()
		m := sent(t, msgs, why+": no web.control", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapWebControl })
		_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true})
		var args ui.WebControlArgs
		if err := json.Unmarshal(m.Args, &args); err != nil {
			t.Fatal(err)
		}
		if args.Screen != "page" || args.Node != "p1" {
			t.Fatalf("%s: %+v, not the page's", why, args)
		}
		return args
	}
	for _, c := range []struct {
		key, op, text string
		value         float64
	}{
		{"1", ui.WebScroll, ui.ScrollTop, 0}, {"2", ui.WebScroll, ui.ScrollUp, 0},
		{"7", ui.WebScroll, ui.ScrollBottom, 0}, {"8", ui.WebScroll, ui.ScrollDown, 0},
		{"3", ui.WebZoom, "", 1.25}, {"9", ui.WebZoom, "", 0.75}, {"r", ui.WebReload, "", 0},
	} {
		press(c.key)
		if got := controlled(c.key); got.Op != c.op || got.Text != c.text || got.Value != c.value {
			t.Errorf("%s: %+v, want %s %q %g", c.key, got, c.op, c.text, c.value)
		}
	}
	opened := func(k, id string) {
		t.Helper()
		press(k)
		sent(t, msgs, k+" did not open "+id, func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen != nil && m.Screen.ID == id })
	}
	opened("0", "address")
	on(b, func() { b.popped("address") })
	opened("5", "pages")
	on(b, func() { b.popped("pages") })
	opened("*", readID(0))
	on(b, func() { b.popped(readID(0)) })
	opened("#", "find")
	act(b, "find", "q", "go", map[string]string{"q": "needle"})
	s = pageWith(t, msgs, "finding did not show the page", func(s ui.Screen) bool { return actionOf(s, ui.WebFindNext) != nil })
	if got := controlled("the find"); got.Op != ui.WebFind || got.Text != "needle" {
		t.Fatalf("the find: %+v", got)
	}
	press("#")
	if got := controlled("# while finding"); got.Op != ui.WebFindNext {
		t.Errorf("# while finding: %+v, want %s", got, ui.WebFindNext)
	}
}

// The start page says how the browser's keys go on the phone's keypad: on
// a 9-key pad the digits, on a keyboard the page keys (Fn with the arrows
// on the QWERTY keypads, a Bluetooth keyboard's own keys), on a
// touchscreen phone the menu. Before, it said the menu on each.
func TestStartHelpByKeypad(t *testing.T) {
	i18ntest.SetLang(t, "en")
	for pad, want := range map[string]string{ui.KeypadT9: "On a page, 2 and 8 scroll a screen", ui.KeypadQwerty: "On a page, Page Down and Page Up (Fn with ↓ ↑)",
		"": "On a page, the left soft key bookmarks"} {
		onKeypad(t, pad)
		s := (&browser{}).home("home", "")
		if !slices.ContainsFunc(s.Body, func(n ui.Node) bool { return strings.Contains(n.Text, want) }) {
			t.Errorf("keypad %q: the start page %+v does not say %q", pad, s.Body, want)
		}
	}
}

// The page's menu follows the keypad (ui.EventKeypad): on a 9-key phone it
// shows the address bar's 0; a keyboard paired, its g; the keyboard gone,
// the 0 again; on a touchscreen phone with none, the g. Before, it kept
// the keypad the browser started with.
func TestPageMenuFollowsTheKeypad(t *testing.T) {
	t.Setenv(ui.EnvKeypad, ui.KeypadT9)
	b, shell, msgs := running(t)
	on(b, func() { b.app.OnEvent = b.event })
	on(b, func() { b.start("open:https://a.example/") })
	shown := func(key string) func(ui.Screen) bool {
		return func(s ui.Screen) bool {
			a := actionOf(s, "address")
			return shows("p1")(s) && a != nil && a.Key == key
		}
	}
	pageWith(t, msgs, "the page not pushed with the address bar on 0", shown("0"))
	for _, c := range []struct{ pad, key string }{{ui.KeypadQwerty, "g"}, {ui.KeypadT9, "0"}, {"", "g"}} {
		if err := shell.Send(ui.Msg{T: ui.MsgEvent, Event: ui.EventKeypad, Value: c.pad}); err != nil {
			t.Fatal(err)
		}
		pageWith(t, msgs, "keypad "+c.pad+": the page's menu does not show the address bar on "+c.key, shown(c.key))
	}
}
