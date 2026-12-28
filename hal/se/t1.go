package se

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// T1 is the link to NXP's eSE over its SPI (the SN220's JCOP, through
// kario-bsp's p73 driver, p73_linux.go): ISO 7816-3's T=1 as NXP's Android
// HAL frames it (AOSP hardware/nxp/secure_element snxxx, libese-teq1
// nxp-ese/lib/phNxpEseProto7816_3.cpp), not GlobalPlatform's T=1' for SPI,
// whose block differs (two length bytes, a CRC, other NADs and S-blocks).
// A block is NAD, PCB, LEN (FF and two bytes big-endian above 254), INF
// and an XOR of every byte but the NAD; the host's NAD is 5A, the eSE's
// A5. The host clocks bytes in until the eSE's NAD comes (00 and FF are
// idle). The eSE's S(INTERFACE RESET) answer carries its ATR, NXP's own
// (vendor, BWT in ms, IFSC, channels: atrIFSC and atrBWT); a WTX is
// answered with 01 whatever it asks, as NXP's HAL does.
//
// The link comes up at the first exchange and after one failed (an
// interface reset, then, if the eSE stays silent, a cold reset through
// the NFC controller and one more); every reset ends the eSE's logical
// channels.
type T1 struct {
	open func() (io.ReadWriteCloser, error)

	mu     sync.Mutex
	dev    io.ReadWriteCloser
	broken bool
	atr    []byte
	ifsc   int
	bwt    time.Duration
	ns, nr byte

	// minWait: the least the host waits for a block; poll: between reads
	// that found nothing; guard: before each write (the HAL's 200 µs);
	// wtxDelay: before a WTX's answer (the HAL's 10 ms).
	minWait, poll, guard, wtxDelay time.Duration
}

// DefaultWait is the least the host waits for a block, whatever BWT the
// ATR gives: NXP's HAL polls for about 1.3 s.
const DefaultWait = 1300 * time.Millisecond

// NewT1 is the link over the device open opens, waiting at least wait
// for each block. A device with a ColdReset method (p73) is cold reset
// when the eSE does not answer.
func NewT1(open func() (io.ReadWriteCloser, error), wait time.Duration) *T1 {
	return &T1{open: open, minWait: wait, poll: time.Millisecond,
		guard: 200 * time.Microsecond, wtxDelay: 10 * time.Millisecond}
}

var (
	ErrTimeout = errors.New("the secure element did not answer in time")
	ErrLink    = errors.New("the link to the secure element broke down")
)

const (
	nadHost = 0x5A
	nadESE  = 0xA5

	pcbI     = 0x00
	pcbR     = 0x80
	pcbS     = 0xC0
	pcbMore  = 0x20
	pcbSResp = 0x20

	sResynch   = 0x00
	sAbort     = 0x02
	sWTX       = 0x03
	sIntfReset = 0x04
	sEndAPDU   = 0x05

	rEDC   = 0x01
	rOther = 0x02

	// maxINF: the p73 driver moves at most 780 bytes in one transfer.
	maxINF = 780 - 6
	// maxErrors: bad blocks in a row before S(RESYNCH) (the HAL's frame
	// retry count); maxWTX: WTX requests in one exchange (the HAL's).
	maxErrors = 3
	maxWTX    = 500
	// The ATR's BWT and default IFSC (phNxpEseProto7816_3.h's
	// phNxpEseProto7816_ATR_Info, from the INF's start).
	atrBWT  = 8
	atrIFSC = 13
)

type t1Block struct {
	pcb byte
	inf []byte
}

func (b t1Block) isI() bool     { return b.pcb&0x80 == 0 }
func (b t1Block) isR() bool     { return b.pcb&0xC0 == pcbR }
func (b t1Block) isS() bool     { return b.pcb&0xC0 == pcbS }
func (b t1Block) ns() byte      { return b.pcb >> 6 & 1 }
func (b t1Block) nr() byte      { return b.pcb >> 4 & 1 }
func (b t1Block) more() bool    { return b.pcb&pcbMore != 0 }
func (b t1Block) sType() byte   { return b.pcb & 0x1F }
func (b t1Block) sResp() bool   { return b.pcb&pcbSResp != 0 }
func (b t1Block) rError() bool  { return b.pcb&0x0F != 0 }
func sReq(typ byte) t1Block     { return t1Block{pcb: pcbS | typ} }
func rBlock(nr, e byte) t1Block { return t1Block{pcb: pcbR | nr<<4 | e} }

func lrc(b []byte) byte {
	var x byte
	for _, c := range b {
		x ^= c
	}
	return x
}

// encodeBlock is b as nad sends it.
func encodeBlock(nad byte, b t1Block) []byte {
	out := []byte{nad, b.pcb}
	if n := len(b.inf); n > 254 {
		out = append(out, 0xFF, byte(n>>8), byte(n))
	} else {
		out = append(out, byte(n))
	}
	out = append(out, b.inf...)
	return append(out, lrc(out[1:]))
}

