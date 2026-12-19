package shell

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Kario's TA on OP-TEE (tee/ta/kario, docs/31-lock-and-biometrics.md
// §12.7) as the selftest reaches it: phone-tee-test runs one of its
// commands in a session of its own, and what the TA returns is checked
// here, in the REE. Only yocto/kas/tee-qemu.yml's image has them.
const teeSupplicant = "tee-supplicant@teepriv0.service"

// How phone-tee-test words the TA's TEE_ERROR_ITEM_NOT_FOUND: no such key.
const teeNoKey = "TEEC error 0xffff0008"

// How phone-tee-test words the TA's TEE_ERROR_ACCESS_DENIED: SIGN handed
// a statement, which only STATEMENT makes, and DELETE of the device key.
const teeDenied = "TEEC error 0xffff0001"

// teeClient, teeDevice, teeTADir and teeExec: tests point them elsewhere.
var (
	teeClient = "/usr/bin/phone-tee-test"
	teeDevice = "/dev/tee0"
	teeTADir  = "/lib/optee_armtz"
	teeExec   = func(ctx context.Context, args ...string) (out, said []byte, err error) {
		var e bytes.Buffer
		cmd := exec.CommandContext(ctx, teeClient, args...)
		cmd.Stderr = &e
		out, err = cmd.Output()
		return out, e.Bytes(), err
	}
)

// teeOff says why there is no TEE to test, "" when the image has one.
func teeOff() string {
	if _, err := os.Stat(teeClient); err != nil {
		return "no phone-tee-test (yocto/kas/tee-qemu.yml's image has it): " + err.Error()
	}
	return ""
}

// teeRun is phone-tee-test's line for args, within ms.
func (r *Runner) teeRun(ms int, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(ms*max(1, r.Scale))*time.Millisecond)
	defer cancel()
	out, said, err := teeExec(ctx, args...)
	if err != nil {
		return "", fmt.Errorf("phone-tee-test %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(said)))
	}
	return strings.TrimSpace(string(out)), nil
}

// teeBytes is phone-tee-test's hex line for args, n bytes.
func (r *Runner) teeBytes(ms, n int, args ...string) ([]byte, error) {
	line, err := r.teeRun(ms, args...)
	if err != nil {
		return nil, err
	}
	b, err := hex.DecodeString(line)
	if err != nil || len(b) != n {
		return nil, fmt.Errorf("phone-tee-test %s printed %q, not %d bytes in hex", args[0], line, n)
	}
	return b, nil
}

// teeSupplicantUp waits up to ms for tee-supplicant, which loads the TA
// and keeps its storage; udev starts it once the driver is up.
func (r *Runner) teeSupplicantUp(ms int) error {
	var down error
	var asked time.Time
	if _, up := r.waitFor(func(string) bool {
		if time.Since(asked) < 250*time.Millisecond {
			return false
		}
		asked = time.Now()
		_, down = unitPID(teeSupplicant)
		return down == nil
	}, ms); !up {
		return down
	}
	return nil
}

