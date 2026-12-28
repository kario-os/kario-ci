// phone-datakeys opens the user data's device class at boot on a board
// whose data is encrypted (43-phone-partitions.md §11.3, §11.4;
// phone-datakeys.service, which only such a board's image has): before any
// service reads the state directory it makes the device and credential
// classes' keys where there are none, gives the device class's to the
// kernel and the credential class's too while no lock-screen PIN wraps it
// (phone-keystored moves its files into both before it reads them), makes
// the directories of the image's list (datacrypt.Classes)
// and sets their policies, checks each against the list, and holds back
// the units using one that is not as listed: each has phone-datakeys.conf,
// whose condition is that datacrypt.Hold left no file for it. A unit the
// list never holds back for a directory (-name: phone-telephonyd, which
// emergency calls need) gets no drop-in: it is said, in the log and in
// datacrypt.UnheldDir, and starts. While a factory reset's request is
// still in the persistent area (its wipe, after phone-wipe.service, did
// not finish at this boot, maybe after destroying the keys) it makes and
// adds no key, makes nothing, and holds back every unit of the list it
// may hold back until a boot whose wipe finishes. On a data partition
// made before the board encrypted the user data (its file system takes no
// policy) it makes, adds and holds back nothing: the directories stay
// unencrypted until the owner asks (Settings: datacrypt.RequestMove), the
// early boot gives the file system the features (slot-abl's crypt_due)
// and allows a boot to move them, which this one does first
// (datacrypt.Move, the display saying how far it is: phone-datamoving.service);
// those left to move hold back nothing until moved, but those of the
// credential class under the lock-screen PIN, whose key the first unlock
// adds: the Shell moves them then (datacrypt.AtUnlockFile) and their other
// units are held back until the next start. On
// an image with Kario's TA the keys are the TA's (phone-tee orders
// tee-supplicant before it), and a new phone whose TA does not answer gets
// none, never software keys in their place (keystore.TEE.Required).
//
//	phone-datakeys start --crypt FLAG    all of that; FLAG is the board's crypt
//	                                     (iv_ino_lblk_64, iv_ino_lblk_32)
//	phone-datakeys status --crypt FLAG   the classes' keys in the kernel and where each
//	                                     is wrapped (Kario's TA, software), the listed
//	                                     directories against the list, the units held
//	                                     back and those not, where the owner's request
//	                                     to move them into their classes stands; exit 1
//	                                     where a directory is not as listed
//	phone-datakeys stop --crypt FLAG     the classes' keys out of the kernel, as a
//	                                     power-off takes them: a selftest's restart in
//	                                     place (phone-shell --crypt), never a phone's;
//	                                     exit 1 where one stays
package datakeyscmd

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/wipe"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	os.Exit(run(os.Args[1:], os.Stdout, datacrypt.Linux{}, required(keystore.OPTEE)))
}

// opener is the backend the state directory is opened with, and why that
// one.
type opener func(stateDir, tee string) (keystore.Backend, string, error)

// required is phone-datakeys' opener: the backend phone-keystored would
// choose, but for a new phone on an image with Kario's TA whose TEE does
// not serve it none (keystore.TEE.Required), rather than the software
// backend, under which the data keys would stay wrapped for good.
func required(tee func(device string) keystore.TEE) opener {
	return func(stateDir, device string) (keystore.Backend, string, error) {
		t := tee(device)
		t.Required = true
		return keystore.SelectBackend(stateDir, t)
	}
}

var classes = []string{datacrypt.DE, datacrypt.CE}

