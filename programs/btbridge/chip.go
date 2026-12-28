package btbridge

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"golang.org/x/sys/unix"
)

const (
	evCommandComplete = 0x0e
	evCommandStatus   = 0x0f
	opReset           = 0x0c03 // HCI_Reset
)

// commandTimeout is how long Command waits for the chip's answer (the
// kernel's HCI_CMD_TIMEOUT).
const commandTimeout = 2 * time.Second

// Chip is the vendor's controller on its byte stream. One goroutine takes
// its packets off the stream, for the setup first and then for the bridge.
type Chip struct {
	w       io.Writer
	in      chan []byte
	err     error // why in was closed
	timeout time.Duration
	say     func(string, ...any)
}

func newChip(rw io.ReadWriter, say func(string, ...any)) *Chip {
	c := &Chip{w: rw, in: make(chan []byte), timeout: commandTimeout, say: say}
	go func() {
		h := newH4Reader(rw)
		for {
			p, err := h.next()
			if err != nil {
				c.err = err
				close(c.in)
				return
			}
			c.in <- p
		}
	}()
	return c
}

// ended says why the chip's stream gave no more packets.
func (c *Chip) ended() error {
	if errors.Is(c.err, io.EOF) {
		return errors.New("its stream ended")
	}
	return c.err
}

// Send writes one whole packet, its type byte first, to the chip.
func (c *Chip) Send(pkt []byte) error {
	_, err := c.w.Write(pkt)
	return err
}

// Next is the chip's next packet, or an error when none came within d or
// its stream ended.
func (c *Chip) Next(d time.Duration) ([]byte, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case p, ok := <-c.in:
		if !ok {
			return nil, c.ended()
		}
		return p, nil
	case <-t.C:
		return nil, fmt.Errorf("no answer from the chip in %v", d)
	}
}

// Command sends an HCI command and waits for its Command Complete, whose
// return parameters it returns (most begin with a status, which the
// caller checks), or its Command Status, an error unless 0. What else the
// chip sends meanwhile is dropped: BlueZ does not see the chip yet.
func (c *Chip) Command(opcode uint16, params ...byte) ([]byte, error) {
	if len(params) > 255 {
		return nil, fmt.Errorf("command 0x%04x: %d bytes of parameters, at most 255", opcode, len(params))
	}
	pkt := append([]byte{typeCommand, byte(opcode), byte(opcode >> 8), byte(len(params))}, params...)
	if err := c.Send(pkt); err != nil {
		return nil, fmt.Errorf("command 0x%04x: %w", opcode, err)
	}
	deadline := time.Now().Add(c.timeout)
	for {
		p, err := c.Next(time.Until(deadline))
		if err != nil {
			return nil, fmt.Errorf("command 0x%04x: %w", opcode, err)
		}
		switch {
		case len(p) >= 6 && p[0] == typeEvent && p[1] == evCommandComplete && binary.LittleEndian.Uint16(p[4:]) == opcode:
			return p[6:], nil
		case len(p) >= 7 && p[0] == typeEvent && p[1] == evCommandStatus && binary.LittleEndian.Uint16(p[5:]) == opcode:
			if p[3] != 0 {
				return nil, fmt.Errorf("command 0x%04x: status 0x%02x", opcode, p[3])
			}
			return nil, nil
		}
		c.say("before BlueZ sees the chip, dropped % x", p[:min(len(p), 8)])
	}
}

// A Setup brings the vendor's chip up before BlueZ sees it (its firmware
// and patches, its address, the line's speed) through the Chip; nil when
// there is nothing to do. A vendor's goes into setups, by the name its
// board's unit gives --setup.
type Setup func(*Chip) error

var setups = map[string]Setup{
	"none":  nil,
	"reset": reset,
}

func setupNames() []string {
	var names []string
	for n := range setups {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// reset sends HCI_Reset, to know the chip answers before it is offered.
func reset(c *Chip) error {
	r, err := c.Command(opReset)
	if err == nil && (len(r) < 1 || r[0] != 0) {
		err = fmt.Errorf("HCI_Reset: status % x", r)
	}
	return err
}

// raw puts a terminal device into raw mode: bytes pass as they are, with
// no echo and no line editing; its speed is the setup's. Anything else is
// left alone.
func raw(f *os.File) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	if err := rc.Control(func(fd uintptr) {
		t, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
		if err != nil {
			if !errors.Is(err, unix.ENOTTY) {
				serr = err
			}
			return
		}
		t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF
		t.Oflag &^= unix.OPOST
		t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
		t.Cflag &^= unix.CSIZE | unix.PARENB
		t.Cflag |= unix.CS8
		t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
		serr = unix.IoctlSetTermios(int(fd), unix.TCSETS, t)
	}); err != nil {
		return err
	}
	return serr
}
