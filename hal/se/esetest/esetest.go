// Package esetest is a fake of NXP's eSE at the far end of its SPI, for
// tests of what reaches it through hal/se's T1: a goroutine plays the eSE's
// side of NXP's T=1 over two pipes, and the host's side clocks in idle
// bytes (00) whenever the eSE has nothing to send, as kario-bsp's p73
// driver gives them. Its card has logical channels, applets that answer
// a SELECT, and an ARA-M with the rules a test gives.
package esetest

import (
	"bytes"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/kario-os/kario/hal/se"
)

// ATR is the fake's ATR as NXP's eSE gives it in S(INTERFACE RESET)'s
// answer: vendor ID (the last byte its OS version), DLL-IC, BGT, BWT 50
// ms, maximum frequency, checksum, default IFSC 254, 20 channels, maximum
// IFSC, capabilities.
var ATR = []byte{0x04, 0x78, 0x00, 0x00, 0x21, 0x01, 0x00, 0x01, 0x00, 0x32, 0x00, 0x00, 0x00, 0xFE, 0x14, 0x01, 0x07, 0x00, 0x00}

// ESE is the fake. Its fields set what it does next; a test changes them
// between exchanges, under its lock (Set).
type ESE struct {
	mu sync.Mutex
	// IFSD: the most INF bytes it puts in one block, so a longer answer
	// is chained.
	IFSD int
	// WTX: WTX requests before its next answer; Corrupt: blocks it sends
	// with a wrong LRC; Junk: blocks it sends as bytes that are no block;
	// Silent: it answers nothing at all.
	WTX, Corrupt, Junk int
	Silent             bool
	// Rules: what its ARA-M answers GET DATA (All) with, nil for no ARA-M;
	// Refresh: its refresh tag (eight bytes) for GET DATA (Refresh), nil
	// for none; Applets: the AIDs besides the ISD that answer a SELECT.
	Rules   []byte
	Refresh []byte
	Applets [][]byte
	// Held: the answer to the next other command, kept back behind 61xx
	// until a GET RESPONSE.
	Held []byte

	// Seen: the PCB of every block the host sent; Resets: interface
	// resets; ColdResets: the device's cold resets.
	Seen       []byte
	Resets     int
	ColdResets int
	// Commands: every APDU the card had, by channel and as the host sent it.
	Commands [][]byte

	open     map[int]bool
	held     []byte
	host, me *os.File // the host's ends: it writes host, reads me
	in, out  *os.File // the eSE's
	closed   chan struct{}
	opens    int
}

// New starts a fake eSE.
func New() *ESE {
	e := &ESE{IFSD: 254, open: map[int]bool{}, closed: make(chan struct{})}
	var err error
	if e.in, e.host, err = os.Pipe(); err != nil {
		panic(err)
	}
	if e.me, e.out, err = os.Pipe(); err != nil {
		panic(err)
	}
	go e.run()
	return e
}

// ISDAnswer is what the issuer security domain answers its SELECT
// with: its FCI (the AID alone) and 9000.
func ISDAnswer() []byte {
	return append(append([]byte{0x6F, 0x0A, 0x84, 0x08}, se.ISDAID...), 0x90, 0x00)
}

// Set changes the fake under its lock.
func (e *ESE) Set(f func(*ESE)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f(e)
}

// Get reads the fake under its lock.
func (e *ESE) Get(f func(*ESE)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f(e)
}

// Stop ends the fake.
func (e *ESE) Stop() {
	e.host.Close()
	e.out.Close()
	<-e.closed
	e.in.Close()
	e.me.Close()
}

// Open is the device's open, for hal/se's NewT1: every open is the
// same device, as the p73 driver has one.
func (e *ESE) Open() (io.ReadWriteCloser, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.opens++
	return dev{e}, nil
}

// Opens is how often the device was opened.
func (e *ESE) Opens() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.opens
}

