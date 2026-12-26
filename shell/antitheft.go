package shell

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/antitheft"
	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The anti-theft lock (31-lock-and-biometrics.md §11, package antitheft).
// With a Kario account signed in, the phone binds itself to the account on
// the account server and keeps a record of it in the persistent area,
// which a factory reset does not reach, and the record's token in the data
// area. A reset from Settings with the owner's PIN takes the record away
// (unless the owner leaves the lock on); after any other way the data was
// erased (the lock screen's, a flashed data partition) the data area lacks
// the token, and the phone starts locked: a system screen asks for the
// account, by a code the server sends to its address, until the server
// signs a release for this phone. A data area that begins without the
// record (the persistent area flashed with it) asks the server whether
// the phone is still bound, and locks the same way when it is.

type theftRecord struct {
	// Account is the account server's ID of the account, Email its address
	// masked (all the locked phone shows of it), Device this phone's ID.
	Account string `json:"account"`
	Email   string `json:"email"`
	Device  string `json:"device"`
	// Token is in the data area too (theftMarkPath) while it is the one
	// this phone was set up with.
	Token string `json:"token"`
	Since int64  `json:"since"`
	// Locked says how the phone came to be locked ("" until it is).
	Locked string `json:"locked,omitempty"`
}

type theftShell struct {
	rec *theftRecord
	// locked: the phone waits for the account (theftOverlay); armed: the
	// record is this data area's.
	locked, armed bool
	// lost: what slot-init's note says of the persistent area it found
	// lost (persistLost); "" while it is there.
	lost string
	// arming: a binding is being asked for; not again before armAt;
	// armWait hear its answer (retryLock).
	arming  bool
	armAt   time.Time
	fails   int
	armWait []func()
	// leftBusy: the server is being asked whether a binding left on it
	// (accountFile.LockLeft) is still there, last at leftAt; leftWait
	// hear the answer; leftAgain: asked again meanwhile.
	leftBusy, leftAgain bool
	leftAt              time.Time
	leftWait            []func(error)
	// open: the question whether the phone is still bound (theftAsk) is
	// this data area's to ask (theftAskPath); unasked: not this boot, for
	// want of an account server; asking: under way; askNet: waiting for a
	// network; not again before askAt, after askFails errors in a row, the
	// last asked at askTried.
	open, unasked, asking, askNet bool
	askAt, askTried               time.Time
	askFails                      int
}

// theftAskFile is the data area's note of the question (theftAskPath).
type theftAskFile struct {
	Open bool  `json:"open"`
	At   int64 `json:"at,omitempty"`
}

// theftReleased is the persistent area's note of the accounts a reset
// with the owner's PIN released the phone from (theftReleasedPath).
type theftReleased struct {
	Accounts []string `json:"accounts"`
	At       int64    `json:"at"`
}

const (
	theftTimeout  = 20 * time.Second
	theftRetryMin = time.Minute
	theftRetryMax = 6 * time.Hour
	// leftEvery: how often Settings looking at the accounts has the server
	// asked whether a binding left on it is still there.
	leftEvery = time.Minute
	// lockNetEvery: how often Settings looking at the accounts has the
	// network looked at for signing out while the lock is bound
	// (lookOffline); a network event has it looked at at once.
	lockNetEvery = 30 * time.Second
	// lockedByData: the data area was replaced without the Shell asking.
	lockedByData = "data"
	// lockedByLoss: the persistent area was lost with the record in it.
	lockedByLoss = "lost"
	// lockedByServer: the phone had no record, and the account server
	// has it bound (theftAnswered).
	lockedByServer = "server"
)

func (c *Core) theftPath() string { return filepath.Join(c.cfg.PersistDir, "antitheft.json") }

func (c *Core) theftMarkPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "antitheft.json")
}

func (c *Core) theftAskPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "antitheft-ask.json")
}

func (c *Core) theftReleasedPath() string {
	return filepath.Join(c.cfg.PersistDir, "antitheft-released.json")
}

func (c *Core) saveTheft() error {
	if c.cfg.PersistDir == "" {
		return errors.New("no persistent area to keep the anti-theft record in")
	}
	if c.theft.rec == nil {
		return statefile.Remove(c.theftPath())
	}
	raw, _ := json.MarshalIndent(c.theft.rec, "", "  ")
	return statefile.WriteKeep(c.theftPath(), raw, 0o600)
}

func (c *Core) theftMark() string {
	var m struct {
		Token string `json:"token"`
	}
	_, _ = statefile.ReadJSON(c.theftMarkPath(), &m)
	return m.Token
}

// theftBound reports the data area's mark there (theftMarkPath): what is
// left to say the phone is bound where the persistent area was lost
// (persistLost). One not whole (neither it nor its copy reads, locked, or
// its token empty) counts, as a record not whole locks.
func (c *Core) theftBound() bool {
	var m struct {
		Token string `json:"token"`
	}
	ok, damaged := readState(c.log.Printf, c.theftMarkPath(), &m)
	return ok || damaged
}

