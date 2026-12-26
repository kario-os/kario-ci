package shell

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wipe"
	"github.com/kario-os/kario/wire"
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

// How phone-tee-test words the TA's refusal of a session: a user neither
// root nor phone-keystored.
const teeRefused = "open session: TEEC error 0xffff0001 (origin 4)"

// teeClient, teeDevice, teeTADir, teeExec and teeExecAs: tests point them
// elsewhere.
var (
	teeClient = "/usr/bin/phone-tee-test"
	teeDevice = "/dev/tee0"
	teeTADir  = "/lib/optee_armtz"
	teeExec   = func(ctx context.Context, args ...string) (out, said []byte, err error) {
		return teeExecAs(ctx, nil, args...)
	}
	// teeExecAs runs phone-tee-test as cred's user (nil: the Shell's).
	teeExecAs = func(ctx context.Context, cred *syscall.Credential, args ...string) (out, said []byte, err error) {
		var e bytes.Buffer
		cmd := exec.CommandContext(ctx, teeClient, args...)
		cmd.Stderr = &e
		if cred != nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
		}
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
	return r.teeRunAs(ms, nil, args...)
}

// teeRunAs is teeRun as cred's user.
func (r *Runner) teeRunAs(ms int, cred *syscall.Credential, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(ms*max(1, r.Scale))*time.Millisecond)
	defer cancel()
	var out, said []byte
	var err error
	if cred == nil {
		out, said, err = teeExec(ctx, args...)
	} else {
		out, said, err = teeExecAs(ctx, cred, args...)
	}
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

// The tee-clients step's users: the TEE driver's clients' group
// (optee-client's udev rule gives it /dev/tee0), a user in it neither
// root nor phone-keystored (nobody), and the system's phone-keystored;
// teeLookup is a user's or a group's number by its name. Tests point them
// elsewhere.
var (
	teeClientGroup   = "teeclnt"
	teeStranger      = uint32(65534)
	teeKeystoredUnit = keystoredSvc + ".service"
	teeKeystoredSock = filepath.Join("/run/phone", svc.KeystoredSock)
	teeLookup        = func(name string, group bool) (uint32, error) {
		id := ""
		if group {
			g, err := user.LookupGroup(name)
			if err != nil {
				return 0, err
			}
			id = g.Gid
		} else {
			u, err := user.Lookup(name)
			if err != nil {
				return 0, err
			}
			id = u.Uid
		}
		n, err := strconv.ParseUint(id, 10, 32)
		return uint32(n), err
	}
)

// teeClientsStep is the step tee-clients [ms]: Kario's TA answers root and
// phone-keystored's user alone (docs/31 §12.7). phone-tee-test, run as a
// user in the TEE driver's clients' group that is neither, is refused its
// session by the TA; as phone-keystored's user in that group it is
// answered, but refused DELETE, which is root's alone (ta.RootOnly); as
// root it is answered. The system's phone-keystored.service, its own user
// in that group (phone-tee's drop-in), hands over the TA's statement v1 of
// its keys, which verifies with the device key phone-tee-test reads from
// the TA and names the P-256 device key it reads there. ms is each
// command's limit.
func (r *Runner) teeClientsStep(arg string) error {
	ms := onlyNum(arg, 60000)
	fail := func(f string, a ...any) error { return fmt.Errorf("tee-clients: "+f, a...) }
	if err := r.teeSupplicantUp(ms); err != nil {
		return fail("%w", err)
	}
	group, err := teeLookup(teeClientGroup, true)
	if err != nil {
		return fail("the group %s: %w", teeClientGroup, err)
	}
	ks, err := teeLookup(keystoredSvc, false)
	if err != nil {
		return fail("the user %s: %w", keystoredSvc, err)
	}
	as := func(uid uint32) *syscall.Credential {
		return &syscall.Credential{Uid: uid, Gid: uid, Groups: []uint32{group}}
	}
	switch line, err := r.teeRunAs(ms, as(teeStranger), "version"); {
	case err == nil:
		return fail("the TA answered uid %d, in %s, neither root nor %s: %s", teeStranger, teeClientGroup, keystoredSvc, line)
	case !strings.Contains(err.Error(), teeRefused):
		return fail("uid %d, in %s: %w; not the TA refusing its session", teeStranger, teeClientGroup, err)
	}
	if line, err := r.teeRunAs(ms, as(ks), "version"); err != nil || !strings.HasPrefix(line, "protocol ") {
		return fail("as %s (uid %d, in %s): %q %v", keystoredSvc, ks, teeClientGroup, line, err)
	}
	switch _, err := r.teeRunAs(ms, as(ks), "delete", "p256", "selftest"); {
	case err == nil:
		return fail("the TA's DELETE answered %s", keystoredSvc)
	case !strings.Contains(err.Error(), "delete: "+teeDenied):
		return fail("%s's DELETE: %w; not refused", keystoredSvc, err)
	}
	if _, err := r.teeRun(ms, "version"); err != nil {
		return fail("as root: %w", err)
	}
	pub, err := r.teeBytes(ms, ta.Ed25519.PubLen(), "public", "ed25519", "device")
	if err != nil {
		return fail("%w", err)
	}
	pubP256, err := r.teeBytes(ms, ta.P256.PubLen(), "public", "p256", "device")
	if err != nil {
		return fail("%w", err)
	}
	if err := r.systemKeystoredTEE(ms, pub, pubP256, ks, group); err != nil {
		return fail("%s: %w", teeKeystoredUnit, err)
	}
	fmt.Fprintf(r.Out, "PHONE-TEE-CLIENTS: uid %d in %s refused its session by the TA; %s (uid %d) answered, refused DELETE (root's alone); root answered; %s, uid %d in %s, handed over the TA's statement v1 of the device key %x and the P-256 device key %x, verified\n",
		teeStranger, teeClientGroup, keystoredSvc, ks, teeKeystoredUnit, ks, teeClientGroup, pub, pubP256)
	return nil
}

// systemKeystoredTEE: the system's phone-keystored (its socket starts it)
// hands over the TA's statement of its keys for a new nonce, v1 covering
// the P-256 chain (teeStatementV1), verified with pub, the TA's device
// key; its request names pub and pubP256, the TA's P-256 device key. Its
// process runs as uid ks, in group.
func (r *Runner) systemKeystoredTEE(ms int, pub, pubP256 []byte, ks, group uint32) error {
	limit := time.Duration(ms*max(1, r.Scale)) * time.Millisecond
	cl, err := wire.Dial(teeKeystoredSock)
	if err != nil {
		return err
	}
	defer cl.Close()
	var csr keystore.CSR
	if err := cl.CallTimeout(svc.KeyCSR, nil, &csr, limit); err != nil {
		return err
	}
	if b64 := base64.StdEncoding.EncodeToString(pub); csr.DevicePub != b64 {
		return fmt.Errorf("its request names the device key %s, the TA's is %s (%s)", csr.DevicePub, b64, keystoredSaid())
	}
	if b64 := base64.StdEncoding.EncodeToString(pubP256); csr.DevicePubP256 != b64 {
		return fmt.Errorf("its request names the P-256 device key %s, the TA's is %s (%s)", csr.DevicePubP256, b64, keystoredSaid())
	}
	raw := make([]byte, 16)
	rand.Read(raw)
	nonce := hex.EncodeToString(raw)
	var ev *keystore.TEEEvidence
	if err := cl.CallTimeout(svc.KeyTEEStatement, map[string]string{"nonce": nonce}, &ev, limit); err != nil {
		return err
	}
	if ev == nil {
		return errors.New("it offers no statement of the TA's")
	}
	if err := teeStatementV1(nonce, csr, ev); err != nil {
		return err
	}
	pid, err := unitPID(teeKeystoredUnit)
	if err != nil {
		return err
	}
	status, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "status"))
	if err != nil {
		return err
	}
	var uids, groups []string
	for _, l := range strings.Split(string(status), "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok && k == "Uid" {
			uids = strings.Fields(v)
		} else if ok && k == "Groups" {
			groups = strings.Fields(v)
		}
	}
	if len(uids) < 2 || uids[1] != strconv.FormatUint(uint64(ks), 10) {
		return fmt.Errorf("process %d runs as uid %v, not %s's %d", pid, uids, keystoredSvc, ks)
	}
	if !slices.Contains(groups, strconv.FormatUint(uint64(group), 10)) {
		return fmt.Errorf("process %d is in the groups %v, not in %s (%d)", pid, groups, teeClientGroup, group)
	}
	return nil
}

// keystoredSaid is what the system's phone-keystored last logged this boot
// of the backend it took (programs/keystored: "device key: <why>").
func keystoredSaid() string {
	out, err := unitJournal(teeKeystoredUnit)
	if err != nil {
		return "no journal: " + err.Error()
	}
	said := "it logged no device key"
	for _, l := range journalLines(out) {
		if i := strings.Index(l.msg, "device key: "); i >= 0 {
			said = l.msg[i:]
		}
	}
	return said
}

// teeData is Kario's TA's data keys as the tee-data step reaches them:
// ta.Client, the session phone-datakeys has.
type teeData interface {
	Version() (protocol, algs uint32, err error)
	PublicKey(a ta.Alg, key uint32) ([]byte, error)
	keystore.DataTA
	keystore.PINTA
	keystore.PINForgetTA
	Close() error
}