func run(args []string, out io.Writer, kern datacrypt.Kernel, open opener) int {
	say := func(f string, a ...any) { fmt.Fprintf(out, "phone-datakeys: "+f+"\n", a...) }
	if len(args) == 0 || (args[0] != "start" && args[0] != "status" && args[0] != "stop") {
		say("start --crypt FLAG | status --crypt FLAG | stop --crypt FLAG")
		return 2
	}
	cmd := args[0]
	fs := flag.NewFlagSet("phone-datakeys "+cmd, flag.ContinueOnError)
	fs.SetOutput(out)
	crypt := fs.String("crypt", "", "the board's [storage] crypt: iv_ino_lblk_64 or iv_ino_lblk_32")
	stateDir := fs.String("state-dir", "/var/lib/phone", "the state directory")
	runDir := fs.String("run-dir", "/run/phone", "where the units held back and those not are said (datakeys/held, datakeys/unheld)")
	tee := fs.String("tee", "/dev/tee0", "the TEE's device, as phone-keystored's")
	persist := fs.String("persist-dir", "/var/lib/slots", "the persistent area, where a factory reset's request waits (package wipe)")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return 2
	}
	if _, err := datacrypt.PolicyFor(*crypt, datacrypt.Identifier{}); err != nil {
		say("%v", err)
		return 2
	}
	dirs := datacrypt.Classes()
	switch cmd {
	case "status":
		code := status(say, kern, *stateDir, *runDir, *crypt, dirs)
		moveStatus(say, kern, *stateDir, *persist, dirs)
		return code
	case "stop":
		return stop(say, kern, *stateDir)
	}
	if err := datacrypt.SetAtUnlock(*runDir, ""); err != nil {
		say("%v", err)
	}
	var r datacrypt.Result
	switch {
	case wipe.Requested(*persist):
		say("a factory reset is pending in %s: no key made or added, nothing made, every unit of the list held back but those it never holds back", *persist)
		r.Held, r.Unheld = map[string]string{}, map[string]string{}
		const why = "a factory reset is pending: its wipe did not finish at this boot"
		for _, d := range dirs {
			for _, u := range d.Units {
				r.Held[u] = why
			}
			for _, u := range d.Unheld {
				r.Unheld[u] = why
			}
		}
	case madeBefore(kern, *stateDir):
		say("the data partition was made before its board encrypted the user data: no key made or added, nothing made or held back;" +
			" its directories stay unencrypted until the owner asks for them to move into their classes (Settings)")
		if datacrypt.MoveRequested(*persist) {
			say("the owner's request to move them: not at this boot: %s", refusal(datacrypt.MoveRefused(*persist, datacrypt.BootID())))
		}
		r.Held = map[string]string{}
	default:
		keys := openKeys(say, kern, *stateDir, open, *tee)
		if datacrypt.MoveRequested(*persist) {
			r = moveDirs(say, kern, *stateDir, *persist, *runDir, dirs, *crypt, keys)
		} else {
			r = datacrypt.Apply(kern, *stateDir, dirs, *crypt, keys)
		}
	}
	report(say, r)
	if err := datacrypt.Hold(*runDir, r.Held, r.Unheld); err != nil {
		say("holding back %v: %v", slices.Sorted(maps.Keys(r.Held)), err)
		// Only a start that succeeds leaves the held directory: without
		// one phone-datalocked.service says this one failed.
		if err := os.RemoveAll(datacrypt.HeldDir(*runDir)); err != nil {
			say("%v", err)
		}
		return 1
	}
	return 0
}

// kernelEncrypts: the kernel's ext4 takes encrypted directories (a test's
// answer in its place).
var kernelEncrypts = func() bool {
	_, err := os.Stat("/sys/fs/ext4/features/encryption")
	return err == nil
}

// madeBefore: the data partition holding stateDir was made before its
// board encrypted the user data: its file system takes no policy, though
// the kernel would. A kernel without fscrypt is not that: what is
// encrypted stays locked, every unit of the list held back (§11.6).
func madeBefore(kern datacrypt.Kernel, stateDir string) bool {
	_, err := kern.Policy(filepath.Dir(stateDir))
	return errors.Is(err, datacrypt.ErrUnsupported) && kernelEncrypts()
}

