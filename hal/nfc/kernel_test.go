package nfc

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeKernel is the NFC subsystem with one device: a target put in the
// field is found while the device polls, as the kernel stops polling
// then.
type fakeKernel struct {
	mu      sync.Mutex
	devs    []kernelDevice
	ups     []uint32
	polled  []uint32
	polling bool
	stops   int
	field   *fakeTarget
	deact   []uint32
	proto   uint32
	ev      chan kernelEvent
}

type fakeTarget struct {
	t kernelTarget
	a Applet
}

const fakeDev = 1

func newFakeKernel() *fakeKernel {
	return &fakeKernel{ev: make(chan kernelEvent, 16), devs: []kernelDevice{{Index: fakeDev, Name: "nfc0", Driver: "nxp-nci_i2c",
		Protocols: 1<<kernelProtoJewel | 1<<kernelProtoMIFARE | 1<<kernelProtoFeliCa | 1<<kernelProtoISO14443 |
			1<<kernelProtoISO14443B | 1<<kernelProtoNFCDEP, Powered: true}}}
}

func (f *fakeKernel) devices() ([]kernelDevice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.devs), nil
}

func (f *fakeKernel) up(dev uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ups = append(f.ups, dev)
	return nil
}

func (f *fakeKernel) startPoll(dev, protocols uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.polling {
		return errors.New("busy")
	}
	f.polled, f.polling = append(f.polled, protocols), true
	f.find()
	return nil
}

func (f *fakeKernel) find() {
	if f.polling && f.field != nil {
		f.polling = false
		f.ev <- kernelEvent{Type: kernelTargetsFound, Dev: fakeDev}
	}
}

// put puts a target in the field (nil takes it away).
func (f *fakeKernel) put(t *fakeTarget) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.field = t
	f.find()
}

func (f *fakeKernel) stopPoll(dev uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polling = false
	f.stops++
	return nil
}

func (f *fakeKernel) targets(dev uint32) ([]kernelTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.field == nil {
		return nil, nil
	}
	return []kernelTarget{f.field.t}, nil
}

func (f *fakeKernel) deactivate(dev, target uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deact = append(f.deact, target)
	return nil
}

func (f *fakeKernel) connect(dev, target, protocol uint32) (kernelLink, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.field == nil || f.field.t.Index != target {
		return nil, errors.New("no such target")
	}
	f.proto = protocol
	return &fakeLink{f: f, t: f.field}, nil
}

func (f *fakeKernel) events() <-chan kernelEvent { return f.ev }
func (f *fakeKernel) close() error               { return nil }

type fakeLink struct {
	f *fakeKernel
	t *fakeTarget
}

func (l *fakeLink) transceive(frame []byte, _ time.Duration) ([]byte, error) {
	l.f.mu.Lock()
	gone := l.f.field != l.t
	l.f.mu.Unlock()
	if gone {
		return nil, errors.New("timed out")
	}
	return l.t.a.Answer(frame), nil
}

func (l *fakeLink) close() error { return nil }

func (f *fakeKernel) deactivated() []uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deact)
}

func TestKernelReadsAType2Tag(t *testing.T) {
	f := newFakeKernel()
	k := newKernel(f, f.devs[0])
	defer k.Close()
	msg := EncodeNDEF([]Record{URIRecord("https://kario.example/demo")})
	f.put(&fakeTarget{t: kernelTarget{Index: 3, Protocols: 1 << kernelProtoMIFARE, SensRes: 0x0044, NFCID1: ntagUID},
		a: NewType2Tag(ntagUID, msg)})
	tag, err := k.Read(within(t, time.Second))
	if err != nil || !bytes.Equal(tag.UID, ntagUID) || tag.ATQA != [2]byte{0x44, 0x00} || tag.SAK != 0 || tag.ISODep {
		t.Fatalf("%+v %v", tag, err)
	}
	if want := uint32(kernelPoll &^ (1 << kernelProtoISO15693)); len(f.polled) != 1 || f.polled[0] != want {
		t.Errorf("polled for %b, want the device's tag protocols %b (no NFC-DEP)", f.polled, want)
	}
	if f.proto != kernelProtoMIFARE {
		t.Errorf("connected over protocol %d", f.proto)
	}
	got, err := ReadNDEF(k, tag)
	if err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("NDEF %X %v", got, err)
	}
	k.Release()
	if d := f.deactivated(); !slices.Equal(d, []uint32{3}) {
		t.Errorf("released: deactivated %v", d)
	}
	if _, err := k.Exchange([]byte{0x30, 4}); err != ErrLost {
		t.Errorf("after Release: %v", err)
	}
}

