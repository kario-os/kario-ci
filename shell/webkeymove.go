package shell

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// A web page's keys (auth.confirm's) were kept until 2026-12-18 under its
// host app and the words "Web page <host>" in the language then in use, as
// its grants were (oldWebOrigin). phone-keystored moves them to the
// identity of the page's origin of today (svc.KeyRename), the https
// page's, as the grants moved: the old identity named no scheme, and a
// page served without TLS may not use keys. The device key certifies each
// anew for the page, its private half never leaving phone-keystored, so a
// site that enrolled the public half knows it again.

// webKeyMoves are the web pages' keys phone-keystored has still to move.
// The moves the grants' found (perms.json, perm-usage.json) are kept in
// StateDir/shell/web-keys.json, written before the grants' old keys are
// written over, until it made them: asked at the Shell's start, when the
// credential class opens, and again later while it does not. Before the
// first call made for an https page in each run (callOver), every old
// identity of the page, in every catalog, moves to it: a page the user
// granted nothing had no grant to say where its keys were.
type webKeyMoves struct {
	path string
	logf func(string, ...any)
	mu   sync.Mutex
	// owed: each old identity whose keys move, to the page's.
	owed map[string]string
	// done: the pages whose every old identity phone-keystored emptied in
	// this run. Nothing makes keys under those any more (handle).
	done map[string]bool
	// turn: one page's moves at a time, the calls behind it waiting.
	turn  sync.Mutex
	timer *time.Timer
	wait  time.Duration
	// retry, retryMax: forgetRetry, forgetRetryMax (tests wait less).
	retry, retryMax time.Duration
	// rounds: the moves under way, each of which may write the file.
	rounds atomic.Int32
}

func loadWebKeys(path string, logf func(string, ...any)) *webKeyMoves {
	w := &webKeyMoves{path: path, logf: logf, owed: map[string]string{}, done: map[string]bool{}, retry: forgetRetry, retryMax: forgetRetryMax}
	readState(logf, path, &w.owed)
	if w.owed == nil {
		w.owed = map[string]string{}
	}
	return w
}

// webKeyPage: identity is an https page's (permKey), whose keys may still
// be under an old identity.
func webKeyPage(identity string) bool {
	_, origin, hosted := strings.Cut(identity, "/")
	u := webOriginURL(origin)
	return hosted && u != nil && u.Scheme == "https" && keystore.CheckIdentity(identity) == nil
}

// add owes the moves of keys, each old identity to the page's; on the disk
// when it returns.
func (w *webKeyMoves) add(moved map[string]string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(w.owed)
	for from, to := range moved {
		if keystore.CheckIdentity(from) == nil && webKeyPage(to) {
			w.owed[from] = to
		}
	}
	if len(w.owed) != n {
		w.saveLocked()
	}
}

// saveLocked writes the moves owed, no file when there are none. One lost
// leaves the keys of a page under their old identity until the page's next
// call to phone-keystored.
func (w *webKeyMoves) saveLocked() {
	var err error
	if len(w.owed) == 0 {
		err = statefile.Remove(w.path)
	} else {
		raw, _ := json.MarshalIndent(w.owed, "", "  ")
		err = statefile.Write(w.path, raw, 0o600)
	}
	if err != nil {
		w.logf("web pages' keys: %s not written: %v", w.path, err)
	}
}

// owedPages are the pages keys are owed to.
func (w *webKeyMoves) owedPages() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	pages := map[string]bool{}
	for _, to := range w.owed {
		pages[to] = true
	}
	return slices.Sorted(maps.Keys(pages))
}