// teeTAStep is the step tee-ta <alg> [ms]: the TA's protocol and the
// algorithm offered; the selftest's key generated (one a cut-off run left
// deleted first), its public key read back in a session of its own, a
// message signed and the signature checked against that key; the key
// deleted, and gone. ms is each command's limit.
func (r *Runner) teeTAStep(arg string) error {
	rest, ms := lastNum(strings.TrimSpace(arg), 60000)
	alg, err := ta.ParseAlg(rest)
	if err != nil {
		return errors.New("usage: tee-ta p256|ed25519 [ms]")
	}
	if _, err := os.Stat(teeDevice); err != nil {
		return fmt.Errorf("tee-ta: no TEE driver: %w", err)
	}
	if _, err := os.Stat(filepath.Join(teeTADir, ta.UUID+".ta")); err != nil {
		return fmt.Errorf("tee-ta: no Kario TA: %w", err)
	}
	if err := r.teeSupplicantUp(ms); err != nil {
		return fmt.Errorf("tee-ta: %w", err)
	}
	line, err := r.teeRun(ms, "version")
	if err != nil {
		return fmt.Errorf("tee-ta: %w", err)
	}
	var proto, algs uint32
	if n, _ := fmt.Sscanf(line, "protocol %x algs %x", &proto, &algs); n != 2 {
		return fmt.Errorf("tee-ta: phone-tee-test version printed %q", line)
	}
	if proto>>16 != ta.Protocol>>16 {
		return fmt.Errorf("tee-ta: the TA speaks protocol %d.%d, the Shell %d.x", proto>>16, proto&0xffff, ta.Protocol>>16)
	}
	if !ta.Offers(algs, alg) {
		return fmt.Errorf("tee-ta: the TA does not offer %v (algorithms %#x)", alg, algs)
	}
	key := func(verb string, more ...string) []string {
		return append([]string{verb, alg.String(), "selftest"}, more...)
	}
	if _, err := r.teeRun(ms, key("delete")...); err != nil && !strings.Contains(err.Error(), teeNoKey) {
		return fmt.Errorf("tee-ta: %w", err)
	}
	pub, err := r.teeBytes(ms, alg.PubLen(), key("generate")...)
	if err != nil {
		return fmt.Errorf("tee-ta: %w", err)
	}
	again, err := r.teeBytes(ms, alg.PubLen(), key("public")...)
	if err != nil {
		return fmt.Errorf("tee-ta: %w", err)
	}
	if !bytes.Equal(again, pub) {
		return fmt.Errorf("tee-ta: the public key read back (%x) is not the one generated (%x)", again, pub)
	}
	nonce := make([]byte, 16)
	rand.Read(nonce)
	msg := []byte("kario-tee-selftest|" + alg.String() + "|" + hex.EncodeToString(nonce))
	sig, err := r.teeBytes(ms, ta.SigLen, key("sign", hex.EncodeToString(msg))...)
	if err != nil {
		return fmt.Errorf("tee-ta: %w", err)
	}
	if err := ta.Verify(alg, pub, msg, sig); err != nil {
		return fmt.Errorf("tee-ta: the TA's signature, checked in the REE: %w", err)
	}
	if ta.Verify(alg, pub, append(msg, '!'), sig) == nil {
		return errors.New("tee-ta: the TA's signature verifies another message too")
	}
	if _, err := r.teeRun(ms, key("delete")...); err != nil {
		return fmt.Errorf("tee-ta: %w", err)
	}
	if _, err := r.teeRun(ms, key("public")...); err == nil || !strings.Contains(err.Error(), teeNoKey) {
		return fmt.Errorf("tee-ta: the key is still there after delete (%v)", err)
	}
	fmt.Fprintf(r.Out, "PHONE-TEE %v: protocol %d.%d, algorithms %#x; a %d-byte public key, the same in a new session; a %d-byte signature verified in the REE; deleted\n",
		alg, proto>>16, proto&0xffff, algs, len(pub), len(sig))
	return nil
}

const keystoredSvc = "phone-keystored"

