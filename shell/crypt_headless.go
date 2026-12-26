package shell

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
)

// User data encryption as the selftest sees it (43-phone-partitions.md
// §11.10): the run's own state directory encrypted as a phone's
// (phone-shell --crypt on the image of a board with crypt:
// yocto/kas/crypt-qemu.yml), its credential class locked after a restart
// until the first right lock-screen PIN.

// sealedApp is the app whose sealed storage sealed saves into, and
// sealedPurpose its purpose: no app has the name.
const (
	sealedApp     = "system.selftest"
	sealedPurpose = "selftest"
)

// noKeyName is the shortest name a locked directory shows for one of its
// own (fscrypt's no-key names: at least 16 bytes of ciphertext, in base64);
// those never have a dot.
const noKeyName = 22

// cryptOff says why the run's state directory has no credential class to
// lock, "" where it has one.
func (r *Runner) cryptOff() string {
	ce := filepath.Join(r.C.cfg.StateDir, "keystore", datacrypt.CE)
	if statefile.DirCrypt(ce) == statefile.Plain {
		return "keystore/ce is not encrypted (phone-shell --crypt, on the image of a board with crypt: yocto/kas/crypt-qemu.yml)"
	}
	return ""
}

// credentialStep: credential locked|open [ms]: wait up to ms for the
// credential class to be so everywhere it shows: phone-keystored's
// lock.status and pay.status, the Shell's apps, the kernel's key of
// keystore/ce and the Shell's directories of the class; locked, their
// names are no-key names, the payment PIN's file is not there by its
// name, a file listed there does not open and no new one is made.
func (r *Runner) credentialStep(arg string) error {
	state, ms := lastNum(strings.TrimSpace(arg), 5000)
	state = strings.TrimSpace(state)
	if state != "locked" && state != "open" {
		return errors.New("credential locked|open [ms]")
	}
	want := state == "locked"
	var why, said string
	var asked time.Time
	if _, ok := r.waitFor(func(string) bool {
		if time.Since(asked) < 250*time.Millisecond {
			return false
		}
		asked = time.Now()
		said, why = r.credentialAs(want)
		return why == ""
	}, ms); !ok {
		return fmt.Errorf("the credential class is not %s: %s", state, why)
	}
	fmt.Fprintf(r.Out, "PHONE-CRYPT: the credential class is %s: %s\n", state, said)
	return nil
}

// credentialAs is what shows the class as locked (want) or open, or why
// it does not.
func (r *Runner) credentialAs(want bool) (said, why string) {
	var lock keystore.LockStatus
	if err := r.C.broker.rpc(svc.Keystored, keystore.MethodLockStatus, nil, &lock); err != nil {
		return "", "lock.status: " + err.Error()
	}
	if lock.CredentialLocked != want || lock.CredentialErr != "" {
		return "", fmt.Sprintf("lock.status: credential_locked %v, credential_err %q", lock.CredentialLocked, lock.CredentialErr)
	}
	var pay keystore.PayStatus
	if err := r.C.broker.rpc(svc.Keystored, keystore.MethodPayStatus, nil, &pay); err != nil {
		return "", "pay.status: " + err.Error()
	}
	if pay.Locked != want {
		return "", fmt.Sprintf("pay.status: locked %v", pay.Locked)
	}
	if r.C.cred.locked != want {
		return "", fmt.Sprintf("the Shell's apps wait for the first unlock: %v", r.C.cred.locked)
	}
	st := r.C.cfg.StateDir
	ce := filepath.Join(st, "keystore", datacrypt.CE)
	dirs := append([]string{ce}, credentialDirs(st)...)
	as := statefile.Open
	if want {
		as = statefile.Locked
	}
	names := 0
	for _, d := range dirs {
		rel, _ := filepath.Rel(st, d)
		if c := statefile.DirCrypt(d); c != as {
			return "", fmt.Sprintf("%s: %s", rel, cryptName(c))
		}
		entries, err := os.ReadDir(d)
		if err != nil {
			return "", fmt.Sprintf("%s: listing it: %v", rel, err)
		}
		for _, e := range entries {
			if want && (len(e.Name()) < noKeyName || strings.Contains(e.Name(), ".")) {
				return "", fmt.Sprintf("%s shows %q, not a no-key name", rel, e.Name())
			}
			names++
		}
	}
	pin := keystore.PayPath(st)
	if !want {
		if _, _, err := statefile.Read(pin, nil); err != nil {
			return "", "the payment PIN's file: " + err.Error()
		}
		return fmt.Sprintf("lock.status and pay.status say so, the Shell's apps start; keystore/ce and %d directories of the Shell open, %d names listed there; keystore/ce/pin.json reads",
			len(dirs)-1, names), ""
	}
	if _, err := os.Stat(pin); !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Sprintf("keystore/ce/pin.json by its name: %v", err)
	}
	var listed string
	entries, _ := os.ReadDir(ce)
	for _, e := range entries {
		if e.Type().IsRegular() {
			_, _, err := statefile.Read(filepath.Join(ce, e.Name()), nil)
			if !errors.Is(err, statefile.ErrLocked) {
				return "", fmt.Sprintf("keystore/ce's listed file %s: %v", e.Name(), err)
			}
			listed = err.Error()
			break
		}
	}
	if listed == "" {
		return "", "keystore/ce lists no file"
	}
	probe := filepath.Join(ce, "selftest-probe")
	err := statefile.Write(probe, nil, 0o600)
	switch {
	case err == nil:
		statefile.Remove(probe)
		return "", "a new file made in keystore/ce"
	case !errors.Is(err, statefile.ErrLocked):
		return "", "a new file in keystore/ce: " + err.Error()
	}
	return fmt.Sprintf("lock.status and pay.status say so, the Shell's apps wait; keystore/ce and %d directories of the Shell locked, their %d names no-key names; keystore/ce/pin.json not there by its name; a file listed there: %s; a new one: %v",
		len(dirs)-1, names, listed, err), ""
}