// dropTheft takes the record away, then the data area's mark: not while the
// record stays, which would lock the phone at the next start without it.
func (c *Core) dropTheft() error {
	c.theft.rec, c.theft.armed = nil, false
	if err := c.saveTheft(); err != nil {
		return err
	}
	return statefile.Remove(c.theftMarkPath())
}

// persistLost takes slot-init's note that the persistent area, where it is
// slots/ on the data partition, was lost after a repair of the partition
// (<PersistDir>.lost, slot-abl's persist_point): the anti-theft record
// went with it, and the Shell keeps nothing there from then on (no
// record, no factory reset's request, no copy of the language), as a new
// area would hold no record. Before anything writes there: those writes
// make the directory.
func (c *Core) persistLost() {
	if c.cfg.PersistDir == "" {
		return
	}
	raw, err := os.ReadFile(c.cfg.PersistDir + ".lost")
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	c.theft.lost = strings.Join(strings.Fields(string(raw)), " ")
	if err != nil {
		c.theft.lost = err.Error()
	}
	if c.theft.lost == "" {
		c.theft.lost = "?"
	}
	c.cfg.PersistDir = ""
}

// startTheft reads the record (or the copy kept of it) at start and locks
// the phone when the data area is not the one it was set up with, or when
// neither the record nor its copy is whole; so too when the persistent
// area was lost (persistLost) and the data area's mark says the phone was
// bound, whatever the account was. A phone locked by its record keeps a
// mark too, with a token of its own that no record holds.
func (c *Core) startTheft() {
	if c.theft.lost != "" {
		if !c.theftBound() {
			c.log.Printf("anti-theft lock: the persistent area was lost after a repair of the data partition (%s), and the data area knows of no binding (no %s): the phone is not locked", c.theft.lost, c.theftMarkPath())
			return
		}
		c.log.Printf("anti-theft lock: the persistent area was lost after a repair of the data partition (%s): the phone is locked, its account not known", c.theft.lost)
		c.theft.rec = &theftRecord{Account: "?", Locked: lockedByLoss}
		c.theft.locked = true
		c.pushOverlay(&theftOverlay{lost: true})
		return
	}
	if c.cfg.PersistDir == "" {
		return
	}
	rec := &theftRecord{}
	ok, damaged := readState(c.log.Printf, c.theftPath(), rec)
	if !ok && !damaged {
		return
	}
	if !ok || rec.Account == "" {
		c.log.Printf("anti-theft lock: the record does not parse")
		rec = &theftRecord{Account: "?", Locked: lockedByData}
	}
	c.theft.rec = rec
	if rec.Locked == "" && rec.Token != "" && c.theftMark() == rec.Token {
		c.theft.armed = true
		return
	}
	if rec.Locked == "" {
		rec.Locked = lockedByData
		_ = c.saveTheft()
	}
	c.log.Printf("anti-theft lock: the phone is locked (%s) until the account %s signs in", rec.Locked, rec.Email)
	c.lockTheft()
}

// lockTheft locks the phone on its record: the system screen, and a mark
// in the data area with a token no record holds.
func (c *Core) lockTheft() {
	c.theft.locked = true
	if !c.theftBound() {
		mark, _ := json.Marshal(map[string]string{"token": theftNonce()})
		if err := statefile.WriteKeep(c.theftMarkPath(), mark, 0o600); err != nil {
			c.log.Printf("anti-theft lock: %v", err)
		}
	}
	c.pushOverlay(&theftOverlay{})
}

// startTheftAsk opens the question whether the phone is still bound on a
// new data area (fresh), whatever its record says: a record there now may
// go later (the persistent area flashed while the phone is locked), and
// the data area is still the one a wipe left. A data area in use before
// the question came (an update) closes it: asking there could lock its
// owner's phone in use (a binding left on the server when the account was
// signed out offline). A note that does not read keeps it open.
func (c *Core) startTheftAsk(fresh bool) {
	t := &c.theft
	t.open, t.unasked, t.askNet, t.askAt, t.askFails = false, false, false, time.Time{}, 0
	if c.cfg.PersistDir == "" {
		return
	}
	var f theftAskFile
	ok, damaged := readState(c.log.Printf, c.theftAskPath(), &f)
	switch {
	case ok && !f.Open:
		return
	case !ok && !damaged && !fresh:
		c.saveTheftAsk(false)
		return
	case !ok && !damaged:
		c.saveTheftAsk(true)
	}
	t.open = true
	c.watchNetEvents()
}

func (c *Core) saveTheftAsk(open bool) {
	raw, _ := json.Marshal(theftAskFile{Open: open, At: c.now().Unix()})
	if err := statefile.WriteKeep(c.theftAskPath(), raw, 0o600); err != nil {
		c.log.Printf("anti-theft lock: %v", err)
	}
}

// closeTheftAsk ends the question on this data area: the server answered
// it, the phone bound itself, or the lock was released.
func (c *Core) closeTheftAsk() {
	if c.theft.open {
		c.theft.open = false
		c.saveTheftAsk(false)
	}
}

