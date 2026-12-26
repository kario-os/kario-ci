package btbridge

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// pair is a socket pair, the bridge's end first: SOCK_STREAM stands for
// the vendor's device (a byte stream), SOCK_SEQPACKET for /dev/vhci (one
// packet a read or write).
func pair(t *testing.T, typ int) (*os.File, *os.File) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, typ|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, b := os.NewFile(uintptr(fds[0]), "bridge"), os.NewFile(uintptr(fds[1]), "test")
	t.Cleanup(func() { a.Close(); b.Close() })
	return a, b
}

// said keeps what the bridge says.
type said struct {
	mu    sync.Mutex
	lines []string
}

func (s *said) say(f string, a ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, fmt.Sprintf(f, a...))
}

func (s *said) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("%q", s.lines)
}

func (s *said) count(re string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, l := range s.lines {
		if regexp.MustCompile(re).MatchString(l) {
			n++
		}
	}
	return n
}

func event(code byte, params ...byte) []byte {
	return append([]byte{typeEvent, code, byte(len(params))}, params...)
}

func command(op uint16, params ...byte) []byte {
	return append([]byte{typeCommand, byte(op), byte(op >> 8), byte(len(params))}, params...)
}

// data is an ACL or ISO packet (two length bytes) or a SCO one (one).
func data(typ byte, handle uint16, d []byte) []byte {
	p := []byte{typ, byte(handle), byte(handle >> 8), byte(len(d))}
	if typ != typeSCO {
		p = append(p, byte(len(d)>>8))
	}
	return append(p, d...)
}

func complete(op uint16, ret ...byte) []byte {
	return event(evCommandComplete, append([]byte{1, byte(op), byte(op >> 8)}, ret...)...)
}

func status(op uint16, st byte) []byte {
	return event(evCommandStatus, st, 1, byte(op), byte(op>>8))
}

// whole is the length a packet's header gives it, as the kernel reads
// it: VHCI takes a write only as one whole packet.
func whole(p []byte) int {
	switch {
	case len(p) >= 3 && p[0] == typeEvent:
		return 3 + int(p[2])
	case len(p) >= 4 && p[0] == typeSCO:
		return 4 + int(p[3])
	case len(p) >= 5 && (p[0] == typeACL || p[0] == typeISO):
		return 5 + int(binary.LittleEndian.Uint16(p[3:]))
	}
	return -1
}

// kernel is VHCI's side of the bridge.
type kernel struct {
	t *testing.T
	f *os.File
}

// read is the bridge's next write, nil with the error after 5 s or at the
// end.
func (k *kernel) read() ([]byte, error) {
	b := make([]byte, readSize)
	k.f.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := k.f.Read(b)
	if err != nil {
		return nil, err
	}
	return b[:n], nil
}

// create takes the bridge's request for a controller and answers it.
func (k *kernel) create(index int) {
	k.t.Helper()
	b, err := k.read()
	if err != nil || !bytes.Equal(b, []byte{typeVendor, primary}) {
		k.t.Fatalf("the bridge's first write on VHCI: % x, %v; want ff 00 (create a controller)", b, err)
	}
	if _, err := k.f.Write([]byte{typeVendor, primary, byte(index), byte(index >> 8)}); err != nil {
		k.t.Fatal(err)
	}
}

// packet is the bridge's next write, which must be one packet VHCI takes.
func (k *kernel) packet() []byte {
	k.t.Helper()
	b, err := k.read()
	if err != nil {
		k.t.Fatalf("no packet on VHCI: %v", err)
	}
	if len(b) < 2 || len(b) > maxFrame || whole(b) != len(b) {
		k.t.Fatalf("a write VHCI would refuse (not one whole packet of 2 to %d bytes): %d bytes, % x", maxFrame, len(b), b[:min(len(b), 16)])
	}
	return b
}

// bridged runs the bridge between a chip and a kernel of the test's; marks
// is where it names the controller the phone's.
type bridged struct {
	chip   *os.File
	kernel *kernel
	said   *said
	marks  string
	opened chan struct{}
	done   chan error
}

func start(t *testing.T, setup Setup) *bridged {
	t.Helper()
	return startMarking(t, setup, t.TempDir())
}