// due: page is an https page's identity whose old ones phone-keystored has
// not emptied in this run.
func (w *webKeyMoves) due(page string) bool {
	if w == nil || !webKeyPage(page) {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return !w.done[page]
}

// froms are the identities page's keys may have been kept under: its app
// and "Web page <host>" in each catalog, and those the grants' moves found
// for it.
func (w *webKeyMoves) froms(page string) []string {
	app, origin, _ := strings.Cut(page, "/")
	host := strings.TrimPrefix(origin, "https:")
	set := map[string]bool{}
	for _, l := range i18n.Languages() {
		if from := app + "/" + tr.In(l.ID).T("Web page %s", host); keystore.CheckIdentity(from) == nil {
			set[from] = true
		}
	}
	w.mu.Lock()
	for from, to := range w.owed {
		if to == page {
			set[from] = true
		}
	}
	w.mu.Unlock()
	return slices.Sorted(maps.Keys(set))
}

// settle has phone-keystored on cl move page's keys from each of its old
// identities (froms), unless it did in this run.
func (w *webKeyMoves) settle(cl *wire.Client, page string) error {
	defer w.busy()()
	w.turn.Lock()
	defer w.turn.Unlock()
	if !w.due(page) {
		return nil
	}
	for _, from := range w.froms(page) {
		var res struct {
			Moved []string `json:"moved"`
		}
		err := cl.CallTimeout(svc.KeyRename, map[string]string{"app": from, "to": page}, &res, svcTimeout)
		if err != nil && strings.HasPrefix(err.Error(), "unknown method") {
			w.logf("web pages' keys: phone-keystored has no %s call (older than this Shell): %s's stay where they were", svc.KeyRename, page)
			break
		}
		if err != nil {
			w.logf("web pages' keys: phone-keystored has not moved %s's from %q: %v", page, from, err)
			return err
		}
		if len(res.Moved) > 0 {
			w.logf("web pages' keys: %s of %q moved to %s", strings.Join(res.Moved, ", "), from, page)
		}
		w.mu.Lock()
		if _, ok := w.owed[from]; ok {
			delete(w.owed, from)
			w.saveLocked()
		}
		w.mu.Unlock()
	}
	w.mu.Lock()
	w.done[page] = true
	w.mu.Unlock()
	return nil
}

// busy counts a round under way until the func it returns is called.
func (w *webKeyMoves) busy() func() {
	w.rounds.Add(1)
	return func() { w.rounds.Add(-1) }
}

// flush waits up to d for the rounds under way to end; whether they did.
// Shutdown does not wait for them: a round it cuts off leaves its moves
// owed on the disk, asked again at the next start.
func (w *webKeyMoves) flush(d time.Duration) bool {
	if w == nil {
		return true
	}
	for end := time.Now().Add(d); w.rounds.Load() > 0; time.Sleep(2 * time.Millisecond) {
		if !time.Now().Before(end) {
			return false
		}
	}
	return true
}

// later runs again after the wait if the round failed, once at a time, the
// wait doubling up to retryMax; a round that moved everything owed starts
// the waits over.
func (w *webKeyMoves) later(failed bool, again func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !failed || len(w.owed) == 0 {
		w.wait = 0
		return
	}
	if w.timer != nil {
		return
	}
	w.wait = min(max(2*w.wait, w.retry), w.retryMax)
	w.timer = time.AfterFunc(w.wait, func() {
		w.mu.Lock()
		w.timer = nil
		w.mu.Unlock()
		again()
	})
}

// settleWebKeys has phone-keystored make the moves owed, off the loop.
func (b *broker) settleWebKeys() {
	w := b.webKeys
	if w == nil || b.c.stopping.Load() || len(w.owedPages()) == 0 {
		return
	}
	end := w.busy()
	go func() {
		defer end()
		cl, err := b.client(svc.Keystored)
		if b.c.stopping.Load() {
			return
		}
		if err != nil {
			w.logf("web pages' keys: %v; asked again later", err)
		}
		for _, page := range w.owedPages() {
			if err == nil {
				err = w.settle(cl, page)
			}
		}
		w.later(err != nil, b.settleWebKeys)
	}()
}

// webKeysFirst moves an https page's keys from its old identities before
// the first call made for it on cl, and refuses the call while they stay
// there: the page would otherwise make a key of an alias it has, which the
// move would then keep as the one made last.
func (b *broker) webKeysFirst(service string, cl *wire.Client, params any) error {
	if service != svc.Keystored || b.webKeys == nil {
		return nil
	}
	page := callIdentity(params)
	if !b.webKeys.due(page) {
		return nil
	}
	if err := b.webKeys.settle(cl, page); err != nil {
		return fmt.Errorf("%s has not yet moved the keys the page had before 2026-12-18: %w", service, err)
	}
	return nil
}
