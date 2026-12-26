package shell

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// A call in the background (19-core-apps.md §5): the call screen is the
// dialer's page and stays its top page while the call goes on. Back, the
// right soft key (ui.ActionHide) and the system's other ways out put it in
// the background; the status bar shows the call on every other screen, and
// the call key, the command palette, the notification centre and the lock
// screen bring the call screen back. The end key ends the call wherever the
// phone is, as Nokia's red key does.

// liveCell is the call the call screen is about: the connected one, else
// one being set up, else a held one; nil when the user has none (a call
// still ringing in is the system's incoming screen, a dial the user hung up
// is over for him).
func (c *Core) liveCell() *ui.TelCall { return c.liveCellOf(false) }

// cellToReturnTo is liveCell less a call the user hung up whose end
// telephonyd has not said yet (endingCells), which cellBlocked does not
// count either: what the standby screen, the lock screen, the menu and the
// notification centre offer to go back to. A hang-up telephonyd refuses
// offers it again.
func (c *Core) cellToReturnTo() *ui.TelCall { return c.liveCellOf(true) }

// anyCallLeft is anyCall less the cells the user hung up (being hung up,
// or a dial cut before its answer), as cellToReturnTo counts them.
func (c *Core) anyCallLeft() bool {
	if len(c.calls) > 0 {
		return true
	}
	for id, call := range c.cells {
		if call.State != "ended" && !c.endingCells[id] && !c.cutCells[id] {
			return true
		}
	}
	return false
}

func (c *Core) liveCellOf(notEnding bool) *ui.TelCall {
	var best *ui.TelCall
	rank := map[string]int{"held": 1, "dialing": 2, "alerting": 2, "active": 3}
	for _, call := range c.cells {
		if c.cutCells[call.ID] || notEnding && c.endingCells[call.ID] {
			continue
		}
		if r := rank[call.State]; r > 0 && (best == nil || r > rank[best.State] || r == rank[best.State] && call.ID > best.ID) {
			call := call
			best = &call
		}
	}
	return best
}

// ownDial is a dial of the dialer's own that telephonyd has not answered
// yet. Hung up on the call screen meanwhile, the dialer drops it at once (its
// main page, "Call ended") and hangs it up when the answer brings its id;
// telephonyd's word on that call comes first, and the red key must not spend
// itself on it instead of going to the standby screen.
type ownDial struct{ cut bool }

// hungUpOnCallScreen: Hang up on the dialer's call screen cuts its dials in
// flight (the screen shows the dial being placed before any other call).
func (c *Core) hungUpOnCallScreen(a *App, v *View) {
	if a.M.ID != appDialer || v.S.ID != "call" {
		return
	}
	for _, d := range c.ownDials {
		d.cut = true
	}
}

// dialAnswered ends a dial's wait: a cut one's call is the user's no more.
func (c *Core) dialAnswered(d *ownDial, id string) {
	c.ownDials = slices.DeleteFunc(c.ownDials, func(x *ownDial) bool { return x == d })
	if d.cut && id != "" {
		c.cutCell(id)
	}
}

// cutDialWaits: a call placed now is a cut dial's.
func (c *Core) cutDialWaits() bool {
	return slices.ContainsFunc(c.ownDials, func(d *ownDial) bool { return d.cut })
}

// endingCell: telephonyd was asked to hang the call up (the dialer, the end
// key, the notification centre); until it says the call ended, the call
// screen shows it ending. Refused, the call is live again.
func (c *Core) endingCell(id string, ending bool) {
	if !ending {
		delete(c.endingCells, id)
		return
	}
	if c.endingCells == nil {
		c.endingCells = map[string]bool{}
	}
	c.endingCells[id] = true
}

// onlyEndingCells: every call the user has is being hung up or is over,
// and no dial of the dialer's or call of an app's is up: at least one is
// being hung up, or the call page in front is the one up as the last call
// ended. The end key then goes to the standby screen: pressed again before
// telephonyd said the call ended, it used to go to the call screen's
// hang-up once more and stay, and the dialer's main page came to the front
// when the call ended; pressed after, the page's hang-up has no call left
// and would leave the dialer in front.
func (c *Core) onlyEndingCells() bool {
	if len(c.calls) > 0 || len(c.ownDials) > 0 {
		return false
	}
	n := 0
	for id, call := range c.cells {
		switch {
		case c.cutCells[id]:
		case call.State == "incoming" || !c.endingCells[id]:
			return false
		default:
			n++
		}
	}
	return n > 0 || c.cellOnScreen() && c.fg.top().serial == c.endedPage
}

// endedOnPage notes the dialer's call page up as a call ends. The dialer
// hears of the end from the Shell, so the page stays a moment after the
// last call; any call or dial after the end is on a page of its own (the
// dialer puts its main page back first).
func (c *Core) endedOnPage() {
	if d := c.appByID(appDialer); d != nil {
		if v := d.top(); v != nil && v.S.ID == "call" {
			c.endedPage = v.serial
		}
	}
}

func (c *Core) cutCell(id string) {
	if c.cutCells == nil {
		c.cutCells = map[string]bool{}
	}
	c.cutCells[id] = true
}

