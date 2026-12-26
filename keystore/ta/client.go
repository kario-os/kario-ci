package ta

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A TEE's results the client tells apart (GlobalPlatform's TEE Client
// and Internal Core APIs share them).
const (
	ResultAccessDenied   = 0xffff0001
	ResultAccessConflict = 0xffff0003
	ResultBadParameters  = 0xffff0006
	ResultItemNotFound   = 0xffff0008
	ResultNotSupported   = 0xffff000a
	ResultBusy           = 0xffff000d
	ResultCommunication  = 0xffff000e
	ResultShortBuffer    = 0xffff0010
	ResultTargetDead     = 0xffff3024
	ResultMACInvalid     = 0xffff3071
)

// Where a result came from (TEEC_ORIGIN_*): the client library, the
// transport to the TEE, the TEE itself, the TA.
const (
	OriginAPI        = 1
	OriginComms      = 2
	OriginTEE        = 3
	OriginTrustedApp = 4
)

// Error is a TEE's result other than success.
type Error struct {
	Op             string
	Result, Origin uint32
}

func (e *Error) Error() string {
	from := map[uint32]string{OriginAPI: "the client", OriginComms: "the transport", OriginTEE: "the TEE", OriginTrustedApp: "the TA"}[e.Origin]
	if from == "" {
		from = fmt.Sprintf("origin %d", e.Origin)
	}
	return fmt.Sprintf("%s: TEE result %#x from %s", e.Op, e.Result, from)
}

// IsResult: err is the TEE's result r.
func IsResult(err error, r uint32) bool {
	var e *Error
	return errors.As(err, &e) && e.Result == r
}

// ErrRefused: Kario's TA opened no session for this process's user: it
// answers root and phone-keystored's user alone (kario_ta.h).
var ErrRefused = errors.New("Kario's TA answers root and phone-keystored alone")

// sessionErr is the TEE's result for a session it did not open, for a
// client whose effective uid is euid: ErrRefused where the TA refused it.
func sessionErr(result, origin uint32, euid int) error {
	e := &Error{Op: "opening a session with Kario's TA", Result: result, Origin: origin}
	if result == ResultAccessDenied && origin == OriginTrustedApp {
		return fmt.Errorf("%w: %w, not uid %d", e, ErrRefused, euid)
	}
	return e
}

// ErrTimeout: the TEE did not answer within the client's limit. OP-TEE
// asks tee-supplicant for a TA's file and for its storage, and the kernel
// waits for tee-supplicant until it comes: without it, a command waits
// for good.
var ErrTimeout = errors.New("the TEE did not answer (is tee-supplicant running?)")

// The kinds of a command's parameters (TEE_IOCTL_PARAM_ATTR_TYPE_*).
const (
	paramNone      = 0
	paramValueIn   = 1
	paramValueOut  = 2
	paramMemrefIn  = 5
	paramMemrefOut = 6
)

// param is one of a command's parameters: a value (a and b, in or out)
// or a memref (in: buf's bytes; out: room for len(buf) bytes, and n the
// bytes the TA wrote, or with ResultShortBuffer the bytes it needs).
type param struct {
	kind uint32
	a, b uint32
	buf  []byte
	n    int
}

// transport is a session with the TA: the kernel's TEE driver (Dial), a
// fake in tests.
type transport interface {
	// invoke runs cmd in the session with p, at most four, filling in the
	// outputs; the TEE's result and where it came from.
	invoke(cmd uint32, p []param) (result, origin uint32, err error)
	// reopen opens a new session, after the TA died.
	reopen() error
	close() error
}

// outMax is the most a memref output may grow to after ResultShortBuffer.
const outMax = 4096

// Client is a session with Kario's TA. Its commands run one at a time,
// each within the client's limit: a TEE that does not answer is
// ErrTimeout after the limit, never a caller blocked for good (the
// command left waiting in the kernel ends when the TEE answers, or with
// the process).
type Client struct {
	t     transport
	limit time.Duration
	busy  chan struct{}
}

func newClient(t transport, limit time.Duration) *Client {
	return &Client{t: t, limit: limit, busy: make(chan struct{}, 1)}
}

