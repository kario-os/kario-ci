package nfc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Kernel is a controller of the kernel's NFC subsystem (net/nfc, with
// mainline's drivers: nxp-nci for the OnePlus 6T's PN553, pn533, st-nci,
// s3fwrn5...): its generic netlink family ("nfc") powers the device up,
// polls and lists the targets found; an AF_NFC raw socket to a target
// exchanges frames with it. phone-nfcd reaches both through
// phone-nfcnetlink (relay_linux.go). Reader mode only: the subsystem gives
// userspace no card emulation (Present of an identity fails), no field
// events and no observe mode. The device keeps the firmware it has (a
// PN553 runs what Android left in it); nothing here downloads one.
type Kernel struct {
	api kernelAPI
	dev kernelDevice
	ev  chan Event
	// found: the kernel reported targets (NFC_EVENT_TARGETS_FOUND).
	found  chan struct{}
	closed chan struct{}
	once   sync.Once
	// readMu: one Read at a time.
	readMu sync.Mutex
	mu     sync.Mutex
	link   kernelLink
	target uint32
}

// kernelAPI is what Kernel needs of the subsystem (kernel_linux.go's is
// the real one).
type kernelAPI interface {
	devices() ([]kernelDevice, error)
	up(dev uint32) error
	startPoll(dev, protocols uint32) error
	stopPoll(dev uint32) error
	targets(dev uint32) ([]kernelTarget, error)
	deactivate(dev, target uint32) error
	connect(dev, target, protocol uint32) (kernelLink, error)
	events() <-chan kernelEvent
	close() error
}

// kernelLink is a raw socket to a target.
type kernelLink interface {
	transceive(frame []byte, timeout time.Duration) ([]byte, error)
	close() error
}

type kernelDevice struct {
	Index     uint32
	Name      string
	Driver    string
	Protocols uint32
	Powered   bool
}

type kernelTarget struct {
	Index     uint32
	Protocols uint32
	SensRes   uint16
	SelRes    byte
	NFCID1    []byte
	SensBRes  []byte
}

type kernelEventType int

const (
	kernelTargetsFound kernelEventType = iota
	kernelTargetLost
	kernelDeviceRemoved
)

type kernelEvent struct {
	Type   kernelEventType
	Dev    uint32
	Target uint32
}

// The kernel's NFC protocols (NFC_PROTO_* of linux/nfc.h), bits of a
// protocol mask.
const (
	kernelProtoJewel     = 1
	kernelProtoMIFARE    = 2
	kernelProtoFeliCa    = 3
	kernelProtoISO14443  = 4
	kernelProtoNFCDEP    = 5
	kernelProtoISO14443B = 6
	kernelProtoISO15693  = 7
)

// kernelPoll is what a Read polls for: the tag protocols, not NFC-DEP
// (peer to peer).
const kernelPoll = 1<<kernelProtoJewel | 1<<kernelProtoMIFARE | 1<<kernelProtoFeliCa |
	1<<kernelProtoISO14443 | 1<<kernelProtoISO14443B | 1<<kernelProtoISO15693

const (
	// kernelTimeout is the longest an exchange waits for the tag.
	kernelTimeout = time.Second
	// kernelDeviceWait is how long OpenKernelRelay waits for the device:
	// at boot its driver may probe after phone-nfcd starts.
	kernelDeviceWait = 30 * time.Second
	kernelDeviceGap  = 500 * time.Millisecond
)

var errReadOnly = errors.New("the kernel's NFC subsystem has no card emulation")

// errNoHelper: nothing listens on phone-nfcnetlink's socket (the board's
// phone-nfcnetlink.socket is not enabled), which waiting does not mend.
var errNoHelper = errors.New("no NFC netlink helper (phone-nfcnetlink.socket)")

// openKernelOn picks the device called name ("" for the first) once it
// is there, looking every gap for at most wait, and powers it up.
func openKernelOn(dial func() (kernelAPI, error), name string, wait, gap time.Duration) (*Kernel, error) {
	end := time.Now().Add(wait)
	for {
		api, dev, err := findKernelDevice(dial, name)
		if err == nil {
			if !dev.Powered {
				if err := api.up(dev.Index); err != nil {
					api.close()
					return nil, fmt.Errorf("nfc device %s: up: %w", dev.Name, err)
				}
			}
			return newKernel(api, dev), nil
		}
		if errors.Is(err, errNoHelper) || !time.Now().Before(end) {
			return nil, err
		}
		time.Sleep(gap)
	}
}

func findKernelDevice(dial func() (kernelAPI, error), name string) (kernelAPI, kernelDevice, error) {
	api, err := dial()
	if err != nil {
		return nil, kernelDevice{}, err
	}
	devs, err := api.devices()
	if err == nil {
		for _, d := range devs {
			if name == "" || d.Name == name {
				return api, d, nil
			}
		}
		err = fmt.Errorf("no nfc device %q", name)
		if name == "" {
			err = errors.New("no nfc device")
		}
	}
	api.close()
	return nil, kernelDevice{}, err
}