func cryptName(c statefile.Crypt) string {
	switch c {
	case statefile.Plain:
		return "not encrypted"
	case statefile.Locked:
		return "locked"
	}
	return "open"
}

// sealedFile, under the run directory, keeps what sealed save sealed for
// the steps after a restart.
const sealedFile = "selftest-sealed.json"

// sealedStep: sealed save|same|locked: save: random data sealed in
// phone-keystored's sealed storage of an app of the credential class
// (keystore.Seal, its key under keystore/ce/apps); same: it unseals to
// the same, and the app's keys are forgotten; locked: unsealing and
// sealing are refused with credential_locked.
func (r *Runner) sealedStep(arg string) error {
	path := filepath.Join(r.C.cfg.RunDir, sealedFile)
	var saved struct{ Data, Sealed string }
	if arg != "save" {
		if _, err := statefile.ReadJSON(path, &saved); err != nil {
			return fmt.Errorf("sealed %s: nothing saved: %v", arg, err)
		}
	}
	var res struct{ Data, Sealed string }
	unseal := func() error {
		return r.C.broker.rpc(svc.Keystored, svc.KeyUnseal, map[string]string{"app": sealedApp, "purpose": sealedPurpose, "sealed": saved.Sealed}, &res)
	}
	switch arg {
	case "save":
		raw := make([]byte, 32)
		rand.Read(raw)
		saved.Data = base64.StdEncoding.EncodeToString(raw)
		if err := r.C.broker.rpc(svc.Keystored, svc.KeySeal, map[string]string{"app": sealedApp, "purpose": sealedPurpose, "data": saved.Data}, &res); err != nil {
			return fmt.Errorf("sealed save: %v", err)
		}
		saved.Sealed = res.Sealed
		raw, _ = json.Marshal(saved)
		return statefile.Write(path, raw, 0o600)
	case "same":
		if err := unseal(); err != nil {
			return fmt.Errorf("sealed same: %v", err)
		}
		if res.Data != saved.Data {
			return errors.New("sealed same: it unseals to other data")
		}
		if err := r.C.broker.rpc(svc.Keystored, svc.KeyForget, map[string]string{"app": sealedApp}, &struct{}{}); err != nil {
			return fmt.Errorf("sealed same: forgetting the app's keys: %v", err)
		}
		os.Remove(path)
		fmt.Fprintf(r.Out, "PHONE-CRYPT: what was sealed before the restart unseals to the same\n")
	case "locked":
		uerr := unseal()
		serr := r.C.broker.rpc(svc.Keystored, svc.KeySeal, map[string]string{"app": sealedApp, "purpose": sealedPurpose, "data": saved.Data}, &res)
		for _, err := range []error{uerr, serr} {
			if err == nil || !strings.Contains(err.Error(), keystore.ErrCredentialLocked.Error()) {
				return fmt.Errorf("sealed locked: unsealing: %v, sealing: %v", uerr, serr)
			}
		}
		fmt.Fprintf(r.Out, "PHONE-CRYPT: the app's sealed storage refuses: unsealing: %v, sealing: %v\n", uerr, serr)
	default:
		return errors.New("sealed save|same|locked")
	}
	return nil
}