// theftAsk asks the account server whether the phone, which has no record,
// is still bound (startTheftAsk's question), with the device's attestation
// as a locked phone asks but naming no account: once a network is up;
// after an error again past a backoff, or at a network event a minute
// after the last try (theftAskNet). Not while a binding is asked for, nor
// while a record is there: one this phone bound closed the question, one
// that locks it waits for its release.
func (c *Core) theftAsk() {
	t := &c.theft
	if !t.open || t.unasked || t.asking || t.askNet || t.arming || t.rec != nil || c.reset.busy || c.now().Before(t.askAt) {
		return
	}
	if c.cfg.AccountURL == "" {
		t.unasked = true
		c.log.Printf("anti-theft lock: no account server in this image: whether this phone is still bound is not asked")
		return
	}
	t.asking = true
	c.netFor(c.cfg.AccountURL, func(online, _ bool) {
		if !online {
			t.asking, t.askNet = false, true
			c.log.Printf("anti-theft lock: no network: whether this phone is still bound is asked once there is one")
			return
		}
		t.askTried = c.now()
		nonce := theftNonce()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), theftTimeout)
			defer cancel()
			req, err := c.theftRequest(ctx, antitheft.PurposeStatus, "", nonce)
			var st antitheft.Status
			device := ""
			if err == nil {
				device = req.Attestation.DeviceID
				st, err = c.theftClient().Status(ctx, req)
			}
			c.Post(func() { c.theftAnswered(device, st, err) })
		}()
	})
}

// theftAskNet: the network came back or changed.
func (c *Core) theftAskNet() {
	t := &c.theft
	if !t.open || t.unasked || t.asking {
		return
	}
	t.askNet = false
	if t.askFails > 0 && ago(c.now(), t.askTried) >= theftRetryMin {
		t.askAt = time.Time{}
	}
	c.theftAsk()
}

// theftAnswered takes the server's answer to theftAsk. Bound: the phone
// writes the record as a binding does and locks as after a wipe without
// the owner's PIN, the question staying open until the release (a record
// flashed away again asks again); not when the account is one a reset
// with the owner's PIN released (theftReleasedPath). Not bound: the
// question is closed. An error never locks.
func (c *Core) theftAnswered(device string, st antitheft.Status, err error) {
	t := &c.theft
	t.asking = false
	if !t.open || t.rec != nil || c.reset.busy {
		return
	}
	if err == nil && st.Bound && st.Account == "" {
		err = errors.New("the server's answer names no account")
	}
	if err != nil {
		t.askFails++
		wait := min(theftRetryMax, theftRetryMin<<min(t.askFails-1, 9))
		t.askAt = c.now().Add(wait)
		c.log.Printf("anti-theft lock: cannot ask whether this phone is still bound: %v; again in %v", err, wait)
		return
	}
	t.askFails = 0
	switch {
	case !st.Bound:
		c.log.Printf("anti-theft lock: the account server has no binding of this phone: not locked")
		if err := statefile.Remove(c.theftReleasedPath()); err != nil {
			c.log.Printf("anti-theft lock: %v", err)
		}
		c.closeTheftAsk()
	case c.released(st.Account):
		c.log.Printf("anti-theft lock: the account server still has this phone bound to %s, which a reset with the owner's PIN released: not locked", st.Email)
		c.closeTheftAsk()
	default:
		t.rec = &theftRecord{Account: st.Account, Email: st.Email, Device: device, Since: c.now().Unix(), Locked: lockedByServer}
		if err := c.saveTheft(); err != nil {
			c.log.Printf("anti-theft lock: %v", err)
		}
		c.log.Printf("anti-theft lock: the phone had no record, and the account server has it bound: locked (%s) until the account %s signs in", lockedByServer, st.Email)
		c.lockTheft()
	}
}

// keepReleased notes in the persistent area the accounts a reset with the
// owner's PIN releases the phone from: the record's, and the one whose
// binding was left on the server when it was signed out of (LockLeft).
// The server may not hear of the reset in time (resetWait), and the
// binding it keeps then locks no phone (theftAnswered).
func (c *Core) keepReleased() {
	var ids []string
	if r := c.theft.rec; r != nil && r.Account != "?" {
		ids = append(ids, r.Account)
	}
	if l := c.accounts.file.LockLeft; l != nil {
		ids = append(ids, l.Account)
	}
	if len(ids) == 0 || c.cfg.PersistDir == "" {
		return
	}
	var was theftReleased
	_, _ = statefile.ReadJSON(c.theftReleasedPath(), &was)
	for _, id := range ids {
		if !slices.Contains(was.Accounts, id) {
			was.Accounts = append(was.Accounts, id)
		}
	}
	was.At = c.now().Unix()
	raw, _ := json.Marshal(was)
	if err := statefile.Write(c.theftReleasedPath(), raw, 0o600); err != nil {
		c.log.Printf("anti-theft lock: %v", err)
	}
}