// teeDial opens a session with Kario's TA (tests point it elsewhere).
var teeDial = func(device string, limit time.Duration) (teeData, error) {
	c, err := ta.Dial(device, limit)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// teeDataClass is the class of the tee-data step's wraps: a label no data
// class has, so the step never reaches a phone's keys. The TA keeps the
// last wrap a run made, which the next run retires.
var teeDataClass = append([]byte("kario-selftest\x00"), bytes.Repeat([]byte{0x5e}, 32)...)

// teeDataStep is the step tee-data [ms]: Kario's TA's data keys (docs/43
// §11.5) through the client phone-datakeys uses. A key made in the TA
// under no PIN (the wraps a run cut off left retired first) unwraps to
// one its identifier names; rewrapped under a PIN it unwraps under that
// PIN to the same key, not under another, not as another class's, not
// changed; a retire keeping a wrap that is not there destroys nothing,
// one keeping the new wrap destroys the old one's secret in the TA, after
// which the old wrap does not open, in a new session neither, and the new
// one does. ms is each command's limit.
func (r *Runner) teeDataStep(arg string) error {
	ms := onlyNum(arg, 60000)
	if err := r.teeSupplicantUp(ms); err != nil {
		return fmt.Errorf("tee-data: %w", err)
	}
	limit := time.Duration(ms*max(1, r.Scale)) * time.Millisecond
	c, err := teeDial(teeDevice, limit)
	if err != nil {
		return fmt.Errorf("tee-data: %w", err)
	}
	defer func() {
		if c != nil {
			c.Close()
		}
	}()
	fail := func(f string, a ...any) error { return fmt.Errorf("tee-data: "+f, a...) }
	proto, _, err := c.Version()
	switch {
	case err != nil:
		return fail("VERSION: %w", err)
	case proto>>16 != ta.Protocol>>16 || proto&0xffff < ta.Protocol&0xffff:
		return fail("the TA speaks protocol %d.%d, its data keys are %d.%d's", proto>>16, proto&0xffff, ta.Protocol>>16, ta.Protocol&0xffff)
	}
	class := teeDataClass
	head := make([]byte, ta.DataHeadLen)
	head[0] = ta.DataVersion
	open, id, err := c.DataNew(class, head, nil)
	if err != nil {
		return fail("DATA_NEW: %w", err)
	}
	if err := c.DataRetire(class, open[ta.DataWrapAt:ta.DataHeadLen]); err != nil {
		return fail("DATA_RETIRE of the wraps before: %w", err)
	}
	key, err := c.DataUnwrap(class, open, nil)
	if err != nil {
		return fail("DATA_UNWRAP: %w", err)
	}
	defer clear(key)
	if len(key) != ta.DataKeyLen || datacrypt.KeyIdentifier(key) != id {
		return fail("the key unwrapped (%d bytes) is not the one DATA_NEW named %x", len(key), id)
	}
	same := func(blob, pin []byte) error {
		again, err := c.DataUnwrap(class, blob, pin)
		defer clear(again)
		if err == nil && !bytes.Equal(again, key) {
			err = errors.New("another key")
		}
		return err
	}
	pinHead := bytes.Clone(head)
	pinHead[1] = ta.DataFlagPIN
	rand.Read(pinHead[2:18])
	binary.BigEndian.PutUint32(pinHead[18:22], 1000)
	pin, other := make([]byte, ta.DataPINLen), make([]byte, ta.DataPINLen)
	rand.Read(pin)
	rand.Read(other)
	pinned, err := c.DataRewrap(class, pinHead, open, nil, pin)
	if err != nil {
		return fail("DATA_REWRAP: %w", err)
	}
	if err := same(pinned, pin); err != nil {
		return fail("the key rewrapped under a PIN: %w", err)
	}
	if _, err := c.DataUnwrap(class, pinned, other); !ta.IsResult(err, ta.ResultMACInvalid) {
		return fail("under another PIN: %v, not MAC_INVALID", err)
	}
	otherClass := append([]byte("kario-selftest\x00"), bytes.Repeat([]byte{0xe5}, 32)...)
	if _, err := c.DataUnwrap(otherClass, pinned, pin); !ta.IsResult(err, ta.ResultItemNotFound) {
		return fail("as another class's: %v, not ITEM_NOT_FOUND", err)
	}
	changed := bytes.Clone(pinned)
	changed[len(changed)-1] ^= 1
	if _, err := c.DataUnwrap(class, changed, pin); !ta.IsResult(err, ta.ResultMACInvalid) {
		return fail("changed: %v, not MAC_INVALID", err)
	}
	missing := make([]byte, ta.DataWrapLen)
	rand.Read(missing)
	if err := c.DataRetire(class, missing); !ta.IsResult(err, ta.ResultItemNotFound) {
		return fail("DATA_RETIRE keeping a wrap that is not there: %v, not ITEM_NOT_FOUND", err)
	}
	if err := same(open, nil); err != nil {
		return fail("after a retire keeping a wrap that is not there: %w", err)
	}
	if err := c.DataRetire(class, pinned[ta.DataWrapAt:ta.DataHeadLen]); err != nil {
		return fail("DATA_RETIRE: %w", err)
	}
	if _, err := c.DataUnwrap(class, open, nil); !ta.IsResult(err, ta.ResultItemNotFound) {
		return fail("the retired wrap: %v, not ITEM_NOT_FOUND", err)
	}
	c.Close()
	if c, err = teeDial(teeDevice, limit); err != nil {
		return fail("a new session: %w", err)
	}
	if _, err := c.DataUnwrap(class, open, nil); !ta.IsResult(err, ta.ResultItemNotFound) {
		return fail("the retired wrap, in a new session: %v, not ITEM_NOT_FOUND", err)
	}
	if err := same(pinned, pin); err != nil {
		return fail("the kept wrap, in a new session: %w", err)
	}
	fmt.Fprintf(r.Out, "PHONE-TEE-DATA: protocol %d.%d; a %d-byte key made in the TA, unwrapped under its identifier %x; rewrapped under a PIN, it unwraps under that PIN only (another: MAC_INVALID), not as another class's (ITEM_NOT_FOUND), not changed (MAC_INVALID); a retire keeping a wrap that is not there refused, nothing destroyed; the old wrap retired, it does not open (ITEM_NOT_FOUND), in a new session neither, the kept one does\n",
		proto>>16, proto&0xffff, len(key), id)
	return nil
}

// teeREEFS is OP-TEE's REE FS, where tee-supplicant keeps what a TA stores
// in TEE_STORAGE_PRIVATE (tee-supplicant@'s StateDirectory=tee): on a
// phone, on the data partition a factory reset makes anew. teeStore is
// the TEE phone-datakeys opens the phone's state directory with. Tests
// point them elsewhere.
var (
	teeREEFS = "/var/lib/tee"
	teeStore = keystore.OPTEE
)

// teeResetClass is the class of the tee-reset step's wrap: a label no data
// class has.
var teeResetClass = append([]byte("kario-selftest-rpmb\x00"), bytes.Repeat([]byte{0x7e}, 32)...)

// teeResetStep is the step tee-reset [ms]: Kario's TA keeps its objects in
// the TEE's RPMB storage, which a factory reset does not reach, and a
// factory reset ends the TA's data keys of the installation it wiped
// (docs/43 §11.5). tee-supplicant stopped, OP-TEE's REE FS moved aside (a
// data partition made anew) and tee-supplicant started again: the TA
// answers, its device key is the one before, and a wrap made before
// opens; the REE FS is put back after. Then a state directory of the
// step's own, opened as phone-datakeys opens the phone's (the TEE
// backend, both classes' keys made in the TA), reset as every factory
// reset is (wipe.Request, then wipe.Boot at the next boot) and opened
// again: the keys of before open no more in the TA (ITEM_NOT_FOUND), the
// new ones do, and the record names the new installation's classes
// alone. Every class the step made is destroyed in the TA at its end. ms
// is each wait's limit.
func (r *Runner) teeResetStep(arg string) error {
	ms := onlyNum(arg, 60000)
	fail := func(f string, a ...any) error { return fmt.Errorf("tee-reset: "+f, a...) }
	if err := r.teeSupplicantUp(ms); err != nil {
		return fail("%w", err)
	}
	limit := time.Duration(ms*max(1, r.Scale)) * time.Millisecond
	c, err := teeDial(teeDevice, limit)
	if err != nil {
		return fail("%w", err)
	}
	var made [][]byte
	defer func() {
		if c == nil {
			if c, err = teeDial(teeDevice, limit); err != nil {
				return
			}
		}
		for _, dom := range made {
			c.DataDestroy(dom)
		}
		c.Close()
	}()
	proto, _, err := c.Version()
	switch {
	case err != nil:
		return fail("VERSION: %w", err)
	case proto>>16 != ta.Protocol>>16 || proto&0xffff < ta.Protocol&0xffff:
		return fail("the TA speaks protocol %d.%d, its storage in RPMB is %d.%d's", proto>>16, proto&0xffff, ta.Protocol>>16, ta.Protocol&0xffff)
	}
	pub, err := c.PublicKey(ta.Ed25519, ta.KeyDevice)
	if err != nil {
		return fail("the device key: %w", err)
	}
	head := make([]byte, ta.DataHeadLen)
	head[0] = ta.DataVersion
	made = append(made, ta.DataDomain(teeResetClass))
	blob, _, err := c.DataNew(teeResetClass, head, nil)
	if err != nil {
		return fail("DATA_NEW: %w", err)
	}
	c.Close()
	c = nil
	back, err := r.teeWithoutREEFS(ms)
	if err != nil {
		return fail("%w", err)
	}
	checked := func() error {
		s, err := teeDial(teeDevice, limit)
		if err != nil {
			return fmt.Errorf("a session: %w", err)
		}
		defer s.Close()
		again, err := s.PublicKey(ta.Ed25519, ta.KeyDevice)
		switch {
		case err != nil:
			return fmt.Errorf("the device key: %w", err)
		case !bytes.Equal(again, pub):
			return fmt.Errorf("another device key %x, not %x", again, pub)
		}
		key, err := s.DataUnwrap(teeResetClass, blob, nil)
		clear(key)
		if err != nil {
			return fmt.Errorf("the wrap made before: %w", err)
		}
		return nil
	}()
	if err := back(); err != nil {
		return fail("putting %s back: %w", teeREEFS, err)
	}
	if checked != nil {
		return fail("with %s made anew: %w", teeREEFS, checked)
	}
	if c, err = teeDial(teeDevice, limit); err != nil {
		return fail("%w", err)
	}
	old, now, err := r.teeResetState(c, &made)
	if err != nil {
		return fail("%w", err)
	}
	fmt.Fprintf(r.Out, "PHONE-TEE-RESET: protocol %d.%d; with %s made anew the TA answered, its device key %x the same, a wrap made before opened; a state directory's de and ce keys made in the TA, then a factory reset: the old ones (domains %s) do not open (ITEM_NOT_FOUND), the new ones (%s) do, the record names those alone\n",
		proto>>16, proto&0xffff, teeREEFS, pub, strings.Join(old, " "), strings.Join(now, " "))
	return nil
}

// teeWithoutREEFS stops tee-supplicant, moves OP-TEE's REE FS aside and
// starts tee-supplicant again on none, as after a factory reset; back
// puts them as they were. A REE FS a run cut short left aside is not
// touched: the step fails until someone puts it back.
func (r *Runner) teeWithoutREEFS(ms int) (back func() error, err error) {
	aside := teeREEFS + ".selftest"
	ctl := func(verb string) error {
		if _, said, err := systemctl(verb, teeSupplicant); err != nil {
			return fmt.Errorf("systemctl %s %s: %v: %s", verb, teeSupplicant, err, strings.TrimSpace(string(said)))
		}
		return nil
	}
	if _, err := os.Lstat(aside); !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is there (a run cut short?): put it back as %s by hand (%v)", aside, teeREEFS, err)
	}
	if err := ctl("stop"); err != nil {
		return nil, err
	}
	moved := false
	back = func() error {
		err := ctl("stop")
		if moved && err == nil {
			if err = os.RemoveAll(teeREEFS); err == nil {
				err = os.Rename(aside, teeREEFS)
			}
		}
		if e := ctl("start"); err == nil {
			err = e
		}
		if err == nil {
			err = r.teeSupplicantUp(ms)
		}
		return err
	}
	if err := os.Rename(teeREEFS, aside); err != nil {
		back()
		return nil, err
	}
	moved = true
	if err := ctl("start"); err != nil {
		back()
		return nil, err
	}
	if err := r.teeSupplicantUp(ms); err != nil {
		back()
		return nil, err
	}
	return back, nil
}

