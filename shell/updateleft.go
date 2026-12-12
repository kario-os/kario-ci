package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// How the last install ended where the phone restarted since, for
// Settings: cut short by the restart (a power cut while RAUC wrote, or
// while a retry waited), or installed and rolled back, its system never
// marked good. Either way the phone runs the system it ran before; Settings
// says why the update is not there until the next install. An install
// whose system was marked good is told too: the version the phone now
// runs, with its release notes.

// leftOff is what a start found of the last install: why ("interrupted",
// "rollback", "updated", "" nothing), its version, and its release notes.
type leftOff struct {
	why     string
	version string
	notes   string
}

// text is why the update is not there, "" when it is.
func (l leftOff) text() string {
	switch l.why {
	case "interrupted":
		return tr.T("Installing %s did not finish: the phone turned off or restarted meanwhile. The system is unchanged; install the update again.", l.version)
	case "rollback":
		return tr.T("%s did not start properly, so the phone went back to the system it had before", l.version)
	}
	return ""
}

// tellUpdate has the start's finding on the last install shown in
// Settings and notified, in Settings' name: opening it shows System
// update.
func (c *Core) tellUpdate(l leftOff) {
	c.update.left = l
	s := c.appByID(healthApp)
	if s == nil {
		return
	}
	n := ui.Notification{ID: ui.NotifSystemUpdate, Title: tr.T("Updated to %s", l.version),
		Body: firstNonEmpty(firstLine(strings.TrimSpace(l.notes), updateNoteRunes), tr.T("The phone restarted into the new system"))}
	if l.why != "updated" {
		n.Title, n.Body = tr.T("System update not installed"), l.text()
	}
	c.addNotif(s, n)
}

// updateNoteRunes: as much of the release notes as the notice shows.
const updateNoteRunes = 120

// tellFallback: phone-initramfs started this boot's system from the other
// slot because the good one failed verification (bootstate.Fallback). The
// user is told once, in Settings' name: a restart of the shell in the same
// boot does not tell again, nor does a later boot.
func (c *Core) tellFallback() {
	f, ok := bootstate.ReadFallback(c.update.slots)
	if !ok || f.Boot != bootID() {
		return
	}
	told := filepath.Join(c.cfg.StateDir, "shell", "slot-fallback-told")
	if raw, _ := os.ReadFile(told); strings.TrimSpace(string(raw)) == f.Boot {
		return
	}
	c.log.Printf("system update: started from the backup copy: slot %s failed verification, slot %s started instead", f.From, f.To)
	if err := c.writeUpdate(told, []byte(f.Boot+"\n")); err != nil {
		c.log.Printf("system update: %v", err)
	}
	c.Post(func() {
		if s := c.appByID(healthApp); s != nil {
			c.addNotif(s, ui.Notification{ID: ui.NotifSystemUpdate, Title: tr.T("The system started from its backup copy"),
				Body: tr.T("The copy of the system the phone usually starts did not pass its check. The next system update replaces it.")})
		}
	})
}

// installing is the install under way, kept in the state directory while
// it runs and waits for its retries: its version, the slot running as it
// began, and the boot; the update server, the release notes for the
// notice, and the offer it installs, to be installed again from Settings.
type installing struct {
	Version string       `json:"version"`
	Slot    string       `json:"slot"`
	Boot    string       `json:"boot"`
	Server  string       `json:"server,omitempty"`
	Notes   string       `json:"notes,omitempty"`
	Offer   *updateOffer `json:"offer,omitempty"`
}

// bootIDFile names this boot of the kernel (tests point it elsewhere).
var bootIDFile = "/proc/sys/kernel/random/boot_id"

func bootID() string {
	raw, _ := os.ReadFile(bootIDFile)
	return strings.TrimSpace(string(raw))
}

// writeUpdateState writes the update's records (tests fill the disk).
var writeUpdateState = statefile.Write

// updateRoom: the bytes kept on the data partition for the update's
// records (the install under way or paused, its report, the day report),
// a few blocks each. RAUC installs on a full data partition, its state
// being elsewhere; without them a restart in the middle of the install
// would go unsaid and its outcome unreported. Another writer may take the
// room first once it is freed.
const updateRoom = 64 << 10

func (c *Core) updateRoomPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "update-room")
}

// keepUpdateRoom keeps the room for the update's records, where the
// phone installs updates, once there is space for it.
func (c *Core) keepUpdateRoom() {
	path := c.updateRoomPath()
	if fi, err := os.Stat(path); err == nil && fi.Size() == updateRoom {
		return
	}
	if !c.updateStatus().Supported {
		return
	}
	_ = writeUpdateState(path, make([]byte, updateRoom), 0o600)
}

// writeUpdate writes one of the update's records; on a full data partition
// into the room kept for them.
func (c *Core) writeUpdate(path string, raw []byte) error {
	err := writeUpdateState(path, raw, 0o600)
	if errors.Is(err, syscall.ENOSPC) && os.Remove(c.updateRoomPath()) == nil {
		c.log.Printf("system update: the data partition is full: %s goes into the room kept for it", filepath.Base(path))
		err = writeUpdateState(path, raw, 0o600)
	}
	return err
}