// released: a reset with the owner's PIN released the phone from the
// account (keepReleased).
func (c *Core) released(account string) bool {
	var r theftReleased
	ok, _ := readState(c.log.Printf, c.theftReleasedPath(), &r)
	return ok && slices.Contains(r.Accounts, account)
}

// TheftLocked reports the anti-theft lock holding (selftest).
func (c *Core) TheftLocked() bool { return c.theft.locked }

func (c *Core) karioAccount() *accountRecord {
	for _, r := range c.accounts.file.Accounts {
		if r.Kind == ui.AccountKario {
			return r
		}
	}
	return nil
}

func (c *Core) theftAvailable() bool {
	return c.cfg.PersistDir != "" && c.cfg.AccountURL != ""
}

// theftCheck arms the lock for the Kario account signed in, and takes the
// record of one no longer signed in away. An account whose password the
// server refused is not tried until the user acts (Sync now, signing in
// again), nor one the server would not bind as it has the phone bound to
// another account (LockTaken: retryLock, a check finding the binding left
// behind gone, signing in again). Not while the server is asked whether
// the phone is still bound (theftAsk), which comes first.
func (c *Core) theftCheck() {
	t := &c.theft
	c.theftAsk()
	if !c.theftAvailable() || t.locked || t.arming || t.asking || c.reset.busy {
		return
	}
	r := c.karioAccount()
	if r == nil {
		t.fails, t.armAt = 0, time.Time{}
		if t.rec != nil {
			c.log.Printf("anti-theft lock: off (no Kario account)")
			if err := c.dropTheft(); err != nil {
				c.log.Printf("anti-theft lock: %v", err)
			}
		}
		return
	}
	if t.armed || r.Problem == problemAuth || r.LockTaken != "" || c.now().Before(t.armAt) {
		return
	}
	t.arming = true
	rec := *r
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), theftTimeout)
		defer cancel()
		pass, err := c.openPassword(rec)
		var bound antitheft.Bound
		var device string
		status := 0
		if err == nil {
			user := strings.ToLower(rec.User)
			var req antitheft.Request
			req, err = c.theftRequest(ctx, antitheft.PurposeBind, user, "")
			if err == nil {
				device = req.Attestation.DeviceID
				bound, err = c.theftClient().Bind(ctx, user, pass, req)
				var se *antitheft.StatusError
				if errors.As(err, &se) {
					status = se.Code
				}
			}
		}
		c.Post(func() { c.theftArmed(rec.ID, device, bound, status, err) })
	}()
}

// theftArmed takes a binding's answer; status: the server's to the
// binding itself when it was not a success (0 otherwise: a challenge's 401
// is no refused password). Those waiting (armWait) hear once it is taken.
func (c *Core) theftArmed(id, device string, bound antitheft.Bound, status int, err error) {
	t := &c.theft
	t.arming = false
	wait := t.armWait
	t.armWait = nil
	defer func() {
		for _, f := range wait {
			f()
		}
	}()
	r := c.karioAccount()
	if r == nil || r.ID != id || t.locked || c.reset.busy {
		return
	}
	switch status {
	case http.StatusUnauthorized:
		t.fails, t.armAt = 0, time.Time{}
		c.accountRefused(r)
		if err := c.saveAccounts(); err != nil {
			c.log.Printf("accounts: %v", err)
		}
		c.log.Printf("anti-theft lock: not armed: the server refused the account's password; %s waits for the user", r.ID)
		return
	case http.StatusConflict:
		t.fails, t.armAt = 0, time.Time{}
		r.LockTaken = device
		if err := c.saveAccounts(); err != nil {
			c.log.Printf("accounts: %v", err)
		}
		c.log.Printf("anti-theft lock: not armed: the server has this phone (%s) bound to another account, until its owner removes it on that account's page; %s waits for the user", device, r.ID)
		return
	}
	if err != nil {
		t.fails++
		t.armAt = c.now().Add(min(theftRetryMax, theftRetryMin<<min(t.fails-1, 9)))
		c.log.Printf("anti-theft lock: not armed yet: %v", err)
		return
	}
	t.fails = 0
	token := theftNonce()
	mark, _ := json.Marshal(map[string]string{"token": token})
	// The data area's token first: a record without it would lock the phone.
	if err := statefile.WriteKeep(c.theftMarkPath(), mark, 0o600); err != nil {
		c.log.Printf("anti-theft lock: %v", err)
		return
	}
	t.rec = &theftRecord{Account: bound.Account, Email: bound.Email, Device: device, Token: token, Since: c.now().Unix()}
	if err := c.saveTheft(); err != nil {
		c.log.Printf("anti-theft lock: %v", err)
		t.rec = nil
		return
	}
	t.armed = true
	c.log.Printf("anti-theft lock: armed for %s on %s", bound.Email, device)
	c.closeTheftAsk()
	if err := statefile.Remove(c.theftReleasedPath()); err != nil {
		c.log.Printf("anti-theft lock: %v", err)
	}
	c.oemOff("the anti-theft lock is on")
	if c.accounts.file.LockLeft != nil {
		c.accounts.file.LockLeft = nil
		if err := c.saveAccounts(); err != nil {
			c.log.Printf("accounts: %v", err)
		}
		c.log.Printf("anti-theft lock: bound again, so no binding is left behind on the server")
	}
}