// keystoreTEEStep is the step keystore-tee [ms]: the run's phone-keystored
// keeps the Ed25519 device key in Kario's TA (docs/31 §12.7). Its
// attestation names the key phone-tee-test reads from the TA and verifies
// against the device certificate; there is no keystore/device.key, and
// the record of the TA's key is there. The TA's statement of its keys,
// which phone-keystored hands over for a nonce, verifies with that key and
// names Kario's TA, and the TA's SIGN refuses to sign one handed to it.
// The TA's DELETE refuses the device key, the same one after.
// Ended (its supervisor starts it
// again), it comes back from the record with the same key; ended with
// tee-supplicant stopped, it refuses to start (its log says why), does
// not serve and makes no software key; with tee-supplicant back, the same
// key again. ms is each wait's limit.
func (r *Runner) keystoreTEEStep(arg string) error {
	_, ms := lastNum(strings.TrimSpace(arg), 60000)
	if !r.canKillService(keystoredSvc) {
		return fmt.Errorf("keystore-tee: %s is not a service this run can end", keystoredSvc)
	}
	if err := r.teeSupplicantUp(ms); err != nil {
		return fmt.Errorf("keystore-tee: %w", err)
	}
	pub, err := r.keystoreTEEKey(ms)
	if err != nil {
		return fmt.Errorf("keystore-tee: %w", err)
	}
	if err := r.keystoreTEEStatement(ms, pub); err != nil {
		return fmt.Errorf("keystore-tee: %w", err)
	}
	switch _, err := r.teeRun(ms, "delete", "ed25519", "device"); {
	case err == nil:
		return errors.New("keystore-tee: the TA's DELETE deleted the device key")
	case !strings.Contains(err.Error(), teeDenied):
		return fmt.Errorf("keystore-tee: the TA's DELETE of the device key: %w", err)
	}
	if err := r.keystoreTEESame(ms, pub, "after the refused DELETE"); err != nil {
		return err
	}
	if err := r.keystoredAgain(ms, "device key: "+keystore.TEEReason+", as "); err != nil {
		return fmt.Errorf("keystore-tee: started again: %w", err)
	}
	if err := r.keystoreTEESame(ms, pub, "started again"); err != nil {
		return err
	}
	if _, said, err := systemctl("stop", teeSupplicant); err != nil {
		return fmt.Errorf("keystore-tee: systemctl stop %s: %v: %s", teeSupplicant, err, strings.TrimSpace(string(said)))
	}
	stopped := true
	defer func() {
		if stopped {
			systemctl("start", teeSupplicant)
		}
	}()
	if err := r.keystoredAgain(ms, keystore.NoSoftwareKey); err != nil {
		return fmt.Errorf("keystore-tee: with %s stopped: %w", teeSupplicant, err)
	}
	if err := r.C.broker.rpc(svc.Keystored, svc.KeyCSR, nil, &struct{}{}); err == nil {
		return fmt.Errorf("keystore-tee: with %s stopped phone-keystored still answers", teeSupplicant)
	}
	if err := r.keystoreTEEFiles(); err != nil {
		return fmt.Errorf("keystore-tee: with %s stopped: %w", teeSupplicant, err)
	}
	if _, said, err := systemctl("start", teeSupplicant); err != nil {
		return fmt.Errorf("keystore-tee: systemctl start %s: %v: %s", teeSupplicant, err, strings.TrimSpace(string(said)))
	}
	stopped = false
	if err := r.teeSupplicantUp(ms); err != nil {
		return fmt.Errorf("keystore-tee: %w", err)
	}
	if err := r.keystoreTEESame(ms, pub, "with "+teeSupplicant+" back"); err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "PHONE-KEYSTORE-TEE: the device key %x is the TA's, its attestation verified against the device certificate, no keystore/device.key; the TA's statement of the keys verified with it and names the TA %s, which refuses to sign one handed to it and to delete the device key; the same after phone-keystored was ended and started again; with %s stopped it refused to start (%s), did not answer and made no software key; the same key with %s back\n",
		pub, ta.UUID, teeSupplicant, keystore.NoSoftwareKey, teeSupplicant)
	return nil
}

// keystoreTEEStatement: phone-keystored's TA statement of the device keys
// for a new nonce, verified with pub (the TA's device key) and naming
// Kario's TA; and the TA's SIGN refusing that statement, so that the
// normal world cannot have one signed with a key or UUID of its choosing.
func (r *Runner) keystoreTEEStatement(ms int, pub []byte) error {
	var csr keystore.CSR
	if err := r.C.broker.rpc(svc.Keystored, svc.KeyCSR, nil, &csr); err != nil {
		return err
	}
	if b64 := base64.StdEncoding.EncodeToString(pub); csr.DevicePub != b64 {
		return fmt.Errorf("phone-keystored's request names the device key %s, the TA's is %s", csr.DevicePub, b64)
	}
	raw := make([]byte, 16)
	rand.Read(raw)
	nonce := hex.EncodeToString(raw)
	var ev *keystore.TEEEvidence
	if err := r.C.broker.rpc(svc.Keystored, svc.KeyTEEStatement, map[string]string{"nonce": nonce}, &ev); err != nil {
		return err
	}
	if ev == nil {
		return errors.New("phone-keystored offers no statement of the TA's")
	}
	if err := keystore.VerifyTEEStatement(nonce, csr, ev); err != nil {
		return err
	}
	st := keystore.TEEStatement(nonce, csr, ta.UUID)
	if _, err := r.teeRun(ms, "sign", "ed25519", "device", hex.EncodeToString(st)); err == nil || !strings.Contains(err.Error(), teeDenied) {
		return fmt.Errorf("the TA's SIGN signed a statement handed to it (%v)", err)
	}
	return nil
}