// refusals say the notes' why= (datacrypt.MoveRefused).
var refusals = map[string]string{
	"trial":   "this start is a new system's trial; at a start once it is marked good",
	"other":   "the other slot's system is not known to read encrypted directories; at a start once both slots' do",
	"tune2fs": "the early boot could not give the file system the features of encrypted directories",
	"room":    "no room on the data partition for the largest directory to move",
}

func refusal(why string) string {
	if s, ok := refusals[why]; ok {
		return s
	}
	return "the early boot left no note allowing this boot"
}

// moveDirs answers the owner's request to move the directories into their
// classes (datacrypt.Move) where the early boot allowed this boot to, and
// applies the list with those left to move waiting, holding nothing back
// but for those the first unlock moves (atUnlock). While it moves, the
// display says how far it is (movingScreen).
func moveDirs(say func(string, ...any), kern datacrypt.Kernel, stateDir, persist, runDir string, dirs []datacrypt.Dir, crypt string,
	keys map[string]datacrypt.Key) datacrypt.Result {
	boot := datacrypt.BootID()
	if !datacrypt.MoveAllowed(persist, boot) {
		say("the owner's request to move the directories into their classes: not at this boot: %s", refusal(datacrypt.MoveRefused(persist, boot)))
		return datacrypt.ApplyWhileMoving(kern, stateDir, dirs, crypt, keys)
	}
	screen := &movingScreen{say: say, runDir: runDir}
	m, err := datacrypt.MoveTelling(kern, stateDir, persist, dirs, crypt, keys, screen.tell)
	screen.end()
	for _, d := range m.Moved {
		say("%s: moved into its class", d)
	}
	for _, d := range slices.Sorted(maps.Keys(m.Waiting)) {
		say("%s: still to move: %s", d, m.Waiting[d])
	}
	switch {
	case err != nil:
		say("moving the directories into their classes: %v", err)
	case m.Refused != "":
		say("moving the directories into their classes: refused, %s", m.Refused)
	case m.Done:
		say("every directory of the list is in its class: the owner's request is done")
		if m.Trim != "" {
			say("%s", m.Trim)
		}
		return datacrypt.Apply(kern, stateDir, dirs, crypt, keys)
	}
	r := datacrypt.ApplyWhileMoving(kern, stateDir, dirs, crypt, keys)
	if err == nil && m.Refused == "" && len(m.AtUnlock) > 0 {
		atUnlock(say, runDir, crypt, dirs, m.AtUnlock, r.Held)
	}
	return r
}

// firstUnlock are the units the first unlock needs, never held back for a
// directory waiting for it: the Shell takes the PIN, then moves those
// directories itself, having kept them closed (shell/credential.go);
// phone-keystored checks the PIN and adds the key.
var firstUnlock = []string{"phone-display.service", "phone-keystored.socket", "phone-keystored.service"}

// atUnlock leaves the directories whose key the first unlock adds to the
// Shell to move then (datacrypt.SetAtUnlock), and holds back the other
// units using them until the next start: none writes into one while it
// moves.
func atUnlock(say func(string, ...any), runDir, crypt string, dirs []datacrypt.Dir, left []string, held map[string]string) {
	if err := datacrypt.SetAtUnlock(runDir, crypt); err != nil {
		say("leaving %s to the first unlock: %v", strings.Join(left, ", "), err)
		return
	}
	say("%s: moved by the Shell at the first unlock, once it has added the %s key", strings.Join(left, ", "), datacrypt.CE)
	for _, d := range dirs {
		if !slices.Contains(left, d.Path) {
			continue
		}
		for _, u := range d.Units {
			if !slices.Contains(firstUnlock, u) && held[u] == "" {
				held[u] = d.Path + ": moved at the first unlock: held back until the next start"
			}
		}
	}
}

