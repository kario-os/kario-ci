package se

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/kario-os/kario/hal/nfc"
)

// ESE is a Card over the eSE's own link (T1): its logical channels as
// ISO 7816-4 has them, MANAGE CHANNEL on the basic channel, then a SELECT
// by name on the new one, each command with its channel's number in the
// class byte (61xx and 6Cxx answered as Android's SE service does). The
// link is closed whenever no channel is open, which lets the eSE sleep, as
// NXP's HAL closes it after the last channel; a channel's open starts
// with an interface reset then. A link that fails ends every channel. A
// channel's handle is its number and a serial no other open gave ("1.7"):
// the eSE numbers the channels after a reset from 1 again, and the handle
// of a channel a failed link ended, still held by its app, names none of
// them.
type ESE struct {
	t    *T1
	mu   sync.Mutex
	open map[int]uint64 // an open channel's number: its handle's serial
	last uint64
}

func NewESE(t *T1) *ESE {
	return &ESE{t: t, open: map[int]uint64{}}
}

// channel is the number of the open channel handle h names.
func (e *ESE) channel(h string) (int, bool) {
	num, serial, ok := strings.Cut(h, ".")
	n, err := strconv.Atoi(num)
	s, err2 := strconv.ParseUint(serial, 10, 64)
	return n, ok && err == nil && err2 == nil && s != 0 && e.open[n] == s
}

// ATR is the eSE's ATR, an error when it does not answer.
func (e *ESE) ATR() ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	atr, err := e.t.ATR()
	if err != nil {
		e.lost()
		return nil, fmt.Errorf("%w (%w)", ErrAbsent, err)
	}
	e.idle()
	return atr, nil
}

func (e *ESE) OpenChannel(aid []byte) (string, []byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.idle()
	r, err := e.t.Transceive([]byte{0x00, 0x70, 0x00, 0x00, 0x01})
	if err != nil {
		e.lost()
		return "", nil, fmt.Errorf("%w (%w)", ErrAbsent, err)
	}
	switch sw := nfc.SW(r); {
	case sw == 0x6A81, sw == 0x6881:
		return "", nil, ErrNoChannel
	case sw != 0x9000 || len(r) != 3 || r[0] == 0 || int(r[0]) > MaxChannels:
		return "", nil, fmt.Errorf("the eSE's answer to MANAGE CHANNEL is %X", r)
	}
	ch := int(r[0])
	sel := nfc.Select(aid)
	sel[0] = withChannel(sel[0], ch)
	if r, err = e.transmit(sel); err != nil {
		e.lost()
		return "", nil, fmt.Errorf("%w (%w)", ErrAbsent, err)
	}
	if sw := nfc.SW(r); !nfc.SWDone(sw) {
		e.close(ch)
		if sw == 0x6A82 || sw == 0x6999 {
			return "", r, ErrNoApplet
		}
		return "", r, fmt.Errorf("the applet refused its SELECT (%04X)", sw)
	}
	e.last++
	e.open[ch] = e.last
	return fmt.Sprintf("%d.%d", ch, e.last), r, nil
}

func (e *ESE) Transmit(ch string, cmd []byte) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	n, ok := e.channel(ch)
	if !ok || len(cmd) < 4 {
		return nil, ErrClosed
	}
	c := append([]byte(nil), cmd...)
	c[0] = withChannel(c[0], n)
	r, err := e.transmit(c)
	if err != nil {
		e.lost()
		return nil, fmt.Errorf("%w (%w)", ErrClosed, err)
	}
	return r, nil
}

func (e *ESE) CloseChannel(ch string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n, ok := e.channel(ch); ok {
		delete(e.open, n)
		e.close(n)
		e.idle()
	}
}

// close is MANAGE CHANNEL's close of channel n.
func (e *ESE) close(n int) {
	if _, err := e.t.Transceive([]byte{withChannel(0x00, n), 0x70, 0x80, byte(n)}); err != nil {
		e.lost()
	}
}

// lost: the link failed, and the eSE is reset before its next use,
// which closes its channels.
func (e *ESE) lost() {
	clear(e.open)
	e.t.Close()
}

func (e *ESE) idle() {
	if len(e.open) == 0 {
		e.t.Close()
	}
}

// transmit sends cmd, fetching what a 61xx keeps back (GET RESPONSE on
// the same channel) and sending it again with the Le a 6Cxx asks.
func (e *ESE) transmit(cmd []byte) ([]byte, error) {
	r, err := e.t.Transceive(cmd)
	if err != nil {
		return nil, err
	}
	if sw := nfc.SW(r); sw>>8 == 0x6C {
		again := append([]byte(nil), cmd...)
		if len(again) > 4 {
			again[len(again)-1] = byte(sw)
		} else {
			again = append(again, byte(sw))
		}
		if r, err = e.t.Transceive(again); err != nil {
			return nil, err
		}
	}
	var out []byte
	for i := 0; nfc.SW(r)>>8 == 0x61 && i < 256; i++ {
		out = append(out, r[:len(r)-2]...)
		if r, err = e.t.Transceive([]byte{cmd[0], 0xC0, 0x00, 0x00, r[len(r)-1]}); err != nil {
			return nil, err
		}
	}
	return append(out, r...), nil
}