var (
	errSilent  = errors.New("no block")
	errCorrupt = errors.New("a corrupted block")
)

// ATR brings the link up if it is not and answers the eSE's ATR.
func (t *T1) ATR() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.up(); err != nil {
		return nil, err
	}
	return append([]byte(nil), t.atr...), nil
}

// Transceive sends one command APDU and answers the eSE's response.
func (t *T1) Transceive(apdu []byte) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.up(); err != nil {
		return nil, err
	}
	r, err := t.exchange(apdu, false)
	if err != nil {
		t.broken = true
	}
	return r, err
}

// Close ends the eSE's session (S(END OF APDU SESSION), which lets it
// sleep) and closes the device.
func (t *T1) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dev == nil {
		return nil
	}
	if !t.broken {
		t.request(sEndAPDU, nil, t.wait(1))
	}
	err := t.dev.Close()
	t.dev = nil
	return err
}

func (t *T1) up() error {
	if t.dev != nil && !t.broken {
		return nil
	}
	if t.dev == nil {
		dev, err := t.open()
		if err != nil {
			return err
		}
		t.dev = dev
	}
	err := t.reset()
	if c, ok := t.dev.(interface{ ColdReset() error }); err != nil && ok {
		if err = c.ColdReset(); err == nil {
			err = t.reset()
		}
	}
	if err != nil {
		t.dev.Close()
		t.dev = nil
		return err
	}
	t.broken = false
	return nil
}

// reset is the eSE's interface reset: block numbers start again, its
// channels close, and its answer is the ATR.
func (t *T1) reset() error {
	atr, err := t.request(sIntfReset, nil, t.minWait)
	if err != nil {
		return err
	}
	t.atr, t.ns, t.nr = atr, 0, 0
	t.ifsc, t.bwt = 254, 0
	if len(atr) > atrIFSC {
		if n := int(atr[atrIFSC]); n > 0 && n < t.ifsc {
			t.ifsc = n
		}
	}
	if len(atr) > atrBWT+1 {
		t.bwt = time.Duration(int(atr[atrBWT])<<8|int(atr[atrBWT+1])) * time.Millisecond
	}
	return nil
}

// wait is how long the host waits for a block, mult times its BWT.
func (t *T1) wait(mult int) time.Duration {
	return max(t.bwt, t.minWait) * time.Duration(mult)
}

// request sends the S-block request typ and answers its response's INF;
// a corrupted answer and a first silence send the request again.
func (t *T1) request(typ byte, inf []byte, wait time.Duration) ([]byte, error) {
	req := sReq(typ)
	req.inf = inf
	if err := t.send(req); err != nil {
		return nil, err
	}
	errs, silent, wtx := 0, 0, 0
	w := wait
	for {
		b, err := t.recv(w)
		w = wait
		switch {
		case errors.Is(err, errSilent):
			if silent++; silent > 1 {
				return nil, ErrTimeout
			}
		case errors.Is(err, errCorrupt):
			if errs++; errs > maxErrors {
				return nil, ErrLink
			}
		case err != nil:
			return nil, err
		case b.isS() && !b.sResp() && b.sType() == sWTX:
			if wtx++; wtx > maxWTX {
				return nil, ErrLink
			}
			if err := t.answerWTX(); err != nil {
				return nil, err
			}
			w = wait * time.Duration(wtxMult(b))
			continue
		case b.isS() && b.sResp() && b.sType() == typ:
			return b.inf, nil
		default:
			if errs++; errs > maxErrors {
				return nil, ErrLink
			}
		}
		if err := t.send(req); err != nil {
			return nil, err
		}
	}
}

func wtxMult(b t1Block) int {
	if len(b.inf) == 1 && b.inf[0] > 0 {
		return int(b.inf[0])
	}
	return 1
}

func (t *T1) answerWTX() error {
	time.Sleep(t.wtxDelay)
	return t.send(t1Block{pcb: pcbS | pcbSResp | sWTX, inf: []byte{0x01}})
}