// theftForReset sets the record for a factory reset: kept, and so the lock
// holds, when lock; else gone, and the server told the binding ended,
// which the persistent area notes (keepReleased).
func (c *Core) theftForReset(why string, lock bool) []func(context.Context) {
	t := &c.theft
	if !lock {
		c.keepReleased()
	}
	if t.rec == nil {
		return nil
	}
	if lock {
		t.rec.Locked = why
		if err := c.saveTheft(); err != nil {
			c.log.Printf("anti-theft lock: %v", err)
		}
		return nil
	}
	was := *t.rec
	if err := c.dropTheft(); err != nil {
		c.log.Printf("anti-theft lock: %v", err)
	}
	if r := c.karioAccount(); r != nil {
		unbind := c.theftUnbind(*r, was)
		return []func(context.Context){func(ctx context.Context) { _ = unbind(ctx) }}
	}
	return nil
}

// theftUnbind tells the server the phone is no longer bound to the account
// (rec: the record as it was). When it cannot (the password refused, no
// network), the binding stays on the server, and so does a note of it for
// Settings (keepLeftBinding).
func (c *Core) theftUnbind(r accountRecord, rec theftRecord) func(context.Context) error {
	return func(ctx context.Context) error {
		pass, err := c.openPassword(r)
		if err == nil {
			user := strings.ToLower(r.User)
			var req antitheft.Request
			if req, err = c.theftRequest(ctx, antitheft.PurposeUnbind, user, ""); err == nil {
				err = c.theftClient().Unbind(ctx, user, pass, req)
			}
		}
		c.Post(func() {
			if err != nil {
				c.log.Printf("anti-theft lock: the server did not hear the binding ended: %v", err)
				c.keepLeftBinding(r, rec)
			} else {
				c.log.Printf("anti-theft lock: the server forgot the binding")
			}
		})
		return err
	}
}

// theftSignOut guards signing out of the Kario account while the lock is
// armed for it: the lock-screen PIN first (else whoever holds the phone
// unlocked could take the lock off, then erase it from the lock screen),
// then the record goes, and then receives unbind, which tells the server;
// the sign-out runs it before revoking a password the server made for the
// phone, which unbind signs in with.
func (c *Core) theftSignOut(r *accountRecord, then func(unbind func(context.Context) error, err error)) {
	if r.Kind != ui.AccountKario || c.theft.rec == nil {
		then(nil, nil)
		return
	}
	off := func() {
		if c.theft.rec == nil {
			then(nil, nil)
			return
		}
		rec, was := *r, *c.theft.rec
		if err := c.dropTheft(); err != nil {
			c.log.Printf("anti-theft lock: %v", err)
		}
		c.log.Printf("anti-theft lock: off (signed out)")
		then(c.theftUnbind(rec, was), nil)
	}
	if !c.lock.pin {
		off()
		return
	}
	c.askLockPIN("signout", 0, func(_ string, err error) {
		if err != nil {
			then(nil, err)
			return
		}
		off()
	})
}

// theftUnbindLater runs unbind (theftSignOut's, nil for none) in the
// background.
func (c *Core) theftUnbindLater(unbind func(context.Context) error) {
	if unbind == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), theftTimeout)
		defer cancel()
		_ = unbind(ctx)
	}()
}

// leftBinding is the anti-theft lock's binding left on the server for an
// account signed out of (accountFile.LockLeft): the server's ID of the
// account, its user name, this phone's device ID and since when.
type leftBinding struct {
	Account string `json:"account"`
	User    string `json:"user"`
	Device  string `json:"device"`
	Since   int64  `json:"since"`
}

// lockStays is why signing out of r now would leave the anti-theft lock's
// binding on the server (ui.Account.LockStays): the server refuses the
// account's password, or there was no network when it was last looked at
// (lookOffline); "" when the phone can end it, or the lock is not bound
// to r.
func (c *Core) lockStays(r *accountRecord) string {
	switch {
	case c.theft.rec == nil || r != c.karioAccount():
		return ""
	case r.Problem == problemAuth:
		return ui.AccountAuth
	case c.accounts.offline:
		return ui.AccountWaitNetwork
	}
	return ""
}

// lookOffline looks whether there is a network to end the lock's binding
// with, for signing out while it is bound (lockStays): at a network event
// (force), and as Settings asks for account.state, at most every
// lockNetEvery; then (nil for none) hears once it knows.
func (c *Core) lookOffline(force bool, then func()) {
	a := &c.accounts
	r := c.karioAccount()
	switch {
	case r == nil || c.theft.rec == nil:
		a.offAt = time.Time{}
	case a.offBusy:
		if force {
			a.offAt = time.Time{}
		}
	case force || a.offAt.IsZero() || ago(c.now(), a.offAt) >= lockNetEvery:
		a.offBusy, a.offAt = true, c.now()
		c.accountNet(r, func(online, _ bool) {
			a.offBusy, a.offline = false, !online
			if then != nil {
				then()
			}
		})
		return
	}
	if then != nil {
		then()
	}
}

