package shell

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The lock screen (31-lock-and-biometrics.md). Without a lock-screen PIN
// the lock is Nokia's keypad lock: a key sequence unlocks it and it hides
// nothing. With one it is a secure lock, as on Android and iOS: the phone
// locks when the screen goes off (after the grace period the user chose)
// and when it starts; the lock screen hides the app that was in front and
// what notifications say; only the PIN, checked by phone-keystored, or an
// enrolled fingerprint unlocks it. Emergency calls, answering a call and
// stopping an alarm work locked (calls and alarms are overlays, which get
// the keys first), and other features add lock-screen shortcuts.
//
// c.keylock is the one lock state, c.locked() its predicate; the PIN only
// decides how it is undone.

// lockShortcut is a key the lock screen answers without unlocking, for
// system UI meant to work locked (the torch). Run sees the phone
// still locked and must show only an overlay: everything else stays behind
// the lock. Keys the lock screen keeps for itself: the digits, OK, the left
// soft key (Tab), *, the call key, the end key, Back and, while there is
// emergency information to show, the right soft key (KeyF2, sosinfo.go);
// free are the arrows and a digit held (Long).
type lockShortcut struct {
	// Key is a key name (KeyRight) or one character ("#"); a
	// character matches a full keyboard's key whose Fn character it is.
	Key string
	// Long: the key held (Key.Long); its press stays the lock screen's.
	Long bool
	// Label is English, translated where the lock screen's hint shows it.
	Label string
	// Has: the phone has what the shortcut works (nil: always); without
	// it the key goes on to the lock screen and the hint leaves it out.
	// Hint: the hint shows it now (nil: whenever Has).
	Has, Hint func(c *Core) bool
	Run       func(c *Core)
}

// lockShortcuts lists them. A feature adds its own with one line, here or
// from an init function in its own file (torch.go):
//
//	lockShortcuts = append(lockShortcuts, lockShortcut{Key: KeyUp, Label: "Torch", Run: (*Core).torch})
//
// The quick card view needs none: the power key's double press opens it
// locked or not (cards.go), and door cards answer readers by themselves.
var lockShortcuts []lockShortcut

func (c *Core) shortcutMatches(s lockShortcut, k Key) bool {
	if s.Long && !k.Long || s.Has != nil && !s.Has(c) {
		return false
	}
	return k.Name == s.Key || (k.Name == KeyRunes && (string(k.Runes) == s.Key || string(c.fnRunes(k.Runes)) == s.Key))
}

// lockGraceChoices: seconds the screen may be off before the phone locks.
var lockGraceChoices = []int{0, 5, 30, 60, 300}

// lockPrefs are Settings › Security's choices (state/shell/lock.json).
type lockPrefs struct {
	Grace        int  `json:"grace,omitempty"`
	ShowContent  bool `json:"show_content,omitempty"`
	FingerUnlock bool `json:"finger_unlock"`
	FingerPay    bool `json:"finger_pay"`
	// Secure: a PIN was set when last heard, so a start begins locked
	// before phone-keystored has answered (so does phone-keystored's file
	// of the PIN being there: startLock).
	Secure bool `json:"secure,omitempty"`
}

type lockState struct {
	prefs lockPrefs
	// pin: a lock-screen PIN is set (phone-keystored's word, kept); heard:
	// phone-keystored has answered since the start.
	pin   bool
	heard bool
	st    keystore.LockStatus
	// What the lock screen hides, given back on unlock: the app in front
	// and the system screens above standby when it locked.
	behind      *App
	behindStack []*View
	// armed: a wait for a fingerprint to unlock is out (armGen tells its
	// answer from a cancelled one's); not again before armAfter.
	armed    bool
	armGen   int
	armAfter time.Time
	// okHeld: a finger on the OK key's sensor answered a prompt; a press of
	// OK before okHeld came with that finger and is dropped.
	okHeld time.Time
	// fgSeen came to the front at fgAt while locked: the dialer or a VoIP
	// app gets callStarts to show its call before it is hidden again.
	fgSeen *App
	fgAt   time.Time
	// The PIN token that opened Settings › Security › Fingerprints, passed
	// on to phone-keystored to enrol or delete until pageUntil.
	pageToken string
	pageUntil time.Time
	// pay is phone-keystored's word on the payment PIN (Settings' line
	// under its row); its wait ends at payUntil.
	pay      keystore.PayStatus
	payUntil time.Time
	// why it last locked; drawn: the lock screen has been drawn since the
	// start (lockDrawn).
	why   string
	drawn bool
}

