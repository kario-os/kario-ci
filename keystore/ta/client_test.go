package ta

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The ioctls and their arguments as include/uapi/linux/tee.h has them
// (the numbers as the kernel's _IOR and _IOWR make them on arm64 and
// x86-64).
func TestIoctlABI(t *testing.T) {
	for name, c := range map[string]struct{ got, want uintptr }{
		"TEE_IOC_VERSION":       {iocVersion, 0x800ca400},
		"TEE_IOC_SHM_ALLOC":     {iocShmAlloc, 0xc010a401},
		"TEE_IOC_OPEN_SESSION":  {iocOpenSession, 0x8010a402},
		"TEE_IOC_INVOKE":        {iocInvoke, 0x8010a403},
		"TEE_IOC_CLOSE_SESSION": {iocCloseSession, 0x8004a405},
	} {
		if c.got != c.want {
			t.Errorf("%s = %#x, want %#x", name, c.got, c.want)
		}
	}
	u := uuidBytes(UUID)
	if want := []byte{0xe2, 0xb7, 0x33, 0x37, 0xc3, 0xda, 0x4c, 0x34, 0xb5, 0xf6, 0xe0, 0x9e, 0xe4, 0xb6, 0x20, 0xb5}; !bytes.Equal(u[:], want) {
		t.Errorf("the TA's UUID as the TEE takes it: %x", u)
	}

	arg := make([]byte, openSessionSize+numParams*paramSize)
	for i := range arg {
		arg[i] = 0xee
	}
	openSessionArg(arg, u)
	if !bytes.Equal(arg[:16], u[:]) || !bytes.Equal(arg[16:32], make([]byte, 16)) || ne.Uint32(arg[32:]) != loginUser || ne.Uint32(arg[52:]) != numParams {
		t.Errorf("open session: %x", arg[:openSessionSize])
	}
	if !bytes.Equal(arg[openSessionSize:], make([]byte, numParams*paramSize)) {
		t.Errorf("open session's parameters are not all none: %x", arg[openSessionSize:])
	}
	ne.PutUint32(arg[40:], 7)
	ne.PutUint32(arg[44:], ResultAccessDenied)
	ne.PutUint32(arg[48:], OriginTrustedApp)
	if s, r, o := openSessionResult(arg); s != 7 || r != ResultAccessDenied || o != OriginTrustedApp {
		t.Errorf("open session's answer: %d %#x %d", s, r, o)
	}

	msg := []byte("kario")
	p := []param{{kind: paramValueIn, a: uint32(Ed25519), b: KeyDevice}, {kind: paramMemrefIn, buf: msg}, {kind: paramMemrefOut, buf: make([]byte, SigLen)}}
	offs, ok := layout(p, shmSize)
	if !ok || !slices.Equal(offs, []int{0, 0, 8}) {
		t.Fatalf("layout: %v %v", offs, ok)
	}
	if _, ok := layout([]param{{kind: paramMemrefIn, buf: make([]byte, shmSize+1)}}, shmSize); ok {
		t.Error("a memref longer than the shared memory fits")
	}
	arg = make([]byte, invokeSize+numParams*paramSize)
	invokeArg(arg, 7, CmdSign, p, offs, 3)
	want := make([]byte, invokeSize+numParams*paramSize)
	ne.PutUint32(want[0:], CmdSign)
	ne.PutUint32(want[4:], 7)
	ne.PutUint32(want[20:], numParams)
	for i, q := range [][4]uint64{{paramValueIn, uint64(Ed25519), KeyDevice, 0}, {paramMemrefIn, 0, 5, 3}, {paramMemrefOut, 8, SigLen, 3}} {
		for j, v := range q {
			ne.PutUint64(want[invokeSize+i*paramSize+j*8:], v)
		}
	}
	if !bytes.Equal(arg, want) {
		t.Errorf("invoke:\n got %x\nwant %x", arg, want)
	}
	ne.PutUint32(arg[12:], ResultShortBuffer)
	ne.PutUint32(arg[16:], OriginTrustedApp)
	ne.PutUint64(arg[invokeSize+2*paramSize+16:], 72)
	if r, o := invokeResult(arg, p); r != ResultShortBuffer || o != OriginTrustedApp || p[2].n != 72 {
		t.Errorf("invoke's answer: %#x %d %d", r, o, p[2].n)
	}
	v := []param{{kind: paramValueOut}}
	arg = make([]byte, invokeSize+numParams*paramSize)
	ne.PutUint64(arg[invokeSize+8:], Protocol)
	ne.PutUint64(arg[invokeSize+16:], 0x6)
	if invokeResult(arg, v); v[0].a != Protocol || v[0].b != 0x6 {
		t.Errorf("a value out: %+v", v[0])
	}
}