// openKeys makes the classes' keys where there are none and adds them,
// but a credential class's key a PIN wraps, which the first unlock adds:
// each class's identifier, or why there is none. With a lock-screen PIN
// set, a PIN change a power cut stopped is left to the first unlock too:
// only that PIN tells which of its two keys stands.
func openKeys(say func(string, ...any), kern datacrypt.Kernel, stateDir string, open opener, tee string) map[string]datacrypt.Key {
	keys := map[string]datacrypt.Key{}
	none := func(err error) map[string]datacrypt.Key {
		say("no keys: %v", err)
		for _, c := range classes {
			keys[c] = datacrypt.Key{Err: err}
		}
		return keys
	}
	if err := os.MkdirAll(stateDir, 0o711); err != nil {
		return none(err)
	}
	rel, _ := filepath.Rel(stateDir, keystore.DataKeysDir(stateDir))
	if err := datacrypt.CheckPlain(kern, stateDir, rel); err != nil {
		return none(fmt.Errorf("where they are kept: %w", err))
	}
	be, why, err := open(stateDir, tee)
	if err != nil {
		return none(err)
	}
	say("the keystore's backend: %s", why)
	dk, err := keystore.OpenDataKeys(stateDir, be)
	if err != nil {
		return none(err)
	}
	if r := dk.Remade(); r != nil {
		say("%s", r.Said())
	}
	for _, c := range classes {
		id, err := dk.Ensure(c)
		keys[c] = datacrypt.Key{ID: id, Err: err}
	}
	later := map[string]string{}
	for _, c := range classes {
		if keys[c].Err != nil {
			continue
		}
		if c == datacrypt.CE && dk.Changing(c) && keystore.LockPINSet(stateDir) {
			later[c] = "a PIN change a power cut stopped, which the first unlock finishes"
			continue
		}
		switch _, err := dk.Add(c, "", kern, stateDir); {
		case c == datacrypt.CE && errors.Is(err, keystore.ErrDataKeyPIN):
			later[c] = "under the lock-screen PIN, for the first unlock to add"
		case err != nil:
			keys[c] = datacrypt.Key{Err: fmt.Errorf("adding it to the kernel: %w", err)}
		}
	}
	for _, c := range classes {
		switch k := keys[c]; {
		case k.Err != nil:
			say("the %s key: %v", c, k.Err)
		case later[c] != "":
			say("the %s key %s: %s", c, k.ID, later[c])
		default:
			say("the %s key %s: in the kernel", c, k.ID)
		}
	}
	return keys
}

// busyFor is how long stop goes on removing a key that files still open
// under it keep (processes still ending): each removal evicts what is no
// longer in use.
var busyFor = 5 * time.Second

// stop takes the classes' keys out of the kernel, so that the next start
// finds the credential class locked as a phone's next boot does. A key
// the kernel keeps (files still open under it, another user's claim) is
// said.
func stop(say func(string, ...any), kern datacrypt.Kernel, stateDir string) int {
	code := 0
	for _, c := range classes {
		id, err := keystore.DataKeyID(stateDir, c)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var st datacrypt.KeyStatus
		if err == nil {
			st, err = kern.KeyStatus(stateDir, id)
		}
		if err == nil && st != datacrypt.KeyAbsent {
			err = kern.RemoveKey(stateDir, id)
			for end := time.Now().Add(busyFor); errors.Is(err, datacrypt.ErrKeyBusy) && time.Now().Before(end); {
				time.Sleep(100 * time.Millisecond)
				err = kern.RemoveKey(stateDir, id)
			}
			if err == nil {
				st, err = kern.KeyStatus(stateDir, id)
			}
			if err == nil && st != datacrypt.KeyAbsent {
				err = fmt.Errorf("still %s after its removal", st)
			}
		}
		switch {
		case err != nil:
			say("the %s key: %v", c, err)
			code = 1
		case st == datacrypt.KeyAbsent:
			say("the %s key %s: out of the kernel", c, id)
		}
	}
	return code
}