func (c *Core) locked() bool { return c.keylock }

// secureLocked: locked with a PIN; only the PIN or a fingerprint undoes it.
func (c *Core) secureLocked() bool { return c.keylock && c.lock.pin }

// Locked reports the lock (selftest).
func (c *Core) Locked() bool { return c.keylock }

func (c *Core) lockPath() string { return filepath.Join(c.cfg.StateDir, "shell", "lock.json") }

func (c *Core) saveLockPrefs() {
	c.lock.prefs.Secure = c.lock.pin
	raw, _ := json.MarshalIndent(c.lock.prefs, "", "  ")
	_ = statefile.WriteKeep(c.lockPath(), raw, 0o600)
}

// startLock reads the choices and, if a PIN is set, starts locked: the
// first unlock after a start needs the PIN (phone-keystored refuses a
// fingerprint until then). A PIN is set when the choices say so or when
// phone-keystored's file of it is there: lock.json lost, damaged or
// rewritten does not start a phone with a PIN unlocked, whether or not
// phone-keystored answers.
func (c *Core) startLock() {
	c.lock.prefs = lockPrefs{FingerUnlock: true}
	readState(c.log.Printf, c.lockPath(), &c.lock.prefs)
	c.lock.pin = c.lock.prefs.Secure || keystore.LockPINSet(c.cfg.StateDir)
	if c.lock.pin {
		c.lockNow("start")
	}
	c.payRefresh(nil)
	if place := c.cfg.SKU.FingerprintAt; place != "" && c.cfg.SKU.ID == "" {
		// A simulated SKU (kario run -sku): keystored has no sku.json.
		c.broker.call(svc.Keystored, keystore.MethodFPSimPlace, map[string]string{"name": place}, nil, func(err error) {
			if err != nil {
				c.log.Printf("lock: fingerprint in the %s: %v", place, err)
			}
			c.lockRefresh(nil)
		})
		return
	}
	c.lockRefresh(nil)
}

// lockRefresh asks phone-keystored for the PIN and the fingerprints.
func (c *Core) lockRefresh(done func()) {
	var st keystore.LockStatus
	c.broker.call(svc.Keystored, keystore.MethodLockStatus, nil, &st, func(err error) {
		if err != nil {
			c.log.Printf("lock: %v", err)
		} else {
			c.applyLockStatus(st)
		}
		if done != nil {
			done()
		}
	})
}

// applyLockStatus takes phone-keystored's word. Its first answer after a
// start corrects the remembered PIN either way; a PIN set later from
// Settings locks the phone only when the screen next goes off. The
// credential class opening (the first right PIN on a board whose data is
// encrypted) opens the Shell's half of it (credential.go), and the
// payment PIN's state is asked again: it was not known. Its first answer
// tells of a device key made anew (tellRemade).
func (c *Core) applyLockStatus(st keystore.LockStatus) {
	was, first := c.lock.pin, !c.lock.heard
	if st.Damaged && !c.lock.st.Damaged {
		c.log.Printf("lock: phone-keystored cannot read the PIN's record; no PIN unlocks, the lock screen offers to erase the phone")
	}
	if first {
		c.tellRemade(st.Remade)
	}
	c.credentialStatus(c.lock.st, st)
	c.lock.st, c.lock.pin, c.lock.heard = st, st.PIN, true
	if was != st.PIN {
		c.saveLockPrefs()
		switch {
		case st.PIN && first:
			c.lockNow("start")
		case !st.PIN && c.keylock:
			c.keylock = false
			c.lock.behind, c.lock.behindStack = nil, nil
		}
	}
	if !c.fingerUnlockReady() {
		c.disarmFinger()
	}
}