func startMarking(t *testing.T, setup Setup, marks string) *bridged {
	t.Helper()
	dev, chip := pair(t, unix.SOCK_STREAM)
	v, k := pair(t, unix.SOCK_SEQPACKET)
	b := &bridged{chip: chip, kernel: &kernel{t, k}, said: &said{}, marks: marks, opened: make(chan struct{}), done: make(chan error, 1)}
	open := func() (io.ReadWriteCloser, error) {
		close(b.opened)
		return v, nil
	}
	m := &marker{dir: marks, dev: "/dev/ttyHS1"}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		b.done <- run(dev, setup, open, m, b.said.say)
	}()
	// The bridge writes in marks until it ends, which must be before the
	// test's directories go.
	t.Cleanup(func() {
		chip.Close()
		k.Close()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			t.Error("the bridge did not end when its chip and VHCI closed")
		}
	})
	return b
}

// named is what the bridge names the phone's: the controllers' files and
// what each holds (not statefile's temporary files, which come and go).
func (b *bridged) named(t *testing.T) map[string]string {
	t.Helper()
	got := map[string]string{}
	es, err := os.ReadDir(b.marks)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, e := range es {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(b.marks, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		got[e.Name()] = string(raw)
	}
	return got
}

// up waits for the controller hci<index>.
func (b *bridged) up(t *testing.T, index int) {
	t.Helper()
	b.kernel.create(index)
	for end := time.Now().Add(5 * time.Second); b.said.count(fmt.Sprintf(`^the chip is hci%d$`, index)) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the bridge never said hci%d: %v", index, b.said)
		}
	}
}

// ended is why the bridge ended.
func (b *bridged) ended(t *testing.T) error {
	t.Helper()
	select {
	case err := <-b.done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the bridge did not end")
	}
	return nil
}

// The chip's stream splits and joins packets anyhow; VHCI gets each one
// whole in a write of its own, in order. The host's packets reach the
// chip as they are.
func TestPacketsCrossWhole(t *testing.T) {
	b := start(t, nil)
	b.up(t, 3)
	r := rand.New(rand.NewSource(1))
	bytesOf := func(n int) []byte {
		d := make([]byte, n)
		r.Read(d)
		return d
	}
	pkts := [][]byte{
		event(0x13),                          // no parameters
		event(0x3e, bytesOf(255)...),         // the longest event
		data(typeACL, 0x2001, nil),           // no data
		data(typeACL, 0x2001, bytesOf(1023)), // the longest VHCI takes
		data(typeSCO, 0x0006, bytesOf(255)),
		data(typeISO, 0x0060, bytesOf(300)),
		data(typeACL, 0x1002, []byte{typeEvent, 0x0e, typeACL, typeSCO}),
	}
	for round, split := range []func(*rand.Rand) int{
		func(*rand.Rand) int { return 1 },                 // a byte at a time
		func(r *rand.Rand) int { return 1 + r.Intn(700) }, // anyhow
		func(*rand.Rand) int { return 1 << 20 },           // all in one write
	} {
		var stream []byte
		for _, p := range pkts {
			stream = append(stream, p...)
		}
		written := make(chan struct{})
		go func() {
			defer close(written)
			r := rand.New(rand.NewSource(int64(round)))
			for len(stream) > 0 {
				n := min(split(r), len(stream))
				b.chip.Write(stream[:n])
				stream = stream[n:]
				if r.Intn(4) == 0 {
					time.Sleep(time.Millisecond)
				}
			}
		}()
		for i, want := range pkts {
			if got := b.kernel.packet(); !bytes.Equal(got, want) {
				t.Fatalf("round %d, packet %d: VHCI got % x…, want % x…", round, i, got[:min(len(got), 8)], want[:min(len(want), 8)])
			}
		}
		<-written
	}

	host := [][]byte{command(opReset), data(typeACL, 0x0001, bytesOf(1021)), data(typeSCO, 0x0006, bytesOf(60)), data(typeISO, 0x0060, bytesOf(120))}
	var want []byte
	for _, p := range host {
		if _, err := b.kernel.f.Write(p); err != nil {
			t.Fatal(err)
		}
		want = append(want, p...)
	}
	got := make([]byte, len(want))
	b.chip.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(b.chip, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("the chip got %d bytes, %v; want the host's %d bytes as they were", len(got), err, len(want))
	}
}

