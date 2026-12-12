// phone-pushd keeps the device's one connection to the push gateway and hands
// messages to the shell, which shows notifications and wakes apps. Apps never
// hold connections to their own servers in the background: one connection for
// the whole device is what lets every app stay frozen.
//
//	phone-pushd --run-dir DIR --state-dir DIR (--gateway URL | --gateway-file PATH) [--keystore SOCK] [--gateway-cert PEM]
//
// Before connecting it registers its push identity with the gateway, proving
// with a keystored attestation (device certificate chained to the
// manufacturer root) that the identity lives on a genuine device. The
// connection is TLS to a pinned gateway certificate (--gateway-cert), and its
// heartbeat interval adapts to the network (push.Heartbeat), kept in the
// state directory across restarts.
//
// RPC on pushd.sock (mode 0600, the shell only):
//
//	register {app} -> {token}    token for an app server to address this app here
//	unregister {app}             the app was uninstalled: void its token at the gateway, drop its messages
//	pending        -> [message]  received but not yet acknowledged
//	ack {id}                     the shell handled it; the gateway may forget it
//	state          -> {gateway, device, connected, network, session_network}
//	net_changed {network, link}  the phone moved to another network
//
// Subscribers receive {"event":"push","msg":...} for every new message and
// {"event":"window","heartbeat_ms":N,"line":"ping"|"hello"} for every
// heartbeat and hello on the gateway connection (the radio is up: the apps'
// own connections' heartbeats ride it, 21-push.md §8; a wake that brought
// only the ping ends early, 28-battery.md §3).
package pushd

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	mrand "math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

type identity struct {
	Device string `json:"device"`
	Secret string `json:"secret"`
}

type daemon struct {
	gwFlag, gwFile string
	keystore       string
	certFile       string
	stateDir       string
	id             identity
	hub            *wire.Hub
	http           *http.Client
	stream         *http.Client // the long-lived connection: no overall timeout
	hb             push.Heartbeat
	// clock: the time since boot, suspended included (nil: sinceBoot).
	clock func() time.Duration
	// timer: a session's watchdog on the gateway's silence (nil:
	// newBootTimer).
	timer func(time.Duration, func()) watchdog
	// connectWait bounds a connection's start, the dial, TLS and the
	// gateway's answer (0: connectTimeout).
	connectWait time.Duration
	// wake ends the wait between tries: the network changed.
	wake chan struct{}
	// ctx ends run, its session and the posts in flight (nil: never; on
	// the phone SIGTERM ends the process). bg: the goroutines pushd
	// starts, which may still write the state directory after ctx ended.
	ctx context.Context
	bg  sync.WaitGroup

	mu        sync.Mutex
	gw        string
	connected bool
	lastRide  time.Duration // since boot, the last keep-alive reset riding on other traffic (0: none)
	pending   []push.Message
	tokens    map[string]string
	// net is the network the Shell says the phone is on (zero: not told);
	// the session's started on sessNet and endSession ends it.
	net, sessNet netLink
	endSession   func()
	// revokes: the uninstalled apps whose tokens the gateway has not yet
	// voided (revokesPath); unregistered counts each app's unregisters
	// since pushd started, so a revoke sent before the latest one does
	// not settle it.
	revokes      []string
	unregistered map[string]int
	// gens: each app's install generation as its last revoke since pushd
	// started answered it (push.Message's Gen).
	gens map[string]int
	// revokeMu: one revoke at a time, and none while a token is asked for.
	revokeMu sync.Mutex
}

func (d *daemon) revokesPath() string { return filepath.Join(d.stateDir, "push-revoke.json") }

// loadRevokes reads the revokes owed from before a restart.
func (d *daemon) loadRevokes() {
	raw, err := os.ReadFile(d.revokesPath())
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(raw, &d.revokes)
	}
	if err != nil {
		log.Printf("%s: %v; no revokes owed", d.revokesPath(), err)
	}
}

// saveRevokes: call with mu held.
func (d *daemon) saveRevokes() error {
	raw, _ := json.Marshal(d.revokes)
	return statefile.Write(d.revokesPath(), raw, 0o600)
}

// owesRevoke: call with mu held.
func (d *daemon) owesRevoke(app string) bool { return slices.Contains(d.revokes, app) }

