package shell

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// forgetCalls are the services that keep something under an app's id
// outside its data directory, each with its call dropping it: phone-keystored
// the app's keys (its own, its mini-programs', its push keys), phone-pushd
// its push token, phone-nfcd the user's choices of its cards. Each call is
// idempotent, and a service too old to know its call has nothing to drop.
var forgetCalls = map[string]string{
	svc.Keystored: svc.KeyForget,
	svc.Pushd:     svc.PushUnregister,
	svc.Nfcd:      svc.NFCForget,
}

// installForgets are the services a first install of an id has drop what
// they may keep under it. Not phone-pushd: its call names the app to the
// push gateway, which would learn every app installed on the phone; push
// tokens are voided at uninstalls, owed on the disk before the Shell
// forgets.
var installForgets = []string{svc.Keystored, svc.Nfcd}

// The waits before asking again a service that did not drop everything;
// each round that fails doubles it.
const forgetRetry, forgetRetryMax = 30 * time.Second, 10 * time.Minute

// svcForgets are the apps each service has still to drop (forgetCalls),
// and the mini-programs their hosts deleted ("app/origin", phone-keystored
// alone: forgetOrigin), kept in StateDir/shell/svc-forget.json until it
// said it did. An app is added before the Shell forgets its own records
// of it, so neither a power cut nor a service down at the uninstall loses
// the debt. A service is
// asked right away, at the Shell's start, when phone-pushd is next up,
// again later while it does not drop everything, and on each new
// connection and after each addition before any other call goes to it
// (callService): an app installed again under the id cannot reach the old
// keys or token first.
type svcForgets struct {
	path string
	logf func(string, ...any)
	mu   sync.Mutex
	apps map[string][]string // by service
	// gen counts the additions; asked is each service's last round, by
	// connection and gen.
	gen   int
	asked map[string]forgetRound
	// turn: one round at a time per service, the calls behind it waiting.
	turn  map[string]*sync.Mutex
	timer map[string]*time.Timer
	wait  map[string]time.Duration
	// retry, retryMax: forgetRetry, forgetRetryMax (tests wait less).
	retry, retryMax time.Duration
	// rounds: the rounds under way, each of which may write the file as
	// a service drops an app (flush). Not under mu: the loop counts one
	// while a round may hold mu through a write.
	rounds atomic.Int32
}

type forgetRound struct {
	cl  *wire.Client
	gen int
}

func loadForgets(path string, logf func(string, ...any)) *svcForgets {
	f := &svcForgets{path: path, logf: logf, apps: map[string][]string{}, asked: map[string]forgetRound{},
		turn: map[string]*sync.Mutex{}, timer: map[string]*time.Timer{}, wait: map[string]time.Duration{},
		retry: forgetRetry, retryMax: forgetRetryMax}
	for s := range forgetCalls {
		f.turn[s] = &sync.Mutex{}
	}
	readState(logf, path, &f.apps)
	if f.apps == nil {
		f.apps = map[string][]string{}
	}
	return f
}

// saveLocked keeps a copy: a debt lost is an app installed later under the
// id taking over the keys.
func (f *svcForgets) saveLocked() {
	maps.DeleteFunc(f.apps, func(_ string, ids []string) bool { return len(ids) == 0 })
	raw, _ := json.MarshalIndent(f.apps, "", "  ")
	if err := statefile.WriteKeep(f.path, raw, 0o600); err != nil {
		f.logf("uninstalled: %s not written: %v", f.path, err)
	}
}

