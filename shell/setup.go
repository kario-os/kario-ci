package shell

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The setup wizard (19-core-apps.md §1.7): the first boot from a new data
// partition (a fresh flash, a factory reset) shows it in front of standby
// where the product's profile asks for it ("setup": true) and the Shell is
// not running a script. Its steps go one after another; each is skipped
// with the right softkey, Back goes to the step before, the end key does
// not leave it. What a step changes is the setting itself, in force at
// once. setup.json keeps the step on the screen, so a restart comes back
// to it, until the last step or "Skip the rest" ends the wizard. A phone
// in use before the wizard came (an update) has its settings.json and
// never sees it.

const (
	setupLanguage = "language"
	setupText     = "text"
	setupTime     = "time"
	setupWifi     = "wifi"
	setupSIM      = "sim"
	setupAccount  = "account"
	setupPrivacy  = "privacy"
	setupKeys     = "keys"
)

var setupSteps = []string{setupLanguage, setupText, setupTime, setupWifi, setupSIM, setupAccount, setupPrivacy, setupKeys}

// setupPrefix begins the wizard's screens' IDs: "sys.setup:<step>".
const setupPrefix = "sys.setup:"

// How a step ended, in setupFile.Steps.
const (
	setupDone    = "done"
	setupSkipped = "skipped"
)

// setupFile is <state>/shell/setup.json.
type setupFile struct {
	// Step is the step on the screen while the wizard runs.
	Step string `json:"step,omitempty"`
	// Steps: how each step left ended (setupDone, setupSkipped).
	Steps map[string]string `json:"steps,omitempty"`
	// Done: the wizard ended, or never ran on this phone.
	Done bool `json:"done"`
	// At: when it ended (Unix milliseconds).
	At int64 `json:"at,omitempty"`
}

type setupState struct {
	file setupFile
	// on: the wizard is in front of standby.
	on bool
	// wifi: the Wi-Fi network the phone is on, "" none; nets: the networks
	// in range, as the Wi-Fi step lists them (setupNets). Both are read off
	// the loop (setupWifiRead), not on every redraw: iwd answers over
	// D-Bus; reading: a read is under way.
	wifi    string
	nets    []ui.WifiNet
	reading bool
	// tried: the keys step's rows tried since the step came up
	// (setupKeyTry).
	tried map[string]bool
}

// setupNetsShown is how many networks the Wi-Fi step lists; Settings'
// Wi-Fi page, behind "Choose a Wi-Fi network", has them all.
const setupNetsShown = 8

func (c *Core) setupPath() string { return filepath.Join(c.cfg.StateDir, "shell", "setup.json") }

func (c *Core) saveSetup() {
	raw, _ := json.MarshalIndent(c.setup.file, "", "  ")
	if err := statefile.Write(c.setupPath(), raw, 0o600); err != nil {
		c.log.Printf("setup: %v", err)
	}
}

// freshData: the data partition is new, the settings never written. A
// locked directory (statefile.ErrLocked) hides them and is not new.
func (c *Core) freshData() bool {
	path := c.settingsPath()
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist) && statefile.DirCrypt(filepath.Dir(path)) != statefile.Locked
}

// loadSetup comes back to the step the wizard stood at, or starts it on a
// new data partition (fresh: there was no settings.json). While the state
// directory is read-only (c.readOnly) it does neither: nothing the wizard
// asks (the language, a PIN, the account) could be kept, and with the data
// partition not mounted at all every phone looks new, so a phone whose
// partition failed to mount would greet its user with the wizard at every
// boot. Such a start gets a new phone's defaults (the privacy step would
// have asked before turning location on) and Settings' read-only notice;
// the wizard begins, or comes back to its step, at the first start whose
// storage is writable.
func (c *Core) loadSetup(fresh bool) {
	ok, _ := readState(c.log.Printf, c.setupPath(), &c.setup.file)
	switch {
	case ok && c.setup.file.Done:
		return
	case ok && c.readOnly.Load():
		c.log.Printf("setup: not back at the step %q: the state directory is read-only", c.setup.file.Step)
		return
	case ok:
		c.log.Printf("setup: back at the step %q", c.setup.file.Step)
		c.setupShow()
		return
	case !c.cfg.Setup || c.profile == nil || !c.profile.Setup:
		return
	case !fresh:
		c.setup.file = setupFile{Done: true}
		c.saveSetup()
		return
	case c.readOnly.Load():
		c.setupDefaults()
		c.log.Printf("setup: not begun: the state directory is read-only (it begins at the first start with the data partition writable)")
		return
	}
	c.setupBegin()
}

