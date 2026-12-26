package shell

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The credential class (43-phone-partitions.md §11.3, §11.4): on a board
// whose data is encrypted, apps/, web/, media/, files/, backups/,
// jscache/ and store/ open at the first right lock-screen PIN after a
// start, when phone-keystored gives the class's key to the kernel. Until
// then the Shell opens nothing there: the media library and Files are
// empty and take nothing, no app starts but the dialer (calls) and
// Settings (the update's health check), each with its data under the run
// directory, the store's licences are not read and its syncs wait
// (buyState), pushes to apps and their jobs wait, the pictures of a
// multimedia message stay with phone-smsd (the list of them in shell/, so
// a restart keeps it), backups and uninstalls wait, and so does the rest
// of an uninstall a power cut stopped; files coming in over the cable or
// over Bluetooth and the developer link's installs are refused, the phone
// or the developer tool saying why. Calls, alarms and text messages are
// in the device class and go on. lock.status without
// credential_locked opens it all and runs what waited. A start with the
// class open (no PIN, a board without encryption, the Shell restarted
// after the first unlock) is as before.
//
// On a data partition made before its board encrypted the user data, the
// boot that moves the directories into their classes leaves those of the
// credential class under the PIN for the first unlock
// (datacrypt.AtUnlock): the Shell keeps them closed as locked ones, moves
// them once lock.status says the class is open, then opens them
// (43-phone-partitions.md §11.9). phone-datakeys holds back the other
// units using them.

// shellUnit is the Shell's unit, as the list names it.
const shellUnit = "phone-display.service"

// beforeUnlockDir, under the run directory, holds the data of the apps
// that start while the class is locked: gone at the next start.
const beforeUnlockDir = "apps-before-unlock"

// credentialNotif is the system's notification that the right PIN did not
// open the class (lock.status's credential_err).
const credentialNotif = "credential-locked"

// credentialMoveNotif is the system's notification while the Shell moves
// what the boot left for the first unlock into the class.
const credentialMoveNotif = "credential-moving"

// credentialWhy is why an app's job waits while the class is locked.
const credentialWhy = "its data is locked until the first unlock"

// errCredentialLocked is why something of the class is refused while the
// class is locked: an app's start, a store's write, a backup. Shown to the
// user, so made in the language of the moment.
func errCredentialLocked() error { return errors.New(tr.T("Your data is still locked")) }

// heldMMSFile, in the Shell's directory of the device class, lists the
// received multimedia messages whose pictures wait for the media library.
const heldMMSFile = "mms-held.json"

type credShell struct {
	// locked: the class was locked at the start, or held directories for
	// the first unlock to move (toMove), and has not opened since;
	// movingIn: the Shell is moving them.
	locked, toMove, movingIn bool
	// held: the apps whose pushes or jobs wait for it; mms: the received
	// multimedia messages whose pictures do, as heldMMSFile keeps them
	// until they are tried, and moving those being tried.
	held   map[string]bool
	mms    []ui.SMS
	moving map[string]bool
}

type heldMMS struct {
	Messages []ui.SMS `json:"messages"`
}

// credentialDirs are the Shell's directories of the class on the list
// (datacrypt/classes.txt).
func credentialDirs(stateDir string) []string {
	var dirs []string
	for _, d := range datacrypt.Classes() {
		if d.Class == datacrypt.CE && slices.Contains(d.Units, shellUnit) {
			dirs = append(dirs, filepath.Join(stateDir, d.Path))
		}
	}
	return dirs
}

// credentialLocked: one of them is encrypted with its key not in the
// kernel. Each is asked its policy (statefile.DirCrypt); nothing in it is
// read.
func credentialLocked(stateDir string) bool {
	return slices.ContainsFunc(credentialDirs(stateDir), func(d string) bool { return statefile.DirCrypt(d) == statefile.Locked })
}

// credentialAtStart: the class is locked as the Shell starts, or this
// boot's move left directories of it for the first unlock to move.
func (c *Core) credentialAtStart() bool {
	c.cred.toMove = datacrypt.AtUnlock(c.cfg.RunDir, c.cfg.PersistDir)
	return c.cred.toMove || credentialLocked(c.cfg.StateDir)
}

// startsLocked: a starts while the class is locked: the dialer, for calls
// and emergency calls, and Settings, which the update's health check
// starts (health.go). Neither keeps anything in its data directory.
func startsLocked(a *App) bool {
	return !a.M.installed && (a.M.ID == appDialer || a.M.ID == healthApp)
}

// credentialHolds: a does not start until the class opens.
func (c *Core) credentialHolds(a *App) bool { return c.cred.locked && !startsLocked(a) }

// credentialRefusal is why a does not start now, nil when it may.
func (c *Core) credentialRefusal(a *App) error {
	if !c.credentialHolds(a) {
		return nil
	}
	return errCredentialLocked()
}