// add puts the app in the debt of the services named, every service's
// when none is; on the disk when it returns.
func (f *svcForgets) add(id string, services ...string) {
	if f == nil {
		return
	}
	if len(services) == 0 {
		services = slices.Collect(maps.Keys(forgetCalls))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range services {
		if !slices.Contains(f.apps[s], id) {
			f.apps[s] = append(f.apps[s], id)
		}
	}
	f.gen++
	f.saveLocked()
}

// owed lists the services with a debt.
func (f *svcForgets) owed() []string {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for s, ids := range f.apps {
		if len(ids) > 0 && forgetCalls[s] != "" {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// owes: the service has the app to drop.
func (f *svcForgets) owes(service, id string) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.apps[service], id)
}

func (f *svcForgets) done(service, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apps[service] = slices.DeleteFunc(f.apps[service], func(x string) bool { return x == id })
	f.saveLocked()
}

// busy counts a round under way until the func it returns is called.
func (f *svcForgets) busy() func() {
	f.rounds.Add(1)
	return func() { f.rounds.Add(-1) }
}

// flush waits up to d for the rounds under way to end; whether they did.
// Shutdown does not wait for them: a round it cuts off leaves its debts
// on the disk, asked again at the next start.
func (f *svcForgets) flush(d time.Duration) bool {
	if f == nil {
		return true
	}
	for end := time.Now().Add(d); f.rounds.Load() > 0; time.Sleep(2 * time.Millisecond) {
		if !time.Now().Before(end) {
			return false
		}
	}
	return true
}

// settle asks the service on cl to drop what it owes, unless this
// connection has been asked since the last addition (again: asked
// anyway). failed: some of it is still owed.
func (f *svcForgets) settle(service string, cl *wire.Client, again bool) (failed bool) {
	if f == nil || f.turn[service] == nil {
		return false
	}
	defer f.busy()()
	t := f.turn[service]
	t.Lock()
	defer t.Unlock()
	f.mu.Lock()
	ids := slices.Clone(f.apps[service])
	round := forgetRound{cl, f.gen}
	if len(ids) == 0 || !again && f.asked[service] == round {
		f.mu.Unlock()
		return false
	}
	f.asked[service] = round
	f.mu.Unlock()
	method := forgetCalls[service]
	for _, id := range ids {
		err := cl.CallTimeout(method, map[string]string{"app": id}, nil, svcTimeout)
		switch {
		case err == nil:
			f.logf("uninstalled: %s: %s dropped what it kept for it", id, service)
		case strings.HasPrefix(err.Error(), "unknown method"):
			f.logf("uninstalled: %s: %s has no %s call (older than this Shell): nothing to drop", id, service, method)
		default:
			f.logf("uninstalled: %s: %s has not dropped what it keeps for it: %v; asked again later", id, service, err)
			failed = true
			continue
		}
		f.done(service, id)
	}
	return failed
}

// later runs again after the service's wait if the round failed, once at
// a time, the wait doubling up to retryMax; a round that settled
// everything starts the waits over.
func (f *svcForgets) later(service string, failed bool, again func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !failed || len(f.apps[service]) == 0 {
		f.wait[service] = 0
		return
	}
	if f.timer[service] != nil {
		return
	}
	w := min(max(2*f.wait[service], f.retry), f.retryMax)
	f.wait[service] = w
	f.timer[service] = time.AfterFunc(w, func() {
		f.mu.Lock()
		f.timer[service] = nil
		f.mu.Unlock()
		again()
	})
}

// settleForgets runs a round for the service off the loop, dialling it
// (again: even if this connection was asked).
func (b *broker) settleForgets(service string, again bool) {
	if b.forgets == nil || b.c.stopping.Load() {
		return
	}
	end := b.forgets.busy()
	go func() {
		defer end()
		cl, err := b.client(service)
		if b.c.stopping.Load() {
			return
		}
		failed := err != nil
		if err == nil {
			failed = b.forgets.settle(service, cl, again)
		}
		b.forgets.later(service, failed, func() { b.settleForgets(service, true) })
	}()
}

// owedFirst runs the service's round before a call on cl, and refuses a
// call made for an app it has still to drop, or for a mini-program its
// host deleted: the app installed again under the id, or a mini-program
// under the name, would otherwise make keys a later round deletes.
func (b *broker) owedFirst(service string, cl *wire.Client, params any) error {
	f := b.forgets
	if f == nil || f.turn[service] == nil {
		return nil
	}
	f.mu.Lock()
	owing := len(f.apps[service]) > 0
	f.mu.Unlock()
	if !owing {
		return nil
	}
	identity := callIdentity(params)
	app, _, hosted := strings.Cut(identity, "/")
	owes := func() bool { return app != "" && (f.owes(service, app) || hosted && f.owes(service, identity)) }
	if f.settle(service, cl, owes()) {
		f.later(service, true, func() { b.settleForgets(service, true) })
	}
	switch {
	case app != "" && f.owes(service, app):
		return fmt.Errorf("%s has not yet dropped what it kept for the app uninstalled as %s", service, app)
	case hosted && f.owes(service, identity):
		return fmt.Errorf("%s has not yet dropped what it kept for %s, deleted by its host", service, identity)
	}
	return nil
}

// callIdentity is who a call is made for: its params' app, an app's ID or
// a mini-program's "app/origin"; "" for none.
func callIdentity(params any) string {
	var p struct {
		App string `json:"app"`
	}
	raw, err := json.Marshal(params)
	if err != nil || json.Unmarshal(raw, &p) != nil {
		return ""
	}
	return p.App
}

// settleAllForgets runs a round for each service owing something.
func (b *broker) settleAllForgets() {
	for _, s := range b.forgets.owed() {
		b.settleForgets(s, false)
	}
}