// setupBegin starts the wizard at its first step, with the defaults a
// new phone starts from.
func (c *Core) setupBegin() {
	c.setup.file, c.setup.tried = setupFile{Step: setupSteps[0], Steps: map[string]string{}}, nil
	c.saveSetup()
	c.setupDefaults()
	c.log.Printf("setup: begun")
	c.setupShow()
}

// setupDefaults are the settings a new phone starts with where they save
// power: location off until the user turns it on (the privacy step asks),
// the backlight following a light sensor where the board has one.
func (c *Core) setupDefaults() {
	_, _ = c.locationSetting(ui.SettingArgs{Key: ui.SettingLocation, Value: 0})
	if !c.screen.alsSim {
		c.settings.AutoBrightness = true
		c.resetAutoLevel()
		c.applyBrightness()
	}
	c.saveSettings()
}

// setupApplies: the step has something to do on this phone.
func (c *Core) setupApplies(step string) bool {
	switch step {
	case setupText:
		// The 9-key pad's phones are the ones bought for eyes that need
		// it (docs/19 §1.7).
		return c.nineKeys()
	case setupWifi:
		return c.wifi != nil
	case setupSIM:
		return c.tel != nil || c.cfg.SKU.Modem != ""
	case setupAccount:
		return c.cfg.AccountURL != ""
	}
	return true
}

// setupOrder is the steps that apply, in order.
func (c *Core) setupOrder() []string {
	var out []string
	for _, s := range setupSteps {
		if c.setupApplies(s) {
			out = append(out, s)
		}
	}
	return out
}

// setupStep is the step to show: the one saved, or the next that applies.
func (c *Core) setupStep() string {
	order := c.setupOrder()
	at := indexOf(setupSteps, c.setup.file.Step)
	for _, s := range order {
		if indexOf(setupSteps, s) >= at {
			return s
		}
	}
	return order[len(order)-1]
}

func indexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

// setupShow puts the wizard's step in front of standby.
func (c *Core) setupShow() {
	c.setup.on = true
	c.setForeground(nil)
	c.sys.stack = []*View{c.sys.stack[0], newView(c.wizardScreen())}
	c.setupWifiRead()
}

// setupReturn shows the wizard again where something left standby in
// front of it (the end key, an app's last Back); false while it is not on.
func (c *Core) setupReturn() bool {
	if !c.setup.on {
		return false
	}
	c.setupShow()
	return true
}

// setupGo moves to the step after (+1) or before (-1) the one shown,
// recording how the one shown ended; past the last, the wizard ends.
func (c *Core) setupGo(dir int, how string) {
	order := c.setupOrder()
	cur := c.setupStep()
	if how != "" {
		if c.setup.file.Steps == nil {
			c.setup.file.Steps = map[string]string{}
		}
		c.setup.file.Steps[cur] = how
	}
	i := indexOf(order, cur) + dir
	switch {
	case i < 0:
		return
	case i >= len(order):
		c.setupFinish()
		return
	}
	c.setup.tried = nil
	c.setup.file.Step = order[i]
	c.saveSetup()
	c.log.Printf("setup: step %q", order[i])
	c.setupShow()
}

// setupFinish ends the wizard and goes to standby.
func (c *Core) setupFinish() {
	c.setup.file.Done, c.setup.file.Step, c.setup.file.At = true, "", time.Now().UnixMilli()
	c.saveSetup()
	c.setup.on = false
	c.log.Printf("setup: finished (%d steps done or skipped)", len(c.setup.file.Steps))
	c.GoHome()
	c.showToast(tr.T("The phone is ready"))
}

// setupNetChanged reads the Wi-Fi network again for the Wi-Fi step.
func (c *Core) setupNetChanged() { c.setupWifiRead() }

