package shell

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/ui"
)

// routeHeard runs the Shell's loop until it has the calls' sound on want.
func routeHeard(t *testing.T, c *Core, step, want string) {
	t.Helper()
	for end := time.After(raceScale * 5 * time.Second); c.callTouch.route != want; {
		select {
		case f := <-c.Events():
			f()
		case <-end:
			t.Fatalf("%s: the Shell has the calls' sound on %q, want %q", step, c.callTouch.route, want)
		}
	}
}

// askRoute is a's audio.route to r, from the page origin ("" the app's
// own), and the broker's answer.
func askRoute(t *testing.T, c *Core, a *App, origin, r string) ui.Msg {
	t.Helper()
	raw, _ := json.Marshal(ui.AudioRouteArgs{Route: r})
	var got *ui.Msg
	c.broker.handleFor(a, ui.Msg{T: ui.MsgReq, Req: 1, Cap: ui.CapAudioRoute, Args: raw, Origin: origin}, func(m ui.Msg, _ []*os.File) { got = &m })
	for end := time.After(raceScale * 10 * time.Second); got == nil; {
		select {
		case f := <-c.Events():
			f()
		case <-end:
			t.Fatalf("audio.route %s from %s: no answer", r, a.M.ID)
		}
	}
	return *got
}

// toldRoutes is what a heard of its call's sound (ui.EventAudioRoute)
// since last asked.
func toldRoutes(a *App) []string {
	var got []string
	for {
		select {
		case o := <-a.out:
			if o.m.T == ui.MsgEvent && o.m.Event == ui.EventAudioRoute {
				got = append(got, o.m.Value)
			}
		default:
			return got
		}
	}
}

// An app without the phone permission routes its own call (audio.route)
// while that call is the call the user has, and only then: refused before
// its call and after it, from another app with no call or with a call
// started earlier, from a page the app hosts, while a cellular call is up
// and while another app's call started later is the user's. When a
// cellular call or another app's call takes over, or the call ends, the
// calls' sound goes back to the earpiece; the dialer (phone) routes the
// cellular call as before, and its speaker button starts off with the
// sound on the earpiece. Before, audio.route always needed the phone
// permission.
func TestAppRoutesItsOwnCall(t *testing.T) {
	c, f, _ := callVolumeCore(t)
	c.audioUp = true
	c.calls = map[string]*callInfo{}
	b := c.broker
	b.perms, b.stats, b.usage = map[string]map[string]string{}, map[string]*CapStat{}, map[string]map[string]*permUse{}
	app := func(id string, perms ...string) *App {
		return &App{M: &Manifest{ID: id, Name: id, Permissions: perms}, running: true}
	}
	chat, other := app("com.example.chat", ui.PermMicrophone, ui.PermVoIP), app("com.example.other", ui.PermMicrophone)
	dialer := app(appDialer, ui.PermPhone)
	ask := func(a *App, origin, route string) ui.Msg {
		t.Helper()
		return askRoute(t, c, a, origin, route)
	}
	routes := func(step string, a *App, route string) {
		t.Helper()
		if r := ask(a, "", route); !r.OK {
			t.Fatalf("%s: audio.route %s from %s refused: %s", step, route, a.M.ID, r.Err)
		}
		routeHeard(t, c, step, route)
	}
	refused := func(step string, a *App, origin string) {
		t.Helper()
		if r := ask(a, origin, ui.RouteSpeaker); r.OK || !strings.Contains(r.Err, ui.PermPhone) {
			t.Fatalf("%s: audio.route speaker from %s answered %+v, want refused for want of %q", step, a.M.ID, r, ui.PermPhone)
		}
	}
	t0 := time.Now()
	call := func(id string, a *App, at time.Duration) {
		c.addCall(&callInfo{id: id, app: a, started: t0.Add(at), ended: make(chan struct{})}, nil)
	}
	var want []string
	sent := func(step string, more ...string) {
		t.Helper()
		want = append(want, more...)
		f.routed(t, step, want...)
	}

	refused("before its call", chat, "")
	call("v1", chat, 0)
	routes("its own call", chat, ui.RouteSpeaker)
	sent("its own call", ui.RouteSpeaker)
	if r := ask(chat, "", "bluetooth"); r.OK || r.Err != "route must be earpiece or speaker" {
		t.Fatalf("audio.route bluetooth: %+v", r)
	}
	refused("another app without a call", other, "")
	refused("a page the app hosts", chat, "mp:com.example.mini")
	call("o1", other, -time.Second)
	refused("another app's call started earlier", other, "")
	c.dropCall("o1")
	sent("the earlier call over")

	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"})
	sent("a cellular call up", ui.RouteEarpiece)
	routeHeard(t, c, "a cellular call up", ui.RouteEarpiece)
	refused("during the cellular call", chat, "")
	routes("the dialer in the cellular call", dialer, ui.RouteSpeaker)
	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "ended"})
	sent("the dialer's speaker, then the cellular call over", ui.RouteSpeaker, ui.RouteEarpiece)
	routeHeard(t, c, "the cellular call over", ui.RouteEarpiece)

	routes("its own call again", chat, ui.RouteSpeaker)
	call("o2", other, time.Second)
	sent("another app's call started later", ui.RouteSpeaker, ui.RouteEarpiece)
	routeHeard(t, c, "another app's call started later", ui.RouteEarpiece)
	refused("another app's call is the user's", chat, "")
	routes("the other app's own call", other, ui.RouteSpeaker)
	c.dropCall("o2")
	sent("the other app's call over, its own going on", ui.RouteSpeaker, ui.RouteEarpiece)
	routeHeard(t, c, "the other app's call over", ui.RouteEarpiece)

	routes("its own call once more", chat, ui.RouteSpeaker)
	c.dropCall("v1")
	sent("its call over", ui.RouteSpeaker, ui.RouteEarpiece)
	if c.callOffEar() {
		t.Fatalf("after the calls the Shell kept the route %q", c.callTouch.route)
	}
	refused("after its call", chat, "")
	sent("nothing more")
}