// appDataDir is a's data directory: under apps/, or, while the class is
// locked, under the run directory.
func (c *Core) appDataDir(a *App) string {
	if c.cred.locked {
		return filepath.Join(c.cfg.RunDir, beforeUnlockDir, a.M.ID)
	}
	return filepath.Join(c.cfg.StateDir, "apps", a.M.ID)
}

// credentialHold keeps ev, for app a that does not start yet, until the
// class opens.
func (c *Core) credentialHold(a *App, ev ui.Msg) {
	a.pushQ = append(a.pushQ, ev)
	if c.cred.held == nil {
		c.cred.held = map[string]bool{}
	}
	c.cred.held[a.M.ID] = true
}

// refuseIncoming refuses a file coming in (how: over the cable, over
// Bluetooth) while the class is locked, before anything of it is taken,
// the phone saying so; nil while the class is open. Off the loop.
func (c *Core) refuseIncoming(how string) error {
	return c.onLoop(func() error {
		if !c.cred.locked {
			return nil
		}
		c.log.Printf("credential: a file coming in %s refused: the data is locked until the first unlock", how)
		why := tr.T("Unlock the phone to receive files")
		c.Wake("file refused")
		c.showToast(why)
		return errors.New(why)
	})
}

func (c *Core) heldMMSPath() string { return filepath.Join(c.cfg.StateDir, "shell", heldMMSFile) }

// loadHeldMMS reads the held list a Shell before this one left.
func (c *Core) loadHeldMMS() {
	var h heldMMS
	if _, err := statefile.ReadJSON(c.heldMMSPath(), &h); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.log.Printf("credential: the pictures waiting for the library: %v", err)
		}
		return
	}
	c.cred.mms = h.Messages
	if len(h.Messages) > 0 {
		c.log.Printf("credential: the pictures of %d multimedia messages wait for the library", len(h.Messages))
	}
}

// holdMMS puts m, whose pictures wait for the class, on the held list:
// what names and fetches them, not the text.
func (c *Core) holdMMS(m ui.SMS) {
	h := ui.SMS{ID: m.ID, Peer: m.Peer, Dir: m.Dir, At: m.At, Kind: m.Kind}
	for _, p := range m.Parts {
		h.Parts = append(h.Parts, ui.SMSPart{Type: p.Type, Media: p.Media, Local: p.Local})
	}
	c.cred.mms = append(slices.DeleteFunc(c.cred.mms, func(x ui.SMS) bool { return x.ID == m.ID }), h)
	c.saveHeldMMS()
}

// saveHeldMMS writes the held list, which changes only as a message comes
// before the first unlock and as its pictures are tried after it; an
// empty one is no file.
func (c *Core) saveHeldMMS() {
	path := c.heldMMSPath()
	var err error
	if len(c.cred.mms) == 0 {
		err = statefile.Remove(path)
	} else {
		raw, _ := json.Marshal(heldMMS{Messages: c.cred.mms})
		err = statefile.Write(path, raw, 0o600)
	}
	if err != nil {
		c.log.Printf("credential: the pictures waiting for the library: %v", err)
	}
}

// importHeldMMS takes the held pictures into the library once the class
// is open and phone-smsd is there; a message leaves the list once its
// pictures were tried.
func (c *Core) importHeldMMS() {
	if c.cred.locked || !c.sms.up {
		return
	}
	for _, m := range slices.Clone(c.cred.mms) {
		if c.cred.moving[m.ID] {
			continue
		}
		if c.cred.moving == nil {
			c.cred.moving = map[string]bool{}
		}
		id := m.ID
		c.cred.moving[id] = true
		m.Name = c.contactName(m.Peer)
		c.smsImportParts(m, func() {
			delete(c.cred.moving, id)
			c.cred.mms = slices.DeleteFunc(c.cred.mms, func(x ui.SMS) bool { return x.ID == id })
			c.saveHeldMMS()
		})
	}
}

// credentialStatus takes phone-keystored's word on the class (was: its
// word before): the class open opens the Shell's half; a right PIN that
// did not open it is said in a notification while the Shell's half stays
// locked.
func (c *Core) credentialStatus(was, st keystore.LockStatus) {
	if st.CredentialErr != "" && st.CredentialErr != was.CredentialErr {
		c.log.Printf("lock: phone-keystored did not open the credential class: %s", st.CredentialErr)
	}
	if was.CredentialLocked && !st.CredentialLocked {
		c.log.Printf("lock: the credential class is open")
		c.payRefresh(nil)
		c.broker.settleWebKeys()
	}
	if !st.CredentialLocked && c.cred.locked {
		c.openCredential()
	}
	switch {
	case st.CredentialErr != "" && c.cred.locked:
		if st.CredentialErr != was.CredentialErr {
			c.addNotif(c.sys, ui.Notification{ID: credentialNotif, Title: tr.T("Your data is still locked"),
				Body: tr.T("The PIN was right, but apps, photos and files did not open. Lock the phone and enter the PIN again.")})
		}
	case c.locDropNotif(c.sys, credentialNotif):
		c.updateLight()
		if c.sys != nil {
			c.refreshSystemTop()
		}
	}
}