// retryLock binds the lock to r again at once (account.set RetryLock),
// the server having had the phone bound to another account; done hears
// once the server answered, at once when nothing was asked.
func (c *Core) retryLock(r *accountRecord, done func()) {
	t := &c.theft
	if r.LockTaken != "" {
		r.LockTaken = ""
		if err := c.saveAccounts(); err != nil {
			c.log.Printf("accounts: %v", err)
		}
	}
	t.fails, t.armAt = 0, time.Time{}
	c.log.Printf("anti-theft lock: %s tries the binding again, as the user asked", r.ID)
	c.theftCheck()
	if !t.arming {
		done()
		return
	}
	t.armWait = append(t.armWait, done)
}

// lockRetried is how binding the lock to the account id again went
// (retryLock): nil once it is bound.
func (c *Core) lockRetried(id string) error {
	r := c.accounts.find(id)
	switch {
	case r == nil:
		return errors.New(tr.T("No such account"))
	case c.theft.armed && r == c.karioAccount():
		return nil
	case r.LockTaken != "":
		return errors.New(tr.T("The previous owner has not removed the phone yet"))
	case r.Problem == problemAuth && r.Device != "":
		return errors.New(deviceAuthText())
	case r.Problem == problemAuth:
		return errors.New(accountProblemText(problemAuth, ""))
	}
	return errors.New(tr.T("The anti-theft lock is not on yet; the phone tries again later"))
}

// keepLeftBinding keeps the note of a binding the server could not be
// told had ended (rec: the record as it was); Settings shows it until
// checkLeftBinding finds it gone, or the phone is bound again.
func (c *Core) keepLeftBinding(r accountRecord, rec theftRecord) {
	c.accounts.file.LockLeft = &leftBinding{Account: rec.Account, User: r.User, Device: rec.Device, Since: c.now().Unix()}
	c.theft.leftAt = c.now()
	if err := c.saveAccounts(); err != nil {
		c.log.Printf("accounts: %v", err)
	}
	c.log.Printf("anti-theft lock: the binding stays on the server until the owner removes the phone on the account's page")
}

// checkLeftBinding asks the server whether the binding left on it is still
// there, at most every leftEvery unless force, as a locked phone asks:
// with the device's attestation, as the phone has no password for the
// account any more. Gone (not bound, released, or the account deleted),
// the note goes, and the Kario account signed in that the server would
// not bind for it (LockTaken) is bound at once. done (nil for none) hears
// once it knows, with the error when the server could not tell; forced
// while a check runs, another follows it, as the one running may have
// asked before what done is waiting for.
func (c *Core) checkLeftBinding(force bool, done func(error)) {
	t := &c.theft
	left := c.accounts.file.LockLeft
	if done != nil {
		t.leftWait = append(t.leftWait, done)
	}
	if t.leftBusy {
		t.leftAgain = t.leftAgain || force
		return
	}
	if left == nil || !c.theftAvailable() || !force && ago(c.now(), t.leftAt) < leftEvery {
		c.leftChecked(nil)
		return
	}
	t.leftBusy, t.leftAt = true, c.now()
	rec := *left
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), theftTimeout)
		defer cancel()
		req, err := c.theftRequest(ctx, antitheft.PurposeStatus, rec.Account, theftNonce())
		var st antitheft.Status
		noAccount := false
		if err == nil {
			st, err = c.theftClient().Status(ctx, req)
			var se *antitheft.StatusError
			noAccount = errors.As(err, &se) && se.Code == http.StatusNotFound
		}
		c.Post(func() {
			t.leftBusy = false
			switch {
			case err == nil && st.Bound:
				c.log.Printf("anti-theft lock: the binding left on the server is still there")
			case err == nil, noAccount:
				err = nil
				if cur := c.accounts.file.LockLeft; cur != nil && *cur == rec {
					c.accounts.file.LockLeft = nil
					r := c.karioAccount()
					if r != nil && r.LockTaken != "" {
						r.LockTaken, t.fails, t.armAt = "", 0, time.Time{}
					}
					if err := c.saveAccounts(); err != nil {
						c.log.Printf("accounts: %v", err)
					}
					c.log.Printf("anti-theft lock: the binding left on the server is gone")
					c.theftCheck()
				}
			default:
				c.log.Printf("anti-theft lock: cannot ask whether the binding left on the server is still there: %v", err)
			}
			if t.leftAgain {
				t.leftAgain = false
				c.checkLeftBinding(true, nil)
				return
			}
			c.leftChecked(err)
		})
	}()
}

func (c *Core) leftChecked(err error) {
	wait := c.theft.leftWait
	c.theft.leftWait = nil
	for _, f := range wait {
		f(err)
	}
}

func (c *Core) theftClient() *antitheft.Client {
	return &antitheft.Client{Server: c.cfg.AccountURL, HTTP: &http.Client{Timeout: theftTimeout}}
}

