package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/family"
	"github.com/kario-os/kario/hal/powerlog"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Push goes through phone-pushd, which holds the device's one gateway
// connection; the shell decides what a message may do:
//   - title/body: a system notification, shown without waking the app
//     (one per thread; none while the app is in the foreground);
//   - data: handed to the app. A frozen app is thawed for pushWakeBudget, a
//     stopped one starts in the background and gets it once ready
//     (wakeOnStart); past pushWakesPerHour the data waits until the app
//     next comes to the foreground;
//   - kind "voip" (voip permission): always wakes the app, which must report
//     the call (a "call" notification) within pushVoIPBudget. An app that
//     misses voipStrikes times in voipStrikeWindow loses the privilege, as
//     on iOS: its VoIP pushes arrive as data pushes, within the wake budget;
//   - collapse_id: a newer push with the same key replaces the notification
//     and any undelivered data of an earlier one.
const (
	pushWakeBudget   = 3 * time.Second
	pushVoIPBudget   = 10 * time.Second
	pushWakesPerHour = 20
	voipStrikes      = 3
	voipStrikeWindow = 24 * time.Hour
)

type pushEvent struct {
	ID     int             `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Event  string          `json:"event"`
	Msg    *push.Message   `json:"msg"`
	// HeartbeatMS: pushd's heartbeat interval, Line the gateway's line that
	// came (svc.PushWindowEvent).
	HeartbeatMS int64  `json:"heartbeat_ms"`
	Line        string `json:"line"`
}

func (c *Core) pushSock() string { return filepath.Join(c.cfg.RunDir, svc.PushdSock) }

func (c *Core) startPush() {
	go func() {
		for !c.stopping.Load() {
			nc, err := net.Dial("unix", c.pushSock())
			if err != nil {
				time.Sleep(500 * time.Millisecond)
				continue
			}
			conn := eventConn(nc)
			_ = conn.Send(wire.RPC{ID: 1, Method: wire.Subscribe})
			c.broker.settleForgets(svc.Pushd, false)
			c.Post(func() {
				c.pushUp = true
				c.watchNetEvents()
				c.pushNetCheck(true)
			})
			for {
				var ev pushEvent
				if err := conn.Recv(&ev); err != nil {
					break
				}
				var msgs []push.Message
				switch {
				case ev.ID == 1:
					// Asked once subscribed (as startAudio): what pushd
					// receives from then on comes as an event, before in
					// this answer.
					_ = conn.Send(wire.RPC{ID: 2, Method: svc.PushPending})
				case ev.ID == 2:
					_ = json.Unmarshal(ev.Result, &msgs)
				case ev.Event == svc.PushEvent && ev.Msg != nil:
					msgs = append(msgs, *ev.Msg)
				case ev.Event == svc.PushWindowEvent:
					iv, ping := time.Duration(ev.HeartbeatMS)*time.Millisecond, ev.Line == svc.PushLinePing
					c.Post(func() {
						c.pushWindow(iv)
						if ping {
							c.heartbeatCame()
						}
					})
				}
				for _, m := range msgs {
					c.Post(func() { c.pushMsg(m) })
				}
			}
			nc.Close()
			c.Post(func() { c.pushUp = false })
			time.Sleep(500 * time.Millisecond)
		}
	}()
}

func (c *Core) pushRPC(method string, params, out any) error {
	if _, err := os.Stat(c.pushSock()); err != nil {
		return errors.New("no push service")
	}
	return c.broker.rpc(svc.Pushd, method, params, out)
}

func (c *Core) pushMsg(m push.Message) {
	ack := func() { go func() { _ = c.pushRPC(svc.PushAck, map[string]string{"id": m.ID}, nil) }() }
	if _, seen := c.pushSeen[m.ID]; seen {
		ack()
		return
	}
	// The app's id was uninstalled and phone-pushd has not taken that yet:
	// the id gets no token until it has (owedFirst), so the push is the old
	// install's, whatever is installed under the id now.
	if c.broker != nil && c.broker.forgets.owes(svc.Pushd, m.App) {
		c.log.Printf("push %s for %s dropped: for the uninstalled install (phone-pushd not yet told)", m.ID, m.App)
		ack()
		return
	}
	// The radio is up for this message: due jobs and heartbeats ride along.
	c.lastPushAt = c.now()
	c.keep.lastPush = c.lastPushAt
	c.sleep.counts.pushes++
	defer c.runJobs()
	defer c.keepalivePushed("a push")
	c.pushRemember(m)
	defer ack()
	if m.App == family.PushApp {
		c.netWake(m.App, powerlog.NetPush)
		c.familyPush(m)
		return
	}
	if m.App == licence.StoreIdentity {
		c.netWake(m.App, powerlog.NetPush)
		c.storePush(m)
		return
	}
	a := c.appByID(m.App)
	if a == nil {
		c.log.Printf("push %s for unknown app %s dropped", m.ID, m.App)
		return
	}
	c.netWake(a.M.ID, powerlog.NetPush)
	c.log.Printf("push %s for %s: %s", m.ID, a.M.ID, pushAge(m, time.Now()))
	// A foreground app gets the push silently and decides itself how to
	// show it (iOS does the same).
	notified := m.Title != "" && c.fg != a && a.M.Has(ui.PermNotify) && !c.notifsOff(a)
	if notified {
		id := "push:" + m.ID
		switch {
		case m.Collapse != "":
			id = "collapse:" + m.Collapse
		case m.Thread != "":
			id = "thread:" + m.Thread
		}
		c.notify(a, ui.Notification{ID: id, Title: m.Title, Body: m.Body, Actions: a.M.NotifyActions, Thread: m.Thread})
	}
	if m.Collapse != "" {
		c.dropCollapsed(a, m.Collapse)
	}
	if m.Data == "" && m.Kind != "voip" {
		return
	}
	voip := m.Kind == "voip"
	if voip && !a.M.Has(ui.PermVoIP) {
		c.log.Printf("push %s: voip push for %s without voip permission dropped", m.ID, a.M.ID)
		return
	}
	if voip && c.voipDemoted(a) {
		c.log.Printf("push %s: %s missed reporting calls %d times; voip push delivered as data", m.ID, a.M.ID, len(a.voipStrikes))
		voip = false
	}
	if voip && a.voipDue.IsZero() {
		a.voipDue = c.now().Add(pushVoIPBudget)
	}
	if m.Data != "" {
		if c.pushSealed == nil {
			c.pushSealed = map[string]int{}
		}
		if push.IsSealed(m.Data) {
			c.pushSealed[a.M.ID]++
		}
	}
	raw, _ := json.Marshal(ui.PushEvent{ID: m.ID, Kind: m.Kind, Data: m.Data, Sent: m.Sent, Notified: notified, Collapse: m.Collapse})
	ev := ui.Msg{T: ui.MsgEvent, Event: ui.EventPush, Value: string(raw)}
	if m.Priority == "normal" && !voip && !(a.running && !a.frozen && a.ready) {
		// It waits for a moment the app is awake anyway (the foreground,
		// another wake), at the latest normalPushWait (in deep standby the
		// next maintenance window).
		a.pushQ = append(a.pushQ, ev)
		if a.normalDue.IsZero() {
			a.normalDue = c.now().Add(normalPushWait)
		}
		c.log.Printf("push %s for %s: normal priority, held", m.ID, a.M.ID)
		return
	}
	budget := map[bool]time.Duration{false: pushWakeBudget, true: pushVoIPBudget}[voip]
	c.deliverBackground(a, ev, budget, voip, "push "+m.ID)
}

// pushAge says when the gateway took m, by its clock (which may be off the
// phone's).
func pushAge(m push.Message, now time.Time) string {
	if m.Sent <= 0 {
		return "sent at an unknown time"
	}
	return fmt.Sprintf("taken by the gateway %v before", now.Sub(time.UnixMilli(m.Sent)).Round(time.Millisecond))
}

// pushSeenMax bounds the push ids kept: an app server sets how long its
// messages live, and a long lifetime would keep each id that long.
// pushSeenSlack is how far the gateway's clock may be behind the phone's.
const (
	pushSeenMax   = 4096
	pushSeenSlack = time.Hour
)

// pushRemember keeps m's id until m expires at the gateway: until then the
// gateway delivers it again when its acknowledgement did not reach it.
func (c *Core) pushRemember(m push.Message) {
	if c.pushSeen == nil {
		c.pushSeen = map[string]int64{}
	}
	now := c.now()
	exp := m.Expires
	if exp == 0 {
		exp = now.Add(push.DefaultTTL * time.Second).UnixMilli()
	}
	if len(c.pushSeen) >= max(c.pushSeenAt, 64) {
		gone := now.Add(-pushSeenSlack).UnixMilli()
		for id, e := range c.pushSeen {
			if e <= gone {
				delete(c.pushSeen, id)
			}
		}
		if len(c.pushSeen) >= pushSeenMax {
			// Those expiring first go, a quarter of them.
			exps := slices.Sorted(maps.Values(c.pushSeen))
			drop := len(exps) - pushSeenMax*3/4
			cut := exps[drop]
			ties := drop - slices.Index(exps, cut)
			for id, e := range c.pushSeen {
				if e < cut || e == cut && ties > 0 {
					if e == cut {
						ties--
					}
					delete(c.pushSeen, id)
				}
			}
		}
		c.pushSeenAt = min(2*len(c.pushSeen), pushSeenMax)
	}
	c.pushSeen[m.ID] = exp
}

// normalPushWait is the longest normal-priority data waits before the system
// wakes the app for it (the same window as background jobs).
const normalPushWait = 15 * time.Minute

// checkNormalPush wakes apps whose held normal-priority data waited long
// enough; one wake delivers all of it, within the wake budget. In deep
// standby it waits for a maintenance window instead, and all of it goes
// then (standbywindow.go).
func (c *Core) checkNormalPush() {
	now := c.now()
	if c.standbyHolds(now) {
		return
	}
	window := c.inWindow(now)
	for _, a := range c.apps {
		if a.normalDue.IsZero() || now.Before(a.normalDue) && !window {
			continue
		}
		a.normalDue = time.Time{}
		if len(a.pushQ) == 0 {
			continue
		}
		last := a.pushQ[len(a.pushQ)-1]
		a.pushQ = a.pushQ[:len(a.pushQ)-1]
		c.deliverBackground(a, last, pushWakeBudget, false, "held normal-priority pushes")
	}
}

// dropCollapsed removes undelivered pushes the newer one with key replaces.
func (c *Core) dropCollapsed(a *App, key string) {
	out := a.pushQ[:0]
	for _, ev := range a.pushQ {
		var pe ui.PushEvent
		if ev.Event == ui.EventPush && json.Unmarshal([]byte(ev.Value), &pe) == nil && pe.Collapse == key {
			c.log.Printf("push %s for %s replaced (collapse_id %s)", pe.ID, a.M.ID, key)
			continue
		}
		out = append(out, ev)
	}
	a.pushQ = out
}

// voipDemoted: the app keeps taking VoIP wakes without reporting calls.
func (c *Core) voipDemoted(a *App) bool {
	cut := c.now().Add(-voipStrikeWindow)
	kept := a.voipStrikes[:0]
	for _, t := range a.voipStrikes {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	a.voipStrikes = kept
	return len(kept) >= voipStrikes
}

// checkVoIP counts a strike for every app past its deadline to report a call.
func (c *Core) checkVoIP() {
	now := c.now()
	for _, a := range c.apps {
		// One still starting has not had the push yet: its deadline moves
		// to count from when it is ready (wokenReady); one that fails to
		// start is frozen, and the deadline stands.
		if a.voipDue.IsZero() || now.Before(a.voipDue) || a.startWake.d > 0 && !a.frozen {
			continue
		}
		a.voipDue = time.Time{}
		a.voipStrikes = append(a.voipStrikes, now)
		c.log.Printf("%s was woken by a voip push but reported no call (%d in %s)", a.M.ID, len(a.voipStrikes), voipStrikeWindow)
	}
}

// deliverBackground hands an event to an app that may be frozen or not
// running (push data, scheduled jobs): within the hourly wake budget it is
// thawed for budget, or started in the background and woken for budget
// once ready; past it the event waits until the app comes to the
// foreground.
func (c *Core) deliverBackground(a *App, ev ui.Msg, budget time.Duration, unlimited bool, why string) {
	switch {
	case a.running && !a.frozen && a.ready && !a.killed:
		a.send(ev)
		c.wake(a, budget, why)
	case !a.running && c.credentialHolds(a):
		c.log.Printf("%s: %s waits for the first unlock", why, a.M.ID)
		c.credentialHold(a, ev)
	case !unlimited && !c.pushBudget(a):
		c.log.Printf("%s: %s over its wake budget, held until foreground", why, a.M.ID)
		a.pushQ = append(a.pushQ, ev)
	case a.running && a.killed:
		c.log.Printf("%s: %s is ending, held for its next process", why, a.M.ID)
		a.pushQ = append(a.pushQ, ev)
		a.wakeAfter = max(a.wakeAfter, budget)
	case !a.running && c.pkgs.held == a:
		c.log.Printf("%s: %s is being installed, removed or backed up, held for its next process", why, a.M.ID)
		a.pushQ = append(a.pushQ, ev)
		a.wakeAfter = max(a.wakeAfter, budget)
	case a.running && !a.ready:
		a.pushQ = append(a.pushQ, ev)
		c.wakeOnStart(a, budget, why)
	case a.running:
		a.pushQ = append(a.pushQ, ev)
		c.wake(a, budget, why)
		c.flushPush(a)
	case c.crashLooping(a):
		c.log.Printf("%s: %s keeps crashing; not started in the background, held until foreground", why, a.M.ID)
		a.pushQ = append(a.pushQ, ev)
	default:
		a.pushQ = append(a.pushQ, ev)
		a.arg = ""
		if err := c.spawn(a); err != nil {
			c.log.Printf("%s: start %s: %v", why, a.M.ID, err)
			return
		}
		c.log.Printf("%s: started %s in the background", why, a.M.ID)
		c.wakeOnStart(a, budget, why)
	}
}

// bgStartMax is how long an app started (or thawed while starting) in the
// background for an event may take to be ready: past it the start counts
// as failed and the app is frozen as at the end of a wake, what it was
// sent waiting for its next wake or the foreground. Some four times the
// slowest start of the QEMU selftests (5.6 s; 0.1 s typical), so that a
// slow phone's start still gets its event, while a hung one burns at most
// this much a wake.
var bgStartMax = 20 * time.Second

// startWake is the wake an app not ready yet owes for what it was sent
// (wakeOnStart); before and beforeWhy are its bgSince and bgWhy from
// before its start's own wake, which set bgSince to capped.
type startWake struct {
	d              time.Duration
	why, beforeWhy string
	before, capped time.Time
}

// wakeOnStart gives a, not ready yet, its wake of d once it is (wokenReady),
// which is when it gets what it was sent: counted from its start, the wake
// of an app slower to start than d ended before it had the event, and the
// app was frozen with it unhandled (r127's QEMU selftest: the chat sample
// ready 3.49 s after its start, frozen 10 ms later). Until then it runs
// for at most bgStartMax.
func (c *Core) wakeOnStart(a *App, d time.Duration, why string) {
	w := &a.startWake
	if w.d == 0 || a.frozen {
		w.before, w.beforeWhy = a.bgSince, a.bgWhy
		c.wake(a, bgStartMax, why+", until it is ready")
		if a.bgSince.After(w.before) {
			a.bgWhy = fmt.Sprintf("%s without being ready (%s): a failed background start", bgStartMax, why)
		}
		w.capped = a.bgSince
	}
	w.d, w.why = max(w.d, d), why
}

// wokenReady starts the wake a, ready now, owes (wakeOnStart) in place of
// its start's. A VoIP push it gets now has its deadline to report the call
// from now too.
func (c *Core) wokenReady(a *App) {
	w := a.startWake
	if w.d == 0 {
		return
	}
	a.startWake = startWake{}
	if a.bgSince.Equal(w.capped) {
		a.bgSince, a.bgWhy = w.before, w.beforeWhy
	}
	c.wake(a, w.d, w.why)
	if !a.voipDue.IsZero() {
		a.voipDue = later(a.voipDue, c.now().Add(pushVoIPBudget))
	}
}

func (c *Core) pushBudget(a *App) bool {
	cut := time.Now().Add(-time.Hour)
	kept := a.pushWakes[:0]
	for _, t := range a.pushWakes {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	a.pushWakes = kept
	if len(kept) >= pushWakesPerHour {
		return false
	}
	a.pushWakes = append(a.pushWakes, time.Now())
	return true
}

// wake runs a background app for about d, then lets it freeze again; why
// is what woke it (a push's, a job's name), for the log.
func (c *Core) wake(a *App, d time.Duration, why string) {
	if a == c.fg {
		return
	}
	if a.frozen {
		if a.proc != nil && !c.thawApp(a, fmt.Sprintf("woke %s for %s (%s)", a.M.ID, d, why)) {
			return
		}
		a.frozen = false
		c.netThawed(a)
		c.viewThawed(a)
	}
	// A wake never shortens one the app is in already.
	if until := time.Now().Add(d - c.freezeAfter()); until.After(a.bgSince) {
		a.bgSince = until
		a.bgWhy = fmt.Sprintf("its %s wake (%s)", d, why)
	}
}

// pushKeyChanged tells every running app, frozen ones too, that the keystore
// replaced its push key. Apps not running fetch the key when they start.
func (c *Core) pushKeyChanged() {
	ev := ui.Msg{T: ui.MsgEvent, Event: ui.EventPushKeyChanged}
	for _, a := range c.apps {
		if a.running {
			c.deliverBackground(a, ev, pushWakeBudget, true, "push key changed")
		}
	}
}

// deliver sends m now, or after start while the app is still starting (a
// message ahead of start would reach an app that has no pages yet).
func (c *Core) deliver(a *App, m ui.Msg) {
	if a.ready {
		a.send(m)
		return
	}
	a.pushQ = append(a.pushQ, m)
}

func (c *Core) flushPush(a *App) {
	if !a.ready || !a.running {
		return
	}
	for _, ev := range a.pushQ {
		a.send(ev)
	}
	a.pushQ, a.normalDue = nil, time.Time{}
}

func (c *Core) HasPush() bool { return c.pushUp }

// SealedPushes counts the data pushes an app received end-to-end encrypted
// (selftest: the shell only ever handled ciphertext).
func (c *Core) SealedPushes(app string) int { return c.pushSealed[app] }

// TestPush is how SendTestPush sends: the kind ("" or "voip"), the priority,
// and whether the data is sealed to the app's push key as its server would.
type TestPush struct {
	Kind, Priority string
	Seal           bool
	// Other posts to a gateway instance the device is not connected to.
	Other bool
}

// PushGateways lists the gateway instances pushd knows and the one it is
// connected to ("" when offline).
func (c *Core) PushGateways() ([]string, string) {
	var st struct {
		Gateway   string   `json:"gateway"`
		Gateways  []string `json:"gateways"`
		Connected bool     `json:"connected"`
	}
	if err := c.pushRPC(svc.PushState, nil, &st); err != nil {
		return nil, ""
	}
	if !st.Connected {
		st.Gateway = ""
	}
	return st.Gateways, st.Gateway
}

// PushNet is pushd's view of the network: the one it was told last
// (ui.NetWifi …, "" none yet), the one its connection was made on, and
// whether it is connected.
type PushNet struct {
	Network   string `json:"network"`
	Session   string `json:"session_network"`
	Connected bool   `json:"connected"`
}

// PushNetState asks pushd (selftest).
func (c *Core) PushNetState() PushNet {
	var st PushNet
	_ = c.pushRPC(svc.PushState, nil, &st)
	return st
}

// SendTestPush plays an app server: it gets the app's token from pushd and
// posts to the gateway, so the message travels the whole production path.
// Fields: title, body, data (any may be empty).
func (c *Core) SendTestPush(appID string, o TestPush, fields ...string) error {
	var tok struct {
		Token string `json:"token"`
	}
	if err := c.pushRPC(svc.PushRegister, map[string]string{"app": appID}, &tok); err != nil {
		return err
	}
	var st struct {
		Gateway  string   `json:"gateway"`
		Gateways []string `json:"gateways"`
		Cert     string   `json:"gateway_cert"`
	}
	// target re-reads the instances: one that was just restarted listens on
	// a new port.
	target := func() (string, error) {
		if err := c.pushRPC(svc.PushState, nil, &st); err != nil || st.Gateway == "" {
			return "", fmt.Errorf("push gateway unknown: %v", err)
		}
		if o.Other {
			for _, gw := range st.Gateways {
				if gw != st.Gateway {
					return gw, nil
				}
			}
		}
		return st.Gateway, nil
	}
	if _, err := target(); err != nil {
		return err
	}
	client, err := push.Client(st.Cert, 10*time.Second)
	if err != nil {
		return err
	}
	f := append(fields, "", "", "")
	if o.Seal && f[2] != "" {
		// The app's server would have the key from the app (push.key).
		var k ui.PushKeyRes
		if err := c.broker.rpc(svc.Keystored, svc.KeyPushKey, map[string]string{"app": appID}, &k); err != nil {
			return err
		}
		sealed, err := push.Seal(k.Key, []byte(f[2]))
		if err != nil {
			return err
		}
		f[2] = sealed
	}
	raw, _ := json.Marshal(push.Send{Token: tok.Token, Kind: o.Kind, Priority: o.Priority, Title: f[0], Body: f[1], Data: f[2]})
	var resp *http.Response
	for try := 0; ; try++ {
		gw, terr := target()
		if terr != nil {
			return terr
		}
		if resp, err = client.Post(gw+"/v1/push", "application/json", bytes.NewReader(raw)); err == nil || try == 20 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("gateway: %s %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// radioActive tells pushd the radio is up for other traffic, so the push
// connection's keep-alive can ride along (off the event loop).
func (c *Core) radioActive() {
	go func() { _ = c.pushRPC(svc.PushRadioActive, nil, nil) }()
}

// pushNetLink is the network as pushd is told it (svc.PushNetChanged).
type pushNetLink struct {
	Network string `json:"network"`
	Link    string `json:"link"`
}

// pushNetState is what pushd was told of the network; told belongs to
// order's runs.
type pushNetState struct {
	order inOrder
	told  pushNetLink
}

// pushNetCheck tells pushd when the phone is on another network than it
// last told it (again: regardless, pushd came back), which moves the
// gateway connection to the new one at once. Where the network may have
// changed: Wi-Fi joined, left or turned off (netMoved), mobile data's link
// up, down or at another address (mobileLink), a burst of the kernel's
// route events (netwatch.go). The apps hear of a move too, and of the
// default routes changing whether they are offline (netmove.go).
// On the loop; the look at Wi-Fi is off it.
func (c *Core) pushNetCheck(again bool) {
	c.netAppsCheck()
	c.wifiBarLook()
	if !c.pushUp {
		return
	}
	wifi, st := c.wifi, c.radioState()
	p := &c.pushNet
	p.order.run(func() {
		n := netLinkNow(wifi, st)
		if n == p.told && !again {
			return
		}
		if err := c.pushRPC(svc.PushNetChanged, n, nil); err != nil {
			c.log.Printf("push: network %s not told: %v", n.Network, err)
			return
		}
		p.told = n
		c.log.Printf("push: network now %s %s", n.Network, n.Link)
	})
}

// mobileLink is mobile data's link as the push connection depends on it:
// up or not, and its address.
func (c *Core) mobileLink() string {
	st := c.radioState()
	return st.Data + " " + st.Address
}