// lockNow locks the phone and ends a parent's PIN window in Settings; with
// a PIN it also closes what was open over the screen and hides the rest.
func (c *Core) lockNow(why string) {
	if c.keylock {
		return
	}
	c.keylock, c.emergency, c.lock.why = true, "", why
	c.log.Printf("locked (%s)", why)
	c.parentLeft()
	if !c.lock.pin {
		return
	}
	c.lock.pageToken = ""
	c.closeForLock()
	c.lock.behind = c.fg
	if len(c.sys.stack) > 1 {
		c.lock.behindStack = append([]*View(nil), c.sys.stack[1:]...)
	}
	// A call screen in front stays there (the screen went off during the
	// call): waking the phone shows the call, as on Android and iOS.
	if !(c.anyCall() && c.callApp(c.fg) && c.callScreenInFront()) {
		c.hideBehindLock()
	}
	c.armFinger()
	c.usbLocked()
}

// closeForLock cancels the dialogs and menus over the screen, and takes
// down a notification's banner (it would say over the lock screen what the
// lock screen hides); a call, an alarm, an emergency alert, a flash message
// (it is kept nowhere else), the SIM's PIN, the lock's own screens and a
// factory reset's stay.
func (c *Core) closeForLock() {
	if b := c.banner; b != nil && b.of != nil {
		c.banner = nil
	}
	for i := len(c.overlays) - 1; i >= 0; i-- {
		if i >= len(c.overlays) {
			continue
		}
		o := c.overlays[i]
		switch o.(type) {
		case *incomingOverlay, *cellIncomingOverlay, *alarmOverlay, *alertOverlay, *flashOverlay, *simPinOverlay, *lockPadOverlay,
			*theftOverlay, *wipingOverlay:
			continue
		}
		if c.usbLockCloses(o) || c.devKeyLockCloses(o) {
			continue
		}
		o.key(c, Named(KeyEsc))
		c.popOverlay(o)
	}
}

// hideBehindLock leaves the standby screen in front.
func (c *Core) hideBehindLock() {
	c.setForeground(nil)
	if len(c.sys.stack) > 1 {
		c.sys.stack = c.sys.stack[:1]
	}
	if len(c.sys.stack) == 1 && c.sys.stack[0].S.ID != "sys.idle" {
		c.sys.stack[0] = newView(c.idleScreen())
	}
}

// unlockNow ends the lock and gives back what it hid.
func (c *Core) unlockNow(how string) {
	if !c.keylock {
		return
	}
	c.keylock, c.emergency = false, ""
	c.inputsUnlocked()
	c.disarmFinger()
	if c.lock.pin {
		c.usbLocked()
	}
	for i := len(c.overlays) - 1; i >= 0; i-- {
		switch o := c.overlays[i].(type) {
		case *lockPadOverlay, *sosInfoOverlay:
			c.popOverlay(o)
		}
	}
	behind, stack := c.lock.behind, c.lock.behindStack
	c.lock.behind, c.lock.behindStack = nil, nil
	c.log.Printf("unlocked (%s)", how)
	if c.fg != nil {
		return
	}
	if len(stack) > 0 && len(c.sys.stack) == 1 {
		c.sys.stack = append(c.sys.stack, stack...)
	}
	if behind != nil && c.appByID(behind.M.ID) == behind {
		c.Launch(behind, "")
	}
}