func newKernel(api kernelAPI, dev kernelDevice) *Kernel {
	k := &Kernel{api: api, dev: dev, ev: make(chan Event), found: make(chan struct{}, 1), closed: make(chan struct{})}
	go k.listen()
	return k
}

func (k *Kernel) listen() {
	defer close(k.ev)
	for {
		select {
		case <-k.closed:
			return
		case e, ok := <-k.api.events():
			if !ok {
				return
			}
			if e.Dev != k.dev.Index {
				continue
			}
			switch e.Type {
			case kernelTargetsFound:
				select {
				case k.found <- struct{}{}:
				default:
				}
			case kernelTargetLost:
				k.mu.Lock()
				lost := k.link != nil && k.target == e.Target
				k.mu.Unlock()
				if lost {
					k.Release()
				}
			case kernelDeviceRemoved:
				return
			}
		}
	}
}

// Events never carries one; it closes when the device goes away.
func (k *Kernel) Events() <-chan Event { return k.ev }

func (k *Kernel) Info() Info {
	name := "kernel NFC device " + k.dev.Name
	if k.dev.Driver != "" {
		name += " (" + k.dev.Driver + ")"
	}
	return Info{Name: name, ReadOnly: true, Tags: true}
}

func (k *Kernel) Present(id *Identity) error {
	if id != nil {
		return errReadOnly
	}
	return nil
}

func (k *Kernel) Respond([]byte) error { return errReadOnly }

func (k *Kernel) Close() error {
	k.once.Do(func() { close(k.closed) })
	k.Release()
	return k.api.close()
}

// Read polls until a tag is found (the kernel stops polling then) and
// keeps it for Exchange; when ctx ends first it stops polling.
func (k *Kernel) Read(ctx context.Context) (Tag, error) {
	k.readMu.Lock()
	defer k.readMu.Unlock()
	k.Release()
	for {
		select {
		case <-k.found:
		default:
		}
		if err := k.api.startPoll(k.dev.Index, kernelPoll&k.dev.Protocols); err != nil {
			return Tag{}, fmt.Errorf("nfc device %s: poll: %w", k.dev.Name, err)
		}
		select {
		case <-ctx.Done():
			_ = k.api.stopPoll(k.dev.Index)
			return Tag{}, ErrNoCard
		case <-k.closed:
			return Tag{}, ErrNoCard
		case <-k.found:
		}
		ts, err := k.api.targets(k.dev.Index)
		if err != nil || len(ts) == 0 {
			continue
		}
		t := ts[0]
		if l, err := k.api.connect(k.dev.Index, t.Index, kernelProtocol(t.Protocols)); err == nil {
			k.mu.Lock()
			k.link, k.target = l, t.Index
			k.mu.Unlock()
		}
		return kernelTag(t), nil
	}
}

// kernelProtocol is the protocol to talk to a target over: ISO-DEP where
// it has it, else its tag protocol.
func kernelProtocol(mask uint32) uint32 {
	for _, p := range []uint32{kernelProtoISO14443, kernelProtoISO14443B, kernelProtoMIFARE,
		kernelProtoJewel, kernelProtoFeliCa, kernelProtoISO15693} {
		if mask&(1<<p) != 0 {
			return p
		}
	}
	return 0
}

// kernelTag: NFC-A's ATQA is SENS_RES low byte first; an NFC-B card has
// no NFCID1, its UID is the PUPI (SENSB_RES after the 0x50).
func kernelTag(t kernelTarget) Tag {
	tag := Tag{UID: clip(t.NFCID1), ATQA: [2]byte{byte(t.SensRes), byte(t.SensRes >> 8)}, SAK: t.SelRes,
		ISODep: t.Protocols&(1<<kernelProtoISO14443|1<<kernelProtoISO14443B) != 0}
	if len(tag.UID) == 0 && len(t.SensBRes) >= 4 {
		tag.UID = clip(t.SensBRes[:4])
	}
	return tag
}

func (k *Kernel) Exchange(cmd []byte) ([]byte, error) {
	k.mu.Lock()
	l := k.link
	k.mu.Unlock()
	if l == nil {
		return nil, ErrLost
	}
	r, err := l.transceive(cmd, kernelTimeout)
	if err != nil {
		k.Release()
		return nil, ErrLost
	}
	return r, nil
}

// Release closes the socket and deactivates the target (closing the
// socket does not).
func (k *Kernel) Release() {
	k.mu.Lock()
	l, t := k.link, k.target
	k.link = nil
	k.mu.Unlock()
	if l != nil {
		_ = l.close()
		_ = k.api.deactivate(k.dev.Index, t)
	}
}
