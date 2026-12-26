package shell

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/subproc"
	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// btPeerOff says why the selftest has no device to pair with (bt-peer,
// bt-oldphone, the files and phone book it sends or reads), "" when it
// has: the simulated radio's, or a second virtual controller beside the
// phone's virtual one (the emulator's btvirt).
func (c *Core) btPeerOff() string {
	switch b := c.bt.(type) {
	case *simBT:
		return ""
	case *bluezRadio:
		o, err := b.load()
		if err != nil {
			return err.Error()
		}
		return b.peerOff(o)
	}
	return "no Bluetooth"
}

// btPeer is the step bt-peer <name>.
func (r *Runner) btPeer(name string) error {
	switch b := r.C.bt.(type) {
	case *simBT:
		b.addPeer(name, false)
		return nil
	case *bluezRadio:
		return b.setPeer(name)
	}
	return errors.New("no Bluetooth")
}

// bt-pair (headless.go): the radio part's cases after its first use the
// headset that one pairs. Run without it (--only on the Contacts cases),
// the last of them found nothing paired and failed at the headset's first
// push. A device an earlier case paired stays: the part's later cases use
// it, and its last case unpairs it.

// btPair is the step bt-pair <name> [ms]: none paired, the phone pairs
// with one as Settings does, off the loop (bt.pair), and answers yes to the
// code BlueZ has the user compare, as a person does; btPairEnd unpairs it
// at the case's end.
func (r *Runner) btPair(arg string) error {
	rest, ms := lastNum(strings.TrimSpace(arg), 15000)
	name, b := strings.TrimSpace(rest), r.C.bt
	if name == "" || b == nil {
		return errors.New("usage: bt-pair <name> [ms] (with Bluetooth)")
	}
	var seen error
	find := func(paired bool) (ui.BTDevice, bool) {
		st, err := b.state()
		seen = err
		for _, d := range st.Devices {
			if d.Name == name && d.Paired == paired {
				return d, true
			}
		}
		return ui.BTDevice{}, false
	}
	if d, ok := find(true); ok {
		fmt.Fprintf(r.Out, "PHONE-BT-PAIR: %q (%s) is paired already\n", name, d.Address)
		return nil
	}
	if err := r.btPeer(name); err != nil {
		return err
	}
	if err := b.discover(true); err != nil {
		return fmt.Errorf("bt-pair: searching: %w", err)
	}
	var d ui.BTDevice
	_, found := r.waitFor(func(string) bool {
		var ok bool
		d, ok = find(false)
		return ok
	}, ms)
	// Settings stops the search as the user picks the device.
	if err := b.discover(false); err != nil && found {
		return fmt.Errorf("bt-pair: stopping the search: %w", err)
	}
	if !found {
		return fmt.Errorf("bt-pair: the search lists no %q (%v)", name, seen)
	}
	asked := func() bool {
		if n := len(r.C.overlays); n > 0 {
			o, ok := r.C.overlays[n-1].(*confirmOverlay)
			return ok && o.secret && strings.Contains(o.text, name)
		}
		return false
	}
	done := make(chan error, 1)
	go func() { done <- b.pair(d.Address) }()
	var err error
	for ended := false; !ended; {
		if _, ok := r.waitFor(func(string) bool {
			select {
			case err = <-done:
				ended = true
			default:
			}
			return ended || asked()
		}, ms); !ok {
			return fmt.Errorf("bt-pair: pairing with %q (%s) has not ended", name, d.Address)
		}
		if !ended {
			r.press(Named(KeyEnter))
		}
	}
	if err != nil {
		return fmt.Errorf("bt-pair: pairing with %q (%s): %w", name, d.Address, err)
	}
	r.btPaired = d.Address
	fmt.Fprintf(r.Out, "PHONE-BT-PAIR: paired with %q (%s)\n", name, d.Address)
	return nil
}