// oldInstall: m is for an install of its app since uninstalled. While a
// revoke is owed pushd gives the app no token, so every message for it is
// the old install's; after it, the old install's are those of an earlier
// generation (on the connection before the gateway took the revoke). Call
// with mu held.
func (d *daemon) oldInstall(m push.Message) bool {
	return d.owesRevoke(m.App) || m.Gen < d.gens[m.App]
}

// revokeAll sends the gateway the revokes it has not taken.
func (d *daemon) revokeAll() {
	d.revokeMu.Lock()
	defer d.revokeMu.Unlock()
	d.mu.Lock()
	apps := slices.Clone(d.revokes)
	d.mu.Unlock()
	for _, app := range apps {
		if err := d.revoke(app); err != nil {
			log.Printf("revoke %s: %v (sent again later)", app, err)
		}
	}
}

// revoke voids the app's tokens at the gateway and then forgets the revoke
// owed, unless the app was unregistered again meanwhile; call with
// revokeMu held.
func (d *daemon) revoke(app string) error {
	d.mu.Lock()
	n := d.unregistered[app]
	d.mu.Unlock()
	var out struct {
		Gen int `json:"gen"`
	}
	if err := d.postAny("/v1/device/revoke", map[string]string{"device": d.id.Device, "secret": d.id.Secret, "app": app}, &out); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.gens == nil {
		d.gens = map[string]int{}
	}
	d.gens[app] = max(d.gens[app], out.Gen)
	if d.unregistered[app] != n {
		return nil
	}
	d.revokes = slices.DeleteFunc(d.revokes, func(a string) bool { return a == app })
	return d.saveRevokes()
}

// netLink is a network as the Shell tells it (svc.PushNetChanged).
type netLink struct {
	Network string `json:"network"`
	Link    string `json:"link"`
}

const (
	// connectTimeout: a network that swallows the connection (a captive
	// portal, a route that went) must not hold the next try up; without
	// it a pinned TLS dial waits as long as the kernel does.
	connectTimeout = 20 * time.Second
	backoffMax     = 30 * time.Second
	// offlineBackoffMax: while the phone has no network the tries back
	// off this far; the network coming back ends the wait.
	offlineBackoffMax = 5 * time.Minute
)

// errNetChanged ends a session whose network the phone left.
var errNetChanged = errors.New("the network changed")

func loadIdentity(stateDir string) (identity, error) {
	p := filepath.Join(stateDir, "push-identity.json")
	var id identity
	if raw, err := os.ReadFile(p); err == nil && json.Unmarshal(raw, &id) == nil && id.Device != "" {
		return id, nil
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return id, err
	}
	id = identity{Device: "dev-" + hex.EncodeToString(b[:8]), Secret: hex.EncodeToString(b[8:])}
	raw, _ := json.Marshal(id)
	return id, statefile.Write(p, raw, 0o600)
}

// postAny posts to the gateway the device is connected to, then to the
// other instances until one answers.
func (d *daemon) postAny(path string, body, out any) error {
	gws, err := push.Gateways(d.gwFlag, d.gwFile)
	if err != nil {
		return err
	}
	d.mu.Lock()
	cur := d.gw
	d.mu.Unlock()
	order := []string{cur}
	for _, g := range gws {
		if g != cur {
			order = append(order, g)
		}
	}
	for _, gw := range order {
		if gw == "" {
			continue
		}
		if err = d.post(gw, path, body, out); err == nil {
			return nil
		}
	}
	return err
}

func (d *daemon) context() context.Context {
	if d.ctx != nil {
		return d.ctx
	}
	return context.Background()
}