// cellBlocked says why no second call can be placed now, "" when one can
// (the connected call is then put on hold). Only another emergency call
// stops an emergency number (sos): telephonyd ends the calls in its way
// (docs/04). A call the user hung up (being hung up, or a dial cut before
// its answer) stops none: telephonyd is asked to hang it up before the
// next dial, on the Shell's one connection to it.
func (c *Core) cellBlocked(sos bool) string {
	connected := 0
	for id, call := range c.cells {
		if c.endingCells[id] || c.cutCells[id] {
			continue
		}
		if call.Emergency && (sos || call.State == "active" || call.State == "held") {
			return tr.T("An emergency call is in progress")
		}
		if sos {
			continue
		}
		switch call.State {
		case "dialing", "alerting":
			return tr.T("The call is still connecting")
		case "incoming":
			return tr.T("A call is ringing")
		case "active", "held":
			connected++
		}
	}
	if connected >= 2 {
		return tr.T("Two calls already")
	}
	return ""
}

// callBlockedHint is what digits typed away from the call say when no
// second call can go out: why, and the way back.
func (c *Core) callBlockedHint(why string) string {
	return tr.T("%s: press Call to go back to the call", why)
}

// returnToCall brings the screen of a call in progress to the front (from
// the secure lock screen too, without unlocking: only the call screen is
// reachable from there, lockedCallKey). False without a call.
func (c *Core) returnToCall() bool {
	for _, ci := range c.calls {
		if ci.app == nil {
			continue
		}
		if !ci.onCallScreen(c) {
			ci.app.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventCallResume, Value: ci.id})
		}
		c.Launch(ci.app, "")
		return true
	}
	call := c.liveCell()
	if call == nil {
		return false
	}
	if d := c.appByID(appDialer); d != nil && !c.cellOnScreen() {
		c.Launch(d, "call:"+call.ID)
	}
	return true
}

// callScreenInFront: a call's own screen is what shows.
func (c *Core) callScreenInFront() bool {
	if c.cellOnScreen() {
		return true
	}
	for _, ci := range c.calls {
		if c.fg == ci.app && ci.onCallScreen(c) {
			return true
		}
	}
	return false
}

// hideApp is ui.ActionHide: the app goes to the background with its page,
// and what was in front before it comes back. Locked, the call screen is all
// there is to show.
func (c *Core) hideApp(a *App) {
	if c.fg != a || c.secureLocked() {
		return
	}
	if p := a.cameFrom; p != nil && p != a && p.running && c.appByID(p.M.ID) == p {
		c.setForeground(p)
		return
	}
	c.setForeground(nil)
	if top := c.sys.top(); top != nil && systemRebuilt(top.S.ID) {
		top.replace(c.systemScreen(top.S.ID))
	}
}

// hangupCellCall is the end key (or the power key, by) away from the
// call screen: it ends the call in progress (the connected one, else the
// one being set up).
func (c *Core) hangupCellCall(by string) bool {
	call := c.liveCell()
	if call == nil {
		return false
	}
	c.log.Printf("%s: hanging up %s", by, call.ID)
	c.hangupCell(call.ID)
	return true
}

// hangupCell asks telephonyd to hang the call up, for the system's own ways.
func (c *Core) hangupCell(id string) {
	c.endingCell(id, true)
	c.tellEnding(id, true)
	c.broker.call(svc.Telephonyd, svc.TelHangup, ui.CallIDArgs{CallID: id}, nil, func(err error) {
		if err != nil {
			c.endingCell(id, false)
			c.tellEnding(id, false)
			c.showToast(tr.T("Hanging up failed: %v", err))
		}
	})
}

// tellEnding tells the dialer that the system is hanging the call up, or
// that telephonyd refused to (ui.EventTelEnding): its New call page then
// counts the call as cellBlocked does, as after its own hang-up. It goes
// as the call's events do (cellCall), so that the call's end comes after.
func (c *Core) tellEnding(id string, ending bool) {
	if d := c.appByID(appDialer); d != nil && d.running {
		raw, _ := json.Marshal(ui.CallIDArgs{CallID: id, On: ending})
		d.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventTelEnding, Value: string(raw)})
	}
}

// tellEndingCells is tellEnding at the dialer's start, for every call being
// hung up: a dialer not running at the hang-up (it crashed during the call)
// heard nothing, and a word on the call before its end would make it a call
// in progress there.
func (c *Core) tellEndingCells() {
	for _, id := range slices.Sorted(maps.Keys(c.endingCells)) {
		c.tellEnding(id, true)
	}
}

// shownCell is the call the status bar and the outer display are about:
// the one to go back to, else one the user hung up whose end telephonyd
// has not said yet (ending). That one may still connect meanwhile: the
// modem confirms a hang-up when it can (ModemManager, the radio HAL).
func (c *Core) shownCell() (call *ui.TelCall, ending bool) {
	if call := c.cellToReturnTo(); call != nil {
		return call, false
	}
	call = c.liveCell()
	return call, call != nil
}