// teeResetState makes a state directory's keys in the TA, resets it as a
// factory reset does and opens it again, checking the TA through c; every
// domain it makes is added to made. It returns the old and the new
// installation's domains.
func (r *Runner) teeResetState(c teeData, made *[][]byte) (old, now []string, err error) {
	tmp, err := os.MkdirTemp("", "tee-reset")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(tmp)
	state, persist := filepath.Join(tmp, "phone"), filepath.Join(tmp, "slots")
	type installed struct {
		classes, blobs [][]byte
		doms           []string
	}
	install := func() (installed, error) {
		var in installed
		t := teeStore(teeDevice)
		t.Required = true
		be, why, err := keystore.SelectBackend(state, t)
		if err != nil {
			return in, err
		}
		if cl, ok := be.(io.Closer); ok {
			defer cl.Close()
		}
		if be.DeviceLevel("") != ui.SecurityTEE {
			return in, fmt.Errorf("not the TEE backend: %s", why)
		}
		dk, err := keystore.OpenDataKeys(state, be)
		if err != nil {
			return in, err
		}
		for _, cl := range []string{datacrypt.DE, datacrypt.CE} {
			class, err := keystore.TEEDataClass(state, cl)
			if err != nil {
				return in, err
			}
			*made = append(*made, ta.DataDomain(class))
			if _, err := dk.Ensure(cl); err != nil {
				return in, fmt.Errorf("the %s key: %w", cl, err)
			}
			var k keystore.DataKey
			if _, err := statefile.ReadJSON(filepath.Join(keystore.DataKeysDir(state), cl+".json"), &k); err != nil {
				return in, err
			}
			blob, err := base64.StdEncoding.DecodeString(k.Blob)
			if err != nil {
				return in, fmt.Errorf("the %s key's blob: %w", cl, err)
			}
			in.classes, in.blobs = append(in.classes, class), append(in.blobs, blob)
			in.doms = append(in.doms, hex.EncodeToString(ta.DataDomain(class)))
		}
		return in, nil
	}
	opens := func(in installed) error {
		for i, class := range in.classes {
			key, err := c.DataUnwrap(class, in.blobs[i], nil)
			clear(key)
			if err != nil {
				return fmt.Errorf("domain %s: %w", in.doms[i], err)
			}
		}
		return nil
	}
	before, err := install()
	if err != nil {
		return nil, nil, fmt.Errorf("a new state directory: %w", err)
	}
	if err := opens(before); err != nil {
		return nil, nil, fmt.Errorf("its keys before the reset: %w", err)
	}
	if err := wipe.Request(persist, "selftest"); err != nil {
		return nil, nil, err
	}
	if _, err := wipe.Boot(state, persist); err != nil {
		return nil, nil, fmt.Errorf("the factory reset: %w", err)
	}
	after, err := install()
	if err != nil {
		return nil, nil, fmt.Errorf("after the factory reset: %w", err)
	}
	for i, class := range before.classes {
		if _, err := c.DataUnwrap(class, before.blobs[i], nil); !ta.IsResult(err, ta.ResultItemNotFound) {
			return nil, nil, fmt.Errorf("a key of before the factory reset (domain %s): %v, not ITEM_NOT_FOUND", before.doms[i], err)
		}
	}
	if err := opens(after); err != nil {
		return nil, nil, fmt.Errorf("the keys after the factory reset: %w", err)
	}
	var rec struct {
		Data []string `json:"data"`
	}
	if _, err := statefile.ReadJSON(keystore.DeviceTEEPath(state), &rec); err != nil {
		return nil, nil, err
	}
	if got, want := slices.Sorted(slices.Values(rec.Data)), slices.Sorted(slices.Values(after.doms)); !slices.Equal(got, want) {
		return nil, nil, fmt.Errorf("%s records the domains %v, not %v", keystore.DeviceTEEPath(state), rec.Data, after.doms)
	}
	return before.doms, after.doms, nil
}

// teePINClass and teePINKeyClass are the classes of the tee-pin step's
// PIN and of its key under a PIN: labels no PIN or data class has, so the
// step never counts a phone's tries. Two, as the TA keeps a verifier and
// keys under a PIN in domains apart (protocol 1.6).
var (
	teePINClass    = append([]byte("kario-selftest-pin\x00"), bytes.Repeat([]byte{0x9e}, 32)...)
	teePINKeyClass = append([]byte("kario-selftest-pin\x00"), bytes.Repeat([]byte{0xe9}, 32)...)
)

// teeSleep waits out the TA's wait (tests move the fake TA's time).
var teeSleep = time.Sleep

// teeWaitSlack is how much of a wait may have passed between a wrong PIN
// and the TA's answer about it: PIN_TRIES answers what is left.
const teeWaitSlack = 3 * time.Second

// teeCounted is nil for a PIN command's answer (PIN_CHECK's, PIN_TRIES')
// of i wrong tries in a row and ta.PINWaits' wait after them, or what is
// left of it (teeWaitSlack).
func teeCounted(i int) func(n int, wait time.Duration, err error) error {
	return func(n int, wait time.Duration, err error) error {
		if full := ta.PINDelay(i); err == nil && (n != i || wait > full || wait <= full-teeWaitSlack) {
			err = fmt.Errorf("the TA counts %d, a wait of %v, not %d and %v", n, wait, i, full)
		}
		return err
	}
}

// teePINStep is the step tee-pin [ms]: Kario's TA checks a PIN and counts
// its wrong tries in RPMB (protocol 1.4, docs/43 §11.5). A PIN of the
// step's own class enrolled in the TA, a key made there under it in a
// class of its own (what a run cut short left destroyed first): five
// wrong PINs at each, through PIN_CHECK and through the key's
// DATA_UNWRAP, each counted, the fifth starting the first of
// ta.PINWaits' waits; during them the TA refuses the right PIN through
// either command and counts no wrong one; with tee-supplicant stopped,
// OP-TEE's REE FS moved aside (a data partition made anew) and
// tee-supplicant started again, a new session (the TA loaded anew) finds
// the counts and the waits and is refused the right PIN; the REE FS put
// back, after the waits the right PIN checks right, unwraps the key and
// clears the counts. The classes are destroyed at the end, the PIN with
// them. ms is each command's limit.
func (r *Runner) teePINStep(arg string) error {
	ms := onlyNum(arg, 60000)
	fail := func(f string, a ...any) error { return fmt.Errorf("tee-pin: "+f, a...) }
	if err := r.teeSupplicantUp(ms); err != nil {
		return fail("%w", err)
	}
	limit := time.Duration(ms*max(1, r.Scale)) * time.Millisecond
	c, err := teeDial(teeDevice, limit)
	if err != nil {
		return fail("%w", err)
	}
	class, keys := teePINClass, teePINKeyClass
	destroy := func(c teeData) error {
		return errors.Join(c.DataDestroy(ta.DataDomain(class)), c.DataDestroy(ta.DataDomain(keys)))
	}
	defer func() {
		if c == nil {
			if c, err = teeDial(teeDevice, limit); err != nil {
				return
			}
		}
		destroy(c)
		c.Close()
	}()
	proto, _, err := c.Version()
	switch {
	case err != nil:
		return fail("VERSION: %w", err)
	case proto>>16 != ta.PINProtocol>>16 || proto&0xffff < ta.PINProtocol&0xffff:
		return fail("the TA speaks protocol %d.%d, its PINs are %d.%d's", proto>>16, proto&0xffff, ta.PINProtocol>>16, ta.PINProtocol&0xffff)
	}
	if err := destroy(c); err != nil {
		return fail("DATA_DESTROY of what a run before left: %w", err)
	}
	pin, other := make([]byte, ta.DataPINLen), make([]byte, ta.DataPINLen)
	rand.Read(pin)
	rand.Read(other)
	if err := c.PINEnroll(class, pin); err != nil {
		return fail("PIN_ENROLL: %w", err)
	}
	head := make([]byte, ta.DataHeadLen)
	head[0], head[1] = ta.DataVersion, ta.DataFlagPIN
	rand.Read(head[2:18])
	binary.BigEndian.PutUint32(head[18:22], 1000)
	blob, id, err := c.DataNew(keys, head, pin)
	if err != nil {
		return fail("DATA_NEW: %w", err)
	}
	const wrong = 5
	full := ta.PINDelay(wrong)
	for i := 1; i <= wrong; i++ {
		if _, err := c.DataUnwrap(keys, blob, other); !ta.IsResult(err, ta.ResultMACInvalid) {
			return fail("wrong PIN %d through DATA_UNWRAP: %v, not MAC_INVALID", i, err)
		}
		if err := teeCounted(i)(c.PINTries(keys)); err != nil {
			return fail("wrong PIN %d through DATA_UNWRAP: %w", i, err)
		}
		if err := teeCounted(i)(c.PINCheck(class, other)); err != nil {
			return fail("wrong PIN %d through PIN_CHECK: %w", i, err)
		}
	}
	if full <= 0 {
		return fail("no wait after %d wrong PINs (ta.PINWaits)", wrong)
	}
	refused := func(c teeData, when string) error {
		if n, wait, err := c.PINCheck(class, pin); err != nil || n != wrong || wait <= 0 || wait > full {
			return fmt.Errorf("the right PIN %s through PIN_CHECK: %d tries, a wait of %v, %v: not refused", when, n, wait, err)
		}
		if key, err := c.DataUnwrap(keys, blob, pin); !ta.IsResult(err, ta.ResultAccessDenied) {
			clear(key)
			return fmt.Errorf("the right PIN %s through DATA_UNWRAP: %v, not ACCESS_DENIED", when, err)
		}
		if n, _, err := c.PINCheck(class, other); err != nil || n != wrong {
			return fmt.Errorf("a wrong PIN %s through PIN_CHECK: %d tries, %v; counted", when, n, err)
		}
		if _, err := c.DataUnwrap(keys, blob, other); !ta.IsResult(err, ta.ResultAccessDenied) {
			return fmt.Errorf("a wrong PIN %s through DATA_UNWRAP: %v, not ACCESS_DENIED", when, err)
		}
		if n, _, err := c.PINTries(keys); err != nil || n != wrong {
			return fmt.Errorf("a wrong PIN %s through DATA_UNWRAP: %d tries, %v; counted", when, n, err)
		}
		return nil
	}
	if err := refused(c, "during the wait"); err != nil {
		return fail("%w", err)
	}
	c.Close()
	c = nil
	back, err := r.teeWithoutREEFS(ms)
	if err != nil {
		return fail("%w", err)
	}
	var left time.Duration
	checked := func() error {
		s, err := teeDial(teeDevice, limit)
		if err != nil {
			return fmt.Errorf("a session: %w", err)
		}
		defer s.Close()
		for _, cl := range [][]byte{class, keys} {
			n, wait, err := s.PINTries(cl)
			switch {
			case err != nil:
				return fmt.Errorf("PIN_TRIES: %w", err)
			case n != wrong || wait <= 0:
				return fmt.Errorf("the TA counts %d, a wait of %v, not %d and a wait", n, wait, wrong)
			}
			left = max(left, wait)
		}
		return refused(s, "in a new session")
	}()
	if err := back(); err != nil {
		return fail("putting %s back: %w", teeREEFS, err)
	}
	if checked != nil {
		return fail("with %s made anew: %w", teeREEFS, checked)
	}
	if c, err = teeDial(teeDevice, limit); err != nil {
		return fail("%w", err)
	}
	var wait time.Duration
	for _, cl := range [][]byte{class, keys} {
		_, w, err := c.PINTries(cl)
		if err != nil {
			return fail("PIN_TRIES: %w", err)
		}
		wait = max(wait, w)
	}
	teeSleep(wait + time.Second)
	for _, cl := range [][]byte{class, keys} {
		if n, wait, err := c.PINTries(cl); err != nil || n != wrong || wait != 0 {
			return fail("after the wait: the TA counts %d, a wait of %v, %v", n, wait, err)
		}
	}
	if err := teeCounted(0)(c.PINCheck(class, pin)); err != nil {
		return fail("the right PIN after the wait, through PIN_CHECK: %w", err)
	}
	key, err := c.DataUnwrap(keys, blob, pin)
	defer clear(key)
	switch {
	case err != nil:
		return fail("the right PIN after the wait, through DATA_UNWRAP: %w", err)
	case len(key) != ta.DataKeyLen || datacrypt.KeyIdentifier(key) != id:
		return fail("the key unwrapped after the wait (%d bytes) is not the one DATA_NEW named %x", len(key), id)
	}
	if err := teeCounted(0)(c.PINTries(keys)); err != nil {
		return fail("after the right PIN: %w", err)
	}
	if err := destroy(c); err != nil {
		return fail("DATA_DESTROY: %w", err)
	}
	if _, _, err := c.PINCheck(class, pin); !ta.IsResult(err, ta.ResultItemNotFound) {
		return fail("the PIN after DATA_DESTROY: %v, not ITEM_NOT_FOUND", err)
	}
	fmt.Fprintf(r.Out, "PHONE-TEE-PIN: protocol %d.%d; %d wrong PINs counted in the TA through PIN_CHECK, %d at a key under the PIN through DATA_UNWRAP (a class each), a wait of %v after the last of each; during it the right PIN refused (PIN_CHECK: the wait; DATA_UNWRAP: ACCESS_DENIED), a wrong one not counted; with %s made anew, in a new session, the counts and the waits (%v left) still there, the right PIN refused; after the wait the right PIN checked right and unwrapped the key (identifier %x), the counts cleared; the classes destroyed, the PIN with them\n",
		proto>>16, proto&0xffff, wrong, wrong, full, teeREEFS, left, id)
	return nil
}