func report(say func(string, ...any), r datacrypt.Result) {
	for _, d := range r.Dirs {
		switch {
		case d.Problem != "":
			say("%s (%s): %s", d.Path, d.Class, d.Problem)
		case d.Waiting:
			say("%s (%s): unencrypted, still to move", d.Path, d.Class)
		case d.Made:
			say("%s (%s): made", d.Path, d.Class)
		default:
			say("%s (%s): as listed", d.Path, d.Class)
		}
	}
	for _, u := range slices.Sorted(maps.Keys(r.Held)) {
		say("held back: %s", u)
	}
	for _, u := range slices.Sorted(maps.Keys(r.Unheld)) {
		say("not held back: %s", u)
	}
}

func status(say func(string, ...any), kern datacrypt.Kernel, stateDir, runDir, crypt string, dirs []datacrypt.Dir) int {
	keys := map[string]datacrypt.Key{}
	for _, c := range classes {
		id, err := keystore.DataKeyID(stateDir, c)
		keys[c] = datacrypt.Key{ID: id, Err: err}
		if err != nil {
			say("the %s key: %v", c, err)
			continue
		}
		st, err := kern.KeyStatus(stateDir, id)
		if err != nil {
			say("the %s key %s: %v", c, id, err)
		} else {
			say("the %s key %s: %s", c, id, st)
		}
		switch inTA, err := keystore.DataKeyInTA(stateDir, c); {
		case err != nil:
			say("the %s key %s: %v", c, id, err)
		case inTA:
			say("the %s key %s: wrapped in Kario's TA", c, id)
		default:
			say("the %s key %s: wrapped by the software backend", c, id)
		}
	}
	r := datacrypt.Check(kern, stateDir, dirs, crypt, keys)
	report(say, r)
	for _, at := range []struct{ dir, what string }{{datacrypt.HeldDir(runDir), "held back"}, {datacrypt.UnheldDir(runDir), "not held back"}} {
		units, _ := os.ReadDir(at.dir)
		for _, e := range units {
			why, _ := os.ReadFile(filepath.Join(at.dir, e.Name()))
			say("%s at boot: %s (%s)", at.what, e.Name(), strings.TrimSpace(string(why)))
		}
	}
	if !r.OK() {
		return 1
	}
	return 0
}

// moveStatus says where the owner's request to move the directories into
// their classes stands (datacrypt.ReadMove): on a data partition made
// before its board encrypted the user data, the request, this boot's
// answer to it, what is left and a move stopped; then the move done.
func moveStatus(say func(string, ...any), kern datacrypt.Kernel, stateDir, persist string, dirs []datacrypt.Dir) {
	const request = "the owner's request to move the directories into their classes"
	m, err := datacrypt.ReadMove(kern, stateDir, persist, dirs)
	switch {
	case err != nil:
		say("%s: %v", request, err)
		return
	case m.Requested:
		say("%s: made %s", request, m.At.UTC().Format(time.RFC3339))
	case m.Plain:
		say("the data partition was made before its board encrypted the user data: unencrypted until the owner asks for the move (Settings)")
	}
	switch {
	case m.Done.IsZero():
	case m.Trimmed:
		say("the directories of the list moved into their classes %s; the file system's free blocks were trimmed then", m.Done.UTC().Format(time.RFC3339))
	default:
		say("the directories of the list moved into their classes %s; the file system was not trimmed: what they held before may remain in its free blocks until a factory reset",
			m.Done.UTC().Format(time.RFC3339))
	}
	if !m.Requested {
		return
	}
	switch {
	case m.Allowed:
		say("this boot: allowed to move them")
	case m.Refused == "room":
		say("this boot: not moved: %s: %d KiB needed, %d KiB free", refusal(m.Refused), (m.Need+1023)/1024, (m.Free+1023)/1024)
	default:
		say("this boot: not moved: %s", refusal(m.Refused))
	}
	if m.Stopped != "" {
		say("%s: its move stopped before it was done; the next boot allowed goes on with it", m.Stopped)
	}
	if len(m.Left) > 0 {
		say("still to move: %s", strings.Join(m.Left, ", "))
	}
}