// openStores opens the media library and Files, as the Shell starts or as
// the class opens.
func (c *Core) openStores() {
	c.media = openMedia(filepath.Join(c.cfg.StateDir, "media"), filepath.Join(filepath.Dir(c.cfg.AppsDir), "examples"), c.log.Printf)
	c.media.side = c.thumbStore
	c.media.fails.mu.Lock()
	c.media.fails.remote = c.mediadPicture
	c.media.fails.mu.Unlock()
	c.media.added.wakeWith(c.postFrame)
	c.files = openFiles(filepath.Join(c.cfg.StateDir, "files"), c.log.Printf)
}

// openCredential opens the Shell's half of the class once phone-keystored
// has opened it: the media library and Files, what the start left undone
// there, and then what waited. What the boot left for the first unlock is
// moved first (moveCredential).
func (c *Core) openCredential() {
	if credentialLocked(c.cfg.StateDir) {
		c.log.Printf("credential: phone-keystored says the class is open, but its directories are still locked")
		return
	}
	if c.cred.toMove {
		c.moveCredential()
		return
	}
	c.cred.locked = false
	c.log.Printf("credential: the class is open: the media library, Files and apps")
	c.openStores()
	c.probeVideos()
	statefile.SweepOld(c.started, c.log.Printf, c.jsCacheOld()...)
	c.recoverGone()
	c.forgetUninstalled()
	c.importHeldMMS()
	c.storeOpened()
	held := c.cred.held
	c.cred.held = nil
	for _, a := range c.apps {
		if !held[a.M.ID] || len(a.pushQ) == 0 {
			continue
		}
		last := a.pushQ[len(a.pushQ)-1]
		a.pushQ = a.pushQ[:len(a.pushQ)-1]
		c.deliverBackground(a, last, pushWakeBudget, false, "what waited for the first unlock")
	}
	c.runJobs()
}

// moveCredential moves what this boot's move left for the first unlock
// into the class (datacrypt.MoveAtUnlock) off the loop, its key now in the
// kernel, and then opens the class; a notification says meanwhile why
// apps, photos and files wait.
func (c *Core) moveCredential() {
	if c.cred.movingIn {
		return
	}
	c.cred.movingIn = true
	c.log.Printf("credential: the class's key is in the kernel: first moving into it what waited for that (43-phone-partitions.md §11.9)")
	c.addNotif(c.sys, ui.Notification{ID: credentialMoveNotif, Title: tr.T("Encrypting your data"),
		Body: tr.T("Apps, photos and files open once they are moved into encrypted folders.")})
	keys := map[string]datacrypt.Key{}
	for _, class := range []string{datacrypt.DE, datacrypt.CE} {
		id, err := keystore.DataKeyID(c.cfg.StateDir, class)
		keys[class] = datacrypt.Key{ID: id, Err: err}
	}
	kern, state, persist, run := c.dataKernel(), c.cfg.StateDir, c.cfg.PersistDir, c.cfg.RunDir
	go func() {
		r, err := datacrypt.MoveAtUnlock(kern, state, persist, run, datacrypt.Classes(), keys)
		c.Post(func() { c.movedCredential(r, err) })
	}()
}

// movedCredential ends moveCredential: what it did in the log, the
// notification gone, the class opened. A directory of the Shell's that
// stopped between its two renames keeps it closed: a start goes on with
// that move.
func (c *Core) movedCredential(r datacrypt.MoveResult, err error) {
	c.cred.toMove, c.cred.movingIn = false, false
	for _, d := range r.Moved {
		c.log.Printf("credential: %s: moved into its class", d)
	}
	for _, d := range slices.Sorted(maps.Keys(r.Waiting)) {
		c.log.Printf("credential: %s: still to move: %s", d, r.Waiting[d])
	}
	switch {
	case err != nil:
		c.log.Printf("credential: moving into the class: %v", err)
	case r.Refused != "":
		c.log.Printf("credential: moving into the class: refused, %s", r.Refused)
	case r.Done:
		c.log.Printf("credential: every directory of the list is in its class: the owner's request is done")
		if r.Trim != "" {
			c.log.Printf("credential: %s", r.Trim)
		}
	}
	if c.locDropNotif(c.sys, credentialMoveNotif) {
		c.updateLight()
		if c.sys != nil {
			c.refreshSystemTop()
		}
	}
	for _, d := range credentialDirs(c.cfg.StateDir) {
		if datacrypt.HalfMoved(d) {
			c.log.Printf("credential: %s stopped between its two renames: the class stays closed until a start goes on with its move", d)
			return
		}
	}
	c.openCredential()
}