// teeEnrollClass and teeEnrollVerifierClass are the classes of the
// tee-pin-enroll step's key under a PIN and of its verifier: labels no
// PIN or data class has.
var (
	teeEnrollClass         = append([]byte("kario-selftest-enroll\x00"), bytes.Repeat([]byte{0xae}, 32)...)
	teeEnrollVerifierClass = append([]byte("kario-selftest-enroll\x00"), bytes.Repeat([]byte{0xea}, 32)...)
)

// teePINEnrollStep is the step tee-pin-enroll [ms]: the TA's count of a
// key's wrong PINs holds against phone-keystored's user (protocol 1.6,
// docs/31 §12.7), whose session the PIN commands and DATA_UNWRAP answer
// as root's (ta.RootOnly). A key of the step's own class made under a
// PIN (what a run cut short left destroyed first), five wrong PINs
// through DATA_UNWRAP, the fifth starting a wait; then a verifier of a
// PIN the REE knows enrolled into that class's domain, to clear the count
// with a right check of it: PIN_ENROLL refused (ACCESS_CONFLICT),
// PIN_CHECK finding no verifier (ITEM_NOT_FOUND), PIN_FORGET refused, the
// count and the wait kept, the right PIN refused; after the wait the
// right PIN opens the key and clears the count, and PIN_ENROLL and
// PIN_FORGET are still refused. A verifier enrolled first, in a class of
// its own, keeps keys from going under a PIN there (DATA_NEW,
// DATA_REWRAP: ACCESS_CONFLICT) and still checks. A TA that takes the
// enrolment (before 1.6) fails the step with what it let through
// (teeEnrollOpen). The classes are destroyed at the end. ms is each
// command's limit.
func (r *Runner) teePINEnrollStep(arg string) error {
	ms := onlyNum(arg, 60000)
	fail := func(f string, a ...any) error { return fmt.Errorf("tee-pin-enroll: "+f, a...) }
	if err := r.teeSupplicantUp(ms); err != nil {
		return fail("%w", err)
	}
	limit := time.Duration(ms*max(1, r.Scale)) * time.Millisecond
	c, err := teeDial(teeDevice, limit)
	if err != nil {
		return fail("%w", err)
	}
	defer c.Close()
	keys, verified := teeEnrollClass, teeEnrollVerifierClass
	destroy := func() error {
		return errors.Join(c.DataDestroy(ta.DataDomain(keys)), c.DataDestroy(ta.DataDomain(verified)))
	}
	defer destroy()
	proto, _, err := c.Version()
	switch {
	case err != nil:
		return fail("VERSION: %w", err)
	case proto>>16 != ta.PINProtocol>>16 || proto&0xffff < ta.PINProtocol&0xffff:
		return fail("the TA speaks protocol %d.%d, its PINs are %d.%d's", proto>>16, proto&0xffff, ta.PINProtocol>>16, ta.PINProtocol&0xffff)
	}
	if err := destroy(); err != nil {
		return fail("DATA_DESTROY of what a run before left: %w", err)
	}
	pin, other, known := make([]byte, ta.DataPINLen), make([]byte, ta.DataPINLen), make([]byte, ta.DataPINLen)
	rand.Read(pin)
	rand.Read(other)
	rand.Read(known)
	head := make([]byte, ta.DataHeadLen)
	head[0], head[1] = ta.DataVersion, ta.DataFlagPIN
	rand.Read(head[2:18])
	binary.BigEndian.PutUint32(head[18:22], 1000)
	blob, id, err := c.DataNew(keys, head, pin)
	if err != nil {
		return fail("DATA_NEW: %w", err)
	}
	const wrong = 5
	for i := 1; i <= wrong; i++ {
		if _, err := c.DataUnwrap(keys, blob, other); !ta.IsResult(err, ta.ResultMACInvalid) {
			return fail("wrong PIN %d through DATA_UNWRAP: %v, not MAC_INVALID", i, err)
		}
		if err := teeCounted(i)(c.PINTries(keys)); err != nil {
			return fail("wrong PIN %d through DATA_UNWRAP: %w", i, err)
		}
	}
	full := ta.PINDelay(wrong)
	switch err := c.PINEnroll(keys, known); {
	case err == nil:
		return fail("%w", teeEnrollOpen(c, keys, blob, other, known, proto, wrong))
	case !ta.IsResult(err, ta.ResultAccessConflict):
		return fail("PIN_ENROLL of a verifier into the domain of a key under a PIN: %v, not ACCESS_CONFLICT", err)
	}
	if n, _, err := c.PINCheck(keys, known); !ta.IsResult(err, ta.ResultItemNotFound) {
		return fail("PIN_CHECK of that verifier: %d tries, %v; not ITEM_NOT_FOUND", n, err)
	}
	if err := c.PINForget(keys); !ta.IsResult(err, ta.ResultAccessConflict) {
		return fail("PIN_FORGET of the key's domain: %v, not ACCESS_CONFLICT", err)
	}
	n, left, err := c.PINTries(keys)
	switch {
	case err != nil:
		return fail("PIN_TRIES: %w", err)
	case n != wrong || left <= 0 || left > full:
		return fail("after PIN_ENROLL, PIN_CHECK and PIN_FORGET the TA counts %d, a wait of %v; not the %d and the wait", n, left, wrong)
	}
	if key, err := c.DataUnwrap(keys, blob, pin); !ta.IsResult(err, ta.ResultAccessDenied) {
		clear(key)
		return fail("the right PIN during the wait: %v, not ACCESS_DENIED", err)
	}
	teeSleep(left + time.Second)
	key, err := c.DataUnwrap(keys, blob, pin)
	defer clear(key)
	switch {
	case err != nil:
		return fail("the right PIN after the wait: %w", err)
	case len(key) != ta.DataKeyLen || datacrypt.KeyIdentifier(key) != id:
		return fail("the key unwrapped after the wait (%d bytes) is not the one DATA_NEW named %x", len(key), id)
	}
	if err := teeCounted(0)(c.PINTries(keys)); err != nil {
		return fail("after the right PIN: %w", err)
	}
	if err := c.PINEnroll(keys, known); !ta.IsResult(err, ta.ResultAccessConflict) {
		return fail("PIN_ENROLL with no wrong PIN counted: %v, not ACCESS_CONFLICT", err)
	}
	if err := c.PINForget(keys); !ta.IsResult(err, ta.ResultAccessConflict) {
		return fail("PIN_FORGET with no wrong PIN counted: %v, not ACCESS_CONFLICT", err)
	}
	if err := c.PINEnroll(verified, known); err != nil {
		return fail("PIN_ENROLL in a class of its own: %w", err)
	}
	if _, _, err := c.DataNew(verified, head, pin); !ta.IsResult(err, ta.ResultAccessConflict) {
		return fail("DATA_NEW under a PIN where a verifier is: %v, not ACCESS_CONFLICT", err)
	}
	none := make([]byte, ta.DataHeadLen)
	none[0] = ta.DataVersion
	plain, _, err := c.DataNew(verified, none, nil)
	if err != nil {
		return fail("DATA_NEW under no PIN where a verifier is: %w", err)
	}
	if _, err := c.DataRewrap(verified, head, plain, nil, pin); !ta.IsResult(err, ta.ResultAccessConflict) {
		return fail("DATA_REWRAP under a PIN where a verifier is: %v, not ACCESS_CONFLICT", err)
	}
	if err := teeCounted(0)(c.PINCheck(verified, known)); err != nil {
		return fail("the verifier's PIN: %w", err)
	}
	if err := destroy(); err != nil {
		return fail("DATA_DESTROY: %w", err)
	}
	fmt.Fprintf(r.Out, "PHONE-TEE-PIN-ENROLL: protocol %d.%d; %d wrong PINs at a key under a PIN counted through DATA_UNWRAP, a wait of %v; a verifier of a PIN the REE knows into the key's domain: PIN_ENROLL ACCESS_CONFLICT, PIN_CHECK ITEM_NOT_FOUND, PIN_FORGET ACCESS_CONFLICT, the count and the wait (%v left) kept, the right PIN refused; after the wait it unwrapped the key (identifier %x), the count cleared, PIN_ENROLL and PIN_FORGET still refused; where a verifier came first, DATA_NEW and DATA_REWRAP under a PIN ACCESS_CONFLICT, the verifier checking right; the classes destroyed\n",
		proto>>16, proto&0xffff, wrong, full, left, id)
	return nil
}