// Dial opens a session with Kario's TA through the TEE driver's device
// (/dev/tee0), within limit, as every command after it.
func Dial(device string, limit time.Duration) (*Client, error) {
	type opened struct {
		t   transport
		err error
	}
	ch := make(chan opened, 1)
	go func() {
		t, err := openDevice(device)
		ch <- opened{t, err}
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case o := <-ch:
		if o.err != nil {
			return nil, o.err
		}
		return newClient(o.t, limit), nil
	case <-timer.C:
		go func() {
			if o := <-ch; o.err == nil {
				o.t.close()
			}
		}()
		return nil, fmt.Errorf("opening a session with Kario's TA: %w (%v)", ErrTimeout, limit)
	}
}

// run runs f alone, within the limit.
func (c *Client) run(op string, f func() error) error {
	timer := time.NewTimer(c.limit)
	defer timer.Stop()
	late := func(what string) error { return fmt.Errorf("%s: %w (%s, %v)", op, ErrTimeout, what, c.limit) }
	select {
	case c.busy <- struct{}{}:
	case <-timer.C:
		return late("an earlier command still waits")
	}
	done := make(chan error, 1)
	go func() {
		defer func() { <-c.busy }()
		done <- f()
	}()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return late("no answer")
	}
}

// counted: the commands that count a PIN's try (kario_ta.h).
func counted(cmd uint32) bool {
	return cmd == CmdPINCheck || cmd == CmdDataUnwrap || cmd == CmdDataRewrap
}