// The setup talks to the chip before VHCI is opened: BlueZ sees the chip
// only once it is up, and nothing the chip said before reaches it.
func TestTheChipIsSetUpBeforeBlueZSeesIt(t *testing.T) {
	b := start(t, setups["reset"])
	got := make([]byte, 4)
	b.chip.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(b.chip, got); err != nil || !bytes.Equal(got, command(opReset)) {
		t.Fatalf("the chip got % x, %v; want HCI_Reset (01 03 0c 00)", got, err)
	}
	b.chip.Write(event(0xff, 0x01, 0x02))      // a vendor event
	b.chip.Write(complete(0x1009, 0, 1, 2, 3)) // another command's answer
	time.Sleep(100 * time.Millisecond)
	select {
	case <-b.opened:
		t.Fatal("VHCI was opened before the chip answered its setup")
	default:
	}
	b.chip.Write(complete(opReset, 0))
	b.up(t, 0)
	if n := b.said.count(`^before BlueZ sees the chip, dropped `); n != 2 {
		t.Errorf("%d packets said dropped before the bridge, want 2: %v", n, b.said)
	}
	b.chip.Write(event(0x05, 0, 0x01, 0x00, 0x13))
	if got := b.kernel.packet(); !bytes.Equal(got, event(0x05, 0, 0x01, 0x00, 0x13)) {
		t.Fatalf("VHCI's first packet: % x, want the event the chip sent after its setup", got)
	}
}

// A setup that fails offers nothing to BlueZ, and says why.
func TestASetupThatFailsOffersNothing(t *testing.T) {
	vendor := func(c *Chip) error { _, err := c.Command(0xfc4c, 1, 2, 3); return err }
	// Only where the chip never answers: on a busy host the test's own
	// answer can come later than 200 ms.
	impatient := func(c *Chip) error { c.timeout = 200 * time.Millisecond; return reset(c) }
	for _, c := range []struct {
		name   string
		setup  Setup
		answer []byte // nil: the chip says nothing; "end": its stream ends
		want   string // "" when VHCI must be opened
	}{
		{"reset failed", setups["reset"], complete(opReset, 0x03), `HCI_Reset: status 03`},
		{"no answer", impatient, nil, `command 0x0c03: no answer from the chip in`},
		{"stream ended", setups["reset"], []byte("end"), `command 0x0c03: its stream ended`},
		{"vendor command refused", vendor, status(0xfc4c, 0x0c), `command 0xfc4c: status 0x0c`},
		{"vendor command taken", vendor, status(0xfc4c, 0), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := start(t, c.setup)
			sent := command(opReset)
			if c.setup != nil && strings.HasPrefix(c.name, "vendor") {
				sent = command(0xfc4c, 1, 2, 3)
			}
			got := make([]byte, len(sent))
			b.chip.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.ReadFull(b.chip, got); err != nil || !bytes.Equal(got, sent) {
				t.Fatalf("the chip got % x, %v; want % x", got, err, sent)
			}
			switch {
			case bytes.Equal(c.answer, []byte("end")):
				b.chip.Close()
			case c.answer != nil:
				b.chip.Write(c.answer)
			}
			if c.want == "" {
				b.up(t, 1)
				return
			}
			err := b.ended(t)
			if err == nil || !regexp.MustCompile(`^the chip's setup: `+c.want).MatchString(err.Error()) {
				t.Fatalf("the bridge ended with %v, want %q", err, c.want)
			}
			select {
			case <-b.opened:
				t.Fatal("VHCI was opened after a failed setup")
			default:
			}
		})
	}
}

// A chip's stream out of step ends the bridge (and with it the
// controller) instead of sending BlueZ packets cut in the wrong places;
// so does a packet longer than VHCI takes.
func TestABadPacketEndsTheBridge(t *testing.T) {
	for _, c := range []struct {
		name  string
		bytes []byte
		want  string
	}{
		{"out of step", []byte{0x07, 0x0e, 0x04}, `^the chip: byte 0x07 where a packet should start: the chip's stream is out of step$`},
		{"a command from the chip", command(opReset), `^the chip: byte 0x01 where a packet should start`},
		{"too long", data(typeACL, 0x2001, make([]byte, 1024)), `^a packet of 1029 bytes from the chip \(type 0x02\): VHCI takes at most 1028$`},
		{"cut", data(typeACL, 0x2001, make([]byte, 100))[:50], `^the chip: unexpected EOF$`},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := start(t, nil)
			b.up(t, 2)
			b.chip.Write(c.bytes)
			if c.name == "cut" {
				unix.Shutdown(int(sysfd(t, b.chip)), unix.SHUT_WR)
			}
			if err := b.ended(t); err == nil || !regexp.MustCompile(c.want).MatchString(err.Error()) {
				t.Fatalf("the bridge ended with %v, want %s", err, c.want)
			}
			if p, err := b.kernel.read(); !errors.Is(err, io.EOF) {
				t.Fatalf("VHCI after the bridge ended: % x, %v; want it closed (the controller goes away)", p, err)
			}
		})
	}
}