// teeEnrollOpen is the tee-pin-enroll step on a TA that took a verifier
// the REE knows into class's domain, whose key's PIN (blob's) has wrong
// tries counted, the wait after them on (before protocol 1.6): once the
// wait is over a right check of the verifier sets the count to 0, and
// wrong PINs at the key go on without a wait, a right check after every
// four. Its error says what the TA let through.
func teeEnrollOpen(c teeData, class, blob, other, known []byte, proto uint32, wrong int) error {
	_, wait, err := c.PINTries(class)
	if err != nil {
		return fmt.Errorf("PIN_TRIES: %w", err)
	}
	teeSleep(wait + time.Second)
	open := fmt.Sprintf("PIN_ENROLL took a verifier of a PIN the REE knows into the domain of a key under a PIN (protocol %d.%d; refused from %d.%d)",
		proto>>16, proto&0xffff, ta.ApartProtocol>>16, ta.ApartProtocol&0xffff)
	if err := teeCounted(0)(c.PINCheck(class, known)); err != nil {
		return fmt.Errorf("%s; its right PIN_CHECK after the wait: %w", open, err)
	}
	const rounds, each = 3, 4
	for round := 1; round <= rounds; round++ {
		for i := 1; i <= each; i++ {
			if _, err := c.DataUnwrap(class, blob, other); !ta.IsResult(err, ta.ResultMACInvalid) {
				return fmt.Errorf("%s; wrong PIN %d of round %d through DATA_UNWRAP: %v, not MAC_INVALID", open, i, round, err)
			}
		}
		if err := teeCounted(0)(c.PINCheck(class, known)); err != nil {
			return fmt.Errorf("%s; its right PIN_CHECK after round %d: %w", open, round, err)
		}
	}
	if err := teeCounted(0)(c.PINTries(class)); err != nil {
		return fmt.Errorf("%s; PIN_TRIES: %w", open, err)
	}
	return fmt.Errorf("the count of a key's wrong PINs does not hold: %s, and after the wait of %v a right PIN_CHECK of it set the count of %d wrong PINs at the key to 0; then %d more wrong PINs at the key through DATA_UNWRAP, a right check after every %d, and never a wait (PIN_TRIES: 0, no wait): guesses at the key's PIN without end",
		open, wait, wrong, rounds*each, each)
}

// datakeysUnit opens the user data's device class at boot on the image of
// a board whose data is encrypted (phone-fw-datakeys).
const datakeysUnit = "phone-datakeys.service"

// teeSystemState and teeKernel: the phone's state directory, which
// phone-datakeys opens at boot, and the kernel's fscrypt keys; tests
// point them elsewhere.
var (
	teeSystemState                  = "/var/lib/phone"
	teeKernel      datacrypt.Kernel = datacrypt.Linux{}
)

// datakeysTEEStep is the step datakeys-tee: on the image of a board whose
// data is encrypted and that has Kario's TA, phone-datakeys.service opened
// the device class at boot through the TA (docs/43 §11.5), tee-supplicant
// up before it (phone-tee's drop-in): the unit active, its journal naming
// the TEE backend and the device class's key added; in the phone's state
// directory the TA's device key (its record, no keystore/device.key), both
// classes' keys wrapped in the TA, the device class's in the kernel. The
// run's state directory, which phone-shell --crypt opened the same way,
// too.
func (r *Runner) datakeysTEEStep(arg string) error {
	out, said, err := systemctl("show", "-p", "ActiveState", "-p", "Result", datakeysUnit)
	if off := systemctlOff(out, said, err, "ActiveState="); off != "" {
		return fmt.Errorf("datakeys-tee: %s: %s", datakeysUnit, off)
	}
	if p := unitProps(out); p["ActiveState"] != "active" || p["Result"] != "success" {
		return fmt.Errorf("datakeys-tee: %s is %s (%s)", datakeysUnit, p["ActiveState"], p["Result"])
	}
	raw, err := unitJournal(datakeysUnit)
	if err != nil {
		return fmt.Errorf("datakeys-tee: %s: journalctl: %w", datakeysUnit, err)
	}
	var lines []string
	for _, e := range journalLines(raw) {
		lines = append(lines, e.msg)
	}
	log := strings.Join(lines, "\n")
	de, err := keystore.DataKeyID(teeSystemState, datacrypt.DE)
	if err != nil {
		return fmt.Errorf("datakeys-tee: %w", err)
	}
	for _, want := range []string{"phone-datakeys: the keystore's backend: " + keystore.TEEReason, "phone-datakeys: the de key " + de.String() + ": in the kernel"} {
		if !strings.Contains(log, want) {
			return fmt.Errorf("datakeys-tee: no %q in %s's journal: %q", want, datakeysUnit, lastLines(log, 8))
		}
	}
	states := []string{teeSystemState}
	if r.cryptOff() == "" {
		states = append(states, r.C.cfg.StateDir)
	}
	for _, state := range states {
		if err := datakeysTEEState(state); err != nil {
			return fmt.Errorf("datakeys-tee: %s: %w", state, err)
		}
	}
	fmt.Fprintf(r.Out, "PHONE-DATAKEYS-TEE: %s active, its backend the TEE's, the de key %s added at boot; in %s: the device key the TA's, no keystore/device.key, the de and ce keys wrapped in Kario's TA, the de key in the kernel\n",
		datakeysUnit, de, strings.Join(states, " and "))
	return nil
}

// datakeysTEEState: state's device key is the TA's, both classes' keys are
// wrapped in the TA, and the device class's is in the kernel.
func datakeysTEEState(state string) error {
	if _, err := os.Stat(keystore.DeviceTEEPath(state)); err != nil {
		return fmt.Errorf("no record of the TA's device key: %w", err)
	}
	if _, err := os.Stat(filepath.Join(state, "keystore", "device.key")); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("a software device key: %v", err)
	}
	for _, c := range []string{datacrypt.DE, datacrypt.CE} {
		if in, err := keystore.DataKeyInTA(state, c); err != nil || !in {
			return fmt.Errorf("the %s key is not wrapped in the TA (%v)", c, err)
		}
	}
	id, err := keystore.DataKeyID(state, datacrypt.DE)
	if err != nil {
		return err
	}
	if st, err := teeKernel.KeyStatus(state, id); err != nil || st != datacrypt.KeyPresent {
		return fmt.Errorf("the de key %s in the kernel: %v %v", id, st, err)
	}
	return nil
}

const keystoredSvc = "phone-keystored"

// keystoreTEEStep is the step keystore-tee [ms]: the run's phone-keystored
// keeps the Ed25519 and P-256 device keys in Kario's TA (docs/31 §12.7). Its
// attestation names the key phone-tee-test reads from the TA and verifies
// against the device certificate; there is no keystore/device.key, and
// the record of the TA's key is there. The P-256 device key is the TA's
// too (keystoreTEEP256), no keystore/device-p256.key. The TA's statement
// of its keys, which phone-keystored hands over for a nonce, is v1: it
// verifies with the Ed25519 key, names the P-256 one and Kario's TA, and
// the TA's SIGN refuses to sign a statement, v0 or v1, handed to it. The
// TA's DELETE refuses both device keys, the same ones after. Ended (its
// supervisor starts it again), it comes back from the record with the
// same keys; ended with tee-supplicant stopped, it refuses to start (its
// log says why), does not serve and makes no software key; with
// tee-supplicant back, the same keys again. ms is each wait's limit.
func (r *Runner) keystoreTEEStep(arg string) error {
	ms := onlyNum(arg, 60000)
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
	pubP256, err := r.keystoreTEEP256(ms)
	if err != nil {
		return fmt.Errorf("keystore-tee: %w", err)
	}
	if err := r.keystoreTEEStatement(ms, pub, pubP256); err != nil {
		return fmt.Errorf("keystore-tee: %w", err)
	}
	for _, alg := range []ta.Alg{ta.Ed25519, ta.P256} {
		switch _, err := r.teeRun(ms, "delete", alg.String(), "device"); {
		case err == nil:
			return fmt.Errorf("keystore-tee: the TA's DELETE deleted the device key (%v)", alg)
		case !strings.Contains(err.Error(), teeDenied):
			return fmt.Errorf("keystore-tee: the TA's DELETE of the device key (%v): %w", alg, err)
		}
	}
	if err := r.keystoreTEESame(ms, pub, "after the refused DELETE"); err != nil {
		return err
	}
	if err := r.keystoreTEESameP256(ms, pubP256, "after the refused DELETE"); err != nil {
		return err
	}
	if err := r.keystoredAgain(ms, "device key: "+keystore.TEEReason+", as "); err != nil {
		return fmt.Errorf("keystore-tee: started again: %w", err)
	}
	if err := r.keystoreTEESame(ms, pub, "started again"); err != nil {
		return err
	}
	if err := r.keystoreTEESameP256(ms, pubP256, "started again"); err != nil {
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
	if err := r.keystoreTEESameP256(ms, pubP256, "with "+teeSupplicant+" back"); err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "PHONE-KEYSTORE-TEE: the device key %x is the TA's, its attestation verified against the device certificate, no keystore/device.key; the P-256 device key %x is the TA's, its attestation verified against the device certificate and its proof of possession against the request's key, no keystore/device-p256.key; the TA's statement v1 of the keys verified with the device key and names the P-256 one and the TA %s, which refuses to sign a statement handed to it (v0 or v1) and to delete either device key; the same after phone-keystored was ended and started again; with %s stopped it refused to start (%s), did not answer and made no software key; the same keys with %s back\n",
		pub, pubP256, ta.UUID, teeSupplicant, keystore.NoSoftwareKey, teeSupplicant)
	return nil
}