// lockTick runs with the housekeeping, and before a key wakes the screen:
// the screen off for the grace period locks the phone; a secure lock keeps
// the standby screen in front once a call is over, and the fingerprint
// sensor armed.
func (c *Core) lockTick() {
	if c.lock.pin && !c.keylock && c.screen.off && c.now().Sub(c.screen.offAt) >= time.Duration(c.lock.prefs.Grace)*time.Second {
		c.lockNow("screen off")
	}
	if !c.secureLocked() {
		return
	}
	if c.fg != c.lock.fgSeen {
		c.lock.fgSeen, c.lock.fgAt = c.fg, time.Now()
	}
	starting := c.fg != nil && time.Since(c.lock.fgAt) < callStarts && (c.fg.M.ID == appDialer || c.fg.M.Has(ui.PermVoIP))
	if !c.anyCall() && !starting && (c.fg != nil || len(c.sys.stack) > 1) {
		c.hideBehindLock()
	}
	c.armFinger()
}

// callStarts: how long an emergency call or an answered call has to show
// up as a call before its app is hidden behind the lock again.
const callStarts = 5 * time.Second

// lockShortcutKey runs the shortcut on the key, if one is.
func (c *Core) lockShortcutKey(k Key) bool {
	for _, s := range lockShortcuts {
		if c.shortcutMatches(s, k) {
			s.Run(c)
			return true
		}
	}
	return false
}

// secureLockedKey: a key on the secure lock screen. A digit, OK or the
// left soft key opens the PIN pad (which also dials emergency numbers),
// the call key opens it for an emergency call.
func (c *Core) secureLockedKey(k Key) {
	switch {
	case k.Name == KeyRunes && len(c.fnRunes(k.Runes)) == 1 && unicode.IsDigit(c.fnRunes(k.Runes)[0]):
		c.openLockPad(string(c.fnRunes(k.Runes)), false)
	case k.Name == KeyEnter || k.Name == KeyTab:
		c.openLockPad("", false)
	case k.Name == KeyCall && c.anyCall():
		c.returnToCall()
	case k.Name == KeyCall:
		c.openLockPad("", true)
	case k.Name == KeyF4:
		// Back to the lock screen after an emergency call.
		if !c.anyCall() {
			c.hideBehindLock()
		}
	case k.Name == KeyEsc:
	default:
		c.showToast(tr.T("Locked: press OK to enter the PIN"))
	}
}

// callApp: the app shows a call in progress (a VoIP app's call, the dialer
// for a cellular one); the secure lock lets its call screen through.
func (c *Core) callApp(a *App) bool {
	if a == nil {
		return false
	}
	for _, ci := range c.calls {
		if ci.app == a {
			return true
		}
	}
	if a.M.ID == appDialer {
		for _, call := range c.cells {
			if call.State != "ended" {
				return true
			}
		}
	}
	return false
}

// lockedCallKey: a key the call screen gets while the phone is securely
// locked; the others would leave it for the rest of the phone, or show or
// take what is on the clipboard.
func lockedCallKey(k Key) bool {
	switch k.Name {
	case KeyTab, KeyF3, KeyEsc, KeyBackspace, KeyLeft, KeyRight, KeyIME, KeySym, KeyLang, KeyCopy, KeyCut, KeyPaste:
		return false
	case KeyRunes:
		return string(k.Runes) != "/"
	}
	return true
}

// lockHides: the lock screen hides what notifications say.
func (c *Core) lockHides() bool { return c.secureLocked() && !c.lock.prefs.ShowContent }

// lockSecret: the lock screen hides what this notification says even when
// Settings › Security lets it show the others', as Android does a
// sensitive notification: the system's notice of sharing with a computer,
// whose title is the password that opens the phone's files to any
// computer on the cable (notifUSB).
func (c *Core) lockSecret(x *notif) bool {
	return c.secureLocked() && x.app == c.sys && x.n.ID == "usb-sharing"
}

