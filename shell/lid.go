package shell

import (
	"errors"
	"slices"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/ui"
)

// A flip's lid (the SKU's lid: a Hall switch reporting SW_LID), as the
// pixel renderer reports it (feature and message "lid",
// 23-renderer-protocol.md); under a renderer that does not, it is open
// (lidReader). Shutting it turns the inner display off and locks as the
// screen going off does, ends a call held to the ear (Close to end call)
// and silences a ringing call. While it is shut the inner display stays
// off (Wake), the keypad under it counts for nothing (lidDrops), the power
// key lights nothing (powerShut), the outer display shows the time, the
// status and what rings (outer.go), and the maintenance wake waits for the
// push heartbeat's (sleep.go). Opening it lights the display as a key
// would and answers a call that rang with the lid shut (Open to answer);
// without a PIN it also releases the keypad lock, with one it asks for
// the PIN (24-sku-framework.md §9.10.8).
type lidState struct {
	shut bool
	// dropped: the keys dropped under the lid since it shut.
	dropped int
	// hushed: the calls ringing when the lid shut, whose ring it silenced:
	// opening it again does not answer them.
	hushed []overlay
}

// lidSwitched takes the lid switch's position; only a change acts.
func (c *Core) lidSwitched(shut bool) {
	if c.lid.shut == shut {
		return
	}
	c.lid.shut = shut
	c.screenLog("lid: %s", map[bool]string{true: "shut", false: "open"}[shut])
	if c.cfg.SKU.Lid == "" {
		return
	}
	if shut {
		c.lidClosed()
	} else {
		c.lidOpened()
	}
	c.outerUpdate()
}

func (c *Core) lidClosed() {
	c.lid.dropped, c.lid.hushed = 0, nil
	if c.lidHangsUp() && c.callAtEar() {
		if c.pageKey(ui.ActionHangup) || c.hangupCellCall("the lid") {
			c.screenLog("lid: the call at the ear hung up (Close to end call)")
		}
	}
	if c.ringing() {
		for _, o := range c.overlays {
			if ringOverlay(o) {
				c.lid.hushed = append(c.lid.hushed, o)
			}
		}
		c.silenceRing("the lid")
	}
	c.screenOff("lid shut")
	c.lockTick()
}

func (c *Core) lidOpened() {
	if n := c.lid.dropped; n > 0 {
		c.screenLog("lid: %d keys pressed under it dropped", n)
		c.lid.dropped = 0
	}
	// A lock due while the lid was shut comes before the screen lights,
	// and the keypad's auto-lock counts from the opening.
	c.lockTick()
	c.lastKey = c.now()
	c.Wake("lid open")
	switch {
	case c.keylock && !c.lock.pin:
		c.unlockNow("lid open")
	case c.secureLocked() && len(c.overlays) == 0 && !c.anyCall():
		c.openLockPad("", false)
	}
	if n := len(c.overlays); n > 0 && ringOverlay(c.overlays[n-1]) && c.lidAnswers() && !c.lidHushed(c.overlays[n-1]) {
		c.screenLog("lid: answering (Open to answer)")
		c.overlays[n-1].key(c, Key{Name: KeyEnter})
	}
	c.lid.hushed = nil
}

// ringOverlay: o is a call ringing (the SIM line's or an app's).
func ringOverlay(o overlay) bool {
	switch o.(type) {
	case *cellIncomingOverlay, *incomingOverlay:
		return true
	}
	return false
}

// lidHushed: the lid's shutting silenced the call ringing on o.
func (c *Core) lidHushed(o overlay) bool { return slices.Contains(c.lid.hushed, o) }

// lidAnswers and lidHangsUp: Settings' Open to answer and Close to end
// call, on unless turned off, on a phone with a lid.
func (c *Core) lidAnswers() bool { return c.cfg.SKU.Lid != "" && !c.settings.LidAnswerOff }
func (c *Core) lidHangsUp() bool { return c.cfg.SKU.Lid != "" && !c.settings.LidHangupOff }

// flipCommands are the places in Settings only a phone with a lid has: its
// Flip page and that page's rows (apps/settings).
var flipCommands = []string{"g.flip", ui.SettingLidAnswer, ui.SettingLidHangup}

// lidOnly: the command opens a place in Settings a phone without a lid
// does not have; the command palette leaves it out there.
func (c *Core) lidOnly(a *App, cmd AppCommand) bool {
	return c.cfg.SKU.Lid == "" && a.M.ID == appSettings && slices.Contains(flipCommands, cmd.Arg)
}

// callAtEar: a call goes on, held to the ear: on the phone's earpiece (its
// speaker on a board without one) and not on the speaker the user chose,
// a headset, Bluetooth or USB, where it goes on with the lid shut.
func (c *Core) callAtEar() bool {
	var o route.Output
	switch {
	case c.liveCell() != nil:
		o = c.callOutput(c.outputs.ModemCall)
	case c.liveVoIP() != nil:
		o = c.callOutput(c.outputs.Call)
	default:
		return false
	}
	return c.callTouch.route != ui.RouteSpeaker && !o.External()
}

// lidReader: a renderer has started; one that does not report the lid
// (feature "lid") leaves it open, as nothing would tell when it opens.
func (c *Core) lidReader(reports bool) {
	if reports || !c.lid.shut {
		return
	}
	c.lid.shut = false
	c.screenLog("lid: the renderer does not report it; open")
}

// SetLid shuts or opens the lid for the selftest, as the renderer reports
// it; only on a SKU with a lid.
func (c *Core) SetLid(shut bool) error {
	if c.cfg.SKU.Lid == "" {
		return errors.New("lid: the SKU has no lid (sku.json's lid)")
	}
	c.lidSwitched(shut)
	return nil
}

// lidShut: the phone has a lid, and it is shut.
func (c *Core) lidShut() bool { return c.cfg.SKU.Lid != "" && c.lid.shut }

// lidDrops drops a key pressed under the shut lid: the keypad's, which the
// lid can press. The power key, the side keys (volume), a headset's media
// keys and keys the computer sends still count. So would a keyboard's
// plugged in, but keys do not say which device they came from: its keys
// are dropped too.
func (c *Core) lidDrops(k Key) bool {
	if !c.lidShut() || k.Injected {
		return false
	}
	switch k.Name {
	case KeyPower, KeyVolUp, KeyVolDown, KeyA11y, KeyPlayPause, KeyNextTrack, KeyPrevTrack:
		return false
	}
	if c.lid.dropped == 0 {
		c.screenLog("lid: keys pressed under the shut lid are dropped")
	}
	c.lid.dropped++
	return true
}

// powerShut is the power key under the shut lid: it silences a ringing
// call or snoozes a ringing alarm, as with the lid open, and otherwise
// draws the outer display anew (§9.10.14): the inner display stays off,
// and the power menu, which nothing could answer there, stays closed.
func (c *Core) powerShut() string {
	switch {
	case c.ringing():
		c.silenceRing("the power key")
		c.outerUpdate()
		return "the ring silenced (the lid is shut)"
	case c.alarmOnTop() != nil:
		c.alarmOnTop().snooze(c)
		c.outerUpdate()
		return "the alarm snoozed (the lid is shut)"
	case c.outerSKU().holdsPicture():
		c.outerRefresh()
		return "the outer display drawn anew (the lid is shut)"
	}
	return "nothing: the lid is shut"
}