// btPairEnd unpairs the device bt-pair paired, at the case's end, failed
// or not, as Settings does (bt.forget): the user's answer about its
// reading the phone book goes too. One the case unpaired itself is gone
// already.
func (r *Runner) btPairEnd() {
	addr := r.btPaired
	if addr == "" {
		return
	}
	r.btPaired = ""
	c := r.C
	if _, ok := c.settings.BTPhonebook[addr]; ok {
		delete(c.settings.BTPhonebook, addr)
		c.saveSettings()
	}
	err := errors.New("no Bluetooth")
	if c.bt != nil {
		err = c.bt.forget(addr)
	}
	fmt.Fprintf(r.Out, "  bt-pair: unpaired at the end of the case: %v\n", err)
}

// btInquiry is the step bt-inquiry yes|no [ms]: btmon records the phone's
// controller for ms (not scaled: the radio inquires at its own pace, a
// round about every 16 s while BlueZ searches) and the HCI Inquiry
// commands in it are counted, at least one wanted or none. It prints
// PHONE-BT-INQUIRY. The simulated radio has no controller: there it is
// whether it searches.
func (r *Runner) btInquiry(want bool, ms int) error {
	var b *bluezRadio
	switch x := r.C.bt.(type) {
	case *simBT:
		st, err := x.state()
		if err == nil && st.Discovering != want {
			err = fmt.Errorf("the simulated radio searches: %v, want %v", st.Discovering, want)
		}
		return err
	case *bluezRadio:
		b = x
	default:
		return fmt.Errorf("no Bluetooth")
	}
	btmon, err := exec.LookPath("btmon")
	if err != nil {
		return fmt.Errorf("no btmon in the image: %w", err)
	}
	o, err := b.load()
	if err != nil {
		return err
	}
	hci := filepath.Base(string(b.adapter(o)))
	snoop := filepath.Join(os.TempDir(), "phone-bt-inquiry.btsnoop")
	defer os.Remove(snoop)
	rec := exec.Command(btmon, "-i", hci, "-w", snoop)
	if err := rec.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- rec.Wait() }()
	for end := time.Now().Add(time.Duration(ms) * time.Millisecond); time.Now().Before(end); {
		select {
		case err := <-done:
			return fmt.Errorf("btmon ended: %v", err)
		default:
			r.pump(50 * time.Millisecond)
		}
	}
	_ = rec.Process.Signal(os.Interrupt)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = rec.Process.Kill()
		<-done
	}
	out, err := exec.Command(btmon, "-r", snoop).Output()
	if err != nil {
		return fmt.Errorf("btmon -r: %v", err)
	}
	n := strings.Count(string(out), "HCI Command: Inquiry (0x01|0x0001)")
	fmt.Fprintf(r.Out, "PHONE-BT-INQUIRY: %s: %d inquiries in %d ms\n", hci, n, ms)
	if (n > 0) != want {
		return fmt.Errorf("%s: %d inquiries in %d ms, want any: %v", hci, n, ms, want)
	}
	return nil
}

// bluealsaUnit is the image's A2DP source (yocto/kas/phone-qemuarm64.yml's
// phone-bluetooth-audio; 20-audio.md §12.5).
var bluealsaUnit = "/usr/lib/systemd/system/bluealsa.service"

// uuidAudioSource is A2DP's source, which the phone's adapter offers
// once bluealsa registered its endpoints with BlueZ.
const uuidAudioSource = "0000110a-0000-1000-8000-00805f9b34fb"

// btAudioSource is the step bt-audio-source [ms]: wait until the phone's
// adapter offers A2DP's source. bluealsa has then started as its user,
// owns its name on the system bus and has BlueZ take its endpoints, as
// its D-Bus policy lets it. It prints PHONE-BT-AUDIO.
func (r *Runner) btAudioSource(ms int) error {
	b, ok := r.C.bt.(*bluezRadio)
	if !ok {
		return fmt.Errorf("bt-audio-source: only with BlueZ")
	}
	var hci string
	var lerr error
	if _, ok := r.waitFor(func(string) bool {
		o, err := b.load()
		if lerr = err; err != nil {
			return false
		}
		a := b.adapter(o)
		hci = filepath.Base(string(a))
		uuids, _ := o.prop(a, bluezAdapter, "UUIDs").([]string)
		return slices.Contains(uuids, uuidAudioSource)
	}, ms); !ok {
		if lerr != nil {
			return lerr
		}
		return fmt.Errorf("%s offers no A2DP source after %d ms (bluealsa: journalctl -u bluealsa)", hci, ms)
	}
	fmt.Fprintf(r.Out, "PHONE-BT-AUDIO: %s offers A2DP's source (bluealsa)\n", hci)
	return nil
}