// setupWifiRead reads the network the phone is on and the networks in
// range for the Wi-Fi step, when it is shown, the network changes and on
// the status bar's Wi-Fi looks (wifiBarTick).
func (c *Core) setupWifiRead() {
	w := c.wifi
	if !c.setup.on || w == nil || c.setupStep() != setupWifi || c.setup.reading {
		return
	}
	c.setup.reading = true
	go func() {
		l, err := w.link()
		st, serr := w.state()
		c.Post(func() {
			c.setup.reading = false
			changed, joined := false, false
			if nets := setupNets(st.Networks); serr == nil && !slices.Equal(nets, c.setup.nets) {
				c.setup.nets, changed = nets, true
			}
			if err == nil && c.setup.wifi != l.ssid {
				joined = c.setup.wifi == ""
				c.setup.wifi, changed = l.ssid, true
			}
			if !changed {
				return
			}
			c.refreshSystemTop()
			if top := c.sys.top(); joined && c.fg == nil && top != nil && top.S.ID == setupPrefix+setupWifi {
				top.focus, top.focusIdx, top.ensure = "setup-next", top.indexOf("setup-next"), true
			}
		})
	}()
}

// setupNets are the networks the Wi-Fi step lists: the one the phone is
// on first, then the strongest, setupNetsShown at most.
func setupNets(all []ui.WifiNet) []ui.WifiNet {
	var nets []ui.WifiNet
	for _, n := range all {
		if n.SSID != "" {
			nets = append(nets, n)
		}
	}
	sort.SliceStable(nets, func(i, j int) bool {
		if nets[i].Connected != nets[j].Connected {
			return nets[i].Connected
		}
		return nets[i].Signal > nets[j].Signal
	})
	return nets[:min(len(nets), setupNetsShown)]
}

// setupNetRow is a network's row on the Wi-Fi step, worded as Settings'.
func setupNetRow(n ui.WifiNet) ui.Node {
	sub := map[string]string{"open": tr.T("Unsecured"), "psk": tr.T("Secured"), "8021x": tr.T("Enterprise network")}[n.Security]
	switch {
	case n.Connected:
		sub = tr.T("Connected")
	case n.Known:
		sub = tr.T("Saved · %s", sub)
	}
	act := ui.Action{ID: ui.ActionOpen, Label: tr.T("Connect"), Primary: true}
	if n.Connected {
		act.Label = tr.T("Open")
	}
	return ui.Node{Kind: ui.KindItem, ID: setupNetPrefix + n.SSID, Title: n.SSID, Subtitle: sub,
		Wifi: &ui.WifiIcon{Bars: n.Signal, Secured: n.Security != "open"}, Actions: []ui.Action{act}}
}

// setupNetPrefix begins a network row's ID on the Wi-Fi step.
const setupNetPrefix = "wifi-net:"

// setupTextPrefix begins a size's row ID on the text size step, the
// size's index in ui.LargeTextZooms after it.
const setupTextPrefix = "text:"