// fakeSession is the TA behind a transport: an Ed25519 device key, a
// session that dies or answers short when told to, and one that hangs.
// Its statements put in pub and uuid, its own key's and UUID unless set.
type fakeSession struct {
	mu      sync.Mutex
	key     ed25519.PrivateKey
	pub     []byte
	uuid    string
	dead    bool
	short   bool
	hang    chan struct{}
	reopens int
	cmds    []uint32
}

func (f *fakeSession) invoke(cmd uint32, p []param) (uint32, uint32, error) {
	if f.hang != nil {
		<-f.hang
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, cmd)
	if f.dead {
		return ResultTargetDead, OriginTEE, nil
	}
	out := func(i int, b []byte) (uint32, uint32, error) {
		p[i].n = len(b)
		if f.short || len(p[i].buf) < len(b) {
			f.short = false
			p[i].n = len(b) + 8
			return ResultShortBuffer, OriginTrustedApp, nil
		}
		copy(p[i].buf, b)
		return 0, OriginTrustedApp, nil
	}
	switch cmd {
	case CmdVersion:
		p[0].a, p[0].b = Protocol, 1<<Ed25519
		return 0, OriginTrustedApp, nil
	case CmdPublicKey:
		if f.key == nil {
			return ResultItemNotFound, OriginTrustedApp, nil
		}
		return out(1, f.key.Public().(ed25519.PublicKey))
	case CmdSign:
		if strings.HasPrefix(string(p[1].buf), StatementTag) {
			return ResultAccessDenied, OriginTrustedApp, nil
		}
		return out(2, ed25519.Sign(f.key, p[1].buf))
	case CmdStatement:
		in := string(p[0].buf)
		if strings.Count(in, "|") != 2 || len(in) > StatementInMax {
			return ResultBadParameters, OriginTrustedApp, nil
		}
		pub, uuid := f.pub, f.uuid
		if pub == nil {
			pub = f.key.Public().(ed25519.PublicKey)
		}
		if uuid == "" {
			uuid = UUID
		}
		bar := strings.LastIndex(in, "|")
		s := StatementV0 + in[:bar+1] + base64.StdEncoding.EncodeToString(pub) + in[bar:] + "|" + uuid
		if len(p[1].buf) < len(s) {
			p[1].n = len(s)
			return ResultShortBuffer, OriginTrustedApp, nil
		}
		p[1].n = copy(p[1].buf, s)
		return out(2, ed25519.Sign(f.key, []byte(s)))
	}
	return ResultNotSupported, OriginTrustedApp, nil
}

func (f *fakeSession) reopen() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reopens++
	f.dead = false
	return nil
}

func (f *fakeSession) close() error { return nil }

