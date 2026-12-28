package shell

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/factory"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// setupCore is stCore on a new phone whose product asks for the setup
// wizard, with Wi-Fi, a modem without a SIM card and an account server.
func setupCore(t *testing.T, state string) (*locTest, map[string]*App) {
	lt, apps := stCore(t)
	c := lt.c
	if state != "" {
		c.cfg.StateDir = state
	}
	_ = os.MkdirAll(c.cfg.StateDir+"/shell", 0o700)
	c.cfg.Setup, c.profile = true, &Profile{Setup: true}
	c.screen.alsSim = true
	c.wifi = newSimWifi()
	c.tel = &telStatus{Sim: "absent"}
	c.cfg.AccountURL = "http://127.0.0.1:1"
	return lt, apps
}

func setupFileOf(t *testing.T, c *Core) setupFile {
	t.Helper()
	var f setupFile
	raw, err := os.ReadFile(c.setupPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func atScreen(t *testing.T, c *Core, want string) {
	t.Helper()
	if got := c.ScreenID(); got != "system/"+want {
		t.Fatalf("the screen is %s, want %s", got, want)
	}
}

// focusOn moves the focus down to the row with that ID.
func focusOn(t *testing.T, c *Core, id string) {
	t.Helper()
	for range 20 {
		if v := c.sys.top(); v.focus == id {
			return
		}
		c.Key(Named(KeyDown))
	}
	t.Fatalf("no row %s on %s (focus %s)", id, c.ScreenID(), c.sys.top().focus)
}

func rowOf(c *Core, id string) (ui.Node, bool) {
	for _, n := range c.sys.top().S.Body {
		if n.ID == id {
			return n, true
		}
	}
	return ui.Node{}, false
}

// A new phone's first boot shows the wizard in front of standby, with
// location off; each step goes on with Next or the right softkey, Back
// goes to the step before, the end key does not leave it, and the last
// step ends it at standby. setup.json says how each step ended.
func TestSetupWizardSteps(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	c.loadSetup(true)
	atScreen(t, c, "sys.setup:language")
	if !c.settings.LocationOff {
		t.Fatal("location is on on a new phone")
	}
	if f := setupFileOf(t, c); f.Done || f.Step != setupLanguage {
		t.Fatalf("setup.json %+v", f)
	}
	c.Key(Named(KeyF4))
	atScreen(t, c, "sys.setup:language")
	c.Key(Named(KeyEsc))
	atScreen(t, c, "sys.setup:language")
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.setup:time")
	focusOn(t, c, "time-24")
	c.Key(Named(KeyEnter))
	if !c.settings.Clock12 {
		t.Fatal("the 24-hour clock did not go off")
	}
	if n, _ := rowOf(c, "time-24"); n.Checked || n.Role != ui.RoleSwitch || n.Trailing != "" {
		t.Fatalf("the switch shown, its state not in words beside it too: %+v", n)
	}
	c.Key(Named(KeyEsc))
	atScreen(t, c, "sys.setup:language")
	c.Key(Named(KeyEnter))
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:wifi")
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:sim")
	if _, ok := rowOf(c, "sim-pin"); ok {
		t.Fatal("a PIN row without a locked SIM")
	}
	c.tel = &telStatus{Sim: "pin"}
	c.refreshSystemTop()
	if _, ok := rowOf(c, "sim-pin"); !ok {
		t.Fatal("no PIN row for a locked SIM")
	}
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:account")
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:privacy")
	focusOn(t, c, "priv-loc")
	c.Key(Named(KeyEnter))
	if c.settings.LocationOff {
		t.Fatal("location did not come on")
	}
	focusOn(t, c, "setup-next")
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.setup:keys")
	focusOn(t, c, "setup-next")
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.idle")
	if c.setup.on || len(c.sys.stack) != 1 {
		t.Fatalf("the wizard is on %v, stack %d", c.setup.on, len(c.sys.stack))
	}
	f := setupFileOf(t, c)
	want := map[string]string{setupLanguage: setupDone, setupTime: setupSkipped, setupWifi: setupSkipped, setupSIM: setupSkipped,
		setupAccount: setupSkipped, setupPrivacy: setupDone, setupKeys: setupSkipped}
	if !f.Done || f.Step != "" || len(f.Steps) != len(want) {
		t.Fatalf("setup.json %+v", f)
	}
	for k, v := range want {
		if f.Steps[k] != v {
			t.Errorf("step %s: %q, want %q", k, f.Steps[k], v)
		}
	}
	c.GoHome()
	atScreen(t, c, "sys.idle")
}

// On a 9-key phone the step after the language is the text size, which a
// keyboard phone has not: the size chosen is in force at once (the frame's
// zoom) and the focus goes on to Continue; Back comes back to the step
// with that size chosen, and skipping it keeps the size. The selftest's
// setup off leaves the size the wizard chose.
func TestSetupTextSize(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	if slices.Contains(c.setupOrder(), "text") {
		t.Fatal("a text size step on a keyboard phone")
	}
	c.ime = &imeClient{keypad: ime.T9Pad}
	c.cfg.RunDir, c.cfg.Setup = t.TempDir(), false
	c.setup.file = setupFile{Done: true}
	c.saveSetup()
	r := &Runner{C: c}
	if err := r.setupStep("start"); err != nil {
		t.Fatal(err)
	}
	zoom := func() float64 {
		var f Frame
		c.lookFrame(&f)
		return f.Zoom
	}
	atScreen(t, c, "sys.setup:language")
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:text")
	if v := c.sys.top(); v.focus != "text:0" {
		t.Fatalf("the focus on %s, not on the size in force", v.focus)
	}
	focusOn(t, c, "text:2")
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.setup:text")
	if n, _ := rowOf(c, "text:2"); zoom() != 1.4 || !n.Checked || n.Role != ui.RoleRadio || c.sys.top().focus != "setup-next" {
		t.Fatalf("the larger size chosen: zoom %v, its row %+v, the focus on %s", zoom(), n, c.sys.top().focus)
	}
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.setup:time")
	if f := setupFileOf(t, c); f.Steps["text"] != setupDone {
		t.Fatalf("setup.json %+v", f)
	}
	c.Key(Named(KeyEsc))
	atScreen(t, c, "sys.setup:text")
	if v := c.sys.top(); v.focus != "text:2" {
		t.Fatalf("back on the step: the focus on %s", v.focus)
	}
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:time")
	r.setupEnd()
	if z := zoom(); z != 1.4 {
		t.Fatalf("setup off: zoom %v", z)
	}
}

// The wizard comes back to its step after a restart, and not once it has
// ended; steps the phone has nothing for are left out.
func TestSetupResumesAfterARestart(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	c.loadSetup(true)
	c.Key(Named(KeyF2))
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:wifi")
	again, _ := setupCore(t, c.cfg.StateDir)
	again.c.settings.LocationOff = false
	again.c.loadSetup(false)
	atScreen(t, again.c, "sys.setup:wifi")
	if again.c.settings.LocationOff {
		t.Fatal("the defaults were applied again")
	}
	again.c.wifi, again.c.tel, again.c.cfg.AccountURL = nil, nil, ""
	again.c.refreshSystemTop()
	if got := again.c.setupOrder(); !slices.Equal(got, []string{setupLanguage, setupTime, setupPrivacy, setupKeys}) {
		t.Fatalf("steps without Wi-Fi, a modem and accounts: %v", got)
	}
	atScreen(t, again.c, "sys.setup:privacy")
	again.c.Key(Named(KeyEsc))
	atScreen(t, again.c, "sys.setup:time")
	again.c.setupFinish()
	third, _ := setupCore(t, c.cfg.StateDir)
	third.c.loadSetup(true)
	atScreen(t, third.c, "sys.idle")
}

// Only a new data partition, with the product asking and no script
// running, starts the wizard; a phone in use before it came never shows it.
func TestSetupOnlyOnANewPhone(t *testing.T) {
	for _, tc := range []struct {
		name          string
		fresh, script bool
		product       bool
		on            bool
		written       bool
	}{
		{"new phone", true, false, true, true, true},
		{"in use before", false, false, true, false, true},
		{"a script", true, true, true, false, false},
		{"the product does not ask", true, false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lt, _ := setupCore(t, "")
			c := lt.c
			c.cfg.Setup, c.profile.Setup = !tc.script, tc.product
			c.loadSetup(tc.fresh)
			if c.setup.on != tc.on {
				t.Fatalf("on %v", c.setup.on)
			}
			_, err := os.Stat(c.setupPath())
			if (err == nil) != tc.written {
				t.Fatalf("setup.json written: %v", err)
			}
			if tc.written && !tc.on && !setupFileOf(t, c).Done {
				t.Fatal("not done")
			}
			if !tc.on && c.settings.LocationOff {
				t.Fatal("a new phone's defaults on a phone without the wizard")
			}
		})
	}
}

// While the state directory is read-only (the data partition mounted
// read-only, or on A/B not at all, when every phone looks new) the wizard
// neither begins nor comes back to its step, and writes nothing; a start
// that looks new keeps a new phone's defaults. The first start with the
// storage writable begins the wizard, or comes back to its step.
func TestSetupNotWhileTheStorageIsReadOnly(t *testing.T) {
	readOnly := func(state string) *Core {
		lt, _ := setupCore(t, state)
		lt.c.readOnly.Store(true)
		return lt.c
	}

	c := readOnly("")
	c.loadSetup(true)
	atScreen(t, c, "sys.idle")
	if c.setup.on {
		t.Fatal("the wizard began")
	}
	if _, err := os.Stat(c.setupPath()); err == nil {
		t.Fatal("setup.json written")
	}
	if !c.settings.LocationOff {
		t.Fatal("location is on on a start that looks new")
	}

	writable, _ := setupCore(t, c.cfg.StateDir)
	writable.c.loadSetup(true)
	atScreen(t, writable.c, "sys.setup:language")
	writable.c.Key(Named(KeyF2))
	writable.c.Key(Named(KeyF2))
	atScreen(t, writable.c, "sys.setup:wifi")

	ro := readOnly(c.cfg.StateDir)
	ro.loadSetup(false)
	atScreen(t, ro, "sys.idle")
	if ro.setup.on {
		t.Fatal("the wizard came back")
	}
	if f := setupFileOf(t, ro); f.Done || f.Step != setupWifi {
		t.Fatalf("setup.json %+v", f)
	}

	again, _ := setupCore(t, c.cfg.StateDir)
	again.c.loadSetup(false)
	atScreen(t, again.c, "sys.setup:wifi")
}

// linkOf is the deep link the running app was opened with last.
func linkOf(a *App) string {
	link := ""
	for {
		select {
		case o := <-a.out:
			if o.m.T == ui.MsgEvent && o.m.Event == ui.EventOpen {
				link = o.m.Value
			}
		default:
			return link
		}
	}
}

// The time zone, Wi-Fi and the account open Settings at their pages, each
// as Settings' only page (ui.LinkSettingsPage); its last Back, and the end
// key there, come back to the wizard's step, which shows the network the
// phone joined.
func TestSetupOpensSettingsAndComesBack(t *testing.T) {
	lt, apps := setupCore(t, "")
	c := lt.c
	open := func(row, page string) {
		t.Helper()
		focusOn(t, c, row)
		c.Key(Named(KeyEnter))
		if c.fg != apps[appSettings] {
			t.Fatalf("%s: in front: %v", row, c.fg)
		}
		if got := linkOf(apps[appSettings]); got != ui.LinkSettingsPage+page {
			t.Errorf("%s: opened at %q, want %q", row, got, ui.LinkSettingsPage+page)
		}
	}
	c.loadSetup(true)
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:time")
	open("time-zone", "zone")
	c.backOut()
	atScreen(t, c, "sys.setup:time")
	if c.fg != nil {
		t.Fatalf("in front after the time zone: %v", c.fg)
	}
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:wifi")
	open("wifi-pick", "wifi")
	c.setup.wifi = "Home"
	c.backOut()
	atScreen(t, c, "sys.setup:wifi")
	if c.fg != nil || c.sys.top().focus != "setup-next" {
		t.Fatalf("in front %v, focus %s", c.fg, c.sys.top().focus)
	}
	found := false
	for _, n := range c.sys.top().S.Body {
		found = found || n.Text == tr.T("Connected to %s", "Home")
	}
	if !found {
		t.Fatal("the network joined is not shown")
	}
	c.Key(Named(KeyEnter))
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:account")
	open("acct-sign", "accounts")
	c.GoHome()
	atScreen(t, c, "sys.setup:account")
}

// The selftest's setup step starts the wizard on a phone in use and, at
// the case's end, even after a restart, puts back what it changed and the
// setup.json it found.
func TestSetupSelftestStepPutsBack(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	c.cfg.RunDir = t.TempDir()
	c.cfg.Setup = false
	c.settings.AutoSystemUpdate = true
	c.setup.file = setupFile{Done: true, At: 7}
	c.saveSetup()
	r := &Runner{C: c}
	if err := r.setupStep("start"); err != nil {
		t.Fatal(err)
	}
	if err := r.setupStep("start"); err == nil {
		t.Fatal("started twice")
	}
	atScreen(t, c, "sys.setup:language")
	c.Key(Named(KeyEnter))
	focusOn(t, c, "time-24")
	c.Key(Named(KeyEnter))
	again, _ := setupCore(t, c.cfg.StateDir)
	again.c.cfg.RunDir, again.c.cfg.Setup = c.cfg.RunDir, false
	again.c.settings = c.settings
	again.c.loadSetup(false)
	atScreen(t, again.c, "sys.setup:time")
	r = &Runner{C: again.c}
	r.setupEnd()
	s := again.c.settings
	if s.Clock12 || s.LocationOff || !s.AutoSystemUpdate || again.c.setup.on {
		t.Fatalf("not put back: %+v, on %v", s, again.c.setup.on)
	}
	atScreen(t, again.c, "sys.idle")
	if f := setupFileOf(t, again.c); !f.Done || f.At != 7 || f.Step != "" {
		t.Fatalf("setup.json %+v", f)
	}
	if _, err := os.Stat(r.setupKeptPath()); err == nil {
		t.Fatal("the kept settings are left behind")
	}
	r.setupEnd()
}

// "Skip the rest" asks once, then ends the wizard with the steps left
// skipped.
func TestSetupSkipTheRest(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	c.loadSetup(true)
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.setup:time")
	c.Key(Named(KeyTab))
	m, ok := overlayOf[*menuOverlay](c)
	if !ok {
		t.Fatal("no options menu")
	}
	for range len(m.visible()) {
		if m.visible()[m.sel].label == tr.T("Skip the rest of setup") {
			break
		}
		c.Key(Named(KeyDown))
	}
	c.Key(Named(KeyEnter))
	o, ok := overlayOf[*confirmOverlay](c)
	if !ok {
		t.Fatal("no confirmation")
	}
	c.overlayShown[o] = time.Now().Add(-overlayArmDelay)
	c.Key(Named(KeyEnter))
	if len(c.overlays) != 0 {
		t.Fatalf("overlays left: %T", c.overlays[0])
	}
	atScreen(t, c, "sys.idle")
	f := setupFileOf(t, c)
	if !f.Done || f.Steps[setupLanguage] != setupDone || f.Steps[setupTime] != setupSkipped || f.Steps[setupKeys] != setupSkipped {
		t.Fatalf("setup.json %+v", f)
	}
}

// keysAt shows the wizard at its keys step.
func keysAt(t *testing.T, c *Core) {
	t.Helper()
	c.loadSetup(true)
	c.setup.file.Step = setupKeys
	c.setupShow()
	atScreen(t, c, "sys.setup:keys")
}

func keyRowIDs(c *Core) []string {
	var out []string
	for _, r := range c.setupKeyRows() {
		out = append(out, r.id)
	}
	return out
}

// tried: the keys step shows the row tried.
func tried(c *Core, id string) bool {
	n, ok := rowOf(c, setupKeyPrefix+id)
	return ok && n.Checked && n.Trailing == "✓"
}

// The keys step names the phone's own keys: the 9-key pad's or the
// keyboard's, and touch where the phone has a touchscreen; a phone with a
// touchscreen and no keys has only touch's.
func TestSetupKeysFollowTheKeypad(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	c.ime = &imeClient{keypad: ime.T9Pad}
	if got := keyRowIDs(c); !slices.Equal(got, []string{setupKeyOK, setupKeyOptions, setupKeyBack, setupKeyEnd, setupKeyDigits}) {
		t.Fatalf("9-key pad: %q", got)
	}
	c.ime = &imeClient{keypad: ime.QWERTY}
	c.cfg.SKU.Touch = true
	want := []string{setupKeyOK, setupKeyOptions, setupKeyBack, setupKeySearch, setupKeyLetters, setupKeyEnd, setupKeyTap, setupKeySwipe}
	if got := keyRowIDs(c); !slices.Equal(got, want) {
		t.Fatalf("keyboard and touch: %q", got)
	}
	c.inputs = inputDevices{n: 1, ok: 1, touch: 1}
	if got := keyRowIDs(c); !slices.Equal(got, []string{setupKeyTap, setupKeySwipe}) {
		t.Fatalf("a touchscreen and no keys: %q", got)
	}
}

// The selftest's wizard cases name the keyboard's rows alone, as on the
// developer machine; on the emulator, whose SKU has a touchscreen, they
// stand in for a SKU without one (sku-touch none), and sku-touch off gives
// the SKU's back.
func TestSetupKeysWithTheTouchscreenStoodInFor(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	c.ime = &imeClient{keypad: ime.QWERTY}
	c.cfg.SKU.Touch = true
	r := &Runner{C: c, Out: io.Discard}
	keys := []string{setupKeyOK, setupKeyOptions, setupKeyBack, setupKeySearch, setupKeyLetters, setupKeyEnd}
	touch := append(slices.Clone(keys), setupKeyTap, setupKeySwipe)
	for _, s := range []struct {
		arg  string
		want []string
	}{{"none", keys}, {"off", touch}, {"none", keys}, {"on", touch}, {"off", touch}} {
		if err := r.step("sku-touch", s.arg); err != nil {
			t.Fatalf("sku-touch %s: %v", s.arg, err)
		}
		if got := keyRowIDs(c); !slices.Equal(got, s.want) {
			t.Errorf("after sku-touch %s: %q, want %q", s.arg, got, s.want)
		}
	}
}

// The keys step has the user try each key: the first press of a row's key
// only marks the row tried and the step stays (Tab opens no options, Back
// and the end key do not leave, / opens no search); OK on a row tries OK.
// With every row tried the focus is on "Start using the phone", which ends
// the wizard with the step done.
func TestSetupKeysAreTried(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	keysAt(t, c)
	if n, _ := rowOf(c, setupKeyPrefix+setupKeyBack); n.Checked || !n.Focusable() {
		t.Fatalf("the Back row before it is tried: %+v", n)
	}
	for _, k := range []struct {
		key Key
		id  string
	}{
		{Named(KeyTab), setupKeyOptions},
		{Named(KeyEsc), setupKeyBack},
		{Runes("/"), setupKeySearch},
		{Runes("q"), setupKeyLetters},
		{Named(KeyF4), setupKeyEnd},
	} {
		c.Key(k.key)
		atScreen(t, c, "sys.setup:keys")
		if len(c.overlays) != 0 {
			t.Fatalf("%s opened %T", k.id, c.overlays[0])
		}
		if !tried(c, k.id) || c.sys.top().focus != setupKeyPrefix+k.id {
			t.Fatalf("%s: tried %v, focus %s", k.id, tried(c, k.id), c.sys.top().focus)
		}
	}
	if c.setupKeysTried() || c.sys.top().focus == "setup-next" {
		t.Fatal("all tried before OK")
	}
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.setup:keys")
	if !tried(c, setupKeyOK) || c.sys.top().focus != "setup-next" {
		t.Fatalf("OK: tried %v, focus %s", tried(c, setupKeyOK), c.sys.top().focus)
	}
	found := false
	for _, n := range c.sys.top().S.Body {
		found = found || n.Text == tr.T("All the keys tried")
	}
	if !found {
		t.Fatal("not told that all the keys are tried")
	}
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.idle")
	if f := setupFileOf(t, c); !f.Done || f.Steps[setupKeys] != setupDone {
		t.Fatalf("setup.json %+v", f)
	}
}

// Pressed again, a tried key does what it does on every step: Tab opens
// the options (an emergency call), Back goes to the step before. Trying
// can be skipped: the right softkey, or "Start using the phone" with rows
// left, ends the step skipped; coming back to the step starts it again.
func TestSetupKeysAgainAndSkipped(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	keysAt(t, c)
	c.Key(Named(KeyTab))
	c.Key(Named(KeyTab))
	m, ok := overlayOf[*menuOverlay](c)
	if !ok || !slices.ContainsFunc(m.visible(), func(e menuEntry) bool { return e.label == tr.T("Emergency call") }) {
		t.Fatal("Tab pressed again: no options with the emergency call")
	}
	c.Key(Named(KeyEsc))
	atScreen(t, c, "sys.setup:keys")
	if len(c.overlays) != 0 || !tried(c, setupKeyOptions) {
		t.Fatalf("overlays %d, options tried %v", len(c.overlays), tried(c, setupKeyOptions))
	}
	c.Key(Named(KeyEsc))
	atScreen(t, c, "sys.setup:keys")
	c.Key(Named(KeyEsc))
	atScreen(t, c, "sys.setup:privacy")
	focusOn(t, c, "setup-next")
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.setup:keys")
	if tried(c, setupKeyOptions) || tried(c, setupKeyBack) {
		t.Fatal("rows still tried on coming back")
	}
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.idle")
	if f := setupFileOf(t, c); !f.Done || f.Steps[setupKeys] != setupSkipped {
		t.Fatalf("right softkey: setup.json %+v", f)
	}

	lt2, _ := setupCore(t, "")
	c = lt2.c
	keysAt(t, c)
	c.Key(Named(KeyF4))
	focusOn(t, c, "setup-next")
	c.Key(Named(KeyEnter))
	atScreen(t, c, "sys.idle")
	if f := setupFileOf(t, c); !f.Done || f.Steps[setupKeys] != setupSkipped {
		t.Fatalf("started with rows left: setup.json %+v", f)
	}
}

// On the 9-key pad C is Back and a digit tries the digits; on a phone of
// a touchscreen only, a swipe in from the edge and a tap on a row are
// tried, the swipe not leaving the step.
func TestSetupKeysOnTheKeypadAndTouch(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	c.ime = &imeClient{keypad: ime.T9Pad}
	keysAt(t, c)
	c.Key(Named(KeyBackspace))
	c.Key(Runes("5"))
	atScreen(t, c, "sys.setup:keys")
	if !tried(c, setupKeyBack) || !tried(c, setupKeyDigits) {
		t.Fatalf("C %v, 5 %v", tried(c, setupKeyBack), tried(c, setupKeyDigits))
	}
	c.Key(Named(KeyBackspace))
	atScreen(t, c, "sys.setup:privacy")

	lt2, _ := setupCore(t, "")
	c = lt2.c
	c.cfg.SKU.Touch = true
	c.inputs = inputDevices{n: 1, ok: 1, touch: 1}
	keysAt(t, c)
	c.Key(Key{Name: KeyEsc, edge: true})
	atScreen(t, c, "sys.setup:keys")
	if !tried(c, setupKeySwipe) {
		t.Fatal("the swipe not tried")
	}
	c.Key(Key{Name: KeyEnter, tap: &tapTarget{v: c.sys.top(), id: setupKeyPrefix + setupKeySwipe}})
	atScreen(t, c, "sys.setup:keys")
	if !tried(c, setupKeyTap) || c.sys.top().focus != "setup-next" {
		t.Fatalf("the tap: tried %v, focus %s", tried(c, setupKeyTap), c.sys.top().focus)
	}
}

// On a SKU with a touchscreen, as the emulator's, the keys step has tap
// and swipe below the keyboard's rows; the selftest's sku-touch none
// stands in for a keyboard phone without one (the keyboard's six rows;
// with those tried the focus is on "Start using the phone"), and
// sku-touch off gives the SKU's touchscreen back.
func TestSetupKeysSKUTouchNone(t *testing.T) {
	lt, _ := setupCore(t, "")
	c := lt.c
	c.ime = &imeClient{keypad: ime.QWERTY}
	c.cfg.SKU.Touch = true
	keyboard := []string{setupKeyOK, setupKeyOptions, setupKeyBack, setupKeySearch, setupKeyLetters, setupKeyEnd}
	r := &Runner{C: c, Out: io.Discard}
	if err := r.step("sku-touch", "none"); err != nil {
		t.Fatal(err)
	}
	if got := keyRowIDs(c); !slices.Equal(got, keyboard) {
		t.Fatalf("sku-touch none: %q", got)
	}
	keysAt(t, c)
	for _, k := range []Key{Named(KeyTab), Named(KeyEsc), Runes("/"), Runes("q"), Named(KeyF4), Named(KeyEnter)} {
		c.Key(k)
	}
	if !c.setupKeysTried() || c.sys.top().focus != "setup-next" {
		t.Fatalf("the keyboard's rows tried: all %v, focus %s", c.setupKeysTried(), c.sys.top().focus)
	}
	if err := r.step("sku-touch", "off"); err != nil {
		t.Fatal(err)
	}
	if got := keyRowIDs(c); !slices.Equal(got, append(slices.Clone(keyboard), setupKeyTap, setupKeySwipe)) {
		t.Fatalf("sku-touch off: %q", got)
	}
}

// On a keyboard phone the keys step names the phone's own keys, from its
// sku.json (factory.keys, and the Fn layer for /): the keyboard reference
// phone has no Tab, Esc or F4, and its keys try every row; a keyboard
// without / has no row for it. A computer's keyboard keeps a computer's
// names: the developer machine's, a whole phone's, and the emulator's
// standing in for its 9-key pad (the QEMU selftest's keyboard case). Each
// name shows whole on the text UI's narrowest row, in each language.
func TestSetupKeysNameThePhonesKeys(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	keyboard := func(search ...string) []string {
		return slices.Concat([]string{tr.T("↑ ↓ and OK"), tr.T("Left softkey"), tr.T("Back or C key")}, search,
			[]string{tr.T("Letters on standby"), tr.T("Red key")})
	}
	computer := func() []string {
		return []string{tr.T("↑ ↓ and Enter"), "Tab", tr.T("Esc or Backspace"), "/", tr.T("Letters on standby"), tr.T("F4 (red key)")}
	}
	for _, tc := range []struct {
		name, sku string
		noSlash   bool
		pad       ime.Keypad
		want      func() []string
		keys      []Key
	}{
		{"the keyboard reference phone", "ref-qwerty-qcm6490-4g", false, ime.QWERTY,
			func() []string { return keyboard(tr.T("Fn + %s (/)", "G")) },
			[]Key{Named(KeyTab), Named(KeyBackspace), Runes("/"), Runes("q"), Named(KeyF4), Named(KeyEnter)}},
		{"a keyboard without /", "ref-qwerty-qcm6490-4g", true, ime.QWERTY, func() []string { return keyboard() },
			[]Key{Named(KeyTab), Named(KeyEsc), Runes("q"), Named(KeyF4), Named(KeyEnter)}},
		{"the developer machine", "", false, ime.QWERTY, computer, nil},
		{"a whole phone's keyboard", "oneplus-fajita-t9", false, ime.QWERTY, computer, nil},
		{"the 9-key emulator typing on its keyboard", "qemu-t9", false, ime.QWERTY, computer, nil},
		{"the 9-key reference phone", "ref-t9-qcm6490-4g", false, ime.T9Pad, func() []string {
			return []string{tr.T("↑ ↓ and OK"), tr.T("Left softkey"), tr.T("C key"), tr.T("Red key"), "1–9"}
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lt, _ := setupCore(t, "")
			c := lt.c
			if tc.sku != "" {
				sku, err := LoadSKUFile(filepath.Join("..", "factory", "testdata", tc.sku+".json"))
				if err != nil {
					t.Fatal(err)
				}
				c.cfg.SKU = sku
			}
			if tc.noSlash {
				c.cfg.SKU.Fn = nil
			}
			c.ime = &imeClient{keypad: tc.pad}
			c.SetNoTouchSKU()
			for _, lang := range []string{i18n.English, i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
				i18n.SetLang(lang)
				var got []string
				for _, r := range c.setupKeyRows() {
					got = append(got, r.key)
					n := ui.Node{Kind: ui.KindItem, Title: r.key, Subtitle: r.what, Role: ui.RoleCheckbox, Checked: true, Trailing: "✓"}
					if row := c.drawItem(&n, MinTextW, true).Plain(); !strings.Contains(row, r.key) {
						t.Errorf("%s: %q cut short on the text UI:\n%s", lang, r.key, row)
					}
				}
				if want := tc.want(); !slices.Equal(got, want) {
					t.Errorf("%s: the keys %q, want %q", lang, got, want)
				}
			}
			if tc.keys == nil {
				return
			}
			keysAt(t, c)
			for _, k := range tc.keys {
				c.Key(k)
			}
			if !c.setupKeysTried() || c.sys.top().focus != "setup-next" {
				t.Fatalf("the phone's keys tried: all %v, focus %s", c.setupKeysTried(), c.sys.top().focus)
			}
		})
	}
}

// e2eSetupCasesEnv set, the child of TestSetupCasesOnATouchSKU or
// TestSetupCasesOnAKeyboardSKU runs the cases.
const e2eSetupCasesEnv = "KARIO_E2E_SETUP_CASES"

// qemuQwertyKeys is qemu-qwerty's sku.json's factory keys (tools/sku.py: a
// USB keyboard's are those every keypad needs and the qwerty form's): a
// keyboard of the phone's own, with no Fn layer and no /.
var qemuQwertyKeys = factory.Hardware{Keypad: &factory.Keypad{Chip: "usb"}, Keys: slices.Concat(
	[]string{"soft-left", "soft-right", "ok", "back", "clear", "call", "end", "up", "down", "left", "right", "space", "shift"},
	strings.Split("abcdefghijklmnopqrstuvwxyz", ""))}

// The selftest's setup wizard cases on a SKU with a touchscreen, as the
// emulator's (qemu-t9: its display's virtio multitouch device), where the
// keys step adds tap and swipe to the keys the cases try. r124's QEMU runs
// failed the full keyboard's case there, at its count of the rows.
func TestSetupCasesOnATouchSKU(t *testing.T) {
	setupCasesOn(t, "pc", func(_ string, cfg *Config) { cfg.SKU.Touch = true })
}

// The same on a SKU whose keyboard is its own, as the emulator's
// qemu-qwerty: the keys step names the phone's keys, so the full keyboard's
// case for them passes and the one for a computer's names skips. On
// qemu-qwerty's QEMU image the latter failed at the keys step (2026-12-18:
// it waited for F4 and Tab), and no chain ran the selftest there.
func TestSetupCasesOnAKeyboardSKU(t *testing.T) {
	setupCasesOn(t, "phone", func(_ string, cfg *Config) { cfg.SKU.Factory = qemuQwertyKeys })
}

// setupCasesOn runs the selftest's setup wizard cases in a child's stack
// on the SKU sku makes; of the full keyboard's cases, the one for the key
// names (require-key-names) passes and the other skips.
func setupCasesOn(t *testing.T, names string, sku func(string, *Config)) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eSetupCasesEnv) == "" {
		go stagedPrefix()
		t.Parallel()
		prefix, err := stagedPrefix()
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
		r := runChild(t, nil, e2eSetupCasesEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
		reapChild(file)
		r.report(t)
		return
	}
	c, _ := e2eStackWith(t, sku)
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	script := boot + "\nat sys.idle 5000\n"
	cases := strings.Split(SelftestScript, "\n== ")[1:]
	kinds := map[string]string{}
	for i, text := range cases {
		// A case the next one goes on from (require-previous) leaves the
		// phone to that one.
		if !strings.Contains(text, "\nsetup start\n") || i+1 < len(cases) && strings.Contains(cases[i+1], "\nrequire-previous\n") {
			continue
		}
		text, _, _ = strings.Cut(text, "\n"+partMark)
		if _, kind, ok := strings.Cut(text, "\nrequire-key-names "); ok {
			name, _, _ := strings.Cut(text, "\n")
			kinds[name], _, _ = strings.Cut(kind, "\n")
		}
		script += "== " + text + "\n"
	}
	var out strings.Builder
	r := &Runner{C: c, Out: &out, Scale: raceScale}
	if !r.Run(script) {
		t.Fatalf("on this SKU:\n%s", out.String())
	}
	passed := 0
	for _, cs := range r.Cases {
		if cs.Status == "PASS" {
			passed++
		}
		if kind, ok := kinds[cs.Name]; ok {
			if want := map[bool]string{true: "PASS", false: "SKIP"}[kind == names]; cs.Status != want {
				t.Errorf("%s (require-key-names %s): %s, want %s", cs.Name, kind, cs.Status, want)
			}
		}
	}
	if len(kinds) != 2 {
		t.Errorf("the full keyboard's cases by their key names: %q", kinds)
	}
	if passed < 2 {
		t.Fatalf("%d of the setup cases passed:\n%s", passed, out.String())
	}
	t.Log("\n" + out.String())
}
