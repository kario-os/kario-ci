package shell

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/devctl"
	"github.com/kario-os/kario/statefile"
)

// The computers that may log in as the developer account (27-usb-typec.md
// §4.2), remembered as Android remembers a computer for USB debugging. One
// on the trusted cable offers its SSH key (kario device, through
// phone-usbshared at devctl.KeyPath); in developer mode the phone shows
// the key's fingerprint and asks, and a key the user allows goes into
// StateDir/devkeys/authorized_keys (Config.DevKeysDir's), the one file the
// SSH server reads keys from (dropbear -D). The file and its directory are root's: the account
// reads them and cannot add to them. Settings › Developer options lists
// the computers and revokes them; turning developer mode off forgets them.
// The PIN lock only ends their sessions until the unlock (usbLocked).

const (
	devKeysDir  = "devkeys"
	devKeysFile = "authorized_keys"
	// maxDevKeys computers are remembered; the oldest goes first.
	maxDevKeys = 16
)

// devKeyWait: how long the question waits for an answer (tests shorten
// it).
var devKeyWait = 2 * time.Minute

type devKeyState struct {
	// ask is the question on the screen, answer what the computer is
	// told (nil: allowed); gen tells one question's timeout from the next.
	ask    *confirmOverlay
	answer func(error)
	gen    int
	// endSessions ends the account's sessions (tests stand in).
	endSessions func(uid int)
}

func (c *Core) devKeysPath() string {
	if c.cfg.DevKeysDir != "" {
		return filepath.Join(c.cfg.DevKeysDir, devKeysFile)
	}
	return filepath.Join(c.cfg.StateDir, devKeysDir, devKeysFile)
}

// startDevKeys: no key outlives developer mode, even when it went off
// while the Shell was not there to forget them.
func (c *Core) startDevKeys() {
	if !c.settings.DeveloperMode {
		c.forgetDevKeys("developer mode is off")
	}
}

// devKeyList is the remembered keys, the oldest first.
func (c *Core) devKeyList() []devctl.Key {
	raw, err := os.ReadFile(c.devKeysPath())
	if err != nil {
		return nil
	}
	var keys []devctl.Key
	for _, line := range strings.Split(string(raw), "\n") {
		if k, err := devctl.ParseKey(line); err == nil {
			keys = append(keys, k)
		}
	}
	return keys
}

// writeDevKeys writes the file from parsed keys only; none removes it.
func (c *Core) writeDevKeys(keys []devctl.Key) error {
	path := c.devKeysPath()
	if len(keys) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	// The SSH server reads the file as the account and refuses it where a
	// directory above it is writable by more than its owner.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k.Line() + "\n")
	}
	return statefile.Write(path, []byte(b.String()), 0o644)
}

// offerDevKey asks the person holding the phone whether the computer that
// offered key may log in as the developer account; answer is told nil
// once it may (or already could), else why not. One question at a time,
// only while developer mode is on and the computer trusted, and never
// over the lock. On the loop.
func (c *Core) offerDevKey(key devctl.Key, answer func(error)) {
	switch {
	case !c.settings.DeveloperMode:
		answer(errors.New(errDevModeOff))
		return
	case !c.usb.trusted || c.usb.mtp != nil:
		answer(errors.New(errDevNoCable))
		return
	case c.locked():
		answer(errors.New(errDevKeyLocked))
		return
	case c.dev.keys.ask != nil:
		answer(errors.New("the phone is asking about another key: answer it first"))
		return
	}
	if slices.ContainsFunc(c.devKeyList(), key.Same) {
		answer(nil)
		return
	}
	c.Wake("usb")
	c.dev.keys.gen++
	gen := c.dev.keys.gen
	c.dev.keys.answer = answer
	c.dev.keys.ask = &confirmOverlay{
		text: tr.T("Allow this computer to log in to the developer account over the cable?") + "\n" +
			tr.T("Its key's fingerprint:") + "\n" + key.Fingerprint() + "\n" +
			tr.T("Check that the computer shows the same. Allow only your own computer."),
		yes: tr.T("Allow"), no: tr.T("Don't allow"), trust: true,
		onYes: func() { c.endDevKeyAsk(c.allowDevKey(key)) },
		onNo:  func() { c.endDevKeyAsk(errors.New("the person holding the phone did not allow this computer")) },
	}
	c.pushOverlay(c.dev.keys.ask)
	c.log.Printf("dev keys: asking whether %s (%s) may log in as %s", key.Fingerprint(), key.Comment, devctl.User)
	time.AfterFunc(devKeyWait, func() {
		c.Post(func() {
			if c.dev.keys.gen == gen {
				c.dropDevKeyAsk("no answer on the phone in time")
			}
		})
	})
}