// theftRequest is a request for purpose: the server's challenge, and the
// device's attestation over the nonce.
func (c *Core) theftRequest(ctx context.Context, purpose, account, own string) (antitheft.Request, error) {
	ch, err := c.theftClient().Challenge(ctx)
	if err != nil {
		return antitheft.Request{}, err
	}
	var att ui.Attestation
	if err := c.broker.rpc(svc.Keystored, svc.KeyAttest, map[string]string{"app": antitheft.App, "nonce": antitheft.Nonce(purpose, account, ch, own)}, &att); err != nil {
		return antitheft.Request{}, fmt.Errorf("the key service: %w", err)
	}
	return antitheft.Request{Challenge: ch, Account: account, Nonce: own, Attestation: &att}, nil
}

func theftNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// theftUnlocked ends the lock: the record and the mark go, the phone is
// the new owner's to set up.
func (c *Core) theftUnlocked(how string) {
	c.theft.locked = false
	if err := c.dropTheft(); err != nil {
		c.log.Printf("anti-theft lock: %v", err)
	}
	c.closeTheftAsk()
	for i := len(c.overlays) - 1; i >= 0; i-- {
		if o, ok := c.overlays[i].(*theftOverlay); ok {
			c.popOverlay(o)
		}
	}
	c.log.Printf("anti-theft lock: released (%s)", how)
	c.showToast(tr.T("The anti-theft lock is off: the phone is yours to set up"))
}

// theftOverlay is the locked phone's system screen: a code sent to the
// account's address, typed in, releases it; so does the owner removing the
// phone on the account's page (OK checks). Emergency numbers can be called
// from it. Nothing else of the phone is reachable behind it.
type theftOverlay struct {
	digits string
	sent   string // where the code went, masked
	busy   bool
	note   string
	bad    bool
	// lost: the persistent area was (persistLost): no account to ask.
	lost bool
}

func (o *theftOverlay) key(c *Core, k Key) {
	if o.busy {
		return
	}
	switch k.Name {
	case KeyBackspace:
		if o.digits != "" {
			o.digits = o.digits[:len(o.digits)-1]
		}
	case KeyRunes:
		for _, r := range c.fnRunes(k.Runes) {
			if r >= '0' && r <= '9' && len(o.digits) < antitheft.CodeLen {
				o.digits += string(r)
			}
		}
	case KeyTab:
		o.send(c)
	case KeyEnter:
		if len(o.digits) == antitheft.CodeLen {
			o.release(c)
		} else {
			o.check(c)
		}
	case KeyCall:
		if c.emergencyNumber(o.digits) {
			n := o.digits
			o.digits = ""
			c.emergencyCall(n)
			return
		}
		o.note, o.bad = tr.T("Only emergency numbers can be called while locked"), true
	case KeyF4:
		c.hangupCellCall("end key")
	}
}

// ask runs one request to the server off the loop; done hears its outcome
// on the loop.
func (o *theftOverlay) ask(c *Core, purpose string, run func(ctx context.Context, cl *antitheft.Client, req antitheft.Request) error, done func(error)) {
	rec := c.theft.rec
	if o.lost {
		o.note, o.bad = tr.T("The Kario account this phone was bound to is not known: it cannot be released here"), true
		return
	}
	if rec == nil || !c.theftAvailable() {
		o.note, o.bad = tr.T("This phone has no Kario account server: it cannot be released here"), true
		return
	}
	o.busy, o.note, o.bad = true, tr.T("Asking the Kario account server…"), false
	nonce := theftNonce()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), theftTimeout)
		defer cancel()
		req, err := c.theftRequest(ctx, purpose, rec.Account, nonce)
		if err == nil {
			err = run(ctx, c.theftClient(), req)
		}
		c.Post(func() {
			o.busy = false
			done(err)
		})
	}()
}

func (o *theftOverlay) failed(err error) {
	var se *antitheft.StatusError
	switch {
	case errors.As(err, &se) && se.Code == http.StatusUnauthorized:
		o.note = tr.T("The code is wrong or has expired")
	case errors.As(err, &se) && se.Code == http.StatusTooManyRequests:
		o.note = tr.T("Too many codes asked for; try again later")
	default:
		o.note = tr.T("The Kario account server cannot be reached: %v", err)
	}
	o.bad = true
}

func (o *theftOverlay) send(c *Core) {
	var to string
	o.ask(c, antitheft.PurposeCode, func(ctx context.Context, cl *antitheft.Client, req antitheft.Request) (err error) {
		to, err = cl.SendCode(ctx, req)
		return err
	}, func(err error) {
		if err != nil {
			o.failed(err)
			return
		}
		o.sent, o.digits = to, ""
		o.note, o.bad = tr.T("A code went to %s", to), false
	})
}