func (c *Core) installingPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "update-installing.json")
}

// noteInstalling keeps the install starting (on) or forgets the one that
// ended.
func (c *Core) noteInstalling(on bool) {
	path := c.installingPath()
	if !on {
		_ = os.Remove(path)
		return
	}
	n := installing{Version: c.update.version, Slot: c.updateStatus().Slot, Boot: bootID(), Server: c.cfg.UpdateURL, Notes: c.update.notes}
	if o := c.update.offer; o != nil && strings.Contains(o.URL, "://") {
		n.Offer = o
	}
	raw, _ := json.Marshal(n)
	if err := c.writeUpdate(path, raw); err != nil {
		c.log.Printf("system update: %v", err)
	}
}

// sideloadLeft: the files a sideload receives the bundle into
// (devupdate.go).
var sideloadLeft = []string{"sideload.raucb.part", "sideload.raucb"}

// interruptedInstall: an install the shell left under way in an earlier
// boot ended there, RAUC's with it. Cut short, the slot it wrote does not
// start (RAUC marked it bad and primary only after an install that
// succeeded, the hooks removed its descriptor): Settings says so and
// offers the same update again. Cut once RAUC had made that slot primary,
// the phone runs it: the install is remembered as one that ended, and told
// and reported as it goes. A bundle a sideload left on the data partition
// goes. After the shell alone restarted, RAUC may still be writing, or
// reading that bundle: nothing to say.
func (c *Core) interruptedInstall() {
	path := c.installingPath()
	var n installing
	_, err := statefile.ReadJSON(path, &n)
	_ = os.Remove(path)
	if err == nil && n.Boot == bootID() {
		return
	}
	for _, name := range sideloadLeft {
		p := filepath.Join(c.cfg.StateDir, "shell", name)
		if os.Remove(p) == nil {
			c.log.Printf("system update: removed %s, which a sideload the restart cut short left", p)
		}
	}
	if err != nil {
		return
	}
	st := c.updateStatus()
	switch {
	case !st.Supported || st.Slot == "":
	case st.Slot != n.Slot:
		c.rememberInstall(updateReport{Version: n.Version, Slot: st.Slot, Server: firstNonEmpty(n.Server, c.cfg.UpdateURL), Notes: n.Notes})
		c.log.Printf("system update: %s was made primary on slot %s before the phone restarted; it runs now", n.Version, st.Slot)
	case st.Pending == "":
		c.update.left = leftOff{why: "interrupted", version: n.Version}
		if c.update.offer == nil && n.Offer != nil && n.Offer.Version == n.Version {
			c.update.offer = n.Offer
		}
		c.log.Printf("system update: installing %s did not finish: the phone restarted meanwhile; still on slot %s", n.Version, st.Slot)
	}
}

// pausedInstall is the install that waits, paused (installPaused), kept in
// the state directory so that a restart of the shell or of the phone does
// not forget it: why it waits, the system it stopped on (the version and
// the slot running), and the offer to go on with. Why is kept as the
// install stopped, not as an automatic install's conditions change while
// it waits (a write each percent the battery loses): the first look after
// a restart finds them again.
type pausedInstall struct {
	Why    string       `json:"why"`
	System string       `json:"system"`
	Slot   string       `json:"slot"`
	Offer  *updateOffer `json:"offer"`
}

func (c *Core) pausedPath() string {
	return filepath.Join(c.cfg.StateDir, "shell", "update-paused.json")
}

// keepPause keeps the install paused, with its offer, or forgets the one
// that no longer waits.
func (c *Core) keepPause() {
	u := &c.update
	path := c.pausedPath()
	if u.paused == "" || u.offer == nil {
		_ = os.Remove(path)
		return
	}
	boot, _, _ := bootstate.Read(u.slots)
	raw, _ := json.Marshal(pausedInstall{Why: u.paused, System: SystemVersion, Slot: boot.Booted, Offer: u.offer})
	if err := c.writeUpdate(path, raw); err != nil {
		c.log.Printf("system update: %v", err)
	}
}

// pausedLeft: the install paused before the shell or the phone restarted
// waits, paused, again with its offer: the user's until the user goes on,
// an automatic one until its conditions hold (resumePaused). One paused on
// another system than the one running (another version or slot), or that
// an install cut short followed, is forgotten.
func (c *Core) pausedLeft() {
	u := &c.update
	var p pausedInstall
	if ok, _ := readState(c.log.Printf, c.pausedPath(), &p); !ok {
		return
	}
	boot, _, _ := bootstate.Read(u.slots)
	switch {
	case p.Why == "" || p.Offer == nil || p.Offer.URL == "":
	case p.System != SystemVersion || p.Slot != boot.Booted:
		c.log.Printf("system update: forgot the paused install of %s: paused on %s (slot %s), the phone runs %s (slot %s)", p.Offer.Version, p.System, p.Slot, SystemVersion, boot.Booted)
	case u.offer != nil || u.left.why != "":
	default:
		u.paused, u.offer = p.Why, p.Offer
		c.log.Printf("system update: %s waits, paused (%s), as before the restart", p.Offer.Version, p.Why)
		return
	}
	_ = os.Remove(c.pausedPath())
}
