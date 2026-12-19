package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// speedRig is the standby screen with the demo contacts (snapCore's), the
// Phone app running (a stand-in) and keys as the speed dial file the Shell
// keeps holds them (no file when "").
func speedRig(t *testing.T, keys string) (*Core, *App) {
	t.Helper()
	c := snapCore(t)
	if keys != "" {
		p := filepath.Join(c.cfg.StateDir, "shell", "speed_dial.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(keys), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := &App{M: &Manifest{ID: appDialer, Name: "Phone", Icon: "P", Permissions: []string{ui.PermPhone, ui.PermContacts}}, running: true, ready: true,
		out: make(chan outbound, appOutQueue)}
	d.stack = []*View{newView(ui.Screen{ID: "main"})}
	c.apps = append(c.apps, d)
	c.GoHome()
	return c, d
}

// phoneOpened drains what the Phone app was sent and returns the deep
// links it was opened with.
func phoneOpened(d *App) []string {
	defer func() { d.input, d.ping.sent = inputBarrier{}, time.Time{} }()
	var out []string
	for {
		select {
		case o := <-d.out:
			if o.m.T == ui.MsgEvent && o.m.Event == ui.EventOpen {
				out = append(out, o.m.Value)
			}
		default:
			return out
		}
	}
}

// holdDigit is a 9-key pad's digit held: the hold comes alone.
func holdDigit(c *Core, r string) { c.Key(Key{Name: KeyRunes, Runes: []rune(r), Long: true}) }

// A digit 2 to 9 held on the standby screen calls the contact on that key.
// On a keyboard the hold comes after the letter the key typed at the press,
// whose search goes first, and the digit is the key's Fn character. A key
// with no contact offers to put one there, from the contacts' numbers.
// Before, a held digit typed itself into the Phone app's number as a press
// does, and nothing put a contact on a key.
func TestSpeedDialHeldOnStandby(t *testing.T) {
	c, d := speedRig(t, `[{"key":"2","number":"13800000001"},{"key":"3","number":"13800000002"}]`)
	holdDigit(c, "2")
	if got := phoneOpened(d); !slices.Equal(got, []string{"speed:13800000001"}) || c.fg != d {
		t.Fatalf("held 2: the Phone app was opened with %q, in front %v", got, c.fg)
	}

	c.GoHome()
	c.SetFnLayer(testFnLayer)
	c.Key(Runes("r"))
	if m, ok := overlayOf[*menuOverlay](c); !ok || !m.palette {
		t.Fatalf("the press opened no search: %+v", c.overlays)
	}
	c.Key(Key{Name: KeyRunes, Runes: []rune("r"), Long: true, Retype: true})
	if got := phoneOpened(d); !slices.Equal(got, []string{"speed:13800000002"}) || len(c.overlays) != 0 || c.fg != d {
		t.Fatalf("held r (Fn 3): opened with %q, %d overlays, in front %v", got, len(c.overlays), c.fg)
	}

	c.GoHome()
	holdDigit(c, "4")
	o := confirm(t, c, tr.T("Speed dial: no contact on key %s yet. Choose one?", "4"))
	if got := phoneOpened(d); len(got) != 0 || c.fg != nil {
		t.Fatalf("a free key: opened with %q, in front %v", got, c.fg)
	}
	o.onYes()
	m, ok := overlayOf[*menuOverlay](c)
	if !ok || m.title != tr.T("Speed dial %s · choose a contact", "4") {
		t.Fatalf("no contact picker: %+v", c.overlays)
	}
	m.query = "13800000002"
	vis := m.visible()
	if len(vis) != 1 {
		t.Fatalf("%q finds %d", m.query, len(vis))
	}
	c.popOverlay(m)
	vis[0].run()
	toastIs(t, c, tr.T("Speed dial %s: %s", "4", "\u674e\u56db"))
	var kept []struct{ Key, ID, Number string }
	raw, err := os.ReadFile(filepath.Join(c.cfg.StateDir, "shell", "speed_dial.json"))
	if err != nil || json.Unmarshal(raw, &kept) != nil || len(kept) != 3 || kept[2].Key != "4" || kept[2].Number != "13800000002" || kept[2].ID == "" {
		t.Fatalf("kept %s (%v)", raw, err)
	}
	holdDigit(c, "4")
	if got := phoneOpened(d); !slices.Equal(got, []string{"speed:13800000002"}) {
		t.Fatalf("held 4 once assigned: opened with %q", got)
	}
}

// Locked, in a call or away from the standby screen a held digit calls no
// speed dial key, and 1 (voicemail's key on other phones) is none: it
// starts a number in the Phone app as before.
func TestSpeedDialOnlyOnStandby(t *testing.T) {
	keys := `[{"key":"2","number":"13800000001"}]`
	c, d := speedRig(t, keys)
	holdDigit(c, "1")
	if got := phoneOpened(d); !slices.Equal(got, []string{"dial:1"}) {
		t.Errorf("held 1: opened with %q", got)
	}

	c.GoHome()
	c.cells = map[string]ui.TelCall{"c1": {ID: "c1", Number: "152", Dir: "out", State: "active"}}
	holdDigit(c, "2")
	if got := phoneOpened(d); slices.ContainsFunc(got, speedLink) {
		t.Errorf("held 2 in a call: opened with %q", got)
	}
	c.cells = nil

	c.GoHome()
	c.openSystem("sys.notifs")
	holdDigit(c, "2")
	if got := phoneOpened(d); slices.ContainsFunc(got, speedLink) {
		t.Errorf("held 2 on the notifications: opened with %q", got)
	}

	for _, pin := range []bool{false, true} {
		c, _ := lockCore(t)
		c.cfg.StateDir = t.TempDir()
		p := filepath.Join(c.cfg.StateDir, "shell", "speed_dial.json")
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		_ = os.WriteFile(p, []byte(keys), 0o600)
		d := &App{M: &Manifest{ID: appDialer, Name: "Phone"}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
		c.apps = append(c.apps, d)
		c.lock.pin = pin
		c.lockNow("test")
		holdDigit(c, "2")
		if got := phoneOpened(d); slices.ContainsFunc(got, speedLink) || !c.locked() {
			t.Errorf("pin %v, locked: opened with %q, locked %v", pin, got, c.locked())
		}
	}
}

func speedLink(arg string) bool { return strings.HasPrefix(arg, "speed:") }
