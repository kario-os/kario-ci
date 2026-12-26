package shell

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/antitheft/antitheftest"
	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wipe"
)

// The factory reset's and the anti-theft lock's selftest steps
// (headless.go): the account server's kario-antitheft/1 in the Shell's
// process (package antitheftest, on 127.0.0.1) as the product's, at the
// CardDAV server's address when one runs (the Kario account signs in
// there), its key as the one the product ships, and the account's owner
// on the page and in the mailbox, and a previous owner's binding left on
// it (theft-bind-other), as steps. Its state is a file in the run
// directory, which a restart of the phone keeps: the Shell that starts over
// opens the same server again. That Shell started without it, so
// theft-ask asks whether the phone is still bound as a start with the
// server does; theft-flash is a flashing tool writing the persistent area
// (the record gone) and the data.

type theftSim struct {
	srv                *antitheftest.Server
	ts                 *httptest.Server // its own address, without a CardDAV server
	login              string
	savedURL, savedKey string
	keyFile, file      string
}

func (r *Runner) theftStep(cmd, arg string) error {
	c := r.C
	arg = strings.TrimSpace(arg)
	s := r.theft
	switch cmd {
	case "theft-server":
		if s != nil {
			if s.ts != nil {
				s.ts.Close()
			}
			if a := c.accounts.sim; a != nil {
				a.theft = nil
			}
			c.cfg.AccountURL, c.cfg.FamilyKey, r.theft = s.savedURL, s.savedKey, nil
			if arg == "off" {
				_ = os.Remove(s.file)
				_ = os.Remove(s.keyFile)
				return nil
			}
		}
		f := strings.Fields(arg)
		if len(f) != 3 || f[0] != "on" {
			return errors.New("usage: theft-server on <login> <app password> | off")
		}
		file := filepath.Join(c.cfg.RunDir, "antitheft-sim.json")
		srv, err := antitheftest.Open(file)
		if err != nil {
			return err
		}
		srv.AddAccount(f[1], f[2])
		s = &theftSim{srv: srv, login: f[1], savedURL: c.cfg.AccountURL, savedKey: c.cfg.FamilyKey,
			keyFile: filepath.Join(c.cfg.RunDir, "antitheft-selftest.pub"), file: file}
		if err := os.WriteFile(s.keyFile, []byte(base64.StdEncoding.EncodeToString(srv.Pub)+"\n"), 0o644); err != nil {
			return err
		}
		if a := c.accounts.sim; a != nil {
			a.theft = srv
		} else {
			s.ts = httptest.NewServer(srv)
			c.cfg.AccountURL = s.ts.URL
		}
		c.cfg.FamilyKey, r.theft = s.keyFile, s
		return nil
	case "device-id":
		var csr struct {
			ID  string `json:"device_id"`
			Pub string `json:"device_pub"`
		}
		if err := c.broker.rpc(svc.Keystored, svc.KeyCSR, nil, &csr); err != nil {
			return err
		}
		root, _ := os.ReadFile(filepath.Join(c.cfg.StateDir, "factory", "root.pub"))
		got := csr.ID + " " + csr.Pub + " " + strings.Join(strings.Fields(string(root)), " ")
		file := filepath.Join(c.cfg.RunDir, "selftest-device-id")
		switch arg {
		case "save":
			return os.WriteFile(file, []byte(got), 0o600)
		case "same":
			was, err := os.ReadFile(file)
			if err != nil {
				return errors.New("no device-id save")
			}
			_ = os.Remove(file)
			if string(was) != got {
				return fmt.Errorf("the device's identity changed: %s, was %s", got, was)
			}
			fmt.Fprintf(r.Out, "PHONE-RESET: the device kept its identity %s\n", csr.ID)
			return nil
		}
		return errors.New("usage: device-id save|same")
	case "device-wipe":
		return deviceWipe(r.Out)
	case "theft-flash":
		if c.cfg.PersistDir == "" {
			return errors.New("no persistent area")
		}
		if err := statefile.Remove(c.theftPath()); err != nil {
			return err
		}
		if err := wipe.Request(c.cfg.PersistDir, wipe.FromLockScreen); err != nil {
			return err
		}
		c.reboot("selftest: the persistent area and the data flashed")
		return nil
	case "oem-unlock":
		return r.oemUnlockStep(arg)
	case "state-file":
		rel, want, ok := strings.Cut(arg, " ")
		if !ok || (want != "present" && want != "absent") || strings.Contains(rel, "..") {
			return errors.New("usage: state-file <path under the state dir> present|absent")
		}
		_, err := os.Stat(filepath.Join(c.cfg.StateDir, rel))
		if (err == nil) != (want == "present") {
			return fmt.Errorf("%s is %s", rel, map[bool]string{true: "there", false: "not there"}[err == nil])
		}
		return nil
	}
	if s == nil {
		return errors.New("no theft-server")
	}
	switch cmd {
	case "theft-bound":
		want, ms := lastNum(arg, 8000)
		if want != "yes" && want != "no" {
			return errors.New("usage: theft-bound yes|no [ms]")
		}
		if _, ok := r.waitFor(func(string) bool { return (len(s.srv.Devices()) > 0) == (want == "yes") }, ms); !ok {
			return fmt.Errorf("the server's bound phones: %v", s.srv.Devices())
		}
	case "theft-code":
		code := s.srv.LastCode(s.login)
		if code == "" {
			return errors.New("no code was sent")
		}
		if arg == "wrong" {
			code = map[bool]string{true: "111111", false: "000000"}[code == "000000"]
		}
		return r.step("type", code)
	case "theft-ask":
		c.startTheftAsk(false)
		c.theftAsk()
	case "theft-remove":
		devs := s.srv.Devices()
		if len(devs) != 1 {
			return fmt.Errorf("bound phones: %v", devs)
		}
		return s.srv.Remove(devs[0])
	case "theft-bind-other":
		if arg == "" || strings.EqualFold(arg, s.login) {
			return errors.New("usage: theft-bind-other <another login>")
		}
		var csr struct {
			ID  string `json:"device_id"`
			Pub string `json:"device_pub"`
		}
		if err := c.broker.rpc(svc.Keystored, svc.KeyCSR, nil, &csr); err != nil {
			return err
		}
		return s.srv.BindTo(csr.ID, csr.Pub, arg)
	}
	return nil
}