// An ISO 14443-B card: its UID is the PUPI, commands go as ISO-DEP.
func TestKernelReadsAnISODepCard(t *testing.T) {
	f := newFakeKernel()
	k := newKernel(f, f.devs[0])
	defer k.Close()
	msg := EncodeNDEF([]Record{TextRecord("en", "hello")})
	f.put(&fakeTarget{t: kernelTarget{Index: 7, Protocols: 1 << kernelProtoISO14443B,
		SensBRes: []byte{0xA1, 0xB2, 0xC3, 0xD4, 0, 0, 0, 0, 0x80, 0x71, 0x81}}, a: &Type4Tag{NDEF: msg}})
	tag, err := k.Read(within(t, time.Second))
	if err != nil || !bytes.Equal(tag.UID, []byte{0xA1, 0xB2, 0xC3, 0xD4}) || !tag.ISODep || f.proto != kernelProtoISO14443B {
		t.Fatalf("%+v %v (protocol %d)", tag, err, f.proto)
	}
	if got, err := ReadNDEF(k, tag); err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("NDEF %X %v", got, err)
	}
}

// A read whose context ends stops the poll (the device would poll on
// and the next start would fail).
func TestKernelReadCancelled(t *testing.T) {
	f := newFakeKernel()
	k := newKernel(f, f.devs[0])
	defer k.Close()
	for range 2 {
		if _, err := k.Read(within(t, 30*time.Millisecond)); err != ErrNoCard {
			t.Fatalf("nothing in the field: %v", err)
		}
	}
	if f.stops != 2 || len(f.polled) != 2 {
		t.Errorf("polled %d times, stopped %d", len(f.polled), f.stops)
	}
}

// A tag taken away mid-exchange is lost and released; one the kernel
// reports lost is released before the next command.
func TestKernelTagLost(t *testing.T) {
	f := newFakeKernel()
	k := newKernel(f, f.devs[0])
	defer k.Close()
	ntag := &fakeTarget{t: kernelTarget{Index: 3, Protocols: 1 << kernelProtoMIFARE, NFCID1: ntagUID}, a: NewType2Tag(ntagUID, nil)}
	f.put(ntag)
	if _, err := k.Read(within(t, time.Second)); err != nil {
		t.Fatal(err)
	}
	f.put(nil)
	if _, err := k.Exchange([]byte{0x30, 3}); err != ErrLost {
		t.Errorf("gone: %v", err)
	}
	if d := f.deactivated(); !slices.Equal(d, []uint32{3}) {
		t.Errorf("deactivated %v", d)
	}
	f.put(ntag)
	if _, err := k.Read(within(t, time.Second)); err != nil {
		t.Fatal(err)
	}
	f.ev <- kernelEvent{Type: kernelTargetLost, Dev: fakeDev, Target: 3}
	deadline := time.Now().Add(time.Second)
	for len(f.deactivated()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := k.Exchange([]byte{0x30, 3}); err != ErrLost || len(f.deactivated()) != 2 {
		t.Errorf("reported lost: %v, deactivated %v", err, f.deactivated())
	}
}

func TestKernelReadOnly(t *testing.T) {
	f := newFakeKernel()
	k := newKernel(f, f.devs[0])
	if err := k.Present(nil); err != nil {
		t.Errorf("nothing to present: %v", err)
	}
	if k.Present(&Identity{HCE: true}) == nil || k.Respond(SWOK) == nil {
		t.Error("the kernel's subsystem emulated a card")
	}
	if i := k.Info(); !i.ReadOnly || !i.Tags || i.Simulated || i.Observe || !strings.Contains(i.Name, "nfc0") || !strings.Contains(i.Name, "nxp-nci_i2c") {
		t.Errorf("%+v", i)
	}
	f.ev <- kernelEvent{Type: kernelDeviceRemoved, Dev: fakeDev + 1}
	f.ev <- kernelEvent{Type: kernelDeviceRemoved, Dev: fakeDev}
	select {
	case _, ok := <-k.Events():
		if ok {
			t.Error("an event")
		}
	case <-time.After(time.Second):
		t.Error("the device went away and Events stayed open")
	}
	k.Close()
}

// At boot the driver may probe after phone-nfcd starts: the device is
// waited for, then powered up.
func TestOpenKernelWaits(t *testing.T) {
	f := newFakeKernel()
	dev := f.devs[0]
	dev.Powered = false
	f.devs = nil
	dials := 0
	dial := func() (kernelAPI, error) {
		dials++
		switch dials {
		case 1:
			return nil, errors.New("the kernel has no NFC subsystem")
		case 3:
			f.devs = []kernelDevice{dev}
		}
		return f, nil
	}
	k, err := openKernelOn(dial, "", time.Second, time.Millisecond)
	if err != nil || dials != 3 || !slices.Equal(f.ups, []uint32{fakeDev}) {
		t.Fatalf("%v after %d dials, up %v", err, dials, f.ups)
	}
	k.Close()
	if _, err := openKernelOn(func() (kernelAPI, error) { return f, nil }, "nfc1", 20*time.Millisecond, time.Millisecond); err == nil {
		t.Error("opened a device that is not there")
	}
}