func sysfd(t *testing.T, f *os.File) uintptr {
	rc, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var fd uintptr
	rc.Control(func(d uintptr) { fd = d })
	return fd
}

// What VHCI gives that is not for a controller is left out; the host's
// next packet still passes.
func TestOnlyTheHostsPacketsReachTheChip(t *testing.T) {
	b := start(t, nil)
	b.up(t, 4)
	b.kernel.f.Write([]byte{typeVendor, 0x01, 0x02, 0x03})
	b.kernel.f.Write(event(0x0e, 1, 2, 3))
	b.kernel.f.Write(command(0x1001))
	got := make([]byte, 4)
	b.chip.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(b.chip, got); err != nil || !bytes.Equal(got, command(0x1001)) {
		t.Fatalf("the chip got % x, %v; want only the command", got, err)
	}
	if n := b.said.count(`^from VHCI, not for the chip: `); n != 2 {
		t.Errorf("%d packets said left out, want 2: %v", n, b.said)
	}
}

// The controller is named the phone's while it is the chip's, for the
// Shell, which would take it for a virtual one like btvirt's otherwise;
// not before VHCI made it, not after the bridge ended.
func TestTheControllerIsNamedThePhones(t *testing.T) {
	b := start(t, setups["reset"])
	got := make([]byte, 4)
	b.chip.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(b.chip, got); err != nil {
		t.Fatal(err)
	}
	if n := b.named(t); len(n) != 0 {
		t.Fatalf("named during the chip's setup: %q", n)
	}
	b.chip.Write(complete(opReset, 0))
	b.up(t, 3)
	want := map[string]string{"hci3": "/dev/ttyHS1\n"}
	for end := time.Now().Add(5 * time.Second); !reflect.DeepEqual(b.named(t), want); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("named %q, want %q: %v", b.named(t), want, b.said)
		}
	}
	b.chip.Close()
	if err := b.ended(t); err == nil || !strings.Contains(err.Error(), "its stream ended") {
		t.Fatalf("the bridge ended with %v", err)
	}
	if n := b.named(t); len(n) != 0 {
		t.Errorf("the bridge ended, still named: %q", n)
	}
}

// Where the controller cannot be named, Bluetooth still works, and the
// bridge says so.
func TestBridgingGoesOnUnnamed(t *testing.T) {
	notDir := filepath.Join(t.TempDir(), "run")
	if err := os.WriteFile(notDir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b := startMarking(t, nil, filepath.Join(notDir, markDir))
	b.up(t, 0)
	b.chip.Write(event(0x13))
	if got := b.kernel.packet(); !bytes.Equal(got, event(0x13)) {
		t.Fatalf("VHCI got % x", got)
	}
	if n := b.said.count(`^hci0 not named the phone's: .*not a directory`); n != 1 {
		t.Errorf("said %v, want hci0 not named", b.said)
	}
}

// Stopped by its unit (SIGTERM), the bridge names no controller any more;
// nor does one it would make after.
func TestStoppedItNamesNothing(t *testing.T) {
	marks := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), stopChild+"="+marks)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line := make([]byte, len("named\n"))
	if _, err := io.ReadFull(out, line); err != nil || string(line) != "named\n" {
		cmd.Process.Kill()
		t.Fatalf("the child said %q, %v\n%s", line, err, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(marks, "hci7")); err != nil {
		t.Fatal(err)
	}
	cmd.Process.Signal(unix.SIGTERM)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("stopped: %v, want a clean end\n%s", err, stderr.String())
	}
	if es, _ := os.ReadDir(marks); len(es) != 0 {
		t.Errorf("stopped, still named: %v\n%s", es, stderr.String())
	}

	m := &marker{dir: marks, dev: "/dev/ttyHS1"}
	if err := m.end(); err != nil {
		t.Fatal(err)
	}
	if err := m.set(1); !errors.Is(err, errStopped) {
		t.Errorf("named after the end: %v", err)
	}
	if es, _ := os.ReadDir(marks); len(es) != 0 {
		t.Errorf("named after the end: %v", es)
	}
}

