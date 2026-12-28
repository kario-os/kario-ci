// phone-keystored owns device and app keys. The shell (broker) makes every
// call but one: it supplies the caller's app id, which apps cannot forge
// because it is bound to the socket the shell handed to the app process.
// phone-pushd's group has the push identity's attestation alone (callers,
// by who the kernel says opened each connection).
package keystored

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/kario-os/kario/hal/fingerprint"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	runDir := flag.String("run-dir", "/run/phone", "directory for service sockets")
	stateDir := flag.String("state-dir", "/var/lib/phone", "persistent state")
	exe, _ := os.Executable()
	sensorName := flag.String("fingerprint", "", `fingerprint sensor backend: "sim" (simulated) or "none"; by default the board's (share/phone/sku.json), simulated without one (a developer machine)`)
	cmdline := flag.String("cmdline", "/proc/cmdline", "the kernel command line with the bootloader's boot state (androidboot.verifiedbootstate, androidboot.vbmeta.digest); empty: none, the boot state is simulated")
	teeDevice := flag.String("tee", "/dev/tee0", "the TEE driver's device, through which Kario's TA, where installed, keeps the Ed25519 device key (31-lock-and-biometrics.md §12.7); empty: software keys")
	factoryGroup := flag.String("prepare-factory", "", "as root before each start, keystored running as a user of its own in this group (its unit's ExecStartPre=+): the development roots of a device the factory has not certified made in factory/, which is root's, and readable by the group (keystore.PrepareFactory); then exit")
	endInstallations := flag.Bool("end-installations", false, "as root before each start on an image with Kario's TA (phone-tee's ExecStartPre=+): the TA's records of the installations a factory reset ended, and the domain a parental PIN's reset replaced, destroyed, which root alone may (keystore.EndInstallations); then exit")
	flag.Parse()
	log.SetPrefix("phone-keystored: ")
	if *factoryGroup != "" {
		if err := prepareFactory(*stateDir, *factoryGroup); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *endInstallations {
		ended, err := keystore.EndInstallations(*stateDir, keystore.OPTEE(*teeDevice))
		if err != nil {
			log.Fatal(err)
		}
		if len(ended) > 0 {
			log.Printf("the TA destroyed the domains no longer in use (the installations a factory reset ended, a PIN's a reset replaced): %v", ended)
		}
		return
	}
	skuPath := filepath.Join(filepath.Dir(filepath.Dir(exe)), "share", "phone", "sku.json")
	board := readSKU(skuPath)
	if *sensorName == "" {
		*sensorName = board.sensor()
	}
	if err := os.MkdirAll(*runDir, 0o755); err != nil {
		log.Fatal(err)
	}
	ks, why, err := keystore.OpenSelected(*stateDir, keystore.OPTEE(*teeDevice))
	if err != nil {
		log.Fatal(err)
	}
	ks.SetLog(log.Printf)
	log.Printf("device key: %s", why)
	if r, now := ks.Remade(); now {
		log.Print(r.Said())
	}
	log.Printf("keys kept in: the Ed25519 device key %s, the SM2 one %s, the P-256 one %s, the rest %s",
		ks.DeviceLevel(""), ks.DeviceLevel(keystore.AlgSM2), ks.DeviceLevel(keystore.AlgP256), ks.LockStatus().Security)
	for _, m := range ks.Moved() {
		log.Print(m)
	}
	for _, d := range ks.Damage() {
		log.Printf("state: %s", d)
	}
	credLocked, _ := ks.Credential()
	if credLocked {
		log.Printf("credential class: locked until the first right lock-screen PIN; the apps' keys, the push keys, the payment PIN and the fingerprints answer %q until then", keystore.ErrCredentialLocked)
	}
	boot := keystore.ReadCmdline(*cmdline)
	for _, o := range boot.Odd {
		log.Printf("boot state: %s", o)
	}
	unlocked, err := ks.SetBoot(boot)
	switch {
	case err != nil:
		log.Printf("boot state: the bootloader is unlocked, the device cannot be marked unlocked: %v", err)
	case unlocked && credLocked:
		log.Printf("boot state: the bootloader is unlocked (orange): the device is unlocked, as in Settings, at the first right lock-screen PIN, every app key erased then")
	case unlocked:
		log.Printf("boot state: the bootloader is unlocked (orange): the device is unlocked, as in Settings; every app key erased")
	}
	log.Printf("boot state: %s", boot.State())
	if ks.LockStatus().Damaged {
		log.Printf("the lock-screen PIN cannot be checked: the phone stays locked; erasing it from the lock screen is the way back")
	}
	if ks.ParentStatus().Damaged {
		log.Printf("the parental PIN cannot be checked: minor mode stays on until a parent's account resets the PIN")
	}
	sensor, err := fingerprint.Open(*sensorName)
	if err != nil {
		log.Printf("fingerprint sensor %q: %v; no fingerprints", *sensorName, err)
	}
	sim, _ := sensor.(*fingerprint.Sim)
	if sensor != nil {
		if err := ks.SetSensor(sensor); err != nil {
			log.Printf("fingerprint sensor: %v", err)
		}
		if err := ks.SetSensorPlace(board.FingerprintAt); err != nil {
			log.Printf("fingerprint sensor: %v", err)
		}
		log.Printf("fingerprint sensor: %s %s", sensor.Name(), board.FingerprintAt)
	}
	log.Printf("state in %s", *stateDir)
	who := callersOf(os.Geteuid())
	log.Printf("callers: %s", who)
	sdwatch.Watch(func() { probe(ks) })
	log.Fatal(wire.ServeGated(filepath.Join(*runDir, svc.KeystoredSock), who.gate, handler(ks, sim)))
}