// keystoredAgain ends the run's phone-keystored, which its supervisor
// starts again, and waits up to ms for want in what the processes after it
// logged; a process that took software keys fails at once.
func (r *Runner) keystoredAgain(ms int, want string) error {
	log := filepath.Join(r.C.cfg.RunDir, keystoredSvc+".log")
	var from int64
	if st, err := os.Stat(log); err == nil {
		from = st.Size()
	}
	if err := r.KillService(keystoredSvc); err != nil {
		return err
	}
	const software = "device key: software"
	var said string
	if _, ok := r.waitFor(func(string) bool {
		if raw, err := os.ReadFile(log); err == nil && int64(len(raw)) >= from {
			said = string(raw[from:])
		}
		return strings.Contains(said, want) || strings.Contains(said, software)
	}, ms); !ok {
		return fmt.Errorf("%s did not log %q; it logged %q", keystoredSvc, want, lastLines(said, 5))
	}
	if strings.Contains(said, software) {
		return fmt.Errorf("%s took software keys: %q", keystoredSvc, lastLines(said, 5))
	}
	return nil
}

// keystoreTEEKey is phone-keystored's Ed25519 device key once it attests
// (within ms), checked: the TA's, as phone-tee-test reads it, the
// attestation verified against the device certificate, and the files.
func (r *Runner) keystoreTEEKey(ms int) ([]byte, error) {
	const app = "system.selftest"
	nonce := make([]byte, 16)
	rand.Read(nonce)
	var att ui.Attestation
	var err error
	var asked time.Time
	if _, ok := r.waitFor(func(string) bool {
		if time.Since(asked) < 250*time.Millisecond {
			return false
		}
		asked = time.Now()
		err = r.C.broker.rpc(svc.Keystored, svc.KeyAttest, map[string]string{"app": app, "nonce": hex.EncodeToString(nonce)}, &att)
		return err == nil
	}, ms); !ok {
		return nil, fmt.Errorf("phone-keystored does not attest: %w", err)
	}
	root, err := keystore.LoadRootPub(keystore.RootPubPath(r.C.cfg.StateDir))
	if err != nil {
		return nil, err
	}
	if err := keystore.VerifyAttestation(root, &att, app, hex.EncodeToString(nonce)); err != nil {
		return nil, fmt.Errorf("the attestation: %w", err)
	}
	pub, err := r.teeBytes(ms, ta.Ed25519.PubLen(), "public", "ed25519", "device")
	if err != nil {
		return nil, err
	}
	if b64 := base64.StdEncoding.EncodeToString(pub); att.DevicePub != b64 {
		return nil, fmt.Errorf("phone-keystored's device key is %s, the TA's %s", att.DevicePub, b64)
	}
	return pub, r.keystoreTEEFiles()
}

// keystoreTEEFiles: the record of the TA's key, and no software one.
func (r *Runner) keystoreTEEFiles() error {
	if _, err := os.Stat(keystore.DeviceTEEPath(r.C.cfg.StateDir)); err != nil {
		return fmt.Errorf("no record of the TA's device key: %w", err)
	}
	if _, err := os.Stat(filepath.Join(r.C.cfg.StateDir, "keystore", "device.key")); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("a software device key beside the TA's: %v", err)
	}
	return nil
}

func (r *Runner) keystoreTEESame(ms int, pub []byte, when string) error {
	again, err := r.keystoreTEEKey(ms)
	if err != nil {
		return fmt.Errorf("keystore-tee: %s: %w", when, err)
	}
	if !bytes.Equal(again, pub) {
		return fmt.Errorf("keystore-tee: %s the device key is %x, was %x", when, again, pub)
	}
	return nil
}