// wizardScreen is the wizard's screen for the step shown.
func (c *Core) wizardScreen() ui.Screen {
	step := c.setupStep()
	order := c.setupOrder()
	s := ui.Screen{ID: setupPrefix + step, Right: "setup_skip", Actions: []ui.Action{
		{ID: "setup_skip", Label: tr.T("Skip")},
		{ID: "setup_rest", Label: tr.T("Skip the rest of setup"), Group: ui.GroupDanger,
			Confirm: tr.T("Skip the rest of setup?\nEach of its choices is in Settings.")},
		{ID: "setup_call", Label: tr.T("Emergency call")},
	}}
	s.Body = []ui.Node{{Kind: ui.KindText, Style: ui.StyleDim, Text: tr.T("Setup · step %d of %d", indexOf(order, step)+1, len(order))}}
	text := func(style, t string) { s.Body = append(s.Body, ui.Node{Kind: ui.KindText, Style: style, Text: t}) }
	item := func(id, title, sub string) *ui.Node {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub,
			Actions: []ui.Action{{ID: ui.ActionOpen, Label: tr.T("Open"), Primary: true}}})
		return &s.Body[len(s.Body)-1]
	}
	toggle := func(id, title, sub string, on bool) {
		n := item(id, title, sub)
		n.Role, n.Checked = ui.RoleSwitch, on
		n.Actions[0].Label = tr.T("Switch")
	}
	next := func() { item("setup-next", tr.T("Continue"), "") }
	switch step {
	case setupLanguage:
		s.Title = tr.T("Language")
		chosen := i18n.Canonical(c.settings.Language)
		auto := item("lang:0", tr.T("Automatic"), i18n.Name(c.autoLanguage()))
		auto.Role, auto.Checked = ui.RoleRadio, chosen == ""
		s.Focus = "lang:0"
		for i, l := range i18n.Languages() {
			n := item("lang:"+strconv.Itoa(i+1), l.Name, "")
			n.Role, n.Checked = ui.RoleRadio, chosen == l.ID
			if n.Checked {
				s.Focus = n.ID
			}
		}
	case setupText:
		s.Title = tr.T("Text size")
		text("", tr.T("Bigger text is easier to read: the whole screen grows with it. Settings › Display and brightness › Large text changes it later."))
		step := c.largeTextStep()
		for i, name := range []string{tr.T("Standard"), tr.T("Large"), tr.T("Larger")} {
			n := item(setupTextPrefix+strconv.Itoa(i), name, "")
			n.Role, n.Checked = ui.RoleRadio, i == step
			if n.Checked {
				s.Focus = n.ID
			}
		}
		next()
	case setupTime:
		s.Title = tr.T("Date and time")
		now := c.shownNow()
		text(ui.StyleBig, c.clockText(now))
		text("", dateText(now)+" · "+zoneCity(c.zoneName(), c.locale.lang))
		sub := tr.T("Set from the network")
		switch {
		case c.settings.ManualTime:
			sub = tr.T("Off: set the clock in Settings")
		case c.locale.timeSync != "" && !ntpSynced():
			sub = tr.T("Set from the network once the phone is online")
		}
		toggle("time-auto", tr.T("Set the time automatically"), sub, !c.settings.ManualTime)
		zone, from := c.zoneInForce()
		zsub := zoneCity(zone.String(), c.locale.lang)
		if c.settings.Zone == "" {
			how := tr.T("automatic, from the region")
			if from == "network" {
				how = tr.T("automatic, from the network")
			}
			zsub = tr.T("%s (%s)", zsub, how)
		}
		item("time-zone", tr.T("Time zone"), zsub)
		toggle("time-24", tr.T("24-hour clock"), "", !c.settings.Clock12)
		next()
	case setupWifi:
		s.Title = tr.T("Wi-Fi")
		text("", tr.T("Wi-Fi sets the clock, brings system updates and saves mobile data."))
		if c.setup.wifi != "" {
			text(ui.StyleAccent, tr.T("Connected to %s", c.setup.wifi))
		} else {
			text(ui.StyleDim, tr.T("Not connected"))
		}
		if len(c.setup.nets) > 0 {
			s.Body = append(s.Body, ui.Node{Kind: ui.KindSection, Text: tr.T("Networks")})
			for _, n := range c.setup.nets {
				s.Body = append(s.Body, setupNetRow(n))
			}
		}
		item("wifi-pick", tr.T("Choose a Wi-Fi network"), "")
		next()
		if c.setup.wifi != "" {
			s.Focus = "setup-next"
		}
	case setupSIM:
		s.Title = tr.T("SIM card")
		sim := ""
		if c.tel != nil {
			sim = c.tel.Sim
		}
		switch sim {
		case "":
			text(ui.StyleDim, tr.T("Looking for the SIM card…"))
		case "absent":
			text("", tr.T("No SIM card: calls, messages and mobile data need one. You can put it in later."))
		case "pin", "puk", "locked":
			text(ui.StyleWarn, tr.T("The SIM card is locked"))
			item("sim-pin", tr.T("Enter the SIM PIN"), "")
			s.Focus = "sim-pin"
		case "error":
			text(ui.StyleWarn, tr.T("SIM card fault"))
		default:
			op := ""
			if c.tel.Registered {
				op = c.tel.Operator
			}
			if op != "" {
				text(ui.StyleAccent, tr.T("SIM card ready: %s", op))
			} else {
				text(ui.StyleAccent, tr.T("SIM card ready"))
			}
		}
		next()
	case setupAccount:
		s.Title = tr.T("Kario account")
		text("", tr.T("A Kario account keeps contacts and calendar in step with your other devices, and locks a lost phone. It is optional: Settings › Accounts signs in later."))
		if accts := c.accounts.file.Accounts; len(accts) > 0 {
			text(ui.StyleAccent, tr.T("Signed in: %s", accts[0].User))
			next()
			s.Focus = "setup-next"
		} else {
			item("acct-sign", tr.T("Sign in"), "")
			next()
		}
	case setupPrivacy:
		s.Title = tr.T("Privacy")
		text("", tr.T("What the phone may do; Settings changes each later."))
		sub := tr.T("Off: no app gets the phone's position, and satellites stay off")
		if !c.settings.LocationOff {
			sub = tr.T("Apps ask before they use it")
		}
		toggle("priv-loc", tr.T("Location"), sub, !c.settings.LocationOff)
		if c.loc.net.loc != nil {
			toggle("priv-netloc", tr.T("Network location"), tr.T("Asks a server where nearby Wi-Fi and cell towers are: a position sooner, with less power"),
				!c.settings.LocationNetworkOff)
		}
		toggle("priv-update", tr.T("Automatic system updates"), tr.T("Downloads and installs system updates by itself"), c.settings.AutoSystemUpdate)
		next()
	case setupKeys:
		s.Title = tr.T("Keys")
		text("", tr.T("Press each key once to try it: here its first press only shows what it does."))
		rows := c.setupKeyRows()
		tried := 0
		for _, r := range rows {
			if c.setup.tried[r.id] {
				tried++
			}
		}
		if tried == len(rows) {
			text(ui.StyleAccent, tr.T("All the keys tried"))
		} else {
			text(ui.StyleDim, tr.T("Tried %d of %d", tried, len(rows)))
		}
		for _, r := range rows {
			on := c.setup.tried[r.id]
			n := item(setupKeyPrefix+r.id, r.key, r.what)
			n.Role, n.Checked = ui.RoleCheckbox, on
			if on {
				n.Trailing = "✓"
			}
		}
		item("setup-next", tr.T("Start using the phone"), "")
		if tried == len(rows) {
			s.Focus = "setup-next"
		}
	}
	text(ui.StyleDim, tr.T("Back: the step before · right softkey: skip"))
	return s
}