func TestClient(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	f := &fakeSession{key: key}
	c := newClient(f, time.Second)
	if proto, algs, err := c.Version(); err != nil || proto != Protocol || !Offers(algs, Ed25519) || Offers(algs, P256) {
		t.Fatalf("version: %#x %#x %v", proto, algs, err)
	}
	pub, err := c.PublicKey(Ed25519, KeyDevice)
	if err != nil || !bytes.Equal(pub, key.Public().(ed25519.PublicKey)) {
		t.Fatalf("public key: %x %v", pub, err)
	}
	msg := []byte("phone-attest-v0|PH-1|app|n|green")
	sig, err := c.Sign(Ed25519, KeyDevice, msg)
	if err != nil || Verify(Ed25519, pub, msg, sig) != nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err := c.Sign(Ed25519, KeyDevice, make([]byte, MsgMax+1)); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("a message longer than the TA takes: %v", err)
	}

	const nonce, sm2 = "n-1", "BMKwrQ=="
	st, stSig, err := c.Statement(nonce, "PH-1", sm2)
	if want := StatementV0 + nonce + "|PH-1|" + base64.StdEncoding.EncodeToString(pub) + "|" + sm2 + "|" + UUID; err != nil || string(st) != want || Verify(Ed25519, pub, st, stSig) != nil {
		t.Fatalf("statement %q %v, want %q signed with the device key", st, err, want)
	}
	sent := len(f.cmds)
	for _, bad := range [][3]string{{"n|1", "PH-1", sm2}, {nonce, "PH|1", sm2}, {nonce, "PH-1", sm2 + "|"}, {nonce, "PH-1", strings.Repeat("A", StatementInMax)}} {
		if _, _, err := c.Statement(bad[0], bad[1], bad[2]); err == nil || !strings.Contains(err.Error(), `without "|"`) {
			t.Errorf("a statement of %q: %v", bad, err)
		}
	}
	if len(f.cmds) != sent {
		t.Errorf("asked the TA for %d statements it refuses", len(f.cmds)-sent)
	}
	if _, err := c.Sign(Ed25519, KeyDevice, st); !IsResult(err, ResultAccessDenied) {
		t.Errorf("a statement signed through SIGN: %v", err)
	}

	f.dead = true
	if sig, err := c.Sign(Ed25519, KeyDevice, msg); err != nil || Verify(Ed25519, pub, msg, sig) != nil || f.reopens != 1 {
		t.Errorf("after the TA died: %v, %d new sessions", err, f.reopens)
	}
	f.short = true
	n := len(f.cmds)
	if sig, err := c.Sign(Ed25519, KeyDevice, msg); err != nil || Verify(Ed25519, pub, msg, sig) != nil || len(f.cmds) != n+2 {
		t.Errorf("after the TA asked for more room: %v, %d commands", err, len(f.cmds)-n)
	}

	f.key = nil
	if _, err := c.PublicKey(Ed25519, KeyDevice); !IsResult(err, ResultItemNotFound) || !strings.Contains(err.Error(), "from the TA") {
		t.Errorf("no key: %v", err)
	}
	if _, err := c.Generate(Ed25519, KeyDevice); !IsResult(err, ResultNotSupported) {
		t.Errorf("a command the fake lacks: %v", err)
	}
}

// A TEE that does not answer (tee-supplicant stopped) fails the command
// after the limit, and the next while the first still waits; once it
// answers, the client works again.
func TestClientTimeout(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	f := &fakeSession{key: key, hang: make(chan struct{})}
	c := newClient(f, 50*time.Millisecond)
	start := time.Now()
	if _, err := c.PublicKey(Ed25519, KeyDevice); !errors.Is(err, ErrTimeout) || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("a TEE that hangs: %v", err)
	}
	if _, _, err := c.Version(); !errors.Is(err, ErrTimeout) || !strings.Contains(err.Error(), "an earlier command still waits") {
		t.Fatalf("while a command waits: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("two commands took %v", took)
	}
	close(f.hang)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, _, err := c.Version()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the TEE answers again, the client does not: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Without the TEE's driver Dial fails at once.
func TestDialNoDevice(t *testing.T) {
	if _, err := Dial(t.TempDir()+"/tee0", time.Second); err == nil || errors.Is(err, ErrTimeout) {
		t.Errorf("no device: %v", err)
	}
}
