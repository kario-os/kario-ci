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
// Its statements put in pub and uuid, its own key's and UUID unless set,
// and v1's pubP256 (nil: no P-256 key).
type fakeSession struct {
	mu      sync.Mutex
	key     ed25519.PrivateKey
	pub     []byte
	pubP256 []byte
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
	case CmdStatement, CmdStatementV1:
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
		if cmd == CmdStatementV1 {
			s = StatementV1 + in[:bar+1] + base64.StdEncoding.EncodeToString(pub) + in[bar:] + "|" + base64.StdEncoding.EncodeToString(f.pubP256) + "|" + uuid
		}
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
	b64 := base64.StdEncoding.EncodeToString
	pubP256 := append([]byte{4}, bytes.Repeat([]byte{7}, 64)...)
	var stV1 []byte
	for _, p256 := range [][]byte{nil, pubP256} {
		f.pubP256 = p256
		st, sig, err := c.StatementV1(nonce, "PH-1", sm2)
		if want := StatementV1 + nonce + "|PH-1|" + b64(pub) + "|" + sm2 + "|" + b64(p256) + "|" + UUID; err != nil || string(st) != want || Verify(Ed25519, pub, st, sig) != nil || f.cmds[len(f.cmds)-1] != CmdStatementV1 {
			t.Fatalf("statement v1 %q %v, want %q signed with the device key", st, err, want)
		}
		stV1 = st
	}
	sent := len(f.cmds)
	for _, bad := range [][3]string{{"n|1", "PH-1", sm2}, {nonce, "PH|1", sm2}, {nonce, "PH-1", sm2 + "|"}, {nonce, "PH-1", strings.Repeat("A", StatementInMax)}} {
		if _, _, err := c.Statement(bad[0], bad[1], bad[2]); err == nil || !strings.Contains(err.Error(), `without "|"`) {
			t.Errorf("a statement of %q: %v", bad, err)
		}
		if _, _, err := c.StatementV1(bad[0], bad[1], bad[2]); err == nil || !strings.Contains(err.Error(), `without "|"`) {
			t.Errorf("a statement v1 of %q: %v", bad, err)
		}
	}
	if len(f.cmds) != sent {
		t.Errorf("asked the TA for %d statements it refuses", len(f.cmds)-sent)
	}
	for _, st := range [][]byte{st, stV1} {
		if _, err := c.Sign(Ed25519, KeyDevice, st); !IsResult(err, ResultAccessDenied) {
			t.Errorf("a statement signed through SIGN: %v", err)
		}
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

// recorder is the TA behind a transport for the data keys' and PINs'
// commands: it keeps each command's parameters as sent and answers with
// out's bytes in the memref outputs out names and vals' a and b in the
// value outputs vals names, or with result; the first busy commands with
// ResultBusy, the first dead with ResultTargetDead (reopens counts the
// new sessions).
type recorder struct {
	cmds    []uint32
	sent    [][]param
	out     map[int][]byte
	vals    map[int][2]uint32
	result  uint32
	busy    int
	dead    int
	reopens int
}

func (r *recorder) invoke(cmd uint32, p []param) (uint32, uint32, error) {
	r.cmds = append(r.cmds, cmd)
	kept := make([]param, len(p))
	for i, q := range p {
		kept[i] = q
		kept[i].buf = bytes.Clone(q.buf)
	}
	r.sent = append(r.sent, kept)
	if r.dead > 0 {
		r.dead--
		return ResultTargetDead, OriginTEE, nil
	}
	if r.busy > 0 {
		r.busy--
		return ResultBusy, OriginTrustedApp, nil
	}
	if r.result != 0 {
		return r.result, OriginTrustedApp, nil
	}
	for i, b := range r.out {
		p[i].n = copy(p[i].buf, b)
	}
	for i, v := range r.vals {
		p[i].a, p[i].b = v[0], v[1]
	}
	return 0, OriginTrustedApp, nil
}

func (r *recorder) reopen() error {
	r.reopens++
	return nil
}
func (r *recorder) close() error { return nil }

// The data keys' commands as kario_ta.h has them: each one's parameters,
// their kinds, sizes and bytes; one's argument as the kernel reads it;
// what the client refuses before it sends any; the TA's answers.
func TestDataCommands(t *testing.T) {
	class := []byte("kario-data-ce\x00" + strings.Repeat("s", 32))
	head := make([]byte, DataHeadLen)
	head[0] = DataVersion
	pinHead := bytes.Clone(head)
	pinHead[1] = DataFlagPIN
	copy(pinHead[2:18], bytes.Repeat([]byte{0x5a}, 16))
	pinHead[21] = 1
	pin := bytes.Repeat([]byte{7}, DataPINLen)
	blob := func(h []byte) []byte {
		b := append(bytes.Clone(h), bytes.Repeat([]byte{0xb1}, DataBlobLen-DataHeadLen)...)
		copy(b[DataWrapAt:], "wrapwrap")
		return b
	}
	id := bytes.Repeat([]byte{0x1d}, DataIDLen)
	key := bytes.Repeat([]byte{0x6b}, DataKeyLen)
	room := func(n int) []byte { return make([]byte, n) }
	type sent struct {
		kind uint32
		buf  []byte
	}
	check := func(t *testing.T, r *recorder, cmd uint32, want []sent) {
		t.Helper()
		if len(r.cmds) != 1 || r.cmds[0] != cmd {
			t.Fatalf("commands %v, want %d", r.cmds, cmd)
		}
		p := r.sent[0]
		if len(p) != len(want) {
			t.Fatalf("%d parameters, want %d", len(p), len(want))
		}
		for i, w := range want {
			if p[i].kind != w.kind || !bytes.Equal(p[i].buf, w.buf) {
				t.Errorf("parameter %d: kind %d %x, want %d %x", i, p[i].kind, p[i].buf, w.kind, w.buf)
			}
		}
	}

	t.Run("new", func(t *testing.T) {
		r := &recorder{out: map[int][]byte{2: blob(pinHead), 3: id}}
		b, got, err := newClient(r, time.Second).DataNew(class, pinHead, pin)
		if err != nil || !bytes.Equal(b, blob(pinHead)) || !bytes.Equal(got[:], id) {
			t.Fatalf("%x %x %v", b, got, err)
		}
		check(t, r, CmdDataNew, []sent{{paramMemrefIn, append(bytes.Clone(pinHead), class...)}, {paramMemrefIn, pin},
			{paramMemrefOut, room(DataBlobLen)}, {paramMemrefOut, room(DataIDLen)}})
	})
	t.Run("unwrap", func(t *testing.T) {
		r := &recorder{out: map[int][]byte{3: key}}
		got, err := newClient(r, time.Second).DataUnwrap(class, blob(head), nil)
		if err != nil || !bytes.Equal(got, key) {
			t.Fatalf("%x %v", got, err)
		}
		check(t, r, CmdDataUnwrap, []sent{{paramMemrefIn, class}, {paramMemrefIn, blob(head)}, {paramMemrefIn, nil}, {paramMemrefOut, room(DataKeyLen)}})
	})
	t.Run("rewrap", func(t *testing.T) {
		r := &recorder{out: map[int][]byte{3: blob(head)}}
		got, err := newClient(r, time.Second).DataRewrap(class, head, blob(pinHead), pin, nil)
		if err != nil || !bytes.Equal(got, blob(head)) {
			t.Fatalf("%x %v", got, err)
		}
		check(t, r, CmdDataRewrap, []sent{{paramMemrefIn, append(bytes.Clone(head), class...)}, {paramMemrefIn, blob(pinHead)}, {paramMemrefIn, pin},
			{paramMemrefOut, room(DataBlobLen)}})
	})
	t.Run("retire", func(t *testing.T) {
		r := &recorder{}
		if err := newClient(r, time.Second).DataRetire(class, []byte("wrapwrap")); err != nil {
			t.Fatal(err)
		}
		check(t, r, CmdDataRetire, []sent{{paramMemrefIn, class}, {paramMemrefIn, []byte("wrapwrap")}})
	})
	t.Run("destroy", func(t *testing.T) {
		dom := DataDomain(class)
		r := &recorder{}
		if err := newClient(r, time.Second).DataDestroy(dom); err != nil {
			t.Fatal(err)
		}
		check(t, r, CmdDataDestroy, []sent{{paramMemrefIn, dom}})
		r = &recorder{busy: 2}
		if err := newClient(r, time.Second).DataDestroy(dom); err != nil || len(r.cmds) != 3 {
			t.Errorf("after two busy answers: %v, %d commands", err, len(r.cmds))
		}
		r = &recorder{busy: destroyCalls + 1}
		if err := newClient(r, time.Second).DataDestroy(dom); !IsResult(err, ResultBusy) || len(r.cmds) != destroyCalls {
			t.Errorf("busy throughout: %v, %d commands", err, len(r.cmds))
		}
	})
	t.Run("the argument", func(t *testing.T) {
		p := []param{{kind: paramMemrefIn, buf: class}, {kind: paramMemrefIn, buf: blob(pinHead)}, {kind: paramMemrefIn, buf: pin}, {kind: paramMemrefOut, buf: room(DataKeyLen)}}
		offs, ok := layout(p, shmSize)
		if !ok || !slices.Equal(offs, []int{0, 48, 176, 208}) {
			t.Fatalf("layout: %v %v", offs, ok)
		}
		arg := make([]byte, invokeSize+numParams*paramSize)
		invokeArg(arg, 9, CmdDataUnwrap, p, offs, 4)
		want := make([]byte, invokeSize+numParams*paramSize)
		ne.PutUint32(want[0:], CmdDataUnwrap)
		ne.PutUint32(want[4:], 9)
		ne.PutUint32(want[20:], numParams)
		for i, q := range [][4]uint64{{paramMemrefIn, 0, 46, 4}, {paramMemrefIn, 48, DataBlobLen, 4}, {paramMemrefIn, 176, DataPINLen, 4}, {paramMemrefOut, 208, DataKeyLen, 4}} {
			for j, v := range q {
				ne.PutUint64(want[invokeSize+i*paramSize+j*8:], v)
			}
		}
		if !bytes.Equal(arg, want) {
			t.Errorf("invoke:\n got %x\nwant %x", arg, want)
		}
	})
	t.Run("refused before the TA", func(t *testing.T) {
		r := &recorder{}
		c := newClient(r, time.Second)
		other := func(i int, v byte) []byte {
			h := bytes.Clone(head)
			h[i] = v
			return h
		}
		for name, f := range map[string]func() error{
			"a long class":    func() error { _, _, err := c.DataNew(make([]byte, DataClassMax+1), head, nil); return err },
			"version 2":       func() error { _, _, err := c.DataNew(class, other(0, 2), nil); return err },
			"unknown flags":   func() error { _, _, err := c.DataNew(class, other(1, 2), nil); return err },
			"a short head":    func() error { _, _, err := c.DataNew(class, head[1:], nil); return err },
			"an unwanted PIN": func() error { _, _, err := c.DataNew(class, head, pin); return err },
			"no PIN":          func() error { _, _, err := c.DataNew(class, pinHead, nil); return err },
			"a short blob":    func() error { _, err := c.DataUnwrap(class, blob(head)[1:], nil); return err },
			"the blob's PIN":  func() error { _, err := c.DataUnwrap(class, blob(pinHead), nil); return err },
			"a short PIN":     func() error { _, err := c.DataRewrap(class, head, blob(pinHead), pin[1:], nil); return err },
			"the new PIN":     func() error { _, err := c.DataRewrap(class, pinHead, blob(head), nil, nil); return err },
			"a short wrap":    func() error { return c.DataRetire(class, []byte("wrap")) },
			"a short domain":  func() error { return c.DataDestroy(DataDomain(class)[1:]) },
		} {
			if err := f(); err == nil {
				t.Errorf("%s: no error", name)
			}
		}
		if len(r.cmds) != 0 {
			t.Errorf("sent %v", r.cmds)
		}
	})
	t.Run("the TA's answers", func(t *testing.T) {
		for _, res := range []uint32{ResultMACInvalid, ResultItemNotFound} {
			if _, err := newClient(&recorder{result: res}, time.Second).DataUnwrap(class, blob(head), nil); !IsResult(err, res) {
				t.Errorf("%#x: %v", res, err)
			}
		}
		if _, _, err := newClient(&recorder{out: map[int][]byte{2: blob(head), 3: id}}, time.Second).DataNew(class, pinHead, pin); err == nil {
			t.Error("a blob under another head than the one asked for")
		}
		if _, _, err := newClient(&recorder{out: map[int][]byte{2: blob(pinHead), 3: id[:8]}}, time.Second).DataNew(class, pinHead, pin); err == nil {
			t.Error("a short identifier")
		}
		if _, err := newClient(&recorder{out: map[int][]byte{3: key[:10]}}, time.Second).DataUnwrap(class, blob(head), nil); err == nil {
			t.Error("a short key")
		}
	})
}

// The PINs' commands as kario_ta.h has them (protocol 1.4, PIN_FORGET
// 1.5): their parameters, the counts and waits they answer, what the
// client refuses before it sends any. A command that counts a PIN's try
// is not sent again after the TA died (it may have counted it), the
// session opened anew for the next; any other is.
func TestPINCommands(t *testing.T) {
	class := []byte("kario-lock-pin\x00" + strings.Repeat("s", 32))
	pin := bytes.Repeat([]byte{7}, DataPINLen)
	r := &recorder{}
	if err := newClient(r, time.Second).PINEnroll(class, pin); err != nil {
		t.Fatal(err)
	}
	if len(r.cmds) != 1 || r.cmds[0] != CmdPINEnroll || len(r.sent[0]) != 2 || r.sent[0][0].kind != paramMemrefIn || !bytes.Equal(r.sent[0][0].buf, class) ||
		r.sent[0][1].kind != paramMemrefIn || !bytes.Equal(r.sent[0][1].buf, pin) {
		t.Errorf("enroll: %v %+v", r.cmds, r.sent)
	}
	r = &recorder{vals: map[int][2]uint32{2: {5, 30000}}}
	n, wait, err := newClient(r, time.Second).PINCheck(class, pin)
	if err != nil || n != 5 || wait != 30*time.Second {
		t.Errorf("check: %d %v %v", n, wait, err)
	}
	if len(r.cmds) != 1 || r.cmds[0] != CmdPINCheck || len(r.sent[0]) != 3 || r.sent[0][2].kind != paramValueOut || !bytes.Equal(r.sent[0][1].buf, pin) {
		t.Errorf("check: %v %+v", r.cmds, r.sent)
	}
	r = &recorder{vals: map[int][2]uint32{1: {12, 61000}}}
	n, wait, err = newClient(r, time.Second).PINTries(class)
	if err != nil || n != 12 || wait != 61*time.Second {
		t.Errorf("tries: %d %v %v", n, wait, err)
	}
	if len(r.cmds) != 1 || r.cmds[0] != CmdPINTries || len(r.sent[0]) != 2 || !bytes.Equal(r.sent[0][0].buf, class) || r.sent[0][1].kind != paramValueOut {
		t.Errorf("tries: %v %+v", r.cmds, r.sent)
	}
	if _, _, err := newClient(&recorder{result: ResultItemNotFound}, time.Second).PINCheck(class, pin); !IsResult(err, ResultItemNotFound) {
		t.Errorf("none enrolled: %v", err)
	}
	if _, _, err := newClient(&recorder{result: ResultItemNotFound}, time.Second).PINTries(class); !IsResult(err, ResultItemNotFound) {
		t.Errorf("tries, no record: %v", err)
	}
	r = &recorder{}
	if err := newClient(r, time.Second).PINForget(class); err != nil {
		t.Fatal(err)
	}
	if len(r.cmds) != 1 || r.cmds[0] != CmdPINForget || len(r.sent[0]) != 1 || r.sent[0][0].kind != paramMemrefIn || !bytes.Equal(r.sent[0][0].buf, class) {
		t.Errorf("forget: %v %+v", r.cmds, r.sent)
	}

	r = &recorder{}
	c := newClient(r, time.Second)
	for name, f := range map[string]func() error{
		"a short PIN":          func() error { return c.PINEnroll(class, pin[1:]) },
		"no PIN":               func() error { _, _, err := c.PINCheck(class, nil); return err },
		"a long class":         func() error { _, _, err := c.PINTries(make([]byte, DataClassMax+1)); return err },
		"forget, a long class": func() error { return c.PINForget(make([]byte, DataClassMax+1)) },
	} {
		if err := f(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if len(r.cmds) != 0 {
		t.Errorf("sent %v", r.cmds)
	}

	head := make([]byte, DataHeadLen)
	head[0], head[1] = DataVersion, DataFlagPIN
	blob := append(bytes.Clone(head), make([]byte, DataBlobLen-DataHeadLen)...)
	for name, f := range map[string]func(*Client) error{
		"check":  func(c *Client) error { _, _, err := c.PINCheck(class, pin); return err },
		"unwrap": func(c *Client) error { _, err := c.DataUnwrap(class, blob, pin); return err },
		"rewrap": func(c *Client) error { _, err := c.DataRewrap(class, head, blob, pin, pin); return err },
	} {
		r := &recorder{dead: 1}
		c := newClient(r, time.Second)
		if err := f(c); !IsResult(err, ResultTargetDead) || len(r.cmds) != 1 || r.reopens != 1 {
			t.Errorf("%s after the TA died: %v, %d commands, %d new sessions", name, err, len(r.cmds), r.reopens)
		}
		if _, _, err := c.PINTries(class); err != nil || len(r.cmds) != 2 {
			t.Errorf("%s: the next command: %v, %d commands", name, err, len(r.cmds))
		}
	}
	r = &recorder{dead: 1}
	if _, _, err := newClient(r, time.Second).PINTries(class); err != nil || len(r.cmds) != 2 || r.reopens != 1 {
		t.Errorf("tries after the TA died: %v, %d commands, %d new sessions", err, len(r.cmds), r.reopens)
	}
	r = &recorder{dead: 1}
	if err := newClient(r, time.Second).PINForget(class); err != nil || len(r.cmds) != 2 || r.reopens != 1 {
		t.Errorf("forget after the TA died: %v, %d commands, %d new sessions", err, len(r.cmds), r.reopens)
	}
}

// A session the TA refuses (a user neither root nor phone-keystored) is
// ErrRefused, the uid named, and still the TA's result; the TEE's own
// refusal and the TA's other results are not.
func TestSessionRefused(t *testing.T) {
	err := sessionErr(ResultAccessDenied, OriginTrustedApp, 1234)
	const want = "opening a session with Kario's TA: TEE result 0xffff0001 from the TA: Kario's TA answers root and phone-keystored alone, not uid 1234"
	if !errors.Is(err, ErrRefused) || !IsResult(err, ResultAccessDenied) || err.Error() != want {
		t.Errorf("refused by the TA: %v, want %s", err, want)
	}
	for _, c := range []struct{ result, origin uint32 }{
		{ResultAccessDenied, OriginTEE}, {ResultAccessDenied, OriginAPI}, {ResultItemNotFound, OriginTEE}, {ResultTargetDead, OriginTrustedApp},
	} {
		if err := sessionErr(c.result, c.origin, 1234); errors.Is(err, ErrRefused) || !IsResult(err, c.result) {
			t.Errorf("result %#x from origin %d: %v", c.result, c.origin, err)
		}
	}
}

// Without the TEE's driver Dial fails at once.
func TestDialNoDevice(t *testing.T) {
	if _, err := Dial(t.TempDir()+"/tee0", time.Second); err == nil || errors.Is(err, ErrTimeout) {
		t.Errorf("no device: %v", err)
	}
}