// exchange sends apdu in I-blocks of at most IFSC bytes, chained, and
// gathers the eSE's chained answer. A corrupted block is refused with
// an R-block naming the one expected, which the eSE sends again; an
// R-block from the eSE that does not acknowledge the last I-block, and a
// first silence, send the last block again. After maxErrors in a row
// the block numbers are resynchronised, once; the command starts over
// then only while the eSE cannot have had all of it.
func (t *T1) exchange(apdu []byte, resynched bool) ([]byte, error) {
	var chunks [][]byte
	for rest := apdu; ; {
		n := min(len(rest), t.ifsc)
		chunks = append(chunks, rest[:n])
		if rest = rest[n:]; len(rest) == 0 {
			break
		}
	}
	var (
		i, errs, silent, wtx int
		resp                 []byte
		answering            bool
		lastI, last          t1Block
	)
	sendI := func() error {
		lastI = t1Block{pcb: pcbI | t.ns<<6, inf: chunks[i]}
		if i < len(chunks)-1 {
			lastI.pcb |= pcbMore
		}
		t.ns ^= 1
		last = lastI
		return t.send(lastI)
	}
	if err := sendI(); err != nil {
		return nil, err
	}
	wait := t.wait(1)
	for {
		b, err := t.recv(wait)
		wait = t.wait(1)
		var nack byte
		switch {
		case errors.Is(err, errSilent):
			if silent++; silent > 1 {
				return nil, ErrTimeout
			}
			if err := t.send(last); err != nil {
				return nil, err
			}
			continue
		case errors.Is(err, errCorrupt):
			nack = rEDC
		case err != nil:
			return nil, err
		case b.isS() && !b.sResp() && b.sType() == sWTX:
			if wtx++; wtx > maxWTX {
				return nil, ErrLink
			}
			if err := t.answerWTX(); err != nil {
				return nil, err
			}
			wait = t.wait(wtxMult(b))
			continue
		case b.isS() && !b.sResp() && b.sType() == sAbort:
			return nil, fmt.Errorf("%w: the eSE aborted the exchange", ErrLink)
		case b.isI() && lastI.more() && !answering, b.isI() && b.ns() != t.nr:
			nack = rOther
		case b.isI():
			silent, errs, answering = 0, 0, true
			t.nr ^= 1
			if resp = append(resp, b.inf...); !b.more() {
				return resp, nil
			}
			last = rBlock(t.nr, 0)
			if err := t.send(last); err != nil {
				return nil, err
			}
			continue
		case b.isR() && !answering && !b.rError() && b.nr() != lastI.ns() && lastI.more():
			silent, errs = 0, 0
			i++
			if err := sendI(); err != nil {
				return nil, err
			}
			continue
		case b.isR():
		default:
			nack = rOther
		}
		if errs++; errs > maxErrors && resynched {
			return nil, ErrLink
		} else if errs > maxErrors {
			return t.resynch(apdu, answering || !lastI.more())
		}
		if nack != 0 {
			last = rBlock(t.nr, nack)
		}
		if err := t.send(last); err != nil {
			return nil, err
		}
	}
}

// resynch is S(RESYNCH): both sides' block numbers start again. A command
// the eSE may have had all of is not sent twice.
func (t *T1) resynch(apdu []byte, whole bool) ([]byte, error) {
	if _, err := t.request(sResynch, nil, t.wait(1)); err != nil {
		return nil, err
	}
	t.ns, t.nr = 0, 0
	if whole {
		return nil, fmt.Errorf("%w: the exchange was lost, the command may have run", ErrLink)
	}
	return t.exchange(apdu, true)
}

func (t *T1) send(b t1Block) error {
	time.Sleep(t.guard)
	_, err := t.dev.Write(encodeBlock(nadHost, b))
	return err
}

// recv reads the eSE's next block, waiting at most wait for its NAD:
// errSilent when none came, errCorrupt for a block that does not check
// (bytes that are neither idle nor a NAD, a length beyond what the link
// carries, a wrong LRC), after the rest of it is read away.
func (t *T1) recv(wait time.Duration) (t1Block, error) {
	deadline := time.Now().Add(wait)
	head := make([]byte, 2)
	for {
		if err := t.read(head); err != nil {
			return t1Block{}, err
		}
		if head[0] == nadESE {
			break
		}
		idle := head[0] == 0x00 || head[0] == 0xFF
		if idle && head[1] == nadESE {
			if err := t.read(head[1:]); err != nil {
				return t1Block{}, err
			}
			break
		}
		if !idle || head[1] != 0x00 && head[1] != 0xFF {
			return t1Block{}, t.flush()
		}
		if time.Now().After(deadline) {
			return t1Block{}, errSilent
		}
		time.Sleep(t.poll)
	}
	b := t1Block{pcb: head[1]}
	n := make([]byte, 1, 3)
	if err := t.read(n); err != nil {
		return t1Block{}, err
	}
	size := int(n[0])
	if size == 0xFF {
		n = n[:3]
		if err := t.read(n[1:]); err != nil {
			return t1Block{}, err
		}
		size = int(n[1])<<8 | int(n[2])
	}
	if size > maxINF {
		return t1Block{}, t.flush()
	}
	rest := make([]byte, size+1)
	if err := t.read(rest); err != nil {
		return t1Block{}, err
	}
	b.inf = rest[:size]
	if lrc(append(append([]byte{b.pcb}, n...), rest...)) != 0 {
		return t1Block{}, errCorrupt
	}
	return b, nil
}

// flush reads away what is left of a corrupted block.
func (t *T1) flush() error {
	if err := t.read(make([]byte, 256)); err != nil {
		return err
	}
	return errCorrupt
}

// read fills p, in transfers the driver takes.
func (t *T1) read(p []byte) error {
	for len(p) > 0 {
		n, err := t.dev.Read(p[:min(len(p), maxINF+6)])
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrUnexpectedEOF
		}
		p = p[n:]
	}
	return nil
}