// deviceWipe runs the image's data-wipe (yocto's phone-wipe) as
// phone-wipe.service would, on a /var/lib and a persistent area made in a
// temporary directory, and checks what it destroyed (a secdiscardable, and
// a file a repair moved into lost+found, each read through a second name:
// overwritten, not only unlinked), what it kept, what it emptied (the
// persistent area's notes of the move into encryption too), that it
// went past its fstrim (on the temporary directory's file system, a tmpfs
// without discard on the emulator), and that the unit comes before
// sysinit.target and is enabled.
func deviceWipe(out io.Writer) error {
	script := wipeScript
	if _, err := os.Stat(script); err != nil {
		return fmt.Errorf("the image has no %s: %v", script, err)
	}
	if err := wipeUnit(systemctl("show", "-p", "Before", "-p", "UnitFileState", "phone-wipe.service")); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "device-wipe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	varlib, persist := filepath.Join(tmp, "var-lib"), filepath.Join(tmp, "slots")
	sd, lost := make([]byte, 16<<10), make([]byte, 100<<10)
	if _, err := rand.Read(sd); err != nil {
		return err
	}
	if _, err := rand.Read(lost); err != nil {
		return err
	}
	const sdRel, lostRel = "phone/keystore/data-keys/secdiscardable-kario-data-ce-3031323334353637", "lost+found/#16386/notes.txt"
	oldSalt := strings.Repeat("s", 32)
	files := map[string]string{"phone/factory/root.pub": "root", "phone/factory/device.cert": "cert", "phone/keystore/device.key": "key",
		"phone/keystore/device-sm2.key": "sm2", "phone/keystore/device-p256.key": "p256", "phone/keystore/device-tee.json": "tee", "phone/keystore/seed.key": "seed", "phone/keystore/lock.json": "pin",
		"phone/shell/contacts.json": "[]", "iwd/Home.psk": "psk", "systemd/timesync/clock": "", "slots/wipe/request": "kario-wipe/1 settings 0",
		"slots/datacrypt/request": "kario-datacrypt/1 0", "slots/datacrypt/done": "at=0\nde=0123456789abcdef0123456789abcdef\ntrimmed=0\n",
		"phone/keystore/data.salt": oldSalt, "phone/keystore/data-keys/de.json": `{"blob":"de"}`, "phone/keystore/data-keys/ce.json.bak": `{"blob":"ce"}`,
		sdRel: string(sd), lostRel: string(lost)}
	for rel, text := range files {
		p := filepath.Join(varlib, rel)
		if strings.HasPrefix(rel, "slots/") {
			p = filepath.Join(persist, strings.TrimPrefix(rel, "slots/"))
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			return err
		}
	}
	keys := filepath.Join(varlib, "phone", "keystore", "data-keys")
	link, lostLink := filepath.Join(tmp, "secdiscardable"), filepath.Join(tmp, "notes.txt")
	for rel, to := range map[string]string{sdRel: link, lostRel: lostLink} {
		if err := os.Link(filepath.Join(varlib, rel), to); err != nil {
			return err
		}
	}
	// data-wipe logs to the kernel where it can write there (as root),
	// else to its standard error.
	klog, _ := openKmsg()
	run, err := exec.Command(script, "empty", varlib, persist).CombinedOutput()
	said := wipeSaid(string(run))
	if klog != nil {
		said = append(said, wipeSaid(strings.Join(klog.next(), "\n"))...)
		klog.Close()
	}
	if err != nil {
		return fmt.Errorf("data-wipe: %v: %s", err, run)
	}
	for rel, want := range map[string]bool{"phone/factory/root.pub": true, "phone/factory/device.cert": true, "phone/keystore/device.key": true,
		"phone/keystore/device-sm2.key": true, "phone/keystore/device-p256.key": true, "phone/keystore/device-tee.json": true, "phone/keystore/seed.key": true, "phone/keystore/lock.json": false,
		"phone/shell/contacts.json": false, "iwd/Home.psk": false, "systemd/timesync/clock": true} {
		raw, err := os.ReadFile(filepath.Join(varlib, rel))
		if (err == nil) != want || want && string(raw) != files[rel] {
			return fmt.Errorf("%s after the wipe: %q %v", rel, raw, err)
		}
	}
	if salt, err := os.ReadFile(filepath.Join(varlib, "phone", "keystore", "data.salt")); err != nil || len(salt) != 32 || string(salt) == oldSalt {
		return fmt.Errorf("data salt: %d bytes, the old one %v, %v", len(salt), string(salt) == oldSalt, err)
	}
	if _, err := os.Lstat(keys); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the data keys outlived the wipe: %v", err)
	}
	if raw, err := os.ReadFile(link); err != nil || len(raw) != len(sd) || !bytes.Equal(raw, make([]byte, len(sd))) {
		return fmt.Errorf("secdiscardable was removed without being overwritten: %d bytes, %d of them not zero, %v",
			len(raw), len(raw)-bytes.Count(raw, []byte{0}), err)
	}
	if ents, err := os.ReadDir(filepath.Join(varlib, "lost+found")); err != nil || len(ents) != 0 {
		return fmt.Errorf("lost+found after the wipe: %v %v", ents, err)
	}
	if raw, err := os.ReadFile(lostLink); err != nil || !bytes.Equal(raw, make([]byte, len(lost))) {
		return fmt.Errorf("what a repair moved into lost+found was removed without being overwritten: %d bytes, %d of them not zero, %v",
			len(raw), len(raw)-bytes.Count(raw, []byte{0}), err)
	}
	if _, err := os.Stat(filepath.Join(persist, "wipe")); err == nil {
		return errors.New("the request outlived the wipe")
	}
	if _, err := os.Lstat(datacrypt.MoveNotes(persist)); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the notes of the move into encryption outlived the wipe: %v", err)
	}
	trim := slices.IndexFunc(said, func(l string) bool { return strings.HasPrefix(l, "phone-wipe: fstrim") })
	if trim < 0 {
		return fmt.Errorf("data-wipe ran no fstrim; it said %q", said)
	}
	fmt.Fprintf(out, "PHONE-RESET: the image's data-wipe destroyed the data keys (secdiscardable overwritten in place), kept the identity and emptied the rest, lost+found overwritten in place too, the persistent area's datacrypt/ gone; %s\n", said[trim])
	return nil
}