func (d *daemon) post(gw, path string, body any, out any) error {
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(d.context(), http.MethodPost, gw+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("gateway %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

type gwLine struct {
	T           string        `json:"t"`
	Msg         *push.Message `json:"msg"`
	HeartbeatMS int64         `json:"heartbeat_ms"`
}

// register proves the push identity to the gateway.
func (d *daemon) register(gw string) error {
	ks, err := wire.Dial(d.keystore)
	if err != nil {
		return fmt.Errorf("keystore: %w", err)
	}
	defer ks.Close()
	var att ui.Attestation
	if err := ks.Call("attest", map[string]string{"app": push.RegisterApp, "nonce": push.RegisterNonce(d.id.Device, d.id.Secret)}, &att); err != nil {
		return fmt.Errorf("attest: %w", err)
	}
	return d.post(gw, "/v1/device/register", map[string]any{"device": d.id.Device, "secret": d.id.Secret, "attestation": &att}, nil)
}

func (d *daemon) sinceBoot() time.Duration {
	if d.clock != nil {
		return d.clock()
	}
	return sinceBoot()
}

// watchdog is a timer on the gateway's silence.
type watchdog interface {
	Reset(time.Duration)
	Stop()
}

type goTimer struct{ t *time.Timer }

func (g goTimer) Reset(d time.Duration) { g.t.Reset(d) }
func (g goTimer) Stop()                 { g.t.Stop() }

func (d *daemon) watchdog(after time.Duration, f func()) watchdog {
	if d.timer != nil {
		return d.timer(after, f)
	}
	return newBootTimer(after, f)
}

func (d *daemon) heartbeatPath() string { return filepath.Join(d.stateDir, "push-heartbeat.json") }

func (d *daemon) loadHeartbeat() {
	d.hb = push.NewHeartbeat()
	if raw, err := os.ReadFile(d.heartbeatPath()); err == nil {
		_ = json.Unmarshal(raw, &d.hb)
	}
	if d.hb.Cur < push.HeartbeatMin {
		d.hb = push.NewHeartbeat()
	}
}

func (d *daemon) saveHeartbeat() {
	raw, _ := json.Marshal(d.hb)
	_ = statefile.Write(d.heartbeatPath(), raw, 0o600)
}

// session runs one gateway connection until it drops, goes silent for
// three heartbeats (the time asleep counted) or the phone leaves its
// network. A connection that outlives push.HeartbeatProbe pings asks for
// a longer interval; one that dies while idle shortens it, but for a
// silence on Wi-Fi the phone slept through most of: asleep, the Wi-Fi
// radio drops the gateway's pings (it wakes the phone for a lost link
// only, 28-battery.md §3), where the modem wakes it for each.
func (d *daemon) session(gw string) error {
	if err := d.register(gw); err != nil {
		log.Printf("register: %v (connecting anyway)", err)
	}
	ctx, cancel := context.WithCancel(d.context())
	defer cancel()
	var moved atomic.Bool
	d.bg.Go(d.revokeAll)
	d.mu.Lock()
	iv := d.hb.Cur
	d.sessNet, d.endSession = d.net, func() { moved.Store(true); cancel() }
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.endSession = nil
		d.mu.Unlock()
	}()
	raw, _ := json.Marshal(map[string]any{"device": d.id.Device, "secret": d.id.Secret, "heartbeat_ms": iv.Milliseconds()})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gw+"/v1/device/connect", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	wait := cmp.Or(d.connectWait, connectTimeout)
	slow := time.AfterFunc(wait, cancel)
	resp, err := d.stream.Do(req)
	if !slow.Stop() && err == nil {
		resp.Body.Close()
		err = ctx.Err()
	}
	switch {
	case moved.Load():
		return errNetChanged
	case d.context().Err() != nil:
		return d.context().Err()
	case err != nil && ctx.Err() != nil:
		return fmt.Errorf("connect: no answer in %s", wait)
	case err != nil:
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("connect: %s", resp.Status)
	}
	silence := 3 * iv
	heard, heardBoot := time.Now(), d.sinceBoot()
	watchdog := d.watchdog(silence, func() { resp.Body.Close() })
	defer watchdog.Stop()
	d.setConnected(gw, true)
	defer d.setConnected(gw, false)
	pings := 0
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var l gwLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		switch l.T {
		case "hello":
			if l.HeartbeatMS > 0 {
				iv = time.Duration(l.HeartbeatMS) * time.Millisecond
				silence = 3 * iv
			}
			d.window(iv, l.T)
		case "msg":
			if l.Msg != nil {
				d.received(*l.Msg)
			}
		case "ping":
			d.window(iv, l.T)
			if pings++; pings == push.HeartbeatProbe {
				pings = 0
				d.longer(gw)
			}
		}
		heard, heardBoot = time.Now(), d.sinceBoot()
		watchdog.Reset(silence)
	}
	if moved.Load() {
		return errNetChanged
	}
	if err := d.context().Err(); err != nil {
		return err
	}
	// Idle long enough that a NAT mapping could have expired: the interval
	// was too long for this network.
	quiet := d.sinceBoot() - heardBoot
	asleep := quiet - time.Since(heard)
	d.mu.Lock()
	switch {
	case d.sessNet.Network == ui.NetWifi && asleep > quiet/2:
		log.Printf("gateway silent for %s on Wi-Fi, %s of it asleep; heartbeat stays %s", quiet.Round(time.Second), asleep.Round(time.Second), d.hb.Cur)
	case pings > 0 || d.hb.Good == 0:
		d.hb.Dropped()
		d.saveHeartbeat()
		log.Printf("gateway connection lost while idle; heartbeat now %s", d.hb.Cur)
	}
	d.mu.Unlock()
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("gateway closed the connection")
}

// longer: the connection held at the current interval; ask for the next.
func (d *daemon) longer(gw string) {
	d.mu.Lock()
	before := d.hb.Cur
	d.hb.Survived()
	d.saveHeartbeat()
	next := d.hb.Cur
	d.mu.Unlock()
	if next == before {
		return
	}
	d.bg.Go(func() {
		body := map[string]any{"device": d.id.Device, "secret": d.id.Secret, "heartbeat_ms": next.Milliseconds()}
		if err := d.post(gw, "/v1/device/heartbeat", body, nil); err != nil {
			log.Printf("heartbeat %s: %v", next, err)
			return
		}
		log.Printf("heartbeat now %s", next)
	})
}

func (d *daemon) setConnected(gw string, on bool) {
	d.mu.Lock()
	d.gw, d.connected = gw, on
	d.mu.Unlock()
	log.Printf("gateway %s connected=%v", gw, on)
}

// window tells the subscribers the radio is up for the gateway connection:
// the Shell lets the apps' own connections' heartbeats ride it. line is the
// gateway's line that came ("ping", "hello"): a ping is the whole of what
// the gateway sends an idle connection, nothing follows it.
func (d *daemon) window(iv time.Duration, line string) {
	d.hub.Broadcast(map[string]any{"event": svc.PushWindowEvent, "heartbeat_ms": iv.Milliseconds(), "line": line})
}

// received hands m to the subscribers, unless it is the old install's of
// an app uninstalled since (oldInstall): that one is acknowledged, so the
// gateway does not send it again, and never reaches the Shell, which would
// hand it to the app installed again under the id.
func (d *daemon) received(m push.Message) {
	d.mu.Lock()
	if d.oldInstall(m) {
		d.mu.Unlock()
		log.Printf("push %s dropped: for an uninstalled install of %s", m.ID, m.App)
		d.bg.Go(func() { d.ackGateway(m.ID) })
		return
	}
	for _, p := range d.pending {
		if p.ID == m.ID {
			d.mu.Unlock()
			return
		}
	}
	d.pending = append(d.pending, m)
	d.mu.Unlock()
	d.hub.Broadcast(map[string]any{"event": svc.PushEvent, "msg": m})
}

// ackGateway lets the gateway forget the message. Unacknowledged there
// means redelivered on reconnect, which the shell deduplicates by id.
func (d *daemon) ackGateway(id string) {
	if err := d.postAny("/v1/device/ack", map[string]string{"device": d.id.Device, "secret": d.id.Secret, "id": id}, nil); err != nil {
		log.Printf("ack %s: %v", id, err)
	}
}

// run keeps one connection up. When it fails or drops, the next gateway of
// the cluster is tried at once: instances share the device's state, so the
// device just reconnects; only when all of them have failed in a row does it
// back off. A session ended by a change of network reconnects at once, on
// the new one, and so does the wait when the network changes.
func (d *daemon) run() {
	backoff, next, failed := time.Second, 0, 0
	for d.context().Err() == nil {
		select {
		case <-d.wake:
		default:
		}
		gws, err := push.Gateways(d.gwFlag, d.gwFile)
		if err == nil {
			gw := gws[next%len(gws)]
			start := time.Now()
			err = d.session(gw)
			if d.context().Err() != nil {
				return
			}
			if errors.Is(err, errNetChanged) {
				backoff, failed = time.Second, 0
				log.Printf("gateway %s: %v; reconnecting", gw, err)
				continue
			}
			if time.Since(start) > 30*time.Second {
				backoff, failed = time.Second, 0
			}
			next++
			if failed++; failed < len(gws) {
				log.Printf("gateway %s: %v; trying the next", gw, err)
				continue
			}
		}
		failed = 0
		wait := jitter(backoff)
		log.Printf("gateway: %v; retry in %s", err, wait.Round(time.Millisecond))
		if d.pause(wait) {
			backoff = time.Second
			continue
		}
		backoff = min(2*backoff, d.backoffMax())
	}
}

// jitter is a wait between half of d and d: phones a network outage
// dropped together do not come back to the gateway together.
func jitter(d time.Duration) time.Duration { return d/2 + mrand.N(d/2+1) }

// pause waits t, less when the network changes (true then) or ctx ends.
func (d *daemon) pause(t time.Duration) bool {
	tm := time.NewTimer(t)
	defer tm.Stop()
	select {
	case <-tm.C:
		return false
	case <-d.wake:
		return true
	case <-d.context().Done():
		return false
	}
}

func (d *daemon) backoffMax() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.net.Network == ui.NetNone {
		return offlineBackoffMax
	}
	return backoffMax
}