// cellStatus is the status bar's call indicator: the connected call's
// time, or that the call is being set up, on hold or hung up.
func (c *Core) cellStatus() string {
	call, ending := c.shownCell()
	switch {
	case call == nil:
		return ""
	case ending:
		return tr.T("● Hanging up…")
	case call.State == "active":
		return tr.T("● Call %s", clock(time.Since(time.Unix(call.Connected, 0))))
	case call.State == "held":
		return tr.T("● On hold %s", clock(time.Since(time.Unix(call.Connected, 0))))
	}
	return tr.T("● Calling…")
}

// cellNotifNodes are the notification centre's rows for the call in
// progress, above the notifications: OK goes back to it, e hangs up.
func (c *Core) cellNotifNodes() []ui.Node {
	call := c.cellToReturnTo()
	d := c.appByID(appDialer)
	if call == nil || d == nil {
		return nil
	}
	return []ui.Node{{Kind: ui.KindItem, ID: "call:" + call.ID, Icon: d.M.Icon, Title: d.M.Name + " · " + strings.TrimPrefix(c.cellStatus(), "● "),
		Subtitle: displayName(*call), Actions: []ui.Action{
			{ID: ui.ActionOpen, Label: tr.T("Back to call"), Primary: true},
			{ID: ui.ActionHangup, Label: tr.T("Hang up"), Key: "e"},
		}}}
}

// cellRowAction runs a notification centre call row's action.
func (c *Core) cellRowAction(id, action string) {
	call, ok := c.cells[id]
	if !ok {
		return
	}
	switch action {
	case ui.ActionOpen:
		c.sys.stack = c.sys.stack[:1]
		if d := c.appByID(appDialer); d != nil {
			c.Launch(d, "call:"+call.ID)
		}
	case ui.ActionHangup:
		c.hangupCell(id)
	}
}

// callEnded says how a call the user had ended, in tr's language: why
// one failed is its cause, never the modem's words (call.Error, logged).
func callEnded(tr *i18n.Catalog, call ui.TelCall) string {
	who := displayName(call)
	dur := int64(0)
	if call.Connected > 0 {
		dur = call.Ended - call.Connected
	}
	switch {
	case call.Reason == "failed" && call.IMS != "":
		return tr.T("Call failed: VoLTE is not registered")
	case call.Reason == "failed" && call.Cause == ui.TelWhyNoNetwork:
		return tr.T("Call failed: no network within reach")
	case call.Reason == "failed" && call.Cause == ui.TelWhyAirplane:
		return tr.T("Call failed: airplane mode is on")
	case call.Reason == "failed" && call.Cause == ui.TelWhyNoSIM:
		return tr.T("Call failed: no SIM card")
	case call.Reason == "failed" && call.Cause == ui.TelWhySIMLocked:
		return tr.T("Call failed: the SIM card is locked")
	case call.Reason == "failed" && call.Cause == ui.TelWhyEmergencyOnly:
		return tr.T("Call failed: the network takes emergency calls only")
	case call.Reason == "failed" && call.Cause == ui.TelWhyBadNumber:
		return tr.T("Call failed: not a phone number")
	case call.Reason == "failed" && call.Cause == ui.TelWhyModem:
		return tr.T("Call failed: the modem or the network reported an error")
	case call.Reason == "failed" && call.Cause == ui.TelWhyService:
		return tr.T("Call failed: the phone service stopped")
	case call.Reason == "failed":
		return tr.T("The call with %s failed", who)
	case call.Reason == "busy":
		return tr.T("%s is busy", who)
	case call.Reason == "dropped":
		return tr.T("The call with %s was cut off · %s", who, clock(time.Duration(dur)*time.Second))
	}
	return tr.T("Call with %s ended · %s", who, clock(time.Duration(dur)*time.Second))
}

// cellChanged follows a call the user had (not one that only rang; one
// answered that failed is had) through its end: away from the call screen
// the system says it ended, since the dialer's own word only shows in
// front; with the last call over the audio goes back to the earpiece,
// whatever the call screen left it on.
func (c *Core) cellChanged(prev, call ui.TelCall, onScreen bool) {
	if call.State != "ended" || prev.State == "incoming" && call.Reason != "failed" {
		return
	}
	if call.Reason == "failed" {
		ims := ""
		if call.IMS != "" {
			ims = " (IMS " + call.IMS + ")"
		}
		c.log.Printf("call %s failed: %s%s", call.ID, firstNonEmpty(call.Error, "no reason given"), ims)
	}
	if !onScreen {
		c.showToast(callEnded(tr, call))
	}
	if len(c.cells) == 0 {
		c.callAudioBack()
	}
}

// callAudioBack puts the calls' sound back on the earpiece, whatever the
// call screen (the dialer's, an app's: audio.route) left it on: the next
// call starts there, and a call still going on is heard there.
func (c *Core) callAudioBack() {
	if !c.audioUp {
		return
	}
	if _, err := os.Stat(filepath.Join(c.cfg.RunDir, svc.AudiodSock)); err == nil {
		c.routeAudio(ui.RouteEarpiece, func(err error) {
			if err == nil {
				c.callRoutedBy(ui.RouteEarpiece, nil)
			}
		})
	}
}