// keystoreTEEP256 is phone-keystored's P-256 device key once it attests on
// that chain (within ms), checked: the TA's, as phone-tee-test reads it,
// the key its request names; the attestation verified against the device
// certificate, and the proof of possession a station asks for (the
// provisioning attestation) against the request's key; no software key.
func (r *Runner) keystoreTEEP256(ms int) ([]byte, error) {
	const app = "system.selftest"
	raw := make([]byte, 16)
	rand.Read(raw)
	nonce := hex.EncodeToString(raw)
	var att ui.Attestation
	var err error
	var asked time.Time
	if _, ok := r.waitFor(func(string) bool {
		if time.Since(asked) < 250*time.Millisecond {
			return false
		}
		asked = time.Now()
		err = r.C.broker.rpc(svc.Keystored, svc.KeyAttest, map[string]string{"app": app, "nonce": nonce, "alg": keystore.AlgP256}, &att)
		return err == nil
	}, ms); !ok {
		return nil, fmt.Errorf("phone-keystored does not attest on the P-256 chain: %w", err)
	}
	root, err := keystore.LoadRootPub(keystore.RootPubPath(r.C.cfg.StateDir))
	if err != nil {
		return nil, err
	}
	if err := keystore.VerifyAttestation(root, &att, app, nonce); err != nil {
		return nil, fmt.Errorf("the P-256 attestation: %w", err)
	}
	pub, err := r.teeBytes(ms, ta.P256.PubLen(), "public", "p256", "device")
	if err != nil {
		return nil, err
	}
	b64 := base64.StdEncoding.EncodeToString(pub)
	if att.DevicePub != b64 {
		return nil, fmt.Errorf("phone-keystored's P-256 device key is %s, the TA's %s", att.DevicePub, b64)
	}
	var csr keystore.CSR
	if err := r.C.broker.rpc(svc.Keystored, svc.KeyCSR, nil, &csr); err != nil {
		return nil, err
	}
	if csr.DevicePubP256 != b64 {
		return nil, fmt.Errorf("phone-keystored's request names the P-256 device key %s, the TA's is %s", csr.DevicePubP256, b64)
	}
	var pop ui.Attestation
	if err := r.C.broker.rpc(svc.Keystored, svc.KeyAttest, map[string]string{"app": keystore.ProvisionApp, "nonce": nonce, "alg": keystore.AlgP256}, &pop); err != nil {
		return nil, err
	}
	if err := keystore.VerifyPossessionP256(csr, &pop, nonce); err != nil {
		return nil, fmt.Errorf("the P-256 proof of possession: %w", err)
	}
	return pub, r.keystoreTEEFiles()
}

func (r *Runner) keystoreTEESameP256(ms int, pub []byte, when string) error {
	again, err := r.keystoreTEEP256(ms)
	if err != nil {
		return fmt.Errorf("keystore-tee: %s: %w", when, err)
	}
	if !bytes.Equal(again, pub) {
		return fmt.Errorf("keystore-tee: %s the P-256 device key is %x, was %x", when, again, pub)
	}
	return nil
}