// An app with a call of its own hears where its call's sound is
// (ui.EventAudioRoute) each time it moves but at the app's own
// audio.route: a cellular call going up takes the speaker back, the
// dialer puts the calls on the speaker and the cellular call's end gives
// the call back on the earpiece; another app's later call takes it back,
// that app's speaker moves it, its end gives the call back; a headset
// comes, a takeback leaves the sound on it, it goes. Nothing comes
// without a move (its own route, its call or another's starting, a
// cellular call ending with the sound on the earpiece, the speaker of a
// phone without an earpiece playing its call there), and nothing to an
// app without a call of its own: another app before its call, the dialer
// (which hears call.route). Before, no app was told.
func TestAppHearsWhereItsCallIs(t *testing.T) {
	c, f, _ := callVolumeCore(t)
	c.audioUp = true
	c.calls = map[string]*callInfo{}
	b := c.broker
	b.perms, b.stats, b.usage = map[string]map[string]string{}, map[string]*CapStat{}, map[string]map[string]*permUse{}
	app := func(id string, perms ...string) *App {
		return &App{M: &Manifest{ID: id, Name: id, Permissions: perms}, running: true, out: make(chan outbound, appOutQueue)}
	}
	chat, other := app("com.example.chat", ui.PermMicrophone, ui.PermVoIP), app("com.example.other", ui.PermMicrophone)
	dialer := app(appDialer, ui.PermPhone)
	c.apps = append(c.apps, dialer)
	routes := func(step string, a *App, r string) {
		t.Helper()
		if m := askRoute(t, c, a, "", r); !m.OK {
			t.Fatalf("%s: audio.route %s from %s refused: %s", step, r, a.M.ID, m.Err)
		}
		routeHeard(t, c, step, r)
	}
	var want []string
	sent := func(step string, more ...string) {
		t.Helper()
		want = append(want, more...)
		f.routed(t, step, want...)
	}
	settle := func() {
		for end := time.After(raceScale * 200 * time.Millisecond); ; {
			select {
			case ev := <-c.Events():
				ev()
			case <-end:
				return
			}
		}
	}
	hears := func(step string, a *App, routes ...string) {
		t.Helper()
		if got := toldRoutes(a); !slices.Equal(got, routes) {
			t.Fatalf("%s: %s heard its call's sound is on %q, want %q", step, a.M.ID, got, routes)
		}
	}
	nobodyElse := func(step string) {
		t.Helper()
		hears(step, other)
		hears(step, dialer)
	}
	call := func(id string, a *App, at time.Duration) {
		c.addCall(&callInfo{id: id, app: a, started: time.Now().Add(at), ended: make(chan struct{})}, nil)
	}
	cell := func(id, state string) { c.cellCall(ui.TelCall{ID: id, Dir: "out", Number: "10086", State: state}) }
	outputs := func(callOn string, outs ...route.Output) {
		c.audioOutputs(outputsView{Decision: route.Decision{Outputs: outs, Media: route.Speaker, Call: callOn}})
	}

	call("v1", chat, 0)
	routes("its own call", chat, ui.RouteSpeaker)
	sent("its own call", ui.RouteSpeaker)
	hears("its own speaker", chat)

	cell("1", "active")
	sent("a cellular call up", ui.RouteEarpiece)
	routeHeard(t, c, "a cellular call up", ui.RouteEarpiece)
	hears("a cellular call took the speaker back", chat, ui.RouteEarpiece)
	routes("the dialer's speaker", dialer, ui.RouteSpeaker)
	hears("the dialer put the calls on the speaker", chat, ui.RouteSpeaker)
	cell("1", "ended")
	sent("the cellular call over", ui.RouteSpeaker, ui.RouteEarpiece)
	routeHeard(t, c, "the cellular call over", ui.RouteEarpiece)
	hears("its call given back on the earpiece", chat, ui.RouteEarpiece)
	cell("2", "active")
	cell("2", "ended")
	sent("a cellular call on the earpiece", ui.RouteEarpiece)
	settle()
	hears("a cellular call that left the sound on the earpiece", chat)
	nobodyElse("the cellular calls")

	routes("its own call again", chat, ui.RouteSpeaker)
	call("o2", other, time.Second)
	sent("another app's call started later", ui.RouteSpeaker, ui.RouteEarpiece)
	routeHeard(t, c, "another app's call started later", ui.RouteEarpiece)
	hears("another app's call took it back", chat, ui.RouteEarpiece)
	hears("its call starting", other)
	routes("the other app's own call", other, ui.RouteSpeaker)
	hears("its own speaker", other)
	hears("the other app's speaker", chat, ui.RouteSpeaker)
	c.dropCall("o2")
	sent("the other app's call over", ui.RouteSpeaker, ui.RouteEarpiece)
	routeHeard(t, c, "the other app's call over", ui.RouteEarpiece)
	hears("its call given back on the earpiece", chat, ui.RouteEarpiece)
	nobodyElse("the other app's call")

	outputs(route.Wired, speakerOut, earpieceOut, headsetOut)
	hears("a headset connected", chat, ui.RouteHeadset)
	routes("its own speaker, the headset in", chat, ui.RouteSpeaker)
	cell("3", "active")
	sent("a cellular call up, the headset in", ui.RouteSpeaker, ui.RouteEarpiece)
	routeHeard(t, c, "a cellular call up, the headset in", ui.RouteEarpiece)
	hears("taken back, the headset in", chat, ui.RouteHeadset)
	cell("3", "ended")
	sent("the cellular call over, the headset in", ui.RouteEarpiece)
	settle()
	hears("the cellular call over, the headset in", chat)
	outputs(route.Earpiece, speakerOut, earpieceOut)
	hears("the headset gone", chat, ui.RouteEarpiece)
	nobodyElse("the headset")

	outputs(route.Speaker, speakerOut)
	hears("the speaker standing in for a missing earpiece", chat)
	routes("its own speaker, no earpiece", chat, ui.RouteSpeaker)
	routes("its own earpiece, no earpiece", chat, ui.RouteEarpiece)
	sent("its own speaker and back, no earpiece", ui.RouteSpeaker, ui.RouteEarpiece)
	hears("its own speaker and back, no earpiece", chat)

	c.dropCall("v1")
	sent("its call over", ui.RouteEarpiece)
	settle()
	hears("its call over", chat)
	nobodyElse("its call over")
}
