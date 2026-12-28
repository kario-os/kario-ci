// Package btbridge is phone-btbridge: a vendor's Bluetooth chip that
// speaks HCI only in user space (through a character device of the
// vendor's, with no HCI driver in the kernel) offered to BlueZ as an
// ordinary controller through the kernel's VHCI (/dev/vhci,
// CONFIG_BT_HCIVHCI), as Sailfish's bluebinder does for Android's
// Bluetooth HAL (24-sku-framework.md §8.10.4). A chip on a UART that
// speaks plain H4 needs no bridge: btattach hands it to the kernel.
//
//	phone-btbridge [--setup <name>] [--vhci /dev/vhci] [--run-dir /run/phone] <device>
//
// The setup runs first (the vendor's bring-up: firmware, patches,
// address; "none" by default, "reset" checks the chip answers HCI_Reset),
// then VHCI makes the controller, which BlueZ sees from then on, and
// packets cross whole both ways: VHCI reads and takes one packet at a
// time, while the device's stream splits and joins them (H4 framing). A
// terminal device is put into raw mode first. It ends, with an error,
// when either side fails or the chip's stream is out of step; closing
// /dev/vhci removes the controller, and the unit starting it again
// brings the chip up from its setup.
//
// While the controller is the chip's, the file btbridge/hci<N> in the run
// directory names it (holding the device): the Shell counts it as the
// phone's own, not as a virtual controller like the selftest's (btvirt),
// which also sits under /sys/devices/virtual.
package btbridge

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kario-os/kario/statefile"
	"golang.org/x/sys/unix"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	setup := flag.String("setup", "none", "the chip's bring-up before BlueZ sees it: "+strings.Join(setupNames(), ", "))
	vhci := flag.String("vhci", "/dev/vhci", "the kernel's maker of virtual controllers")
	runDir := flag.String("run-dir", "/run/phone", "where the controller is named the phone's (btbridge/hci<N>), for the Shell")
	flag.Parse()
	log.SetPrefix("phone-btbridge: ")
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "phone-btbridge [--setup <name>] [--vhci /dev/vhci] [--run-dir /run/phone] <the vendor's device>")
		os.Exit(2)
	}
	s, ok := setups[*setup]
	if !ok {
		log.Fatalf("no setup %q (%s)", *setup, strings.Join(setupNames(), ", "))
	}
	dev, err := os.OpenFile(flag.Arg(0), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		log.Fatal(err)
	}
	if err := raw(dev); err != nil {
		log.Fatalf("%s: raw mode: %v", dev.Name(), err)
	}
	m := &marker{dir: filepath.Join(*runDir, markDir), dev: dev.Name()}
	endOnSignal(m)
	log.Fatal(run(dev, s, func() (io.ReadWriteCloser, error) { return os.OpenFile(*vhci, os.O_RDWR, 0) }, m, log.Printf))
}

// endOnSignal ends the bridge on the signals a unit stops it by, the
// controller no longer named the phone's; the kernel removes the
// controller as /dev/vhci closes with the process.
func endOnSignal(m *marker) {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, unix.SIGTERM, unix.SIGINT, unix.SIGHUP)
	go func() {
		s := <-stop
		if err := m.end(); err != nil {
			log.Print(err)
		}
		log.Printf("stopped (%v)", s)
		os.Exit(0)
	}()
}

// run bridges the chip to a controller of VHCI's: its setup first, then
// the controller, which m names the phone's while it is the chip's, then
// packets both ways until either side fails. It returns why it ended.
func run(dev io.ReadWriteCloser, setup Setup, openVHCI func() (io.ReadWriteCloser, error), m *marker, say func(string, ...any)) error {
	defer dev.Close()
	c := newChip(dev, say)
	if setup != nil {
		if err := setup(c); err != nil {
			return fmt.Errorf("the chip's setup: %w", err)
		}
	}
	v, err := openVHCI()
	if err != nil {
		return err
	}
	defer v.Close()
	index, err := create(v)
	if err != nil {
		return err
	}
	say("the chip is hci%d", index)
	if err := m.set(index); err != nil {
		// Bluetooth works without it; only the selftest takes the
		// controller for a virtual one like its peer's.
		say("hci%d not named the phone's: %v", index, err)
	}
	defer func() {
		if err := m.end(); err != nil {
			say("hci%d still named the phone's: %v", index, err)
		}
	}()
	return bridge(c, v, say)
}

// markDir, in the run directory, holds the controllers bridges made; the
// Shell reads them there (shell/radio_bluez.go's btBridgeDir).
const markDir = "btbridge"

// errStopped: the bridge is stopping and names no controller any more.
var errStopped = errors.New("stopping")

// A marker names the controller the bridge made in dir: the file
// hci<index>, holding the chip's device. end takes it away (when the
// bridge ends or is stopped) and names none after it.
type marker struct {
	dir, dev string
	mu       sync.Mutex
	path     string
	ended    bool
}

func (m *marker) set(index int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ended {
		return errStopped
	}
	p := filepath.Join(m.dir, fmt.Sprintf("hci%d", index))
	if err := statefile.Write(p, []byte(m.dev+"\n"), 0o644); err != nil {
		return err
	}
	m.path = p
	return nil
}

func (m *marker) end() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ended = true
	if m.path == "" {
		return nil
	}
	p := m.path
	m.path = ""
	return statefile.Remove(p)
}

// bridge moves packets between the chip and VHCI until either side fails.
func bridge(c *Chip, v io.ReadWriter, say func(string, ...any)) error {
	errs := make(chan error, 2)
	go func() {
		for p := range c.in {
			if len(p) > maxFrame {
				errs <- fmt.Errorf("a packet of %d bytes from the chip (type 0x%02x): VHCI takes at most %d", len(p), p[0], maxFrame)
				return
			}
			if _, err := v.Write(p); err != nil {
				errs <- fmt.Errorf("to VHCI: %w", err)
				return
			}
		}
		errs <- fmt.Errorf("the chip: %w", c.ended())
	}()
	go func() {
		b := make([]byte, readSize)
		for {
			n, err := v.Read(b)
			if err != nil {
				errs <- fmt.Errorf("from VHCI: %w", err)
				return
			}
			if n == 0 || !toChip[b[0]] {
				say("from VHCI, not for the chip: % x", b[:min(n, 8)])
				continue
			}
			if err := c.Send(b[:n]); err != nil {
				errs <- fmt.Errorf("to the chip: %w", err)
				return
			}
		}
	}()
	return <-errs
}
