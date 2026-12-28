package shell

import (
	"cmp"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/ui"
)

// An app routes its own call (22-developer-api.md §4.3, 20-audio.md §4.2):
// audio.route needs the phone permission, except from an app whose call
// (media.call.start) is the call the user has. The route it picks lasts
// while that call is the user's; once it is not (it ended, a cellular call
// went up, another app's call started), the Shell puts the calls' sound
// back on the earpiece, so the next call and the dialer's speaker button
// start there.

// callSoundOf is a's call when it is the call the user has: the app call
// started last, with no cellular call up (one holds the card first,
// 20-audio.md §10); nil otherwise.
func (c *Core) callSoundOf(a *App) *callInfo {
	ci := c.liveVoIP()
	if ci == nil || ci.app != a || c.liveCell() != nil {
		return nil
	}
	return ci
}

// callRoutedBy: audiod took the calls' sound to route at an app's word;
// own is the app's call it routed as its own (callSoundOf when it asked),
// nil for the dialer and the other apps with the phone permission outside
// a call of their own.
func (c *Core) callRoutedBy(route string, own *callInfo) {
	c.callRouted(route)
	if c.anyCall() {
		c.callTouch.own = own
	}
	c.followCallRoute()
}

// followCallRoute takes an app's route for its own call back once that
// call is not the user's any more.
func (c *Core) followCallRoute() {
	own := c.callTouch.own
	if own == nil || c.calls[own.id] == own && c.callSoundOf(own.app) == own {
		return
	}
	c.callTouch.own = nil
	if c.anyCall() && c.callOffEar() {
		c.log.Printf("call audio: the call %s of %s is not the user's any more: back to the earpiece", own.id, own.app.M.ID)
		c.callAudioBack()
	}
}

// An app with a call of its own hears where its call's sound is
// (ui.EventAudioRoute) once it is not where the app knows it: the Shell
// took the route back or gave the call back, the dialer moved it, a
// headset came or went; not for its own audio.route, whose answer says
// so. Nothing comes as a call starts, before its app has the answer to
// media.call.start: the call starts on the earpiece as far as its app
// knows.

// callRouteNow is where the calls' sound is (ui.Route*): every call's
// goes to the one route. RouteSpeaker is the speakerphone; the speaker
// standing in for the earpiece of a phone without one (route.Policy.Call)
// is RouteEarpiece, as audio.route has it.
func (c *Core) callRouteNow() string {
	if c.callTouch.route == ui.RouteSpeaker {
		return ui.RouteSpeaker
	}
	switch c.callOutput(c.outputs.Call).Kind {
	case route.Wired, route.USB:
		return ui.RouteHeadset
	case route.Bluetooth:
		return ui.RouteBluetooth
	}
	return ui.RouteEarpiece
}

// callRouteKnown: a's own audio.route put the calls' sound on r, as its
// answer tells it.
func (c *Core) callRouteKnown(a *App, r string) {
	for _, ci := range c.calls {
		if ci.app == a {
			ci.heard = r
		}
	}
}

// tellCallRoute tells each app with a call of its own where its call's
// sound is now, unless it knows.
func (c *Core) tellCallRoute() {
	now := c.callRouteNow()
	told := map[*App]bool{}
	for _, ci := range c.calls {
		if ci.app == nil || cmp.Or(ci.heard, ui.RouteEarpiece) == now {
			continue
		}
		ci.heard = now
		if !told[ci.app] {
			told[ci.app] = true
			c.log.Printf("call audio: told %s its call is on %s", ci.app.M.ID, now)
			ci.app.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventAudioRoute, Value: now})
		}
	}
}