// idleNotifLines are the standby screen's notification lines: the newest
// three, or, on a lock screen that hides them, each app with its count.
func (c *Core) idleNotifLines() []string {
	var lines []string
	if c.lockHides() {
		count := map[*App]int{}
		var apps []*App
		for _, n := range c.notifs {
			if count[n.app] == 0 {
				apps = append(apps, n.app)
			}
			count[n.app]++
		}
		for i, a := range apps {
			if i == 3 {
				lines = append(lines, tr.T("Notifications from %d more apps", len(apps)-3))
				break
			}
			lines = append(lines, tr.T("%s: %d notifications", a.M.Name, count[a]))
		}
		return lines
	}
	for i, n := range c.notifs {
		if i == 3 {
			lines = append(lines, tr.T("%d more notifications", len(c.notifs)-3))
			break
		}
		title := n.n.Title
		if c.lockSecret(n) {
			title = tr.T("Contents hidden")
		}
		lines = append(lines, tr.T("%s: %s", n.app.M.Name, title))
	}
	return lines
}

// notifBanner is the banner of a new notification in the centre: on a lock
// screen that hides it, the app's name only.
func (c *Core) notifBanner(x *notif) *banner {
	b := &banner{title: x.app.M.Name + " · " + x.n.Title, body: x.n.Body, until: time.Now().Add(4 * time.Second), of: x}
	if c.lockHides() || c.lockSecret(x) {
		b.title, b.body = x.app.M.Name, tr.T("New notification")
	}
	return b
}

// bannerUp is the banner on the screen, nil for none. A notification's
// goes as soon as the notification leaves the centre (opened, its action
// run, cleared, replaced, taken back): it would stand over the page the
// user opened it to, for what they are reading there. It goes as well when
// the centre opens, and a new one's is not shown there: it would cover the
// centre's title and first row, which is that notification.
func (c *Core) bannerUp() *banner {
	if b := c.banner; b != nil && b.of != nil && (!slices.Contains(c.notifs, b.of) || c.notifsOpen()) {
		c.banner = nil
	}
	return c.banner
}

// notifsOpen: the notification centre is the page on the screen.
func (c *Core) notifsOpen() bool {
	if c.fg != nil || c.sys == nil {
		return false
	}
	top := c.sys.top()
	return top != nil && top.S.ID == "sys.notifs"
}

// lockHint is the standby screen's hint line while locked ("" for the
// keypad lock without shortcuts, as before).
func (c *Core) lockHint() string {
	var parts []string
	if c.lock.pin && c.anyCallLeft() {
		parts = append(parts, tr.T("Call key: back to the call"))
	}
	if c.lock.pin {
		parts = append(parts, tr.T("OK: enter the PIN"))
		switch {
		case c.fingerUnlockReady():
			parts = append(parts, tr.T("or touch the fingerprint sensor"))
		case c.lock.prefs.FingerUnlock && len(c.lock.st.Fingers) > 0 && !c.fingerInOK():
			parts = append(parts, c.fingerBlockedText())
		}
	}
	for _, s := range lockShortcuts {
		switch {
		case s.Has != nil && !s.Has(c), s.Hint != nil && !s.Hint(c):
		case s.Long:
			parts = append(parts, tr.T("Hold %s: %s", keyLabel(s.Key), tr.T(s.Label)))
		default:
			parts = append(parts, keyLabel(s.Key)+" "+tr.T(s.Label))
		}
	}
	return strings.Join(parts, " · ")
}

// fingerBlockedText says why a fingerprint cannot unlock yet.
func (c *Core) fingerBlockedText() string {
	switch c.lock.st.Blocked {
	case keystore.BlockedRestart:
		return tr.T("After a restart the PIN is needed first")
	case keystore.BlockedTimeout:
		return tr.T("The PIN is needed once every 48 hours")
	case keystore.BlockedLockout:
		return tr.T("Too many tries with a fingerprint: enter the PIN")
	}
	return ""
}
