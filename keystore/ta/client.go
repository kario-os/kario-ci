package ta

import (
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
	ResultCommunication  = 0xffff000e
	ResultShortBuffer    = 0xffff0010
	ResultTargetDead     = 0xffff3024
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

// call runs cmd with p: again in a new session when the TA died (none of
// the protocol's commands counts anything, so none is taken twice), and
// again with the room a memref output asks for.
func (c *Client) call(op string, cmd uint32, p []param) error {
	return c.run(op, func() error {
		result, origin, err := c.t.invoke(cmd, p)
		if err == nil && result == ResultTargetDead {
			if err := c.t.reopen(); err != nil {
				return fmt.Errorf("%s: the TA died, and a new session: %w", op, err)
			}
			result, origin, err = c.t.invoke(cmd, p)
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
// Ed25519 key in base64, the UUID and their bars.
const statementMax = StatementInMax + 128

// Statement is the TA's statement for nonce, deviceID and pubSM2, with
// the Ed25519 device key's public half and the TA's UUID put in by the
// TA (keystore.TEEStatement), and that key's signature of it. None of
// the three may hold "|".
func (c *Client) Statement(nonce, deviceID, pubSM2 string) (statement, sig []byte, err error) {
	const op = "the TA's statement"
	in := nonce + "|" + deviceID + "|" + pubSM2
	if strings.Count(in, "|") != 2 || len(in) > StatementInMax {
		return nil, nil, fmt.Errorf(`%s: a nonce, device ID and SM2 key without "|", %d bytes at most together`, op, StatementInMax-2)
	}
	p := []param{{kind: paramMemrefIn, buf: []byte(in)}, {kind: paramMemrefOut, buf: make([]byte, statementMax)}, {kind: paramMemrefOut, buf: make([]byte, SigLen)}}
	if err := c.call(op, CmdStatement, p); err != nil {
		return nil, nil, err
	}
	statement = p[1].buf[:min(p[1].n, len(p[1].buf))]
	sig = p[2].buf[:min(p[2].n, len(p[2].buf))]
	if len(sig) != SigLen {
		return nil, nil, fmt.Errorf("%s: a %d-byte signature, want %d", op, len(sig), SigLen)
	}
	return statement, sig, nil
}

// Close ends the session.
func (c *Client) Close() error {
	return c.run("closing the session with Kario's TA", c.t.close)
}