// keystoreTEEStatement: phone-keystored's TA statement of the device keys
// for a new nonce, v1 (teeStatementV1), verified with pub (the TA's device
// key) and naming pubP256 (the TA's P-256 one) and Kario's TA; and the
// TA's SIGN refusing that statement and its v0, so that the normal world
// cannot have one signed with keys or a UUID of its choosing.
func (r *Runner) keystoreTEEStatement(ms int, pub, pubP256 []byte) error {
	var csr keystore.CSR
	if err := r.C.broker.rpc(svc.Keystored, svc.KeyCSR, nil, &csr); err != nil {
		return err
	}
	if b64 := base64.StdEncoding.EncodeToString(pub); csr.DevicePub != b64 {
		return fmt.Errorf("phone-keystored's request names the device key %s, the TA's is %s", csr.DevicePub, b64)
	}
	if b64 := base64.StdEncoding.EncodeToString(pubP256); csr.DevicePubP256 != b64 {
		return fmt.Errorf("phone-keystored's request names the P-256 device key %s, the TA's is %s", csr.DevicePubP256, b64)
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
	if err := teeStatementV1(nonce, csr, ev); err != nil {
		return err
	}
	for _, st := range [][]byte{keystore.TEEStatement(nonce, csr, ta.UUID), keystore.TEEStatementV1(nonce, csr, ta.UUID)} {
		if _, err := r.teeRun(ms, "sign", "ed25519", "device", hex.EncodeToString(st)); err == nil || !strings.Contains(err.Error(), teeDenied) {
			return fmt.Errorf("the TA's SIGN signed a statement handed to it, %q (%v)", st[:len(ta.StatementV0)], err)
		}
	}
	return nil
}

// teeStatementV1: ev, the TA's statement of csr's keys for nonce, verifies
// and is v1, covering the P-256 chain beside the Ed25519 one, as a station
// takes it to state tee on both (factory.UnitLevels).
func teeStatementV1(nonce string, csr keystore.CSR, ev *keystore.TEEEvidence) error {
	chains, err := keystore.VerifyTEEStatement(nonce, csr, ev)
	if err != nil {
		return err
	}
	if !chains.P256 {
		return fmt.Errorf("the TA's statement (%s) covers the Ed25519 chain alone: not v1 (%s) naming the P-256 device key", ev.Format, keystore.TEEFormatV1)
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

// keystoreTEEFiles: the record of the TA's keys, and no software ones.
func (r *Runner) keystoreTEEFiles() error {
	if _, err := os.Stat(keystore.DeviceTEEPath(r.C.cfg.StateDir)); err != nil {
		return fmt.Errorf("no record of the TA's device key: %w", err)
	}
	for _, name := range []string{"device.key", "device-p256.key"} {
		if _, err := os.Stat(filepath.Join(r.C.cfg.StateDir, "keystore", name)); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("a software device key beside the TA's (keystore/%s): %v", name, err)
		}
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

// The tee-pin-reboot step's record from one boot to the next, in the
// persistent area, which no factory reset reaches: on the A/B disk the
// state partition, beside the data partition that slot-init and rescue
// mode make anew; the persistent area, where a reset's request waits; how
// long after the step began the first boot tries the wrong PINs. Tests
// point them elsewhere.
var (
	teeRebootFile  = "/var/lib/slots/selftest-tee-pin-reboot.json"
	teePersist     = "/var/lib/slots"
	teeRebootAfter = 90 * time.Second
)

// teeRebootClass is the class of the tee-pin-reboot step's PIN: a label
// no PIN or data class has.
var teeRebootClass = append([]byte("kario-selftest-reboot\x00"), bytes.Repeat([]byte{0x6e}, 32)...)

// teeRebootSlack is how much shorter than the whole wait the second boot
// may find it: the time between the TA's restart rule and PIN_TRIES' answer.
const teeRebootSlack = 3 * time.Second

// teeReboot is teeRebootFile's record: the boot of the wrong PINs
// (bootID), the right one (hex) and the fifth wrong one's time since that
// boot; then the phone's lock screen PIN's class (hex), its wrong tries
// counted in the TA before the factory reset, the data salt then (hex),
// and the TA's device key the state directory's record named then (its
// public half, base64); the payment PIN's class and the parental PIN's
// two, before its reset and after (hex, teeRebootOthers).
type teeReboot struct {
	Boot   string   `json:"boot"`
	PIN    string   `json:"pin"`
	At     int64    `json:"at_ms"`
	Lock   string   `json:"lock,omitempty"`
	Salt   string   `json:"salt,omitempty"`
	Device string   `json:"device,omitempty"`
	Pay    string   `json:"pay,omitempty"`
	Parent []string `json:"parent,omitempty"`
}

func writeTEEReboot(rec teeReboot) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return statefile.Write(teeRebootFile, b, 0o600)
}

// teePINRebootStep is the step tee-pin-reboot wrong|wait|lock|reset [ms],
// one phase in each boot of one machine (yocto/qemu-teepin.sh), the TEE's
// time starting again at each: Kario's TA's count of a PIN's wrong tries
// across a real restart, and each way of erasing the data ending the TA's
// records of the lock screen, payment and parental PINs (docs/43 §11.5).
// ms is each command's limit.
func (r *Runner) teePINRebootStep(arg string) error {
	phase, ms := lastNum(strings.TrimSpace(arg), 60000)
	if !slices.Contains([]string{"wrong", "wait", "lock", "reset"}, phase) {
		return fmt.Errorf("tee-pin-reboot: %q: not wrong, wait, lock or reset", phase)
	}
	fail := func(f string, a ...any) error { return fmt.Errorf("tee-pin-reboot "+phase+": "+f, a...) }
	if err := r.teeSupplicantUp(ms); err != nil {
		return fail("%w", err)
	}
	limit := time.Duration(ms*max(1, r.Scale)) * time.Millisecond
	c, err := teeDial(teeDevice, limit)
	if err != nil {
		return fail("%w", err)
	}
	defer c.Close()
	proto, _, err := c.Version()
	switch {
	case err != nil:
		return fail("VERSION: %w", err)
	case proto>>16 != ta.ForgetProtocol>>16 || proto&0xffff < ta.ForgetProtocol&0xffff:
		return fail("the TA speaks protocol %d.%d, a PIN forgotten and a missing record found are %d.%d's", proto>>16, proto&0xffff, ta.ForgetProtocol>>16, ta.ForgetProtocol&0xffff)
	}
	var said string
	switch phase {
	case "wrong":
		said, err = r.teeRebootWrong(c)
	case "wait":
		said, err = r.teeRebootWait(c, limit)
	case "lock":
		said, err = r.teeRebootLockOnly(c, limit)
	default:
		said, err = r.teeRebootReset(c, limit)
	}
	if err != nil {
		return fail("%w", err)
	}
	fmt.Fprintf(r.Out, "PHONE-TEE-PIN-REBOOT: %s: protocol %d.%d; %s\n", phase, proto>>16, proto&0xffff, said)
	return nil
}

// teeRebootWrong is the first boot's phase: a PIN of the step's own class
// enrolled in the TA (what a run before left destroyed first); after
// teeRebootAfter, later in the TEE's time than the next boot reaches the
// step, five wrong ones, each counted, the first wait after them; the
// record written.
func (r *Runner) teeRebootWrong(c teeData) (string, error) {
	if err := os.Remove(teeRebootFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	class := teeRebootClass
	if err := c.DataDestroy(ta.DataDomain(class)); err != nil {
		return "", fmt.Errorf("DATA_DESTROY of what a run before left: %w", err)
	}
	pin, other := make([]byte, ta.DataPINLen), make([]byte, ta.DataPINLen)
	rand.Read(pin)
	rand.Read(other)
	if err := c.PINEnroll(class, pin); err != nil {
		return "", fmt.Errorf("PIN_ENROLL: %w", err)
	}
	fmt.Fprintf(r.Out, "tee-pin-reboot: the wrong PINs in %v\n", teeRebootAfter)
	teeSleep(teeRebootAfter)
	const wrong = 5
	for i := 1; i <= wrong; i++ {
		n, wait, err := c.PINCheck(class, other)
		switch {
		case err != nil:
			return "", fmt.Errorf("wrong PIN %d: %w", i, err)
		case n != i || wait != ta.PINDelay(i):
			return "", fmt.Errorf("wrong PIN %d: the TA counts %d, a wait of %v, not %d and %v", i, n, wait, i, ta.PINDelay(i))
		}
	}
	at := monoNow()
	rec := teeReboot{Boot: bootID(), PIN: hex.EncodeToString(pin), At: at.Milliseconds()}
	if err := writeTEEReboot(rec); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d wrong PINs counted in the TA, the last %v after boot %s started, a wait of %v after it", wrong, at.Round(time.Second), rec.Boot, ta.PINDelay(wrong)), nil
}

// teeRebootWait is the second boot's phase: a boot other than the first,
// at the step earlier than the last wrong PIN was in the first, the TA
// counts the five and gives the whole wait again (its time before the
// last try's); the right PIN refused during it, then opening and clearing
// the count; the class destroyed. Then the phone's lock screen PIN
// (teeRebootLock), its payment and parental PINs (teeRebootOthers), and
// a factory reset asked for.
func (r *Runner) teeRebootWait(c teeData, limit time.Duration) (string, error) {
	var rec teeReboot
	if _, err := statefile.ReadJSON(teeRebootFile, &rec); err != nil {
		return "", fmt.Errorf("the first boot's record: %w", err)
	}
	pin, err := hex.DecodeString(rec.PIN)
	if err != nil || len(pin) != ta.DataPINLen {
		return "", fmt.Errorf("corrupt %s", teeRebootFile)
	}
	now, last := monoNow(), time.Duration(rec.At)*time.Millisecond
	switch {
	case rec.Boot == bootID():
		return "", fmt.Errorf("boot %s is the one of the wrong PINs: the machine did not restart", rec.Boot)
	case now >= last:
		return "", fmt.Errorf("this boot reached the step %v after it started, the last wrong PIN was %v after the first did: the restart cannot show (the first boot waits too little before the wrong PINs for this machine)", now.Round(time.Second), last.Round(time.Second))
	}
	class := teeRebootClass
	const wrong = 5
	full := ta.PINDelay(wrong)
	n, again, err := c.PINTries(class)
	switch {
	case err != nil:
		return "", fmt.Errorf("PIN_TRIES: %w", err)
	case n != wrong || again < full-teeRebootSlack || again > full:
		return "", fmt.Errorf("after the restart the TA counts %d, a wait of %v, not %d and the whole wait (%v) again", n, again, wrong, full)
	}
	if n, wait, err := c.PINCheck(class, pin); err != nil || n != wrong || wait <= 0 {
		return "", fmt.Errorf("the right PIN during the wait: %d tries, a wait of %v, %v: not refused", n, wait, err)
	}
	_, left, err := c.PINTries(class)
	if err != nil {
		return "", fmt.Errorf("PIN_TRIES: %w", err)
	}
	teeSleep(left + time.Second)
	if n, wait, err := c.PINCheck(class, pin); err != nil || n != 0 || wait != 0 {
		return "", fmt.Errorf("the right PIN after the wait: %d tries, a wait of %v, %v", n, wait, err)
	}
	if err := c.DataDestroy(ta.DataDomain(class)); err != nil {
		return "", fmt.Errorf("DATA_DESTROY: %w", err)
	}
	lock, err := r.teeRebootLock(c, limit, &rec)
	if err != nil {
		return "", fmt.Errorf("the phone's lock screen PIN: %w", err)
	}
	others, err := r.teeRebootOthers(c, limit, &rec)
	if err != nil {
		return "", fmt.Errorf("the phone's payment and parental PINs: %w", err)
	}
	if err := writeTEEReboot(rec); err != nil {
		return "", err
	}
	if err := wipe.Request(teePersist, "selftest"); err != nil {
		return "", fmt.Errorf("asking for a factory reset: %w", err)
	}
	return fmt.Sprintf("boot %s, at the step %v after it started (the last wrong PIN: %v after boot %s started): the TA counts %d, the whole wait again (%v of %v); the right PIN refused during it, then opened, the count cleared; the class destroyed; %s; %s; a factory reset asked for",
		bootID(), now.Round(time.Second), last.Round(time.Second), rec.Boot, wrong, again, full, lock, others), nil
}

// teeRebootLockOnly is the phase before rescue mode's erase (the A/B disk
// of yocto/qemu-teepin.sh): the phone's three PINs as the second boot's
// phase leaves them (teeRebootLock, teeRebootOthers), recorded, and no
// factory reset asked for, so that the next boot's erase is rescue mode's
// own.
func (r *Runner) teeRebootLockOnly(c teeData, limit time.Duration) (string, error) {
	if wipe.Requested(teePersist) {
		return "", errors.New("a factory reset's request waits already: the next boot's erase would be the system's, not rescue mode's")
	}
	rec := teeReboot{Boot: bootID()}
	lock, err := r.teeRebootLock(c, limit, &rec)
	if err != nil {
		return "", fmt.Errorf("the phone's lock screen PIN: %w", err)
	}
	others, err := r.teeRebootOthers(c, limit, &rec)
	if err != nil {
		return "", fmt.Errorf("the phone's payment and parental PINs: %w", err)
	}
	if err := writeTEEReboot(rec); err != nil {
		return "", err
	}
	return fmt.Sprintf("boot %s: %s; %s; no factory reset asked for", rec.Boot, lock, others), nil
}

// teeRebootLock is the phone's lock screen PIN through the system's
// phone-keystored (root may call it all): set, the TA keeping its record;
// removed, the record gone (PIN_FORGET: no wrong try counted); set again
// and tried wrong twice, counted in the TA under the data salt's class,
// whose domain the state directory's record names. rec gets the class,
// the salt and the device key the record names.
func (r *Runner) teeRebootLock(c teeData, limit time.Duration, rec *teeReboot) (string, error) {
	cl, err := wire.Dial(teeKeystoredSock)
	if err != nil {
		return "", err
	}
	defer cl.Close()
	var st keystore.LockStatus
	if err := cl.CallTimeout(keystore.MethodLockStatus, nil, &st, limit); err != nil {
		return "", err
	}
	if st.PIN {
		return "", errors.New("one is set already: the step wants a phone without one")
	}
	const right, wrong = "2468", "1357"
	call := func(method string, params map[string]string, want bool) error {
		var res keystore.PINResult
		if err := cl.CallTimeout(method, params, &res, limit); err != nil || res.OK != want {
			return fmt.Errorf("%s: %+v %v", method, res, err)
		}
		return nil
	}
	if err := call(keystore.MethodLockSetPIN, map[string]string{"old": "", "pin": right}, true); err != nil {
		return "", err
	}
	class, err := keystore.TEELockClass(teeSystemState)
	if err != nil {
		return "", err
	}
	dom := hex.EncodeToString(ta.DataDomain(class))
	if n, _, err := c.PINTries(class); err != nil || n != 0 {
		return "", fmt.Errorf("set, the TA's record of it (domain %s): %d tries, %v", dom, n, err)
	}
	if err := call(keystore.MethodLockClearPIN, map[string]string{"old": right}, true); err != nil {
		return "", err
	}
	if _, _, err := c.PINTries(class); !ta.IsResult(err, ta.ResultItemNotFound) {
		return "", fmt.Errorf("removed, the TA's record of it: %v, not ITEM_NOT_FOUND", err)
	}
	if err := call(keystore.MethodLockSetPIN, map[string]string{"old": "", "pin": right}, true); err != nil {
		return "", err
	}
	for range 2 {
		if err := call(keystore.MethodLockVerify, map[string]string{"pin": wrong}, false); err != nil {
			return "", err
		}
	}
	if n, _, err := c.PINTries(class); err != nil || n != 2 {
		return "", fmt.Errorf("the TA counts %d of its wrong tries, %v; not 2", n, err)
	}
	tee, err := readTEERecord()
	if err != nil {
		return "", err
	}
	if !slices.Contains(tee.Data, dom) {
		return "", fmt.Errorf("%s does not name its domain %s: %v", keystore.DeviceTEEPath(teeSystemState), dom, tee.Data)
	}
	if tee.Pub == "" {
		return "", fmt.Errorf("%s names no device key", keystore.DeviceTEEPath(teeSystemState))
	}
	salt, err := os.ReadFile(keystore.DataSaltPath(teeSystemState))
	if err != nil {
		return "", err
	}
	rec.Lock, rec.Salt, rec.Device = hex.EncodeToString(class), hex.EncodeToString(salt), tee.Pub
	return fmt.Sprintf("the phone's lock screen PIN set through %s, its record in the TA; removed, the record gone (PIN_FORGET); set again, 2 wrong tries counted in the TA (domain %s)", keystoredSvc, dom), nil
}

// teeRebootOthers is the phone's payment and parental PINs through
// phone-keystored as teeRebootLock has the lock screen PIN: the payment
// PIN set from the factory default, its record in the TA under a class of
// its own, two wrong tries counted there; the parental PIN set, two wrong
// tries counted in its class, then reset through the parent's account:
// enrolled in a new domain, which counts none, the old one's verifier
// dropped (PIN_CHECK: ITEM_NOT_FOUND) and its count kept (PIN_TRIES)
// until root ends the domain; the new PIN right in it, the old one wrong
// and counted there. The state directory's record names the three
// domains; rec gets the classes.
func (r *Runner) teeRebootOthers(c teeData, limit time.Duration, rec *teeReboot) (string, error) {
	cl, err := wire.Dial(teeKeystoredSock)
	if err != nil {
		return "", err
	}
	defer cl.Close()
	var pay keystore.PayStatus
	if err := cl.CallTimeout(keystore.MethodPayStatus, nil, &pay, limit); err != nil {
		return "", err
	}
	var parent keystore.ParentStatus
	if err := cl.CallTimeout(keystore.MethodParentStatus, nil, &parent, limit); err != nil {
		return "", err
	}
	switch {
	case !pay.Default:
		return "", fmt.Errorf("the payment PIN is not the factory default (%+v): the step wants a phone without one set", pay)
	case parent.PIN:
		return "", errors.New("a parental PIN is set already: the step wants a phone without one")
	}
	call := func(method string, params map[string]string, want bool) error {
		var res keystore.PINResult
		if err := cl.CallTimeout(method, params, &res, limit); err != nil || res.OK != want {
			return fmt.Errorf("%s: %+v %v", method, res, err)
		}
		return nil
	}
	tries := func(what string, class []byte, want int) error {
		if n, _, err := c.PINTries(class); err != nil || n != want {
			return fmt.Errorf("%s (domain %x): the TA counts %d of its wrong tries, %v; not %d", what, ta.DataDomain(class), n, err, want)
		}
		return nil
	}

	const payPIN, payWrong = "135790", "000000"
	if err := call(keystore.MethodPaySetPIN, map[string]string{"old": keystore.DefaultPIN, "pin": payPIN}, true); err != nil {
		return "", err
	}
	payClass, err := keystore.TEEPayClass(teeSystemState)
	if err != nil {
		return "", err
	}
	if err := tries("the payment PIN set", payClass, 0); err != nil {
		return "", err
	}
	for range 2 {
		if err := call(keystore.MethodPaySetPIN, map[string]string{"old": payWrong, "pin": payPIN}, false); err != nil {
			return "", err
		}
	}
	if err := tries("the payment PIN tried wrong twice", payClass, 2); err != nil {
		return "", err
	}

	const right, wrong, renewed = "2468", "1357", "8642"
	if err := call(keystore.MethodParentSetPIN, map[string]string{"old": "", "pin": right}, true); err != nil {
		return "", err
	}
	before, err := keystore.TEEParentClass(teeSystemState)
	if err != nil {
		return "", err
	}
	for range 2 {
		if err := call(keystore.MethodParentVerify, map[string]string{"pin": wrong}, false); err != nil {
			return "", err
		}
	}
	if err := tries("the parental PIN tried wrong twice", before, 2); err != nil {
		return "", err
	}
	if err := call(keystore.MethodParentResetPIN, map[string]string{"pin": renewed}, true); err != nil {
		return "", err
	}
	after, err := keystore.TEEParentClass(teeSystemState)
	switch {
	case err != nil:
		return "", err
	case bytes.Equal(after, before):
		return "", fmt.Errorf("the parental PIN reset in its old domain %x", ta.DataDomain(before))
	}
	if err := tries("the parental PIN reset", after, 0); err != nil {
		return "", err
	}
	if err := tries("the parental PIN's domain before its reset", before, 2); err != nil {
		return "", err
	}
	probe := make([]byte, ta.DataPINLen)
	rand.Read(probe)
	if _, _, err := c.PINCheck(before, probe); !ta.IsResult(err, ta.ResultItemNotFound) {
		return "", fmt.Errorf("the parental PIN's domain before its reset (%x): PIN_CHECK %v, not ITEM_NOT_FOUND: the TA keeps its verifier", ta.DataDomain(before), err)
	}
	if err := call(keystore.MethodParentVerify, map[string]string{"pin": renewed}, true); err != nil {
		return "", err
	}
	if err := call(keystore.MethodParentVerify, map[string]string{"pin": right}, false); err != nil {
		return "", err
	}
	if err := tries("the parental PIN reset, the old one tried", after, 1); err != nil {
		return "", err
	}

	tee, err := readTEERecord()
	if err != nil {
		return "", err
	}
	doms := make([]string, 3)
	for i, class := range [][]byte{payClass, before, after} {
		doms[i] = hex.EncodeToString(ta.DataDomain(class))
		if !slices.Contains(tee.Data, doms[i]) {
			return "", fmt.Errorf("%s does not name the domain %s: %v", keystore.DeviceTEEPath(teeSystemState), doms[i], tee.Data)
		}
	}
	rec.Pay, rec.Parent = hex.EncodeToString(payClass), []string{hex.EncodeToString(before), hex.EncodeToString(after)}
	return fmt.Sprintf("the payment PIN set from the factory default through %s, 2 wrong tries counted in the TA (domain %s); the parental PIN set, 2 wrong tries counted in the TA (domain %s), reset through the parent's account into a domain of its own (%s), which counts none, the old one's verifier dropped (PIN_CHECK ITEM_NOT_FOUND) and its 2 tries kept; the new PIN right, the old one wrong, counted in the new domain",
		keystoredSvc, doms[0], doms[1], doms[2]), nil
}

// teeRebootReset is the phase of the boot after a factory reset, whichever
// erased the data: the wipe done (its request gone, a new data salt);
// phone-keystored started, no lock screen PIN, the payment PIN the factory
// default, no parental PIN; the TA keeps no record of the PINs of before
// (the lock screen PIN, the payment PIN, the parental PIN in both its
// domains; PIN_TRIES and PIN_CHECK: ITEM_NOT_FOUND) and the state
// directory's record names their domains no more; a lock screen PIN set
// and cleared through phone-keystored, which records the new one's domain
// there. The record still names the device key it named before, which the
// TA still holds: its storage outlived the erase, so the records are gone
// through the sweep, not with the rest of the TEE. phone-keystored's
// ExecStartPre (as root) names the domains it ended, unless the image has
// phone-datakeys, which ended them at boot. The step's record is removed.
func (r *Runner) teeRebootReset(c teeData, limit time.Duration) (string, error) {
	var rec teeReboot
	if _, err := statefile.ReadJSON(teeRebootFile, &rec); err != nil {
		return "", fmt.Errorf("the second boot's record: %w", err)
	}
	class, err := hex.DecodeString(rec.Lock)
	if err != nil || len(class) == 0 {
		return "", fmt.Errorf("%s names no lock screen PIN: the second boot did not get that far", teeRebootFile)
	}
	if rec.Pay == "" || len(rec.Parent) != 2 {
		return "", fmt.Errorf("%s names not the payment PIN's class and the parental PIN's two: the second boot did not get that far", teeRebootFile)
	}
	whats := []string{"the lock screen PIN of before", "the payment PIN of before", "the parental PIN's domain before its reset", "the parental PIN of before"}
	classes := [][]byte{class}
	for _, h := range append([]string{rec.Pay}, rec.Parent...) {
		b, err := hex.DecodeString(h)
		if err != nil || len(b) == 0 {
			return "", fmt.Errorf("corrupt %s", teeRebootFile)
		}
		classes = append(classes, b)
	}
	if wipe.Requested(teePersist) {
		return "", errors.New("the factory reset's request still waits: phone-wipe did not run")
	}
	salt, err := os.ReadFile(keystore.DataSaltPath(teeSystemState))
	switch {
	case err != nil:
		return "", err
	case hex.EncodeToString(salt) == rec.Salt:
		return "", errors.New("the data salt is the one before the factory reset")
	}
	cl, err := wire.Dial(teeKeystoredSock)
	if err != nil {
		return "", err
	}
	defer cl.Close()
	var st keystore.LockStatus
	if err := cl.CallTimeout(keystore.MethodLockStatus, nil, &st, limit); err != nil {
		return "", fmt.Errorf("%s: %w", keystoredSvc, err)
	}
	if st.PIN {
		return "", fmt.Errorf("%s has a lock screen PIN after the factory reset", keystoredSvc)
	}
	var pay keystore.PayStatus
	if err := cl.CallTimeout(keystore.MethodPayStatus, nil, &pay, limit); err != nil || !pay.Default || pay.Failures != 0 {
		return "", fmt.Errorf("the payment PIN after the factory reset: %+v %v, not the factory default", pay, err)
	}
	var parent keystore.ParentStatus
	if err := cl.CallTimeout(keystore.MethodParentStatus, nil, &parent, limit); err != nil || parent.PIN || parent.Failures != 0 {
		return "", fmt.Errorf("the parental PIN after the factory reset: %+v %v, not none", parent, err)
	}
	// Where the boot's sweep rewrote the record as root, a PIN set has
	// phone-keystored read and write it as its own user.
	const pin = "2468"
	var res keystore.PINResult
	if err := cl.CallTimeout(keystore.MethodLockSetPIN, map[string]string{"old": "", "pin": pin}, &res, limit); err != nil || !res.OK {
		return "", fmt.Errorf("a lock screen PIN set after the factory reset (%s writing %s): %+v %v", keystoredSvc, keystore.DeviceTEEPath(teeSystemState), res, err)
	}
	now, err := keystore.TEELockClass(teeSystemState)
	if err != nil {
		return "", err
	}
	res = keystore.PINResult{}
	if err := cl.CallTimeout(keystore.MethodLockClearPIN, map[string]string{"old": pin}, &res, limit); err != nil || !res.OK {
		return "", fmt.Errorf("the lock screen PIN set after the factory reset, cleared: %+v %v", res, err)
	}
	tee, err := readTEERecord()
	if err != nil {
		return "", err
	}
	probe := make([]byte, ta.DataPINLen)
	rand.Read(probe)
	doms := make([]string, len(classes))
	for i, class := range classes {
		dom := hex.EncodeToString(ta.DataDomain(class))
		doms[i] = dom
		if _, _, err := c.PINTries(class); !ta.IsResult(err, ta.ResultItemNotFound) {
			return "", fmt.Errorf("%s (domain %s): PIN_TRIES %v, not ITEM_NOT_FOUND: the TA keeps its record", whats[i], dom, err)
		}
		if _, _, err := c.PINCheck(class, probe); !ta.IsResult(err, ta.ResultItemNotFound) {
			return "", fmt.Errorf("%s (domain %s): PIN_CHECK %v, not ITEM_NOT_FOUND", whats[i], dom, err)
		}
		if slices.Contains(tee.Data, dom) {
			return "", fmt.Errorf("%s still names %s, %s: %v", keystore.DeviceTEEPath(teeSystemState), whats[i], dom, tee.Data)
		}
	}
	if mine := hex.EncodeToString(ta.DataDomain(now)); !slices.Contains(tee.Data, mine) {
		return "", fmt.Errorf("%s does not name the domain %s of the lock screen PIN set after the factory reset: %v", keystore.DeviceTEEPath(teeSystemState), mine, tee.Data)
	}
	if tee.Pub != rec.Device {
		return "", fmt.Errorf("%s names the device key %q, before the factory reset %q: the erase did not keep the record", keystore.DeviceTEEPath(teeSystemState), tee.Pub, rec.Device)
	}
	if pub, err := c.PublicKey(ta.Ed25519, ta.KeyDevice); err != nil || base64.StdEncoding.EncodeToString(pub) != rec.Device {
		return "", fmt.Errorf("the TA's device key after the factory reset: %x %v, not the one recorded (%s): the TA's storage did not outlive the erase", pub, err, rec.Device)
	}
	var ended string
	if out, err := unitJournal(teeKeystoredUnit); err == nil {
		for _, l := range journalLines(out) {
			if i := strings.Index(l.msg, "the TA destroyed the domains"); i >= 0 {
				ended = l.msg[i:]
			}
		}
	}
	all := strings.Join(doms, " ")
	switch {
	case ended != "" && slices.ContainsFunc(doms, func(d string) bool { return !strings.Contains(ended, d) }):
		return "", fmt.Errorf("%s's start ended other domains than %s: %q", keystoredSvc, all, ended)
	case ended != "":
		ended = fmt.Sprintf("%q", ended)
	case teeDatakeysLoaded():
		ended = "nothing in its log (" + datakeysUnit + " ended the installation at boot)"
	default:
		return "", fmt.Errorf("%s's start names no domain it ended, and the image has no %s to have ended %s", keystoredSvc, datakeysUnit, all)
	}
	if err := os.Remove(teeRebootFile); err != nil {
		return "", err
	}
	return fmt.Sprintf("the factory reset done (its request gone, a new data salt); %s started, no lock screen PIN, the payment PIN the factory default, no parental PIN, its start: %s; the TA keeps no record of the PINs of before (the lock screen PIN's domain %s, the payment PIN's %s, the parental PIN's %s and %s: PIN_TRIES and PIN_CHECK ITEM_NOT_FOUND), the state directory's record names them no more; the TA's device key the one recorded before; a lock screen PIN set and cleared after it, %s recording its domain",
		keystoredSvc, ended, doms[0], doms[1], doms[2], doms[3], keystoredSvc), nil
}

// teeRecord is what the tee-pin-reboot step reads of the phone's record
// of the TA (keystore.DeviceTEEPath): the device key's public half
// (base64) and the domains.
type teeRecord struct {
	Pub  string   `json:"pub"`
	Data []string `json:"data"`
}

func readTEERecord() (teeRecord, error) {
	var tee teeRecord
	_, err := statefile.ReadJSON(keystore.DeviceTEEPath(teeSystemState), &tee)
	return tee, err
}

// teeDatakeysLoaded: the image has phone-datakeys, which ends the
// installations a factory reset ended at boot, before phone-keystored.
func teeDatakeysLoaded() bool {
	out, _, err := systemctl("show", "-p", "LoadState", datakeysUnit)
	return err == nil && unitProps(out)["LoadState"] == "loaded"
}