// wipeSaid is data-wipe's lines in its output.
func wipeSaid(out string) []string {
	var said []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "phone-wipe: ") {
			said = append(said, l)
		}
	}
	return said
}

// wipeScript is the image's data-wipe (tests put another in its place).
var wipeScript = "/usr/lib/phone/data-wipe"

// frpOff says why the system's phone-oemunlock has no frp partition to
// work on, "" when it has one: it asks the helper, as the Shell does.
func (r *Runner) frpOff() string {
	c := r.C
	if c.oem.prog == "" {
		return oemUnlockProgram + " runs on a phone only"
	}
	var err error
	done := false
	c.oemRun("", func(e error) { err, done = e, true })
	r.waitFor(func(string) bool { return done }, int(oemUnlockWait/time.Millisecond)+2000)
	switch {
	case !done:
		return oemUnlockProgram + " did not answer"
	case errors.Is(err, errNoOEMUnlock):
		return "no partition is named frp"
	case err != nil:
		return err.Error()
	}
	return ""
}

// oemUnlockStep is oem-unlock allowed|not-allowed: what the system's
// phone-oemunlock reads, and the lowest bit of the last byte of the
// partition named frp, read here.
func (r *Runner) oemUnlockStep(arg string) error {
	want := map[string]string{"allowed": "allowed", "not-allowed": "not allowed"}[strings.TrimSpace(arg)]
	if want == "" {
		return errors.New("usage: oem-unlock allowed|not-allowed")
	}
	if r.C.oem.prog == "" {
		return errNoOEMUnlock
	}
	ctx, cancel := context.WithTimeout(context.Background(), oemUnlockWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, r.C.oem.prog).CombinedOutput()
	if said := strings.TrimSpace(string(out)); err != nil || said != oemUnlockProgram+": "+want {
		return fmt.Errorf("%s says %q (%v), not %s", oemUnlockProgram, said, err, want)
	}
	dev, last, err := frpLast()
	if err != nil {
		return err
	}
	if on := last&1 == 1; on != (want == "allowed") {
		return fmt.Errorf("%s says %s, but the last byte of %s (frp) is 0x%02x", oemUnlockProgram, want, dev, last)
	}
	fmt.Fprintf(r.Out, "PHONE-OEMUNLOCK: %s; the last byte of %s (frp) is 0x%02x\n", want, dev, last)
	return nil
}