// prepareFactory is --prepare-factory: keystore.PrepareFactory for the
// group by its name.
func prepareFactory(stateDir, group string) error {
	g, err := user.LookupGroup(group)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return fmt.Errorf("group %s: %w", group, err)
	}
	return keystore.PrepareFactory(stateDir, gid)
}

// probe passes where the requests pass, for systemd's watchdog: the
// store's locks, each held through the calls into the TEE made under it.
func probe(ks *keystore.Store) {
	ks.LockStatus()
	ks.PayStatus()
	ks.ParentStatus()
}

// request is the parameters of keystored.sock's methods, read alike by
// the handler and by callers.gate.
type request struct {
	App, Key, Alg, Prompt, Payload, PIN, Nonce string
	Cert, Root                                 string
	CertSM2                                    string `json:"cert_sm2"`
	CertP256                                   string `json:"cert_p256"`
	Rotate, On, Asked                          bool
	P256TEE                                    bool   `json:"p256_tee"`
	BioKey                                     string `json:"bio_key"`
	Old, Token, Name, Finger, To               string
	Purpose, Data, Sealed                      string
	Challenge                                  uint64
	ID                                         int
	Signals                                    *ui.AttestSignals
}

// handler answers keystored.sock; sim is the sensor when it is simulated.
func handler(ks *keystore.Store, sim *fingerprint.Sim) wire.Handler {
	return func(method string, params json.RawMessage) (any, error) {
		var p request
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		ok := map[string]bool{"ok": true}
		switch method {
		case svc.KeyAttest:
			switch {
			case p.App == keystore.ProvisionApp:
				return ks.AttestProvision(p.Nonce, p.Alg)
			case p.Signals != nil:
				return ks.AttestWith(p.App, p.Nonce, p.Alg, *p.Signals)
			}
			return ks.Attest(p.App, p.Nonce, p.Alg)
		case svc.KeyForget:
			return ok, ks.Forget(p.App)
		case svc.KeyRename:
			moved, err := ks.Rename(p.App, p.To)
			if len(moved) > 0 {
				log.Printf("%s: keys %v moved to %s", p.App, moved, p.To)
			}
			return map[string][]string{"moved": moved}, err
		case svc.KeyCSR:
			csr, err := ks.StationCSR(p.P256TEE)
			if err != nil {
				return nil, err
			}
			return map[string]any{"device_id": csr.DeviceID, "device_pub": csr.DevicePub, "device_pub_sm2": csr.DevicePubSM2,
				"device_pub_p256": csr.DevicePubP256, "provisioned": ks.Provisioned()}, nil
		case svc.KeyInstallCert:
			return ok, ks.InstallDeviceCerts(keystore.DeviceCerts{Cert: p.Cert, CertSM2: p.CertSM2, CertP256: p.CertP256, Root: p.Root})
		case svc.KeyCheckCert:
			return ok, ks.CheckDeviceCerts(keystore.DeviceCerts{Cert: p.Cert, CertSM2: p.CertSM2, CertP256: p.CertP256, Root: p.Root})
		case svc.KeyTEEStatement:
			return ks.TEEEvidence(p.Nonce)
		case svc.KeySetUnlocked:
			return map[string]bool{"unlocked": p.On}, ks.SetUnlocked(p.On)
		case svc.KeySign:
			return ks.Sign(p.App, p.Key, p.Alg, p.Payload)
		case svc.KeyPushKey:
			if p.Rotate {
				k, err := ks.RotatePush(p.App)
				return map[string]string{"key": k}, err
			}
			k, err := ks.PushKey(p.App)
			return map[string]string{"key": k}, err
		case svc.KeyPushOpen:
			plain, err := ks.OpenPush(p.App, p.Payload)
			return map[string]string{"data": base64.StdEncoding.EncodeToString(plain)}, err
		case svc.KeySeal:
			plain, err := base64.StdEncoding.DecodeString(p.Data)
			if err != nil {
				return nil, errors.New("data: not base64")
			}
			sealed, err := ks.Seal(p.App, p.Purpose, plain)
			return map[string]string{"sealed": sealed}, err
		case svc.KeyUnseal:
			plain, err := ks.Unseal(p.App, p.Purpose, p.Sealed)
			return map[string]string{"data": base64.StdEncoding.EncodeToString(plain)}, err
		case svc.KeyConfirm:
			proof, r, err := ks.Confirm(p.App, p.Key, p.Alg, p.Prompt, p.Payload, p.PIN)
			switch {
			case errors.Is(err, keystore.ErrWrongPIN):
				return nil, fmt.Errorf("wrong_pin:%d", r.Left)
			case errors.Is(err, keystore.ErrPINWait):
				log.Printf("payment PIN wrong (%d in a row): next try in %d ms", r.Failures, r.WaitMS)
				return nil, fmt.Errorf("pin_wait:%d", r.WaitMS)
			}
			if err == nil && p.BioKey != "" {
				// The payment PIN just confirmed: the biometric key may be
				// made (again) now, and only now.
				if berr := ks.EnsureBioKey(p.App, p.BioKey, p.Alg); berr != nil {
					log.Printf("%s: biometric key %s: %v", p.App, p.BioKey, berr)
				}
			}
			return proof, err
		case keystore.MethodConfirmBio:
			return ks.ConfirmBio(p.App, p.Key, p.Alg, p.Prompt, p.Payload, p.Token)
		case keystore.MethodPayStatus:
			return ks.PayStatus(), nil
		case keystore.MethodPaySetPIN:
			r, err := ks.SetPayPIN(p.Old, p.PIN)
			if r.OK {
				log.Printf("payment PIN changed; fingerprint payment keys voided")
			}
			return r, err
		case keystore.MethodLockStatus:
			return ks.LockStatus(), nil
		case keystore.MethodLockSetPIN:
			r, err := ks.SetLockPIN(p.Old, p.PIN)
			if r.OK {
				log.Printf("lock-screen PIN set")
			}
			return r, err
		case keystore.MethodLockClearPIN:
			r, err := ks.ClearLockPIN(p.Old)
			if r.OK {
				log.Printf("lock-screen PIN removed, and the fingerprints with it")
			}
			return r, err
		case keystore.MethodLockVerify:
			r, err := ks.VerifyLockPIN(p.PIN, p.Challenge)
			if err == nil && !r.OK {
				log.Printf("lock-screen PIN wrong (%d in a row)", r.Failures)
			}
			return r, err
		case keystore.MethodParentStatus:
			return ks.ParentStatus(), nil
		case keystore.MethodParentSetPIN:
			r, err := ks.SetParentPIN(p.Old, p.PIN)
			if r.OK {
				log.Printf("parental PIN set")
			}
			return r, err
		case keystore.MethodParentClearPIN:
			r, err := ks.ClearParentPIN(p.Old)
			if r.OK {
				log.Printf("parental PIN removed")
			}
			return r, err
		case keystore.MethodParentVerify:
			r, err := ks.VerifyParentPIN(p.PIN)
			if err == nil && !r.OK {
				log.Printf("parental PIN wrong (%d in a row)", r.Failures)
			}
			return r, err
		case keystore.MethodParentResetPIN:
			r, err := ks.ResetParentPIN(p.PIN)
			if r.OK {
				log.Printf("parental PIN reset through the parent's account")
			}
			return r, err
		case keystore.MethodFPChallenge:
			c, err := ks.EnrollChallenge()
			return map[string]uint64{"challenge": c}, err
		case keystore.MethodFPEnroll:
			steps, err := ks.EnrollBegin(p.Token, p.Name)
			return map[string]int{"steps": steps}, err
		case keystore.MethodFPEnrollNext:
			st, err := ks.EnrollNext(context.Background())
			if st.Finger != nil {
				log.Printf("fingerprint %d enrolled", st.Finger.ID)
			}
			return st, err
		case keystore.MethodFPAuth:
			r, err := ks.Authenticate(context.Background(), p.App, p.Key)
			if r.Disabled {
				log.Printf("fingerprints off until the PIN: %d failed matches", r.Failures)
			}
			return r, err
		case keystore.MethodFPCancel:
			ks.CancelSensor()
			return ok, nil
		case keystore.MethodFPRename:
			return ok, ks.RenameFinger(p.ID, p.Name)
		case keystore.MethodFPRemove:
			err := ks.RemoveFinger(p.Token, p.ID)
			if err == nil {
				log.Printf("fingerprint %d removed", p.ID)
			}
			return ok, err
		case keystore.MethodSecretSeal:
			plain, err := base64.StdEncoding.DecodeString(p.Data)
			if err != nil {
				return nil, err
			}
			sealed, err := ks.SealSecret(p.Purpose, plain)
			return map[string]string{"sealed": sealed}, err
		case keystore.MethodSecretOpen:
			plain, err := ks.OpenSecret(p.Purpose, p.Sealed)
			return map[string]string{"data": base64.StdEncoding.EncodeToString(plain)}, err
		case keystore.MethodFPSimTouch:
			if sim == nil {
				return nil, errors.New("the fingerprint sensor is not simulated")
			}
			if p.Asked {
				return map[string]bool{"read": sim.TouchAsked(p.Finger)}, nil
			}
			return map[string]bool{"read": sim.Touch(p.Finger)}, nil
		case keystore.MethodFPSimPlace:
			if sim == nil {
				return nil, errors.New("the fingerprint sensor is not simulated")
			}
			return ok, ks.SetSensorPlace(p.Name)
		}
		return nil, fmt.Errorf("unknown method %q", method)
	}
}

// skuSensor is what sku.json says of the fingerprint sensor: the board's
// backend, and where the keypad has it (FingerprintAt).
type skuSensor struct {
	missing, bad  bool
	Fingerprint   string `json:"fingerprint"`
	FingerprintAt string `json:"fingerprint_at"`
}

func readSKU(path string) skuSensor {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return skuSensor{missing: true}
	}
	var s skuSensor
	if err != nil || json.Unmarshal(raw, &s) != nil {
		return skuSensor{bad: true}
	}
	return s
}

// sensor is the fingerprint backend the board names: a phone has no sensor
// until its driver exists (most need the vendor's TEE), the emulator a
// simulated one; no sku.json is a developer machine.
func (s skuSensor) sensor() string {
	switch {
	case s.missing:
		return "sim"
	case s.bad || s.Fingerprint == "":
		return "none"
	}
	return s.Fingerprint
}