// btBridgeProgs are the programs bt-bridge on runs: BlueZ's emulator
// btvirt (bluez5-noinst-tools, in the emulator's image only), whose -S
// plays the vendor's chip, and phone-btbridge among the system's programs.
var btBridgeProgs = func(c *Core) (chip, bridge string) {
	return "/usr/bin/btvirt", filepath.Join(filepath.Dir(c.devProgram()), "phone-btbridge")
}

// btBridge is what bt-bridge on started: btvirt -S, a controller of
// BlueZ's emulator that speaks H4 on a pseudo terminal (dev) as a vendor's
// chip does on its character device, and phone-btbridge, which offers it
// to BlueZ through hci_vhci as hci. Both end on SIGTERM, and with the
// Shell. logs are the chip's and the bridge's output.
type btBridge struct {
	chip, bridge *btHelper
	dev, hci     string
	logs         [2]string
}

// btHelper is a program bt-bridge on started: done closes once it has
// exited, err then says how.
type btHelper struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func startBTHelper(out *os.File, prog string, args ...string) (*btHelper, error) {
	cmd := exec.Command(prog, args...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if err := subproc.Start(cmd); err != nil {
		return nil, err
	}
	h := &btHelper{cmd: cmd, done: make(chan struct{})}
	go func() {
		h.err = cmd.Wait()
		close(h.done)
	}()
	return h, nil
}

func (h *btHelper) gone() bool {
	select {
	case <-h.done:
		return true
	default:
		return false
	}
}

// btBridgeStep is the step bt-bridge on|off [ms].
func (r *Runner) btBridgeStep(arg string) error {
	rest, ms := lastNum(strings.TrimSpace(arg), 15000)
	b, ok := r.C.bt.(*bluezRadio)
	if !ok {
		return errors.New("bt-bridge: Bluetooth here is not BlueZ")
	}
	switch rest {
	case "on":
		return r.btBridgeOn(b, ms)
	case "off":
		return r.btBridgeOff(b, ms)
	}
	return errors.New("usage: bt-bridge on|off [ms]")
}

// btBridgeOn starts btvirt -S and phone-btbridge on its pseudo terminal,
// and waits until the bridge has named the controller it made, BlueZ has
// it powered (as AutoEnable leaves it; else the step powers it, as
// Settings does) and the Shell takes it as the phone's adapter, the
// virtual peer refused beside it. It prints PHONE-BT-BRIDGE.
func (r *Runner) btBridgeOn(b *bluezRadio, ms int) error {
	if r.btBridge != nil {
		return errors.New("bt-bridge: on already")
	}
	chipProg, bridgeProg := btBridgeProgs(r.C)
	br := &btBridge{logs: [2]string{filepath.Join(r.C.cfg.RunDir, "btbridge-chip.log"), filepath.Join(r.C.cfg.RunDir, "btbridge.log")}}
	r.btBridge = br
	fail := func(format string, v ...any) error { return fmt.Errorf(format+"%s", append(v, br.said())...) }
	ptys, err := br.startChip(chipProg)
	if err != nil {
		return err
	}
	r.waitFor(func(string) bool {
		select {
		case br.dev = <-ptys:
		default:
		}
		return br.dev != "" || br.chip.gone()
	}, ms)
	if br.dev == "" {
		return fail("btvirt -S named no pseudo terminal")
	}
	out, err := br.openLog(1)
	if err != nil {
		return err
	}
	br.bridge, err = startBTHelper(out, bridgeProg, "--setup", "reset", "--vhci", vhciDev, "--run-dir", filepath.Dir(btBridgeDir), br.dev)
	out.Close()
	if err != nil {
		return err
	}
	r.waitFor(func(string) bool { br.hci = btBridgedAs(br.dev); return br.hci != "" || br.bridge.gone() }, ms)
	if br.hci == "" {
		return fail("phone-btbridge named no controller of %s in %s", br.dev, btBridgeDir)
	}
	a := dbus.ObjectPath("/org/bluez/" + br.hci)
	var o bluezObjs
	if _, ok := r.waitFor(func(string) bool {
		var err error
		o, err = b.load()
		return err == nil && slices.Contains(o.adapters(), a) && bluezSettled(o, a) || br.bridge.gone()
	}, ms); !ok || br.bridge.gone() {
		return fail("BlueZ has no %s settled (its adapters %v)", br.hci, o.adapters())
	}
	by := "BlueZ itself"
	if o.prop(a, bluezAdapter, "Powered") != true {
		by = "the step"
		if err := busCall(b.bus.Object(bluezName, a), "org.freedesktop.DBus.Properties.Set", bluezAdapter, "Powered", dbus.MakeVariant(true)).Err; err != nil {
			return fail("powering %s: %v", br.hci, err)
		}
	}
	if _, ok := r.waitFor(func(string) bool {
		var err error
		o, err = b.load()
		return err == nil && o.prop(a, bluezAdapter, "Powered") == true && b.adapter(o) == a
	}, ms); !ok {
		return fail("%s powered: %v; the phone's adapter: %q", br.hci, o.prop(a, bluezAdapter, "Powered"), b.adapter(o))
	}
	off := b.peerOff(o)
	if !strings.Contains(off, br.hci+" (phone-btbridge's, of "+br.dev+")") {
		return fail("beside %s the virtual peer is not refused for the bridge: %q", br.hci, off)
	}
	sys, _ := filepath.EvalSymlinks(filepath.Join(hal.SysRoot, "class", "bluetooth", br.hci))
	addr, _ := o.prop(a, bluezAdapter, "Address").(string)
	fmt.Fprintf(r.Out, "PHONE-BT-BRIDGE: on: %s (%s), phone-btbridge's of btvirt -S on %s, is the phone's adapter, address %s, powered by %s; needs bt-peer: %s\n",
		br.hci, sys, br.dev, addr, by, off)
	return nil
}

// btBridgeOff stops what bt-bridge on started and waits until BlueZ has
// no adapter of the bridge's and the phone's adapter is a virtual one
// again, the virtual peer offered. It prints PHONE-BT-BRIDGE.
func (r *Runner) btBridgeOff(b *bluezRadio, ms int) error {
	br := r.btBridge
	if br == nil {
		return errors.New("bt-bridge: not on")
	}
	r.btBridge = nil
	if err := r.stopBTBridge(br, ms); err != nil {
		return err
	}
	if dev, ok := btBridged(br.hci); ok {
		return fmt.Errorf("phone-btbridge has ended and still names %s the phone's (of %s)", br.hci, dev)
	}
	a := dbus.ObjectPath("/org/bluez/" + br.hci)
	var o bluezObjs
	var phone dbus.ObjectPath
	off := "BlueZ not read"
	if _, ok := r.waitFor(func(string) bool {
		var err error
		if o, err = b.load(); err != nil {
			return false
		}
		phone, off = b.adapter(o), b.peerOff(o)
		return !slices.Contains(o.adapters(), a) && btVirtual(phone) && off == ""
	}, ms); !ok {
		return fmt.Errorf("the bridge gone: BlueZ's adapters %v, the phone's %q; the virtual peer: %q", o.adapters(), phone, off)
	}
	fmt.Fprintf(r.Out, "PHONE-BT-BRIDGE: off: %s gone; the phone's adapter is %s again, a virtual controller, the virtual peer offered\n", br.hci, path.Base(string(phone)))
	return nil
}

// btBridgeEnd stops what bt-bridge on started and the case did not: the
// cases after it, a run that stops at a failure too, find the phone's
// adapter as the boot left it.
func (r *Runner) btBridgeEnd() {
	if br := r.btBridge; br != nil {
		r.btBridge = nil
		fmt.Fprintf(r.Out, "  bt-bridge: stopped at the end of the case: %v\n", r.stopBTBridge(br, 5000))
	}
}

// stopBTBridge ends the bridge, then the chip, each with SIGTERM: the
// bridge takes its name of the controller away and exits 0 on it.
func (r *Runner) stopBTBridge(br *btBridge, ms int) error {
	var errs []error
	if h := br.bridge; h != nil {
		early := h.gone()
		killed := r.stopBTHelper(h, ms)
		switch {
		case early:
			errs = append(errs, fmt.Errorf("phone-btbridge had ended by itself (%v)", h.err))
		case killed:
			errs = append(errs, errors.New("phone-btbridge did not end on SIGTERM: killed"))
		case h.err != nil:
			errs = append(errs, fmt.Errorf("phone-btbridge on SIGTERM: %v", h.err))
		}
	}
	if h := br.chip; h != nil && r.stopBTHelper(h, ms) {
		errs = append(errs, errors.New("btvirt -S did not end on SIGTERM: killed"))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%w%s", err, br.said())
	}
	return nil
}

// stopBTHelper sends h SIGTERM and waits for it until ms (scaled), then
// kills it; killed says it had to.
func (r *Runner) stopBTHelper(h *btHelper, ms int) (killed bool) {
	if h.gone() {
		return false
	}
	_ = h.cmd.Process.Signal(syscall.SIGTERM)
	if _, ok := r.waitFor(func(string) bool { return h.gone() }, ms); ok {
		return false
	}
	_ = h.cmd.Process.Kill()
	<-h.done
	return true
}

// btBridgedAs is the controller phone-btbridge names the phone's of the
// device dev, "" for none. The bridge writes a name as statefile does, a
// temporary ".hciN.*.tmp" renamed into place, which names no controller.
func btBridgedAs(dev string) string {
	ents, _ := os.ReadDir(btBridgeDir)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if d, ok := btBridged(e.Name()); ok && d == dev {
			return e.Name()
		}
	}
	return ""
}