// The keys step's rows, by the press that tries each (setupKeyTry); a
// row's ID is setupKeyPrefix and its name.
const (
	setupKeyPrefix  = "key:"
	setupKeyOK      = "ok"      // OK on one of the rows
	setupKeyOptions = "options" // the left softkey (Tab)
	setupKeyBack    = "back"    // Esc, or Backspace: the 9-key pad's C
	setupKeyEnd     = "end"     // the red key
	setupKeySearch  = "search"  // a full keyboard's /
	setupKeyLetters = "letters" // a full keyboard's letter or digit
	setupKeyDigits  = "digits"  // the 9-key pad's digit
	setupKeyTap     = "tap"     // a tap on one of the rows
	setupKeySwipe   = "swipe"   // a swipe in from a side edge
)

// setupKeyRow is a row of the keys step: what to press, what it does.
type setupKeyRow struct{ id, key, what string }

// setupKeyRows are the keys step's rows for the phone's own keys, those
// of its 9-key pad or keyboard where it has one, and touch where it has a
// touchscreen.
func (c *Core) setupKeyRows() []setupKeyRow {
	var out []setupKeyRow
	add := func(id, k, what string) { out = append(out, setupKeyRow{id, k, what}) }
	switch {
	case c.noKeyboard():
	case c.ime.Keypad() == ime.T9Pad:
		add(setupKeyOK, tr.T("↑ ↓ and OK"), tr.T("Move and open: try it on these rows"))
		add(setupKeyOptions, tr.T("Left softkey"), tr.T("Options for what is in focus"))
		add(setupKeyBack, tr.T("C key"), tr.T("Back"))
		add(setupKeyEnd, tr.T("Red key"), tr.T("Back to standby"))
		add(setupKeyDigits, "1–9", tr.T("In the menu: open an app at once; on standby: dial a number"))
	default:
		move, options, back, search, end := tr.T("↑ ↓ and Enter"), "Tab", tr.T("Esc or Backspace"), "/", tr.T("F4 (red key)")
		if c.ownKeyboard() {
			move, options, back, search, end = tr.T("↑ ↓ and OK"), tr.T("Left softkey"), tr.T("Back or C key"), c.searchKey(), tr.T("Red key")
		}
		add(setupKeyOK, move, tr.T("Move and open: try it on these rows"))
		add(setupKeyOptions, options, tr.T("Options for what is in focus"))
		add(setupKeyBack, back, tr.T("Back"))
		if search != "" {
			add(setupKeySearch, search, tr.T("Search for an app, a setting, a contact or a command"))
		}
		add(setupKeyLetters, tr.T("Letters on standby"), tr.T("Search; digits dial"))
		add(setupKeyEnd, end, tr.T("Back to standby"))
	}
	if c.touchSKU() {
		add(setupKeyTap, tr.T("Tap"), tr.T("Open what you touch"))
		add(setupKeySwipe, tr.T("Swipe in from the left edge"), tr.T("Back"))
	}
	return out
}