// frpBlock and frpDev are where frpLast looks (tests point them elsewhere).
var frpBlock, frpDev = "/sys/class/block", "/dev"

// frpLast is the device of the one partition the GPT names frp, and its
// last byte.
func frpLast() (string, byte, error) {
	var found []string
	ents, _ := os.ReadDir(frpBlock)
	for _, e := range ents {
		raw, _ := os.ReadFile(filepath.Join(frpBlock, e.Name(), "uevent"))
		if slices.Contains(strings.Split(string(raw), "\n"), "PARTNAME=frp") {
			found = append(found, filepath.Join(frpDev, e.Name()))
		}
	}
	if len(found) != 1 {
		return "", 0, fmt.Errorf("partitions named frp: %v", found)
	}
	f, err := os.Open(found[0])
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil || end == 0 {
		return "", 0, fmt.Errorf("%s (frp): %d bytes, %v", found[0], end, err)
	}
	b := make([]byte, 1)
	if _, err := f.ReadAt(b, end-1); err != nil {
		return "", 0, err
	}
	return found[0], b[0], nil
}

// systemctl runs systemctl with args: what it printed, and what it said
// on the side (tests stand in for it).
var systemctl = func(args ...string) (out, said []byte, err error) {
	var e bytes.Buffer
	cmd := exec.Command("systemctl", args...)
	cmd.Stderr = &e
	out, err = cmd.Output()
	return out, e.Bytes(), err
}

// systemdOff says why this system's service manager does not answer, ""
// when it does: systemctl fails where no systemd runs, and prints nothing
// and exits 0 where the systemd running is another root's (it only says
// "Running in chroot, ignoring command").
func systemdOff() string {
	out, said, err := systemctl("show", "-p", "Version")
	return systemctlOff(out, said, err, "Version=")
}

// systemctlOff is why systemctl's answer lacks want, "" when it has it.
func systemctlOff(out, said []byte, err error, want string) string {
	why := strings.TrimSpace(string(said))
	switch {
	case err != nil:
		return strings.TrimSpace(fmt.Sprintf("systemctl: %v %s", err, why))
	case !bytes.Contains(out, []byte(want)):
		return "systemctl answered nothing: " + firstNonEmpty(why, "it printed nothing and said nothing")
	}
	return ""
}

// unitProps is what systemctl show printed, by property.
func unitProps(out []byte) map[string]string {
	props := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			props[k] = v
		}
	}
	return props
}

// wipeUnit checks systemctl's show of phone-wipe.service: installed,
// enabled, before sysinit.target.
func wipeUnit(out, said []byte, err error) error {
	if off := systemctlOff(out, said, err, "UnitFileState="); off != "" {
		return errors.New("phone-wipe.service: " + off)
	}
	props := unitProps(out)
	switch state := props["UnitFileState"]; {
	case state == "":
		return errors.New("phone-wipe.service: systemd has no such unit")
	case state != "enabled":
		return fmt.Errorf("phone-wipe.service is %s, not enabled", state)
	case !slices.Contains(strings.Fields(props["Before"]), "sysinit.target"):
		return fmt.Errorf("phone-wipe.service does not come before sysinit.target (Before=%s)", props["Before"])
	}
	return nil
}
