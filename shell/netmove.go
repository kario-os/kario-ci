package shell

import (
	"cmp"
	"encoding/json"
	"strings"
	"time"

	"github.com/kario-os/kario/ui"
)

// What an app's fetch needs to fail at once rather than at its timeout
// (22-developer-api.md §9.4): the TypeScript runtimes read net.state's
// offline and moved before the app's handler does. An app with the network
// permission that runs and is not frozen is told by a net.state event when
// the phone moves to another network (moved: the connections it was still
// making went out on the old one) and when it has no network it may use,
// or has one again (offline); at start only when it starts offline (the
// runtimes take a network to be there until told), and once thawed what
// it missed while frozen. Its start waits for a look at the network begun
// at its hello, so that one that starts offline has it in start's net,
// which the runtimes take before the start handler runs (netStart). A
// move is what the push connection follows
// (pushNetCheck's callers): another Wi-Fi network or address, mobile
// data's link up, down or at another address, none.

// netTold is what an app was last told: the moves until then, and whether
// it was offline.
type netTold struct {
	moves   int
	offline bool
}

// netAppsState is the network as the apps are told it: the last look's
// network and link ("" before the first look) and default routes, the
// moves since the Shell started, what each app was told.
type netAppsState struct {
	order  inOrder
	link   string
	routes netRoutes
	moves  int
	told   map[string]netTold
	// readRoutes, when set (tests), gives the links of the default routes
	// instead of the kernel (kernelDefaultRoutes); startWait, when set,
	// stands for netStartWait.
	readRoutes func() ([]string, error)
	startWait  time.Duration
}

// netLinkNow is the network the phone is on and its link, with a look at
// Wi-Fi (off the loop); st is the radios' state, read on it.
func netLinkNow(wifi wifiRadio, st ui.RadioState) pushNetLink {
	var l wifiLink
	if wifi != nil {
		l, _ = wifi.link()
	}
	switch {
	case l.ssid != "" && l.addr != "":
		return pushNetLink{Network: ui.NetWifi, Link: l.ssid + " " + l.addr}
	case st.Data == "connected" && !st.Airplane:
		return pushNetLink{Network: ui.NetMobile, Link: st.Address}
	}
	return pushNetLink{Network: ui.NetNone}
}

// netAppsLook is the look netAppsCheck takes, made on the loop to run off
// it: the network the phone is on and its link, and the default routes
// while it is not on Wi-Fi.
func (c *Core) netAppsLook() func() (pushNetLink, netRoutes) {
	wifi, st, routes := c.wifi, c.radioState(), c.routeLook()
	return func() (pushNetLink, netRoutes) {
		l := netLinkNow(wifi, st)
		var r netRoutes
		if routes != nil && l.Network != ui.NetWifi {
			r = routes()
		}
		return l, r
	}
}

// netAppsCheck looks at the network where it may have changed and tells
// the apps once the phone moved, or its default routes changed while it
// is not on Wi-Fi. On the loop; the look is off it.
func (c *Core) netAppsCheck() {
	look := c.netAppsLook()
	c.radios.netApps.order.run(func() {
		l, r := look()
		c.Post(func() { c.netAppsLink(l.Network+" "+l.Link, r) })
	})
}

// netAppsLink takes a look's network and link, and default routes: a move
// when the last look found another network or link; the apps told what
// changed for them.
func (c *Core) netAppsLink(link string, r netRoutes) {
	s := &c.radios.netApps
	if link == s.link && r == s.routes {
		return
	}
	if s.link != "" && link != s.link {
		s.moves++
		kind, _, _ := strings.Cut(link, " ")
		c.log.Printf("net: the phone moved to %s; the apps are told", kind)
	}
	if r != s.routes {
		c.log.Printf("net: default routes over mobile data %v, over another link %v", r.Mobile, r.Other)
	}
	s.link, s.routes = link, r
	c.lookNetwork(func(n netNow) {
		for _, a := range c.apps {
			c.netTell(a, n, false)
		}
	})
}

// netTell sends a net.state event to a, if it has the network permission,
// runs and is not frozen, when the phone moved since it was last told or
// it went offline or online; always: regardless, its block changed
// (netPolicyCheck).
func (c *Core) netTell(a *App, n netNow, always bool) {
	if !a.M.Has(ui.PermNet) || !a.running || a.frozen || a.killed {
		return
	}
	s := &c.radios.netApps
	st := c.netStateOf(a, n)
	was := s.told[a.M.ID]
	st.Moved = was.moves != s.moves
	if !always && !st.Moved && st.Offline == was.offline {
		return
	}
	if s.told == nil {
		s.told = map[string]netTold{}
	}
	s.told[a.M.ID] = netTold{moves: s.moves, offline: st.Offline}
	raw, _ := json.Marshal(st)
	c.deliver(a, ui.Msg{T: ui.MsgEvent, Event: ui.EventNetState, Value: string(raw)})
}

// netStartWait is how long an app's start waits for the look its hello
// began (netStart): the look is in long before in the common case, while
// the runtime still loads the app; an app whose look does not come (an
// iwd that does not answer) starts without it.
const netStartWait = 100 * time.Millisecond

// netStart calls start once the Shell knows whether a, whose hello it has
// just taken, starts offline, with the net.state it is told then (nil:
// none, it starts online). The look is off the loop; with none in within
// netStartWait, a starts without net and is told once a full look
// (lookNetwork) is in. An app without the network permission starts at
// once.
func (c *Core) netStart(a *App, start func(net *ui.NetState)) {
	if !a.M.Has(ui.PermNet) {
		start(nil)
		return
	}
	conn, begun, at := a.conn, false, time.Now()
	begin := func(n *netNow) bool {
		if begun || a.conn != conn || !a.running || a.killed {
			return false
		}
		begun = true
		var net *ui.NetState
		if n != nil && n.Kind != netWifi {
			if st := c.netStateOf(a, *n); st.Offline {
				net = &st
				c.log.Printf("%s starts offline, %s after its hello", a.M.ID, time.Since(at).Round(time.Millisecond))
			}
		}
		start(net)
		return true
	}
	d := cmp.Or(c.radios.netApps.startWait, netStartWait)
	wait := time.AfterFunc(d, func() {
		c.Post(func() {
			if begin(nil) {
				c.log.Printf("%s: no look at the network within %s of its hello; started without", a.M.ID, d)
				c.lookNetwork(func(n netNow) { c.netTell(a, n, false) })
			}
		})
	})
	look := c.netAppsLook()
	go func() {
		l, r := look()
		n := netNow{Kind: l.Network, Metered: l.Network == netMobile, Routes: r}
		c.Post(func() {
			wait.Stop()
			begin(&n)
		})
	}()
}

// netAppStarted: a was started with net (netStart), which its runtime has
// taken; the same net.state event follows for its handlers. Without, its
// runtime takes a network to be there.
func (c *Core) netAppStarted(a *App, net *ui.NetState) {
	if !a.M.Has(ui.PermNet) {
		return
	}
	s := &c.radios.netApps
	if s.told == nil {
		s.told = map[string]netTold{}
	}
	s.told[a.M.ID] = netTold{moves: s.moves, offline: net != nil}
	if net != nil {
		raw, _ := json.Marshal(net)
		c.deliver(a, ui.Msg{T: ui.MsgEvent, Event: ui.EventNetState, Value: string(raw)})
	}
}

// netThawed: a frozen app is told nothing; thawed, what it missed.
func (c *Core) netThawed(a *App) {
	if a.M.Has(ui.PermNet) && a.running && !a.killed {
		c.lookNetwork(func(n netNow) { c.netTell(a, n, false) })
	}
}