type dev struct{ e *ESE }

func (d dev) Write(p []byte) (int, error) { return d.e.host.Write(p) }

func (d dev) Read(p []byte) (int, error) {
	if err := d.e.me.SetReadDeadline(time.Now().Add(time.Millisecond)); err != nil {
		return 0, err
	}
	n, err := io.ReadFull(d.e.me, p)
	if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		return n, err
	}
	clear(p[n:])
	return len(p), nil
}

func (d dev) Close() error { return nil }

func (d dev) ColdReset() error {
	d.e.mu.Lock()
	defer d.e.mu.Unlock()
	d.e.ColdResets++
	d.e.Silent = false
	return nil
}

const (
	nadHost = 0x5A
	nadESE  = 0xA5
)

type block struct {
	pcb byte
	inf []byte
}

func lrc(b []byte) byte {
	var x byte
	for _, c := range b {
		x ^= c
	}
	return x
}

func encode(b block) []byte {
	out := []byte{nadESE, b.pcb}
	if n := len(b.inf); n > 254 {
		out = append(out, 0xFF, byte(n>>8), byte(n))
	} else {
		out = append(out, byte(n))
	}
	out = append(out, b.inf...)
	return append(out, lrc(out[1:]))
}

var errBad = errors.New("a bad block")

// recv reads the host's next block.
func (e *ESE) recv() (block, error) {
	head := make([]byte, 3)
	if _, err := io.ReadFull(e.in, head); err != nil {
		return block{}, err
	}
	n := int(head[2])
	lenBytes := head[2:]
	if n == 0xFF {
		ext := make([]byte, 2)
		if _, err := io.ReadFull(e.in, ext); err != nil {
			return block{}, err
		}
		n = int(ext[0])<<8 | int(ext[1])
		lenBytes = append(lenBytes, ext...)
	}
	rest := make([]byte, n+1)
	if _, err := io.ReadFull(e.in, rest); err != nil {
		return block{}, err
	}
	b := block{pcb: head[1], inf: rest[:n]}
	if head[0] != nadHost || lrc(append(append([]byte{b.pcb}, lenBytes...), rest...)) != 0 {
		return b, errBad
	}
	return b, nil
}

// run is the eSE's side of the link: block numbers, chaining both ways,
// the R-blocks that ask a block again, S-blocks.
func (e *ESE) run() {
	defer close(e.closed)
	var (
		ns, nr  byte
		cmd     []byte
		pending [][]byte
		last    []byte
	)
	emit := func(raw []byte) {
		e.mu.Lock()
		switch {
		case e.Junk > 0:
			e.Junk--
			raw = bytes.Repeat([]byte{0x3C}, len(raw))
		case e.Corrupt > 0:
			e.Corrupt--
			raw = append([]byte(nil), raw...)
			raw[len(raw)-1] ^= 0xFF
		}
		e.mu.Unlock()
		e.out.Write(raw)
	}
	send := func(b block) {
		last = encode(b)
		emit(last)
	}
	next := func() {
		b := block{pcb: ns << 6, inf: pending[0]}
		if len(pending) > 1 {
			b.pcb |= 0x20
		}
		pending = pending[1:]
		ns ^= 1
		send(b)
	}
	answer := func() {
		e.mu.Lock()
		wtx := e.WTX > 0
		if wtx {
			e.WTX--
		}
		e.mu.Unlock()
		if wtx {
			send(block{pcb: 0xC3, inf: []byte{0x01}})
			return
		}
		next()
	}
	for {
		b, err := e.recv()
		if errors.Is(err, errBad) {
			e.out.Write(encode(block{pcb: 0x80 | nr<<4 | 0x01}))
			continue
		}
		if err != nil {
			return
		}
		e.mu.Lock()
		e.Seen = append(e.Seen, b.pcb)
		silent := e.Silent
		e.mu.Unlock()
		if silent {
			continue
		}
		switch {
		case b.pcb == 0xC4:
			ns, nr, cmd, pending = 0, 0, nil, nil
			e.mu.Lock()
			e.Resets++
			clear(e.open)
			e.mu.Unlock()
			send(block{pcb: 0xE4, inf: ATR})
		case b.pcb == 0xC0:
			ns, nr, cmd, pending = 0, 0, nil, nil
			send(block{pcb: 0xE0})
		case b.pcb == 0xC5:
			send(block{pcb: 0xE5})
		case b.pcb == 0xE3:
			if len(pending) > 0 {
				answer()
			}
		case b.pcb&0x80 == 0 && b.pcb>>6&1 != nr:
			emit(last)
		case b.pcb&0x80 == 0:
			nr ^= 1
			cmd = append(cmd, b.inf...)
			if b.pcb&0x20 != 0 {
				send(block{pcb: 0x80 | nr<<4})
				continue
			}
			r := e.apdu(cmd)
			cmd = nil
			e.mu.Lock()
			ifsd := e.IFSD
			e.mu.Unlock()
			for pending = nil; len(r) > 0; r = r[min(len(r), ifsd):] {
				pending = append(pending, r[:min(len(r), ifsd)])
			}
			answer()
		case b.pcb&0xC0 == 0x80 && b.pcb&0x0F == 0 && b.pcb>>4&1 == ns && len(pending) > 0:
			next()
		case b.pcb&0xC0 == 0x80:
			emit(last)
		}
	}
}