// ownKeyboard: the keyboard typed on is the phone's own, as its sku.json's
// factory keys have the letters (phoneKeys). A computer's, a whole phone's
// Bluetooth or USB one, or the emulator's standing in for its 9-key pad
// (the QEMU selftest's) has a computer's key names.
func (c *Core) ownKeyboard() bool { return c.phoneKeys()["a"] }

// searchKey names what types / on the phone's own keyboard: Fn and the key
// that has it for its second legend (the SKU's Fn layer); "" where none
// does.
func (c *Core) searchKey() string {
	fn := c.cfg.SKU.Fn
	for _, k := range slices.Sorted(maps.Keys(fn)) {
		if fn[k] == "/" {
			return tr.T("Fn + %s (/)", strings.ToUpper(k))
		}
	}
	return ""
}

// setupKeysTried: each of the keys step's rows was tried.
func (c *Core) setupKeysTried() bool {
	for _, r := range c.setupKeyRows() {
		if !c.setup.tried[r.id] {
			return false
		}
	}
	return true
}

// setupKeyTry takes a key on the keys step (key, before the key does what
// it does): the first press of a row's key there only marks the row tried;
// pressed again it does what it does on every step, so that Back, the
// options (an emergency call) and the right softkey's Skip are never more
// than a press away. ↑ ↓ move as ever; OK, or a tap, on a row tries it.
func (c *Core) setupKeyTry(k Key) bool {
	if !c.setup.on || c.fg != nil {
		return false
	}
	v := c.sys.top()
	if v == nil || v.S.ID != setupPrefix+setupKeys {
		return false
	}
	id := ""
	switch k.Name {
	case KeyEnter:
		n := v.focused()
		if k.tap != nil {
			n = c.tapFocus(k.tap)
		}
		if n == nil || !strings.HasPrefix(n.ID, setupKeyPrefix) {
			return false
		}
		id = setupKeyOK
		if k.tap != nil {
			id = setupKeyTap
		}
		if !c.setupKeyShown(id) || c.setup.tried[id] {
			return true
		}
	case KeyTab:
		id = setupKeyOptions
	case KeyEsc, KeyBackspace:
		id = setupKeyBack
		if k.edge {
			id = setupKeySwipe
		}
	case KeyF4:
		id = setupKeyEnd
	case KeyRunes:
		r := k.Runes
		switch {
		case len(r) != 1 || k.Long:
		case r[0] == '/':
			id = setupKeySearch
		case c.ime.Keypad() == ime.T9Pad && r[0] >= '0' && r[0] <= '9':
			id = setupKeyDigits
		case unicode.IsLetter(r[0]) || unicode.IsDigit(r[0]):
			id = setupKeyLetters
		}
	}
	if id == "" || k.tap != nil && id != setupKeyTap || c.setup.tried[id] || !c.setupKeyShown(id) {
		return false
	}
	if c.setup.tried == nil {
		c.setup.tried = map[string]bool{}
	}
	c.setup.tried[id] = true
	c.log.Printf("setup: the key %q tried", id)
	v.replace(c.wizardScreen())
	focus := setupKeyPrefix + id
	if c.setupKeysTried() {
		focus = "setup-next"
	}
	if i := v.indexOf(focus); i >= 0 {
		v.focus, v.focusIdx, v.ensure = focus, i, true
	}
	return true
}

// setupKeyShown: the keys step has the row of that name on this phone.
func (c *Core) setupKeyShown(id string) bool {
	return slices.ContainsFunc(c.setupKeyRows(), func(r setupKeyRow) bool { return r.id == id })
}