// call runs cmd with p: again in a new session when the TA died (a wrap
// a CmdDataNew or CmdDataRewrap made before it died is one more that the
// class's next CmdDataRetire destroys), but for a command that counts a
// PIN's try, which the TA may have counted before it died: its answer is
// ResultTargetDead, and the next command goes to the new session. And
// again with the room a memref output asks for.
func (c *Client) call(op string, cmd uint32, p []param) error {
	return c.run(op, func() error {
		result, origin, err := c.t.invoke(cmd, p)
		if err == nil && result == ResultTargetDead {
			if err := c.t.reopen(); err != nil {
				return fmt.Errorf("%s: the TA died, and a new session: %w", op, err)
			}
			if !counted(cmd) {
				result, origin, err = c.t.invoke(cmd, p)
			}
		}
		if err == nil && result == ResultShortBuffer {
			grown := false
			for i := range p {
				if p[i].kind == paramMemrefOut && p[i].n > len(p[i].buf) && p[i].n <= outMax {
					p[i].buf, grown = make([]byte, p[i].n), true
				}
			}
			if grown {
				result, origin, err = c.t.invoke(cmd, p)
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
		if result != 0 {
			return &Error{Op: op, Result: result, Origin: origin}
		}
		return nil
	})
}

// Version is the TA's protocol (major<<16 | minor) and the algorithms
// this TEE offers it (Offers).
func (c *Client) Version() (protocol, algs uint32, err error) {
	p := []param{{kind: paramValueOut}}
	if err := c.call("the TA's version", CmdVersion, p); err != nil {
		return 0, 0, err
	}
	return p[0].a, p[0].b, nil
}

// key runs a command on key of a whose answer is a public key.
func (c *Client) key(op string, cmd uint32, a Alg, key uint32) ([]byte, error) {
	p := []param{{kind: paramValueIn, a: uint32(a), b: key}, {kind: paramMemrefOut, buf: make([]byte, a.PubLen())}}
	if err := c.call(op, cmd, p); err != nil {
		return nil, err
	}
	pub := p[1].buf[:min(p[1].n, len(p[1].buf))]
	if len(pub) != a.PubLen() {
		return nil, fmt.Errorf("%s: a %d-byte public key, want %d", op, len(pub), a.PubLen())
	}
	return pub, nil
}

// Generate makes key of a in the TA and returns its public half;
// ResultAccessConflict when the TA has it already.
func (c *Client) Generate(a Alg, key uint32) ([]byte, error) {
	return c.key(fmt.Sprintf("generating the TA's %v key %d", a, key), CmdGenerate, a, key)
}

// PublicKey is the public half of key of a; ResultItemNotFound when the
// TA has none.
func (c *Client) PublicKey(a Alg, key uint32) ([]byte, error) {
	return c.key(fmt.Sprintf("the TA's %v key %d", a, key), CmdPublicKey, a, key)
}

// Sign is the TA's signature of msg (at most MsgMax bytes) with key of a.
func (c *Client) Sign(a Alg, key uint32, msg []byte) ([]byte, error) {
	op := fmt.Sprintf("signing with the TA's %v key %d", a, key)
	if len(msg) > MsgMax {
		return nil, fmt.Errorf("%s: a %d-byte message, the TA signs at most %d", op, len(msg), MsgMax)
	}
	p := []param{{kind: paramValueIn, a: uint32(a), b: key}, {kind: paramMemrefIn, buf: msg}, {kind: paramMemrefOut, buf: make([]byte, SigLen)}}
	if err := c.call(op, CmdSign, p); err != nil {
		return nil, err
	}
	sig := p[2].buf[:min(p[2].n, len(p[2].buf))]
	if len(sig) != SigLen {
		return nil, fmt.Errorf("%s: a %d-byte signature, want %d", op, len(sig), SigLen)
	}
	return sig, nil
}

// statementMax is the longest statement: the longest input, the tag, the
// Ed25519 key in base64, the UUID and their bars; statementV1Max with the
// P-256 key in base64 and its bar too.
const (
	statementMax   = StatementInMax + 128
	statementV1Max = StatementInMax + 256
)

// Statement is the TA's statement for nonce, deviceID and pubSM2, with
// the Ed25519 device key's public half and the TA's UUID put in by the
// TA (keystore.TEEStatement), and that key's signature of it. None of
// the three may hold "|".
func (c *Client) Statement(nonce, deviceID, pubSM2 string) (statement, sig []byte, err error) {
	return c.statement("the TA's statement", CmdStatement, statementMax, nonce, deviceID, pubSM2)
}

// StatementV1 is Statement's version 1 (protocol 1.7): the P-256 device
// key's public half put in by the TA too, after pubSM2, empty where the
// TA has none (keystore.TEEStatementV1).
func (c *Client) StatementV1(nonce, deviceID, pubSM2 string) (statement, sig []byte, err error) {
	return c.statement("the TA's statement v1", CmdStatementV1, statementV1Max, nonce, deviceID, pubSM2)
}

func (c *Client) statement(op string, cmd uint32, room int, nonce, deviceID, pubSM2 string) (statement, sig []byte, err error) {
	in := nonce + "|" + deviceID + "|" + pubSM2
	if strings.Count(in, "|") != 2 || len(in) > StatementInMax {
		return nil, nil, fmt.Errorf(`%s: a nonce, device ID and SM2 key without "|", %d bytes at most together`, op, StatementInMax-2)
	}
	p := []param{{kind: paramMemrefIn, buf: []byte(in)}, {kind: paramMemrefOut, buf: make([]byte, room)}, {kind: paramMemrefOut, buf: make([]byte, SigLen)}}
	if err := c.call(op, cmd, p); err != nil {
		return nil, nil, err
	}
	statement = p[1].buf[:min(p[1].n, len(p[1].buf))]
	sig = p[2].buf[:min(p[2].n, len(p[2].buf))]
	if len(sig) != SigLen {
		return nil, nil, fmt.Errorf("%s: a %d-byte signature, want %d", op, len(sig), SigLen)
	}
	return statement, sig, nil
}

// dataIn checks what the REE hands the data keys' commands: a class of
// at most DataClassMax bytes; a head (nil where there is none) of
// DataVersion with known flags; a blob (nil where there is none) of
// DataBlobLen bytes with such a head; and the stretched PINs, each
// DataPINLen bytes where its head's flags want one, else none.
func dataIn(class, head, blob, old, pin []byte) error {
	want := func(h []byte) int {
		if h[1]&DataFlagPIN != 0 {
			return DataPINLen
		}
		return 0
	}
	ok := func(h []byte) bool {
		return len(h) >= DataHeadLen && h[0] == DataVersion && h[1]&^DataFlagPIN == 0
	}
	switch {
	case len(class) > DataClassMax:
		return fmt.Errorf("a %d-byte class, the TA takes at most %d", len(class), DataClassMax)
	case head != nil && (len(head) != DataHeadLen || !ok(head)):
		return fmt.Errorf("not a head of version %d", DataVersion)
	case blob != nil && (len(blob) != DataBlobLen || !ok(blob)):
		return fmt.Errorf("not a blob of version %d", DataVersion)
	case blob != nil && len(old) != want(blob):
		return fmt.Errorf("a %d-byte stretched PIN for a blob that wants %d", len(old), want(blob))
	case head != nil && len(pin) != want(head):
		return fmt.Errorf("a %d-byte stretched PIN for a head that wants %d", len(pin), want(head))
	}
	return nil
}

// dataBlob is the blob a memref output holds, checked against the head it
// was asked under: the TA put in the wrap only.
func dataBlob(p param, head []byte) ([]byte, error) {
	blob := p.buf[:min(p.n, len(p.buf))]
	if len(blob) != DataBlobLen || !bytes.Equal(blob[:DataWrapAt], head[:DataWrapAt]) {
		return nil, fmt.Errorf("a %d-byte blob, not one of %d under the head asked for", len(blob), DataBlobLen)
	}
	return blob, nil
}

// DataNew has the TA make a data class's key and wrap it under head
// (DataHeadLen bytes; the TA puts in the wrap) and pin, a stretched PIN
// where the head's flags want one: the blob and the key's fscrypt
// identifier. The key stays in the TA. From protocol 1.6
// ResultAccessConflict, nothing made, for a head under a PIN where the
// class has a verifier (PINEnroll).
func (c *Client) DataNew(class, head, pin []byte) ([]byte, [DataIDLen]byte, error) {
	const op = "a new data key in the TA"
	var id [DataIDLen]byte
	if err := dataIn(class, head, nil, nil, pin); err != nil {
		return nil, id, fmt.Errorf("%s: %w", op, err)
	}
	p := []param{{kind: paramMemrefIn, buf: append(bytes.Clone(head), class...)}, {kind: paramMemrefIn, buf: pin},
		{kind: paramMemrefOut, buf: make([]byte, DataBlobLen)}, {kind: paramMemrefOut, buf: make([]byte, DataIDLen)}}
	if err := c.call(op, CmdDataNew, p); err != nil {
		return nil, id, err
	}
	blob, err := dataBlob(p[2], head)
	if err != nil {
		return nil, id, fmt.Errorf("%s: %w", op, err)
	}
	if p[3].n != DataIDLen {
		return nil, id, fmt.Errorf("%s: a %d-byte identifier, want %d", op, p[3].n, DataIDLen)
	}
	copy(id[:], p[3].buf)
	return blob, id, nil
}

// DataUnwrap is the key that blob, class's, wraps, with pin as for
// DataNew: ResultMACInvalid where pin is not the one or the blob was
// changed, ResultItemNotFound where its wrap was retired or is another
// class's, ResultAccessDenied, pin not tried, while the wait after the
// class's last wrong PIN is on (protocol 1.4: PINTries), and from
// protocol 1.6 ResultAccessConflict, pin not tried, where the class has a
// verifier (PINEnroll). The caller clears it.
func (c *Client) DataUnwrap(class, blob, pin []byte) ([]byte, error) {
	const op = "unwrapping a data key in the TA"
	if err := dataIn(class, nil, blob, pin, nil); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	p := []param{{kind: paramMemrefIn, buf: class}, {kind: paramMemrefIn, buf: blob}, {kind: paramMemrefIn, buf: pin},
		{kind: paramMemrefOut, buf: make([]byte, DataKeyLen)}}
	if err := c.call(op, CmdDataUnwrap, p); err != nil {
		clear(p[3].buf)
		return nil, err
	}
	if p[3].n != DataKeyLen {
		clear(p[3].buf)
		return nil, fmt.Errorf("%s: a %d-byte key, want %d", op, p[3].n, DataKeyLen)
	}
	return p[3].buf, nil
}

// DataRewrap wraps the key of blob, class's, under old as for DataUnwrap,
// anew under head and pin as for DataNew, in a new wrap: the new blob.
// The key stays in the TA. ResultAccessConflict, no new wrap, as for
// those two.
func (c *Client) DataRewrap(class, head, blob, old, pin []byte) ([]byte, error) {
	const op = "rewrapping a data key in the TA"
	if err := dataIn(class, head, blob, old, pin); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	pins := append(bytes.Clone(old), pin...)
	defer clear(pins)
	p := []param{{kind: paramMemrefIn, buf: append(bytes.Clone(head), class...)}, {kind: paramMemrefIn, buf: blob}, {kind: paramMemrefIn, buf: pins},
		{kind: paramMemrefOut, buf: make([]byte, DataBlobLen)}}
	if err := c.call(op, CmdDataRewrap, p); err != nil {
		return nil, err
	}
	nb, err := dataBlob(p[3], head)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return nb, nil
}

// DataRetire has the TA destroy the secret of every wrap of class but
// keep (a blob's DataWrapLen bytes at DataWrapAt): ResultItemNotFound, and
// nothing destroyed, where the TA has no such wrap.
func (c *Client) DataRetire(class, keep []byte) error {
	const op = "retiring a data key's wraps in the TA"
	if err := dataIn(class, nil, nil, nil, nil); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if len(keep) != DataWrapLen {
		return fmt.Errorf("%s: a %d-byte wrap, want %d", op, len(keep), DataWrapLen)
	}
	return c.call(op, CmdDataRetire, []param{{kind: paramMemrefIn, buf: class}, {kind: paramMemrefIn, buf: keep}})
}

// destroyCalls is how many times DataDestroy sends CmdDataDestroy while
// the TA answers ResultBusy, more wraps left than one call destroys.
const destroyCalls = 8

// DataDestroy has the TA destroy every wrap of domain, a class's
// (DataDomain): the keys they wrap never open again. None there is no
// error. Root's alone (RootOnly).
func (c *Client) DataDestroy(domain []byte) error {
	const op = "destroying a data class's wraps in the TA"
	if len(domain) != DataDomLen {
		return fmt.Errorf("%s: a %d-byte domain, want %d", op, len(domain), DataDomLen)
	}
	var err error
	for range destroyCalls {
		if err = c.call(op, CmdDataDestroy, []param{{kind: paramMemrefIn, buf: domain}}); !IsResult(err, ResultBusy) {
			break
		}
	}
	return err
}

// pinIn checks a PIN command's class and stretched PIN.
func pinIn(class, pin []byte) error {
	if err := dataIn(class, nil, nil, nil, nil); err != nil {
		return err
	}
	if len(pin) != DataPINLen {
		return fmt.Errorf("a %d-byte stretched PIN, want %d", len(pin), DataPINLen)
	}
	return nil
}

// PINEnroll has the TA keep the verifier of pin, class's stretched PIN
// (protocol 1.4): the count of wrong tries stays as it is. From protocol
// 1.6 ResultAccessConflict, nothing kept, where the class has keys under
// a PIN, whose wrong tries the count is (DataNew, DataUnwrap): a right
// PINCheck of a verifier the caller knows would take it back.
func (c *Client) PINEnroll(class, pin []byte) error {
	const op = "enrolling a PIN in the TA"
	if err := pinIn(class, pin); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return c.call(op, CmdPINEnroll, []param{{kind: paramMemrefIn, buf: class}, {kind: paramMemrefIn, buf: pin}})
}

// PINCheck has the TA check pin, class's stretched PIN, the try counted
// there before the check unless the wait after the last wrong one is on:
// the wrong tries in a row after it (0: it was right) and the wait before
// the next is checked. ResultItemNotFound where none was enrolled.
func (c *Client) PINCheck(class, pin []byte) (failures int, wait time.Duration, err error) {
	const op = "checking a PIN in the TA"
	if err := pinIn(class, pin); err != nil {
		return 0, 0, fmt.Errorf("%s: %w", op, err)
	}
	p := []param{{kind: paramMemrefIn, buf: class}, {kind: paramMemrefIn, buf: pin}, {kind: paramValueOut}}
	if err := c.call(op, CmdPINCheck, p); err != nil {
		return 0, 0, err
	}
	return int(p[2].a), time.Duration(p[2].b) * time.Millisecond, nil
}

// PINTries is the wrong tries in a row of class's PIN as the TA counts
// them, and the wait left before the next is checked; from protocol 1.5
// ResultItemNotFound where the TA keeps no record of the class's domain.
func (c *Client) PINTries(class []byte) (failures int, wait time.Duration, err error) {
	const op = "the wrong tries of a PIN in the TA"
	if err := dataIn(class, nil, nil, nil, nil); err != nil {
		return 0, 0, fmt.Errorf("%s: %w", op, err)
	}
	p := []param{{kind: paramMemrefIn, buf: class}, {kind: paramValueOut}}
	if err := c.call(op, CmdPINTries, p); err != nil {
		return 0, 0, err
	}
	return int(p[1].a), time.Duration(p[1].b) * time.Millisecond, nil
}

// PINForget has the TA drop class's verifier (protocol 1.5): its record
// goes where it counts no wrong try, and keeps the count otherwise. From
// protocol 1.6 ResultAccessConflict, the record kept, where the class has
// keys under a PIN.
func (c *Client) PINForget(class []byte) error {
	const op = "forgetting a PIN in the TA"
	if err := dataIn(class, nil, nil, nil, nil); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return c.call(op, CmdPINForget, []param{{kind: paramMemrefIn, buf: class}})
}

// Close ends the session.
func (c *Client) Close() error {
	return c.run("closing the session with Kario's TA", c.t.close)
}