// netChanged: the Shell says the phone is on another network. A session
// started on another one ends (its connection's address or route is gone,
// or mobile data would carry the heartbeats Wi-Fi now can), and the wait
// between tries ends. A session started before pushd was told any is on
// the network the Shell names first.
func (d *daemon) netChanged(n netLink) {
	d.mu.Lock()
	if n == d.net {
		d.mu.Unlock()
		return
	}
	d.net = n
	end := d.endSession
	if d.sessNet == (netLink{}) && end != nil {
		d.sessNet = n
	}
	if d.sessNet == n {
		end = nil
	}
	d.mu.Unlock()
	log.Printf("network now %s %s", n.Network, n.Link)
	if end != nil {
		end()
	}
	for _, c := range []*http.Client{d.http, d.stream} {
		if c != nil {
			c.CloseIdleConnections()
		}
	}
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *daemon) handle(method string, params json.RawMessage) (any, error) {
	var p struct {
		App string `json:"app"`
		ID  string `json:"id"`
	}
	_ = json.Unmarshal(params, &p)
	switch method {
	case svc.PushRegister:
		if p.App == "" {
			return nil, errors.New("register needs app")
		}
		d.mu.Lock()
		tok := d.tokens[p.App]
		d.mu.Unlock()
		if tok != "" {
			return map[string]string{"token": tok}, nil
		}
		// A revoke owed for the app goes first: the gateway hands out the
		// token of the app's last install until it is voided, and that is
		// the token the uninstalled app's server holds.
		d.revokeMu.Lock()
		defer d.revokeMu.Unlock()
		d.mu.Lock()
		owed := d.owesRevoke(p.App)
		d.mu.Unlock()
		if owed {
			if err := d.revoke(p.App); err != nil {
				return nil, fmt.Errorf("the token of the app's last install is not voided yet: %w", err)
			}
		}
		var out struct {
			Token string `json:"token"`
		}
		if err := d.postAny("/v1/device/token", map[string]string{"device": d.id.Device, "secret": d.id.Secret, "app": p.App}, &out); err != nil {
			return nil, err
		}
		d.mu.Lock()
		d.tokens[p.App] = out.Token
		d.mu.Unlock()
		return out, nil
	case svc.PushUnregister:
		// The app was uninstalled: forget its token here and void it at the
		// gateway, so its server gets 410 Gone instead of reaching a
		// reinstalled app with the same id. The revoke owed is on the disk
		// before the answer: with the gateway away or pushd restarted it is
		// sent at the next connection, and before the app's next token.
		// Its messages not yet handled are the old install's: acknowledged
		// and dropped, as those arriving until the revoke is taken.
		if p.App == "" {
			return map[string]bool{"ok": true}, nil
		}
		d.mu.Lock()
		delete(d.tokens, p.App)
		if d.unregistered == nil {
			d.unregistered = map[string]int{}
		}
		d.unregistered[p.App]++
		var err error
		if !d.owesRevoke(p.App) {
			d.revokes = append(d.revokes, p.App)
			err = d.saveRevokes()
		}
		var old []string
		d.pending = slices.DeleteFunc(d.pending, func(m push.Message) bool {
			if m.App == p.App {
				old = append(old, m.ID)
			}
			return m.App == p.App
		})
		d.mu.Unlock()
		if len(old) > 0 {
			log.Printf("unregister %s: %d pending messages dropped", p.App, len(old))
			d.bg.Go(func() {
				for _, id := range old {
					d.ackGateway(id)
				}
			})
		}
		if err != nil {
			return nil, err
		}
		d.bg.Go(d.revokeAll)
		return map[string]bool{"ok": true}, nil
	case svc.PushRadioActive:
		// Other traffic has the radio up: let the gateway push its next ping
		// a full interval out (at most once per half interval, the time
		// suspended included).
		now := d.sinceBoot()
		d.mu.Lock()
		gw, on, iv, last := d.gw, d.connected, d.hb.Cur, d.lastRide
		ride := on && (last == 0 || now-last > iv/2)
		if ride {
			d.lastRide = now
		}
		d.mu.Unlock()
		if ride {
			d.bg.Go(func() {
				body := map[string]any{"device": d.id.Device, "secret": d.id.Secret, "heartbeat_ms": iv.Milliseconds()}
				if err := d.post(gw, "/v1/device/heartbeat", body, nil); err != nil {
					log.Printf("radio active: %v", err)
				}
			})
		}
		return map[string]bool{"rode": ride}, nil
	case svc.PushPending:
		d.mu.Lock()
		defer d.mu.Unlock()
		return append([]push.Message{}, d.pending...), nil
	case svc.PushAck:
		d.mu.Lock()
		for i, m := range d.pending {
			if m.ID == p.ID {
				d.pending = append(d.pending[:i], d.pending[i+1:]...)
				break
			}
		}
		d.mu.Unlock()
		d.bg.Go(func() { d.ackGateway(p.ID) })
		return map[string]bool{"ok": true}, nil
	case svc.PushNetChanged:
		var n netLink
		if err := json.Unmarshal(params, &n); err != nil || n.Network == "" {
			return nil, errors.New("net_changed needs network")
		}
		d.netChanged(n)
		return map[string]bool{"ok": true}, nil
	case svc.PushState:
		gws, _ := push.Gateways(d.gwFlag, d.gwFile)
		d.mu.Lock()
		defer d.mu.Unlock()
		return map[string]any{"gateway": d.gw, "gateways": gws, "device": d.id.Device, "connected": d.connected,
			"gateway_cert": d.certFile, "heartbeat_ms": d.hb.Cur.Milliseconds(), "network": d.net.Network, "session_network": d.sessNet.Network}, nil
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	runDir := flag.String("run-dir", "/run/phone", "directory for pushd.sock")
	stateDir := flag.String("state-dir", "/var/lib/phone", "device push identity")
	gw := flag.String("gateway", "", "push gateway URLs, comma-separated (instances of one cluster)")
	gwFile := flag.String("gateway-file", "", "read the gateway URLs from these files, comma-separated (written by phone-pushgw --addr-file)")
	ksSock := flag.String("keystore", "", "keystored socket for the device attestation (default <run-dir>/keystored.sock)")
	certFile := flag.String("gateway-cert", "", "pin the gateway's TLS certificate (PEM); without it the gateway is plain HTTP")
	flag.Parse()
	if *ksSock == "" {
		*ksSock = filepath.Join(*runDir, svc.KeystoredSock)
	}
	if (*gw == "") == (*gwFile == "") {
		log.Fatal("give exactly one of --gateway and --gateway-file")
	}
	id, err := loadIdentity(*stateDir)
	if err != nil {
		log.Fatal(err)
	}
	httpc, err := push.Client(*certFile, 10*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	stream, err := push.Client(*certFile, 0)
	if err != nil {
		log.Fatal(err)
	}
	d := &daemon{gwFlag: *gw, gwFile: *gwFile, keystore: *ksSock, certFile: *certFile, stateDir: *stateDir, id: id,
		tokens: map[string]string{}, http: httpc, stream: stream, wake: make(chan struct{}, 1)}
	d.loadHeartbeat()
	d.loadRevokes()
	sock := filepath.Join(*runDir, svc.PushdSock)
	if d.hub, err = wire.ServeHub(sock, d.handle); err != nil {
		log.Fatal(err)
	}
	log.Printf("phone-pushd: device %s on %s", id.Device, sock)
	d.run()
}