// setupAction runs a choice on the wizard's screens; false for another
// screen's.
func (c *Core) setupAction(v *View, node *ui.Node, act ui.Action) bool {
	if !strings.HasPrefix(v.S.ID, setupPrefix) {
		return false
	}
	id := act.ID
	if node != nil && act.ID == ui.ActionOpen {
		id = node.ID
	}
	switch {
	case id == "setup_skip":
		c.setupGo(1, setupSkipped)
	case id == "setup_rest":
		order := c.setupOrder()
		if c.setup.file.Steps == nil {
			c.setup.file.Steps = map[string]string{}
		}
		for _, s := range order[max(indexOf(order, c.setupStep()), 0):] {
			if c.setup.file.Steps[s] == "" {
				c.setup.file.Steps[s] = setupSkipped
			}
		}
		c.setupFinish()
	case id == "setup_call":
		if d := c.appByID(appDialer); d != nil {
			c.Launch(d, "")
		}
	case id == "setup-next":
		how := setupDone
		if c.setupStep() == setupKeys && !c.setupKeysTried() {
			how = setupSkipped
		}
		c.setupGo(1, how)
	case strings.HasPrefix(id, "lang:"):
		i, _ := strconv.Atoi(strings.TrimPrefix(id, "lang:"))
		if err := c.setLocale(ui.SettingLanguage, float64(i)); err != nil {
			c.showToast(err.Error())
			return true
		}
		c.saveSettings()
		c.setupGo(1, setupDone)
	case strings.HasPrefix(id, setupTextPrefix):
		// The size is in force at once; it is tried before going on.
		i, _ := strconv.Atoi(strings.TrimPrefix(id, setupTextPrefix))
		c.setupSet(ui.SettingLargeText, float64(i))
		if top := c.sys.top(); top == v && c.setup.on {
			v.replace(c.wizardScreen())
			v.focus, v.focusIdx, v.ensure = "setup-next", v.indexOf("setup-next"), true
		}
		return true
	case id == "time-auto":
		on := 0.0
		if c.settings.ManualTime {
			on = 1
		}
		c.setupSet(ui.SettingAutoTime, on)
	case id == "time-24":
		on := 0.0
		if c.settings.Clock12 {
			on = 1
		}
		c.setupSet(ui.SettingClock24, on)
	case id == "time-zone":
		c.setupOpen(ui.LinkSettingsPage + "zone")
	case id == "wifi-pick":
		c.setupOpen(ui.LinkSettingsPage + "wifi")
	case strings.HasPrefix(id, setupNetPrefix):
		// Settings joins it as its own row's Connect does (a password, an
		// enterprise network's sign-in); its last Back comes back here.
		ssid := strings.TrimPrefix(id, setupNetPrefix)
		page := ui.LinkSettingsPage + "wifi:" + ssid
		for _, n := range c.setup.nets {
			if n.SSID == ssid && n.Connected {
				page = ui.LinkSettingsPage + "wifi"
			}
		}
		c.setupOpen(page)
	case id == "sim-pin":
		c.askSimPin()
	case id == "acct-sign":
		c.setupOpen(ui.LinkSettingsPage + "accounts")
	case id == "priv-loc":
		on := 0.0
		if c.settings.LocationOff {
			on = 1
		}
		if _, err := c.locationSetting(ui.SettingArgs{Key: ui.SettingLocation, Value: on}); err != nil {
			c.showToast(err.Error())
		}
	case id == "priv-netloc":
		if err := c.locSetNetwork(c.settings.LocationNetworkOff); err != nil {
			c.showToast(err.Error())
		}
	case id == "priv-update":
		on := 0.0
		if !c.settings.AutoSystemUpdate {
			on = 1
		}
		c.setupSet(ui.SettingAutoSystemUpdate, on)
	}
	if top := c.sys.top(); top == v && c.setup.on {
		v.replace(c.wizardScreen())
	}
	return true
}

// setupSet changes a system setting as Settings does.
func (c *Core) setupSet(key string, v float64) {
	if err := c.settingsSet(key, v); err != nil {
		c.showToast(err.Error())
	}
}

// setupOpen opens Settings at one of its pages; its last Back comes back
// to the wizard (setupReturn).
func (c *Core) setupOpen(page string) {
	if s := c.appByID(appSettings); s != nil {
		c.Launch(s, page)
	}
}