func (br *btBridge) openLog(i int) (*os.File, error) {
	return os.OpenFile(br.logs[i], os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
}

// startChip starts btvirt -S with its output on a pseudo terminal of the
// step's, copied into the chip's log: stdio holds a pipe's or a file's
// until it exits, and with it the line naming the controller's terminal.
// The channel gets the terminals it names (a new one each time the one
// before was hung up).
func (br *btBridge) startChip(prog string) (<-chan string, error) {
	log, err := br.openLog(0)
	if err != nil {
		return nil, err
	}
	this, other, err := openPTY()
	if err != nil {
		log.Close()
		return nil, err
	}
	br.chip, err = startBTHelper(other, prog, "-S")
	other.Close()
	if err != nil {
		this.Close()
		log.Close()
		return nil, err
	}
	ptys := make(chan string, 1)
	go chipSays(this, log, ptys)
	return ptys, nil
}

// chipSays copies btvirt's output into log until it exits.
func chipSays(from io.ReadCloser, log *os.File, ptys chan<- string) {
	defer log.Close()
	defer from.Close()
	sc := bufio.NewScanner(from)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		fmt.Fprintln(log, line)
		if p, ok := strings.CutPrefix(line, "Pseudo terminal at "); ok {
			select {
			case ptys <- p:
			default:
			}
		}
	}
}

// openPTY makes a pseudo terminal: this end, and the other end a program
// is given; reading this end ends once no program has the other open.
func openPTY() (this, other *os.File, err error) {
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, err
	}
	fd := int(m.Fd())
	n, err := unix.IoctlGetUint32(fd, unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	}
	if err == nil {
		other, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	}
	if err != nil {
		m.Close()
		return nil, nil, err
	}
	return m, other, nil
}

// said is the end of the chip's and the bridge's output, for a failure.
func (br *btBridge) said() string {
	var b strings.Builder
	for _, p := range br.logs {
		for _, l := range logTail(p, 8) {
			if l != "" {
				fmt.Fprintf(&b, "\n    %s: %s", filepath.Base(p), l)
			}
		}
	}
	return b.String()
}