// stopChild has this test binary name a controller as a bridge does (in
// the directory it gives), then wait for its unit's SIGTERM.
const stopChild = "PHONE_BTBRIDGE_STOP_CHILD"

func TestMain(m *testing.M) {
	if marks := os.Getenv(stopChild); marks != "" {
		mk := &marker{dir: marks, dev: "/dev/ttyHS1"}
		endOnSignal(mk)
		if err := mk.set(7); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("named")
		select {}
	}
	os.Exit(m.Run())
}

// VHCI's answer to the request for a controller is checked.
func TestVHCIsAnswer(t *testing.T) {
	for _, c := range []struct {
		answer []byte
		index  int
		want   string
	}{
		{[]byte{0xff, 0x00, 0x02, 0x01}, 0x102, ""},
		{[]byte{0xff, 0x40, 0x00, 0x00}, 0, "VHCI answered ff 40 00 00"},
		{[]byte{0xff, 0x00, 0x00}, 0, "VHCI answered ff 00 00"},
		{event(0x0e, 1, 3, 0x0c, 0), 0, "VHCI answered 04 0e 04"},
	} {
		v, k := pair(t, unix.SOCK_SEQPACKET)
		k.Write(c.answer)
		index, err := create(v)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if index != c.index || (c.want == "") != (err == nil) || !strings.Contains(got, c.want) {
			t.Errorf("answer % x: hci%d, %v; want hci%d, %q", c.answer, index, err, c.index, c.want)
		}
	}
}

// A terminal device (a vendor's tty) passes the bytes as they are: no
// carriage returns changed, no control characters taken, no echo.
func TestATerminalIsRaw(t *testing.T) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal here: %v", err)
	}
	defer m.Close()
	var n int
	rc, err := m.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	rc.Control(func(fd uintptr) {
		if err = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); err == nil {
			n, err = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
		}
	})
	if err != nil {
		t.Skipf("no pseudo-terminal here: %v", err)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal here: %v", err)
	}
	defer s.Close()
	if err := raw(s); err != nil {
		t.Fatal(err)
	}
	pkt := append(event(0x0e, 0x0d, 0x0a, 0x03, 0x04, 0x11, 0x13, 0x1a, 0x1c, 0x7f, 0x00), '\r', '\n')
	read := func(f *os.File, n int) ([]byte, error) {
		b := make([]byte, n)
		if err := f.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		_, err := io.ReadFull(f, b)
		return b, err
	}
	m.Write(pkt)
	if got, err := read(s, len(pkt)); err != nil || !bytes.Equal(got, pkt) {
		t.Fatalf("the device read % x, %v; want % x", got, err, pkt)
	}
	s.Write(pkt)
	if got, err := read(m, len(pkt)); err != nil || !bytes.Equal(got, pkt) {
		t.Fatalf("the other end read % x, %v; want % x (with no echo before it)", got, err, pkt)
	}
	if got, err := read(m, 1); err == nil {
		t.Fatalf("the other end read % x more: an echo", got)
	}
	f, err := os.CreateTemp(t.TempDir(), "notatty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := raw(f); err != nil {
		t.Fatalf("raw on a file that is no terminal: %v, want it left alone", err)
	}
}

// The image has it: kario-system runs it and stage.sh links it.
func TestInstalled(t *testing.T) {
	read := func(p string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if !regexp.MustCompile(`for b in [^;]* phone-btbridge[ ;]`).MatchString(read("scripts/stage.sh")) {
		t.Error("stage.sh does not link phone-btbridge to kario-system")
	}
	if !regexp.MustCompile(`"phone-btbridge": +btbridge\.Main,`).MatchString(read("cmd/kario-system/main.go")) {
		t.Error("kario-system does not run phone-btbridge")
	}
	if !regexp.MustCompile(`flag\.String\("run-dir", "/run/phone",`).MatchString(read("programs/btbridge/main.go")) ||
		!strings.Contains(read("shell/radio_bluez.go"), `btBridgeDir = "/run/phone/`+markDir+`"`) {
		t.Error("the Shell does not read the controllers the bridge names where it names them (/run/phone/" + markDir + ")")
	}
}