// verified takes a release the server signed: for this phone, the account
// it was bound to and this attempt, under the product's key.
func (o *theftOverlay) verified(c *Core, s antitheft.Signed, req antitheft.Request) error {
	key, err := familyKey(c.cfg.FamilyKey)
	if err != nil {
		return err
	}
	_, err = antitheft.Verify(key, s, req.Attestation.DeviceID, req.Account, req.Nonce)
	return err
}

func (o *theftOverlay) release(c *Core) {
	code := o.digits
	var signed antitheft.Signed
	var asked antitheft.Request
	o.ask(c, antitheft.PurposeRelease, func(ctx context.Context, cl *antitheft.Client, req antitheft.Request) (err error) {
		req.Code, asked = code, req
		signed, err = cl.Release(ctx, req)
		return err
	}, func(err error) {
		o.digits = ""
		if err == nil {
			err = o.verified(c, signed, asked)
			if err != nil {
				o.note, o.bad = tr.T("The server's answer does not check out: %v", err), true
				return
			}
			c.theftUnlocked("the account's code")
			return
		}
		o.failed(err)
	})
}

func (o *theftOverlay) check(c *Core) {
	var st antitheft.Status
	var asked antitheft.Request
	o.ask(c, antitheft.PurposeStatus, func(ctx context.Context, cl *antitheft.Client, req antitheft.Request) (err error) {
		asked = req
		st, err = cl.Status(ctx, req)
		return err
	}, func(err error) {
		switch {
		case err != nil:
			o.failed(err)
		case st.Release != nil:
			if err := o.verified(c, *st.Release, asked); err != nil {
				o.note, o.bad = tr.T("The server's answer does not check out: %v", err), true
				return
			}
			c.theftUnlocked("removed from the account")
		default:
			o.note, o.bad = tr.T("Still locked to %s: send a code there, or remove the phone on the account's page", c.theft.rec.Email), true
		}
	})
}

func (o *theftOverlay) lines(c *Core) (lines []string, note string, bad bool) {
	email := "?"
	if rec := c.theft.rec; rec != nil {
		email = rec.Email
	}
	switch {
	case o.lost:
		lines = append(lines, tr.T("A repair of this phone's storage lost the folder that keeps its anti-theft lock, so it is locked as if erased without its owner's PIN. The Kario account it was signed in to, if any, is not known."))
	case o.sent != "":
		lines = append(lines, tr.T("This phone was erased without its owner's PIN. It was signed in to the Kario account %s: sign in to that account to use it.", email),
			tr.T("Enter the code sent to %s.", o.sent), tr.T("Removed the phone on the account's page? Press OK to check."))
	default:
		lines = append(lines, tr.T("This phone was erased without its owner's PIN. It was signed in to the Kario account %s: sign in to that account to use it.", email),
			tr.T("The left soft key sends a sign-in code to that address."), tr.T("Removed the phone on the account's page? Press OK to check."))
	}
	if call := c.liveCell(); call != nil {
		lines = append(lines, tr.T("A call is going on with %s: the end key hangs up.", call.Number))
	}
	return lines, o.note, o.bad
}

func (o *theftOverlay) footer() []string {
	if o.lost {
		return []string{tr.T("Call key: emergency numbers only")}
	}
	return []string{tr.T("Left soft key: send a code · Digits: the code · OK: confirm"), tr.T("Call key: emergency numbers only")}
}

func (o *theftOverlay) frame(c *Core) *FrameOverlay {
	lines, note, bad := o.lines(c)
	return &FrameOverlay{Kind: "auth", Title: tr.T("Anti-theft lock"), Lines: lines, PIN: [2]int{len(o.digits), antitheft.CodeLen},
		Note: note, NoteBad: bad, Footer: o.footer()}
}

func (o *theftOverlay) render(c *Core, can *cv.Canvas) {
	lines, note, bad := o.lines(c)
	W, H := c.cfg.W, c.cfg.H
	bs := st(colFG, colTrustBG)
	can.Box(0, 1, W, H-1, st(colTrusted, colTrustBG), true)
	can.Text(2, 2, "■ "+tr.T("Anti-theft lock"), bold(st(colTrusted, colTrustBG)), W-4)
	var rows []bodyRow
	for _, l := range lines {
		for _, w := range cv.Wrap(l, W-6) {
			rows = append(rows, bodyRow{3, W - 6, w, bs})
		}
	}
	var noteRows []string
	if note != "" {
		noteRows = cv.Wrap(note, W-6)
	}
	// Under the body: a blank row, the code's, a blank row and the note's,
	// above the footer's.
	y := c.dialogBody(can, o, rows, 4, H-4-4-3-len(noteRows))
	y++
	can.Text(3, y, o.digits+strings.Repeat("_", max(0, antitheft.CodeLen-len(o.digits))), bold(bs), W-6)
	y += 2
	sty := st(colAccent, colTrustBG)
	if bad {
		sty = bold(st(colDanger, colTrustBG))
	}
	for _, w := range noteRows {
		can.Text(3, y, w, sty, W-6)
		y++
	}
	for i, f := range o.footer() {
		can.Text(3, H-2-2+i, cv.Truncate(f, W-6), st(colDim, colTrustBG), W-6)
	}
}