// apdu is the card: MANAGE CHANNEL, SELECT by name of the ISD, the
// ARA-M and the applets, the ARA-M's GET DATA, and 9000 for anything
// else on an open channel.
func (e *ESE) apdu(cmd []byte) []byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Commands = append(e.Commands, append([]byte(nil), cmd...))
	if len(cmd) < 4 {
		return []byte{0x67, 0x00}
	}
	ch := se.ChannelOf(cmd[0])
	if ch != 0 && !e.open[ch] {
		return []byte{0x68, 0x81}
	}
	switch {
	case cmd[1] == 0x70 && cmd[2] == 0x00:
		for n := 1; n <= se.MaxChannels; n++ {
			if !e.open[n] {
				e.open[n] = true
				return []byte{byte(n), 0x90, 0x00}
			}
		}
		return []byte{0x6A, 0x81}
	case cmd[1] == 0x70 && cmd[2] == 0x80:
		delete(e.open, int(cmd[3]))
		return []byte{0x90, 0x00}
	case cmd[1] == 0xA4 && cmd[2] == 0x04 && len(cmd) >= 5 && len(cmd) >= 5+int(cmd[4]):
		aid := cmd[5 : 5+int(cmd[4])]
		switch {
		case bytes.Equal(aid, se.ISDAID):
			return ISDAnswer()
		case bytes.Equal(aid, se.ARAM) && e.Rules != nil:
			return []byte{0x90, 0x00}
		}
		for _, a := range e.Applets {
			if bytes.Equal(aid, a) {
				return []byte{0x90, 0x00}
			}
		}
		return []byte{0x6A, 0x82}
	case cmd[1] == 0xCA && cmd[2] == 0xFF && cmd[3] == 0x40:
		return append(append([]byte(nil), e.Rules...), 0x90, 0x00)
	case cmd[1] == 0xCA && cmd[2] == 0xDF && cmd[3] == 0x20 && e.Refresh != nil:
		return append(append([]byte{0xDF, 0x20, byte(len(e.Refresh))}, e.Refresh...), 0x90, 0x00)
	case cmd[1] == 0xC0 && e.held != nil:
		r := append(e.held, 0x90, 0x00)
		e.held = nil
		return r
	}
	if e.Held != nil {
		e.held, e.Held = e.Held, nil
		return []byte{0x61, byte(len(e.held))}
	}
	return []byte{0x90, 0x00}
}