func (c *Core) endDevKeyAsk(err error) {
	answer := c.dev.keys.answer
	c.dev.keys.ask, c.dev.keys.answer = nil, nil
	if answer != nil {
		answer(err)
	}
}

// dropDevKeyAsk takes the question away unanswered: the cable's trust or
// developer mode went, the phone locked, or no one answered.
func (c *Core) dropDevKeyAsk(why string) {
	if c.dev.keys.ask == nil {
		return
	}
	c.popOverlay(c.dev.keys.ask)
	c.log.Printf("dev keys: the question went unanswered (%s)", why)
	c.endDevKeyAsk(errors.New(why))
}

const errDevKeyLocked = "the phone is locked: unlock it, then try again"

// devKeyLockCloses: the lock takes the question away, which is no
// refusal (closeForLock).
func (c *Core) devKeyLockCloses(o overlay) bool {
	if c.dev.keys.ask == nil || o != overlay(c.dev.keys.ask) {
		return false
	}
	c.dropDevKeyAsk(errDevKeyLocked)
	return true
}

func (c *Core) allowDevKey(key devctl.Key) error {
	if !c.settings.DeveloperMode {
		return errors.New(errDevModeOff)
	}
	keys := slices.DeleteFunc(c.devKeyList(), key.Same)
	keys = append(keys, key)
	if len(keys) > maxDevKeys {
		keys = keys[len(keys)-maxDevKeys:]
	}
	if err := c.writeDevKeys(keys); err != nil {
		c.log.Printf("dev keys: %v", err)
		return fmt.Errorf("the phone could not keep the key: %v", err)
	}
	c.log.Printf("dev keys: the user allowed %s (%s) to log in as %s", key.Fingerprint(), key.Comment, devctl.User)
	c.showToast(tr.T("This computer may log in over the cable now"))
	return nil
}

// forgetDevKeys forgets every computer (revoked in Settings, developer
// mode off) and ends the sessions they had.
func (c *Core) forgetDevKeys(why string) {
	c.dropDevKeyAsk(why)
	if _, err := os.Lstat(c.devKeysPath()); err != nil {
		return
	}
	n := len(c.devKeyList())
	if err := c.writeDevKeys(nil); err != nil {
		c.log.Printf("dev keys: %v", err)
		return
	}
	c.log.Printf("dev keys: forgot %d computers (%s)", n, why)
	c.endDevSessions()
}

// endDevSessions ends what the developer account runs, and with it every
// session it is logged in by: the SSH server goes down and comes back
// (devssh.go), and where another server holds them (the development
// image's dropbear) the account's processes are killed.
func (c *Core) endDevSessions() {
	if c.dev.uid <= 0 {
		return
	}
	c.restartDevSSH()
	if end := c.dev.keys.endSessions; end != nil {
		end(c.dev.uid)
	} else if c.Sandboxed() {
		killUser(c.dev.uid)
	}
}

// killUser kills every process whose real uid is uid, never the Shell's
// own user's.
func killUser(uid int) {
	if uid <= 0 || uid == os.Geteuid() {
		return
	}
	ents, _ := os.ReadDir("/proc")
	want := "Uid:\t" + strconv.Itoa(uid) + "\t"
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "status"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, want) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				break
			}
		}
	}
}

// devComputers is the list Settings shows: each remembered key's name
// (its comment) and fingerprint, the latest first.
func (c *Core) devComputers() []map[string]any {
	keys := c.devKeyList()
	out := make([]map[string]any, 0, len(keys))
	for i := len(keys) - 1; i >= 0; i-- {
		out = append(out, map[string]any{"name": keys[i].Comment, "fingerprint": keys[i].Fingerprint()})
	}
	return out
}
