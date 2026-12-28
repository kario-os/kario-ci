package boardprobe

import (
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// plans are the SKUs' plans the fake boards are made from, as tools/sku.py
// writes them (tools/sku_test.py keeps them its output).
//
//go:embed testdata/*.json
var plans embed.FS

// FakeSKUs are the SKUs there are fake boards of.
func FakeSKUs() []string {
	ents, _ := plans.ReadDir("testdata")
	var out []string
	for _, e := range ents {
		out = append(out, strings.TrimSuffix(e.Name(), ".json"))
	}
	return out
}

// FakePlan is the plan of one of them.
func FakePlan(sku string) (*Plan, error) {
	b, err := plans.ReadFile("testdata/" + sku + ".json")
	if err != nil {
		return nil, fmt.Errorf("no fake board of %s (there are: %s)", sku, strings.Join(FakeSKUs(), ", "))
	}
	return ParsePlan(b)
}

// Fake is a board in a directory, made from a plan with every part there
// and working: the device tree, sysfs, /dev, /proc and debugfs files the
// probe reads, and hardware answering as the board's would. The tests
// break it part by part; phone-boardprobe --fake probes it.
type Fake struct {
	Dir  string
	Plan *Plan
	HW   *FakeHW

	err     error
	units   int
	order   []string            // the nodes made, in order
	compat  map[string][]string // node -> its compatibles
	devs    map[string]string   // node -> its device's directory
	made    map[string]string   // parent|compatible -> node
	buses   map[string]*fakeBus // I2C and SPI buses by label
	labels  map[string]bool
	inputs  int
	cards   int
	procs   int
	events  map[string]string // input device -> its event node
	evdata  map[string][]byte
	keyIn   map[int]string // key code -> the input device reporting it
	keypad  string         // the keypad's input device
	scans   map[int]int    // the keypad's codes' scan codes
	epoch   int64
	elapsed time.Duration
	// The emulator's PCI slots and virtio devices made, its xHCI.
	slots, virtios int
	xhciDev        string
}

type fakeBus struct {
	node, dir string
	n         int
	used      map[int]bool
}

// FakeHW is a fake board's hardware: the chips answering on I2C (by
// adapter and address), the sound cards' controls, the modem's QRTR
// servers and revision, a UFS host leaking its clocks' enables, a suspend
// failing.
type FakeHW struct {
	f           *Fake
	Answer      map[[2]int]bool
	Ctl         map[int][]string
	Servers     []Service
	ServicesErr error
	Rev         string
	RevErr      error
	LeakyUFS    bool
	SuspendErr  error
	// Reads and Suspends count the direct reads and the suspends.
	Reads, Suspends int
	mono, boot      time.Duration
}

// NewFake makes the board of plan p in dir.
func NewFake(dir string, p *Plan) (*Fake, error) {
	f := &Fake{Dir: dir, Plan: p, compat: map[string][]string{}, devs: map[string]string{}, made: map[string]string{},
		buses: map[string]*fakeBus{}, labels: map[string]bool{}, events: map[string]string{}, evdata: map[string][]byte{},
		keyIn: map[int]string{}, scans: map[int]int{}, epoch: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC).Unix()}
	f.HW = &FakeHW{f: f, Answer: map[[2]int]bool{}, Ctl: map[int][]string{}, Rev: "MPSS.HI.4.3.3-00123-KODIAK_GEN_PACK-1",
		mono: 40 * time.Second, boot: 40 * time.Second}
	f.build()
	if f.err != nil {
		return nil, f.err
	}
	return f, nil
}

// Env probes the fake board.
func (f *Fake) Env() *Env {
	return &Env{Root: f.Dir, HW: f.HW, Sleep: f.Sleep,
		Now: func() time.Time { return time.Unix(f.epoch, 0).UTC().Add(f.elapsed) }}
}

// Sleep moves the fake board's clocks on, its RTC's too.
func (f *Fake) Sleep(d time.Duration) {
	f.elapsed += d
	f.HW.mono += d
	f.HW.boot += d
	if _, err := os.Stat(f.abs("sys/class/rtc/rtc0")); err == nil {
		f.set("sys/class/rtc/rtc0/since_epoch", strconv.FormatInt(f.epoch+int64(f.elapsed/time.Second), 10))
	}
}

func (f *Fake) abs(rel string) string { return filepath.Join(f.Dir, filepath.FromSlash(rel)) }

func (f *Fake) fail(err error) {
	if err != nil && f.err == nil {
		f.err = err
	}
}

func (f *Fake) write(rel, content string) {
	p := f.abs(rel)
	f.fail(os.MkdirAll(filepath.Dir(p), 0o755))
	f.fail(os.WriteFile(p, []byte(content), 0o644))
}

// set writes an attribute, its line ended as sysfs ends it.
func (f *Fake) set(rel, v string) { f.write(rel, v+"\n") }

func (f *Fake) read(rel string) string {
	b, _ := os.ReadFile(f.abs(rel))
	return strings.TrimSpace(string(b))
}

func (f *Fake) mkdir(rel string) { f.fail(os.MkdirAll(f.abs(rel), 0o755)) }

// link makes rel a symbolic link to target, relative as sysfs's are.
func (f *Fake) link(rel, target string) {
	p := f.abs(rel)
	f.fail(os.MkdirAll(filepath.Dir(p), 0o755))
	to, err := filepath.Rel(filepath.Dir(p), f.abs(target))
	f.fail(err)
	f.fail(os.Symlink(to, p))
}

func strProp(s ...string) string { return strings.Join(s, "\x00") + "\x00" }

func cellProp(v ...uint32) string {
	b := make([]byte, 4*len(v))
	for i, x := range v {
		binary.BigEndian.PutUint32(b[4*i:], x)
	}
	return string(b)
}

func (f *Fake) prop(node, name, v string) { f.write(treeBase+node+"/"+name, v) }

func (f *Fake) node(p string, compat ...string) {
	f.mkdir(treeBase + p)
	if _, ok := f.compat[p]; !ok {
		f.order = append(f.order, p)
	}
	f.compat[p] = compat
	if len(compat) > 0 {
		f.prop(p, "compatible", strProp(compat...))
	}
}

func (f *Fake) label(l, node string) {
	f.write(treeBase+"/__symbols__/"+l, node+"\x00")
	f.labels[l] = true
}

// find is the first node made with compatible c, "" for none.
func (f *Fake) find(c string) string {
	for _, p := range f.order {
		if slices.Contains(f.compat[p], c) {
			return p
		}
	}
	return ""
}

func (f *Fake) next() int {
	f.units++
	return 0x100000 + f.units*0x1000
}

func nodeName(c string) string {
	if _, n, ok := strings.Cut(c, ","); ok {
		return n
	}
	return c
}

func driverOf(p *Part) string {
	if len(p.Drivers) == 0 {
		return "fake"
	}
	return strings.TrimSuffix(path.Base(p.Drivers[0]), ".c")
}

// device makes a device on a bus at dir under sys/devices, of node (""
// for none), bound to driver ("" for none).
func (f *Fake) device(bus, name, dir, node, driver string) string {
	d := "sys/devices/" + dir
	f.mkdir(d)
	f.link("sys/bus/"+bus+"/devices/"+name, d)
	if node != "" {
		f.link(d+"/of_node", treeBase+node)
		if _, ok := f.devs[node]; !ok {
			f.devs[node] = d
		}
	}
	if driver != "" {
		f.mkdir("sys/bus/" + bus + "/drivers/" + driver)
		f.link(d+"/driver", "sys/bus/"+bus+"/drivers/"+driver)
	}
	return d
}

// platform makes a node's platform device, named as the kernel names it:
// its unit address, a dot, its name.
func (f *Fake) platform(node, driver string) string {
	name := path.Base(node)
	if n, at, ok := strings.Cut(name, "@"); ok {
		name = at + "." + n
	}
	return f.device("platform", name, "platform/"+name, node, driver)
}

// ensure is the node with compatible c under parent ("" for /soc@0) and
// its platform device bound to driver, made once.
func (f *Fake) ensure(c, parent, driver string) string {
	if parent == "" {
		parent = "/soc@0"
	}
	key := parent + "|" + c
	if p, ok := f.made[key]; ok {
		return p
	}
	p := fmt.Sprintf("%s/%s@%x", parent, nodeName(c), f.next())
	f.node(p, c)
	f.platform(p, driver)
	f.made[key] = p
	return p
}

// class makes a class device of the device at dev ("" for a virtual one).
func (f *Fake) class(class, name, dev string) string {
	dir := dev + "/" + class + "/" + name
	if dev == "" {
		dir = "sys/devices/virtual/" + class + "/" + name
	}
	f.mkdir(dir)
	f.link("sys/class/"+class+"/"+name, dir)
	if dev != "" {
		f.link(dir+"/device", dev)
	}
	return dir
}

func (f *Fake) wake(dev string) {
	f.set(dev+"/power/wakeup", "enabled")
	f.set(dev+"/power/wakeup_count", "0")
}

func (f *Fake) bus(label, kind string) *fakeBus {
	key := kind + "|" + label
	if b, ok := f.buses[key]; ok {
		return b
	}
	b := &fakeBus{n: 20 + len(f.buses), used: map[int]bool{}}
	if n, err := strconv.Atoi(strings.TrimPrefix(label, kind)); err == nil && strings.HasPrefix(label, kind) {
		b.n = n
	}
	b.node = fmt.Sprintf("/soc@0/%s@%x", kind, f.next())
	f.node(b.node, "qcom,geni-"+kind)
	if label != "" {
		f.label(label, b.node)
	}
	ctl := strings.TrimPrefix(f.platform(b.node, "geni_"+kind), "sys/devices/")
	if kind == "i2c" {
		b.dir = fmt.Sprintf("%s/i2c-%d", ctl, b.n)
		f.device("i2c", fmt.Sprintf("i2c-%d", b.n), b.dir, b.node, "")
		f.write(fmt.Sprintf("dev/i2c-%d", b.n), "")
	} else {
		b.dir = fmt.Sprintf("%s/spi_master/spi%d", ctl, b.n)
	}
	f.buses[key] = b
	return b
}

// i2cClient makes a chip at addr (0: the next free one) on the I2C bus a
// label names, its node and its client bound to driver; the chip answers.
func (f *Fake) i2cClient(label string, addr int, compat []string, driver string) (node, dev string) {
	b := f.bus(label, "i2c")
	if addr == 0 {
		for addr = 0x40; b.used[addr]; addr++ {
		}
	}
	b.used[addr] = true
	node = fmt.Sprintf("%s/%s@%x", b.node, nodeName(compat[0]), addr)
	f.node(node, compat...)
	f.prop(node, "reg", cellProp(uint32(addr)))
	name := fmt.Sprintf("%d-%04x", b.n, addr)
	dev = f.device("i2c", name, b.dir+"/"+name, node, driver)
	f.HW.Answer[[2]int{b.n, addr}] = true
	return node, dev
}

func (f *Fake) spiDevice(label, compat, driver string) (node, dev string) {
	b := f.bus(label, "spi")
	cs := len(b.used)
	b.used[cs] = true
	node = fmt.Sprintf("%s/%s@%x", b.node, nodeName(compat), cs)
	f.node(node, compat)
	f.prop(node, "reg", cellProp(uint32(cs)))
	name := fmt.Sprintf("spi%d.%d", b.n, cs)
	return node, f.device("spi", name, b.dir+"/"+name, node, driver)
}

// pmics are the PMICs on the SPMI arbiter; the SPMI parts' nodes are
// the first one's.
func (f *Fake) pmics() string {
	const arb = "/soc@0/spmi@c440000"
	if _, ok := f.compat[arb]; !ok {
		f.node(arb, "qcom,spmi-pmic-arb")
		ctl := strings.TrimPrefix(f.platform(arb, "spmi_pmic_arb"), "sys/devices/")
		for i := range 2 {
			p := fmt.Sprintf("%s/pmic@%d", arb, i)
			f.node(p, "qcom,fake-pmic", "qcom,spmi-pmic")
			f.prop(p, "reg", cellProp(uint32(i), 0))
			f.device("spmi", fmt.Sprintf("0-0%d", i), fmt.Sprintf("%s/spmi-0/0-0%d", ctl, i), p, "pmic-spmi")
		}
	}
	return arb + "/pmic@0"
}

// input makes an input device of the device at dev ("" for a virtual one)
// with the keys and switches it reports.
func (f *Fake) input(name, dev string, keys, sw []int) {
	n := f.inputs
	f.inputs++
	if dev == "" {
		dev = "sys/devices/virtual"
	}
	dir := fmt.Sprintf("%s/input/input%d", dev, n)
	f.set(dir+"/name", name)
	f.set(dir+"/capabilities/key", formatBitmap(keys...))
	f.set(dir+"/capabilities/sw", formatBitmap(sw...))
	ev := fmt.Sprintf("%s/event%d", dir, n)
	f.mkdir(ev)
	f.link(ev+"/device", dir)
	f.link(fmt.Sprintf("sys/class/input/event%d", n), ev)
	f.events[name] = fmt.Sprintf("dev/input/event%d", n)
	f.write(f.events[name], "")
	for _, k := range keys {
		if _, ok := f.keyIn[k]; !ok {
			f.keyIn[k] = name
		}
	}
}

// drmCard makes a DRM card of dev with a connected connector listing
// modes, the preferred first as the kernel lists them.
func (f *Fake) drmCard(dev, conn string, modes ...string) {
	card := f.class("drm", fmt.Sprintf("card%d", f.cards), dev)
	c := fmt.Sprintf("card%d-%s", f.cards, conn)
	f.cards++
	f.mkdir(card + "/" + c)
	f.link("sys/class/drm/"+c, card+"/"+c)
	f.set(card+"/"+c+"/status", "connected")
	f.set(card+"/"+c+"/enabled", "enabled")
	f.set(card+"/"+c+"/modes", strings.Join(modes, "\n"))
}

func size(w, h int) string { return fmt.Sprintf("%dx%d", w, h) }

// virtPCI is the PCIe host of QEMU's virt machine, where the selftest's
// machine plugs its devices (-device ...-pci).
const virtPCI = "platform/4010000000.pcie/pci0000:00"

// pci makes a device at the emulator's next PCI slot bound to driver and,
// for vdriver, its virtio device bound to that: the virtio device's
// directory, else the PCI device's.
func (f *Fake) pci(driver, vdriver string) string {
	if f.slots == 0 {
		f.node("/pcie@10000000", "pci-host-ecam-generic")
		f.device("platform", "4010000000.pcie", "platform/4010000000.pcie", "/pcie@10000000", "pci-host-generic")
	}
	f.slots++
	name := fmt.Sprintf("0000:00:%02x.0", f.slots)
	dev := f.device("pci", name, virtPCI+"/"+name, "", driver)
	if vdriver == "" {
		return dev
	}
	v := fmt.Sprintf("virtio%d", f.virtios)
	f.virtios++
	return f.device("virtio", v, strings.TrimPrefix(dev, "sys/devices/")+"/"+v, "", vdriver)
}

// xhci is QEMU's xHCI (qemu-xhci) with its two root hubs, made once.
func (f *Fake) xhci() string {
	if f.xhciDev == "" {
		f.xhciDev = f.pci("xhci_hcd", "")
		for _, hub := range []string{"usb1", "usb2"} {
			f.device("usb", hub, strings.TrimPrefix(f.xhciDev, "sys/devices/")+"/"+hub, "", "usb")
		}
	}
	return f.xhciDev
}

// pcKeyboard is what hid-input makes of QEMU's USB keyboard: a US PC
// keyboard's main block, F1 to F12, the keypad, the editing keys and the
// arrows; none of a phone keypad's codes.
func pcKeyboard() []int {
	var k []int
	for c := 1; c <= 88; c++ {
		if c != 84 {
			k = append(k, c)
		}
	}
	for c := 96; c <= 111; c++ {
		k = append(k, c)
	}
	return k
}

// qemuInputs are the input devices of the selftest's machine: QEMU's USB
// tablet and keyboard on its xHCI (QB_OPT_APPEND), the virt machine's
// power button (gpio-keys) and, with a touchscreen, virtio-multitouch.
func (f *Fake) qemuInputs() {
	xhci := strings.TrimPrefix(f.xhci(), "sys/devices/")
	for i, d := range []struct {
		name string
		keys []int
	}{{"QEMU QEMU USB Tablet", []int{272, 273, 274}}, {"QEMU QEMU USB Keyboard", pcKeyboard()}} {
		port, hid := fmt.Sprintf("1-%d", i+1), fmt.Sprintf("0003:0627:0001.%04X", i+1)
		f.input(d.name, f.device("hid", hid, fmt.Sprintf("%s/usb1/%s/%s:1.0/%s", xhci, port, port, hid), "", "hid-generic"), d.keys, nil)
	}
	f.node("/gpio-keys", "gpio-keys")
	f.input("gpio-keys", f.platform("/gpio-keys", "gpio-keys"), []int{116}, nil)
	if d := f.Plan.Display; d != nil && d.Touchscreen != "" {
		f.input("QEMU Virtio MultiTouch", f.pci("virtio-pci", "virtio_input"), []int{330}, nil)
	}
}

func (f *Fake) remoteproc(node, firmware string) {
	dev := f.devs[node]
	dir := f.class("remoteproc", fmt.Sprintf("remoteproc%d", f.procs), dev)
	f.procs++
	f.set(dir+"/name", path.Base(dev))
	f.set(dir+"/state", "running")
	f.set(dir+"/firmware", firmware)
}

// partOf is the first part of a kind with a compatible's node, "" for
// none.
func (f *Fake) partOf(kind string) string {
	for _, pt := range f.Plan.Parts {
		if pt.has(kind) && pt.Compatible != "" {
			if n := f.find(pt.Compatible); n != "" {
				return n
			}
		}
	}
	return ""
}

func (f *Fake) build() {
	p := f.Plan
	root := []string{"kario," + p.Board}
	switch {
	case p.Compatible != "":
		root = []string{p.Compatible}
	case p.Virtual:
		root = []string{"linux,dummy-virt"}
	}
	f.node("/", root...)
	f.prop("/", "model", strProp(p.Name))
	f.node("/soc@0")
	f.set("proc/sys/kernel/osrelease", "6.18.0-kario")
	f.set("sys/kernel/debug/devices_deferred", "")
	f.buildParts()
	f.buildInput()
	f.buildDisplay()
	f.buildProcs()
	f.buildAudio()
	f.buildUSB()
	f.buildPower()
	f.buildStorage()
	f.buildRest()
	for _, l := range p.Overlay {
		if !f.labels[l] {
			f.node("/" + l)
			f.label(l, "/"+l)
		}
	}
}

func (f *Fake) buildParts() {
	for i := range f.Plan.Parts {
		pt := &f.Plan.Parts[i]
		switch {
		case pt.Bus == "virtual":
			f.virtualPart(pt)
		case pt.onI2C() && (pt.Address != 0 || pt.Compatible != ""):
			compat := []string{pt.Compatible}
			if pt.Compatible == "" {
				compat = []string{"fake," + slug(pt)}
			}
			f.i2cClient(pt.i2c(), pt.Address, compat, driverOf(pt))
		case pt.Compatible == "":
		case pt.On["spi"] != "":
			f.spiDevice(pt.On["spi"], pt.Compatible, driverOf(pt))
		case pt.Bus == "spmi":
			f.ensure(pt.Compatible, f.pmics(), driverOf(pt))
		default:
			f.ensure(pt.Compatible, "", driverOf(pt))
		}
	}
	if slices.ContainsFunc(f.Plan.Parts, func(pt Part) bool { return pt.Bus == "spmi" }) {
		f.pmics()
	}
}

func (f *Fake) virtualPart(pt *Part) {
	for _, k := range pt.Kind {
		// mac80211_hwsim radios=3, btvirt -l2, vivid, virtio-sound-pci.
		switch k {
		case "wifi":
			for i := range 3 {
				f.set(f.class("ieee80211", fmt.Sprintf("phy%d", i), "")+"/name", fmt.Sprintf("phy%d", i))
			}
		case "bluetooth":
			for i := range 2 {
				f.set(f.class("bluetooth", fmt.Sprintf("hci%d", i), "")+"/name", fmt.Sprintf("hci%d", i))
			}
		case "camera":
			f.set(f.class("video4linux", "video0", f.device("platform", "vivid.0", "platform/vivid.0", "", "vivid"))+"/name", "vivid-000-vid-cap")
		case "sound-card":
			f.set(f.class("sound", "card0", f.pci("virtio-pci", "virtio_snd"))+"/id", "SoundCard")
		}
	}
}

func (f *Fake) buildInput() {
	p := f.Plan
	if p.Virtual {
		f.qemuInputs()
		return
	}
	if kp := p.Keypad; kp != nil {
		var dev string
		if kp.Bus != "" {
			var node string
			node, dev = f.i2cClient(kp.Bus, kp.Address, []string{kp.Compatible}, "tca8418_keypad")
			f.prop(node, "wakeup-source", "")
			f.wake(dev)
		} else {
			dev = f.devs[f.ensure("gpio-matrix-keypad", "", "matrix-keypad")]
		}
		f.keypad = kp.Chip
		f.input(kp.Chip, dev, kp.Codes, nil)
		for i, c := range kp.Codes {
			f.scans[c] = i/8<<4 | i%8
		}
	}
	var rest []int
	for _, k := range p.Keys {
		if _, ok := f.keyIn[k.Code]; !ok && k.Code != 116 {
			rest = append(rest, k.Code)
		}
	}
	if slices.ContainsFunc(p.Keys, func(k Key) bool { return k.Code == 116 }) || slices.Contains(p.Buttons, "pm8941_pwrkey") {
		node := ""
		for _, n := range f.order {
			if slices.ContainsFunc(f.compat[n], func(c string) bool { return strings.HasSuffix(c, "-pwrkey") }) {
				node = n
				break
			}
		}
		if node == "" {
			node = f.ensure("qcom,pm8941-pwrkey", f.pmics(), "pm8941-pwrkey")
		}
		f.wake(f.devs[node])
		f.input("pm8941_pwrkey", f.devs[node], []int{116}, nil)
	}
	buttons := slices.DeleteFunc(slices.Clone(p.Buttons), func(b string) bool { return b == "pm8941_pwrkey" })
	keys := f.devs[f.ensure("gpio-keys", "", "gpio-keys")]
	if len(buttons) == 0 && len(rest) > 0 {
		buttons = []string{"gpio-keys"}
	}
	for i, b := range buttons {
		if i == 0 {
			f.input(b, keys, rest, nil)
		} else {
			f.input(b, keys, nil, nil)
		}
	}
	if name := p.Switches["lid"]; name != "" {
		f.node("/lid", "gpio-keys")
		f.label("sku_lid", "/lid")
		dev := f.platform("/lid", "gpio-keys")
		f.wake(dev)
		f.input(name, dev, nil, []int{0})
	}
	if name := p.Switches["sound"]; name != "" {
		f.node("/alert-slider", "gpio-keys")
		f.input(name, f.platform("/alert-slider", "gpio-keys"), nil, nil)
	}
}

func (f *Fake) buildDisplay() {
	p := f.Plan
	d := p.Display
	if d == nil {
		return
	}
	if p.Virtual {
		// The selftest's machine: a virtio-gpu-pci with QEMU's EDID, and the
		// outer one with edid=off, whose modes the kernel makes up; each
		// card on the PCI device, as 6.18 makes it.
		f.drmCard(path.Dir(f.pci("virtio-pci", "virtio_gpu")), "Virtual-1", size(d.Width, d.Height), "1024x768", "800x600")
		if o := p.Outer; o != nil {
			f.drmCard(path.Dir(f.pci("virtio-pci", o.DRMDriver)), "Virtual-1", size(o.Width, o.Height), "1920x1080", "1024x768", "640x480")
		}
		return
	}
	dpu := f.partOf("display")
	if dpu == "" || slices.Contains(f.compat[dpu], firstOr(outerCompat(p), "")) {
		dpu = f.ensure("qcom,fake-dpu", "", "msm_dpu")
	}
	if len(d.Compatible) > 0 {
		dsi := f.ensure("qcom,fake-dsi", "", "msm_dsi")
		panel := dsi + "/panel@0"
		f.node(panel, d.Compatible...)
		f.prop(panel, "reg", cellProp(0))
		name := path.Base(f.devs[dsi]) + ".0"
		f.device("mipi-dsi", name, strings.TrimPrefix(f.devs[dsi], "sys/devices/")+"/"+name, panel, "panel-"+nodeName(d.Compatible[len(d.Compatible)-1]))
		f.node(panel + "/port")
		f.node(panel + "/port/endpoint")
		f.label("sku_panel_in", panel+"/port/endpoint")
	}
	f.drmCard(f.devs[dpu], "DSI-1", size(d.Width, d.Height))
	if o := p.Outer; o != nil && len(o.Compatible) > 0 {
		node := f.find(o.Compatible[0])
		if node == "" {
			node, _ = f.spiDevice("", o.Compatible[0], o.DRMDriver)
		}
		f.label("sku_outer", node)
		f.drmCard(f.devs[node], "SPI-1", size(o.Width, o.Height))
	}
	name := p.Backlight
	if name == "" {
		name = "backlight"
	}
	bl := f.class("backlight", name, f.devs[f.find("pwm-backlight")])
	f.set(bl+"/max_brightness", "1023")
	f.set(bl+"/brightness", "512")
	f.set(bl+"/bl_power", "0")
	if d.Touchscreen != "" {
		f.i2cClient("", 0, []string{d.Touchscreen}, "rmi4_i2c")
	}
}

func outerCompat(p *Plan) []string {
	if p.Outer == nil {
		return nil
	}
	return p.Outer.Compatible
}

func (f *Fake) buildProcs() {
	p := f.Plan
	if p.Virtual {
		return
	}
	modem := f.partOf("modem")
	if fw := p.Firmware; fw != nil {
		for _, label := range sortedKeys(fw.Files) {
			file := fw.Dir + "/" + fw.Files[label]
			name, proc := strings.CutPrefix(label, "remoteproc_")
			var node string
			switch {
			case label == "remoteproc_mpss" && modem != "":
				node = modem
			case proc:
				node = f.ensure("qcom,fake-"+name+"-pas", "", "qcom_q6v5_pas")
			default:
				node = fmt.Sprintf("/soc@0/%s@%x", label, f.next())
				f.node(node)
			}
			f.label(label, node)
			f.prop(node, "firmware-name", strProp(file))
			f.write("lib/firmware/"+file, "firmware "+fw.Files[label]+"\n")
			if proc {
				f.remoteproc(node, file)
			}
		}
	} else {
		if p.Modem != "" && p.Modem != "sim" {
			if modem == "" {
				modem = f.ensure("qcom,fake-mss-pil", "", "qcom-q6v5-mss")
			}
			f.remoteproc(modem, "qcom/mba.mbn")
		}
		for _, dsp := range []string{"adsp", "cdsp"} {
			f.remoteproc(f.ensure("qcom,fake-"+dsp+"-pas", "", "qcom_q6v5_pas"), "qcom/"+dsp+".mbn")
		}
	}
	if p.Modem != "" && p.Modem != "sim" {
		for i, s := range []uint32{1, 2, 3, 5, 9, 11, 16, 26, 42, 43, 49} {
			f.HW.Servers = append(f.HW.Servers, Service{Service: s, Version: 1, Node: 0, Port: uint32(i + 1)})
		}
		f.HW.Servers = append(f.HW.Servers, Service{Service: 64, Version: 1, Node: 1, Port: 16384})
	}
}

func (f *Fake) buildAudio() {
	a := f.Plan.Audio
	if a == nil {
		return
	}
	card := 0
	if m := hwRe.FindStringSubmatch(a.Card); m != nil {
		card, _ = strconv.Atoi(m[1])
	}
	dev := f.partOf("sound-card")
	if dev == "" {
		dev = f.ensure("qcom,fake-sndcard", "", "snd-soc")
	}
	dir := f.class("sound", fmt.Sprintf("card%d", card), f.devs[dev])
	f.set(dir+"/id", "Kario")
	f.set("proc/asound/cards", fmt.Sprintf("%2d [Kario          ]: fake - %s", card, f.Plan.Board))
	var pcm []string
	for _, s := range a.PCMs {
		if m := pcmRe.FindStringSubmatch(s); m != nil {
			n := "pcmC" + m[1] + "D" + m[2] + "p"
			f.mkdir(dir + "/" + n)
			f.link("sys/class/sound/"+n, dir+"/"+n)
			d, _ := strconv.Atoi(m[2])
			pcm = append(pcm, fmt.Sprintf("%02d-%02d: MultiMedia%d (*) :  : playback 1 : capture 1", card, d, d+1))
		}
	}
	f.set("proc/asound/pcm", strings.Join(slices.Compact(pcm), "\n"))
	f.HW.Ctl[card] = append(slices.Clone(a.Controls), "Master Playback Volume")
}

func (f *Fake) buildUSB() {
	u := f.Plan.USB
	if u.Device != "" && u.Device != "none" {
		dev := f.devs[f.ensure(u.Device, "", "dwc3-qcom")]
		name := u.Controller
		if name == "" {
			name = "a600000.usb"
		}
		f.set(f.class("udc", name, dev)+"/state", "configured")
		if u.Host {
			f.set(f.class("usb_role", name+"-role-switch", dev)+"/role", "device")
		}
	}
	if u.PHY != "" {
		f.ensure(u.PHY, "", "qcom-snps-hs-phy")
	}
	if u.Host && f.Plan.Virtual {
		f.xhci()
	}
}

func (f *Fake) buildPower() {
	if f.Plan.Virtual {
		return
	}
	bat := f.class("power_supply", "battery", "")
	for k, v := range map[string]string{"type": "Battery", "voltage_now": "3912000", "capacity": "76", "status": "Charging", "technology": "Li-ion"} {
		f.set(bat+"/"+k, v)
	}
	chg := f.class("power_supply", "usb", "")
	f.set(chg+"/type", "USB")
	f.set(chg+"/online", "1")
	for _, pt := range f.Plan.Parts {
		if !strings.Contains(pt.Compatible, "pmic-glink") {
			continue
		}
		dev := strings.TrimPrefix(f.devs[f.find(pt.Compatible)], "sys/devices/")
		for _, c := range [][2]string{{"power-supply", "qcom_battmgr"}, {"ucsi", "ucsi_glink"}, {"altmode", "pmic_glink_altmode"}} {
			name := "pmic_glink." + c[0] + ".0"
			f.device("auxiliary", name, dev+"/"+name, "", c[1]+".pmic_glink_"+strings.ReplaceAll(c[0], "-", "_"))
		}
		break
	}
}

func (f *Fake) buildStorage() {
	if f.Plan.Virtual {
		// virtio-blk-pci: the root (QB_ROOTFS_OPT), the FRP drive.
		for _, d := range []struct{ name, size string }{{"vda", "16777216"}, {"vdb", "2048"}} {
			vd := f.pci("virtio-pci", "virtio_blk")
			f.set(vd+"/block/"+d.name+"/size", d.size)
			f.link("sys/block/"+d.name, vd+"/block/"+d.name)
			f.link(vd+"/block/"+d.name+"/device", vd)
		}
		return
	}
	const node = "/soc@0/ufshc@1d84000"
	f.node(node, "qcom,fake-ufshc", "qcom,ufshc", "jedec,ufs-2.0")
	host := f.platform(node, "ufshcd-qcom")
	f.set(host+"/clkgate_delay_ms", "150")
	f.set(host+"/clkgate_enable", "1")
	lun := host + "/host0/target0:0:0/0:0:0:0"
	f.set(lun+"/model", "KLUDG4UHGC-B0E1")
	f.set(lun+"/block/sda/size", "249737216")
	f.link("sys/block/sda", lun+"/block/sda")
	f.link(lun+"/block/sda/device", lun)
	f.write("dev/sda", "")
	for _, c := range []struct {
		name string
		n    int
	}{{"bi_tcxo", 4}, {"bi_tcxo_ao", 3}, {"ln_bb_clk2", 1}, {"gcc_ufs_phy_axi_clk", 0}, {"gcc_ufs_phy_unipro_core_clk", 0},
		{"gcc_ufs_phy_ice_core_clk", 0}, {"gcc_ufs_phy_phy_aux_clk", 0}, {"gcc_ufs_1_clkref_en", 0}, {"gcc_usb30_prim_master_clk", 1}} {
		f.set("sys/kernel/debug/clk/"+c.name+"/clk_enable_count", strconv.Itoa(c.n))
	}
}

func (f *Fake) buildRest() {
	p := f.Plan
	rtc, driver := f.partOf("rtc"), "rtc-fake"
	switch {
	case rtc != "":
	case p.Virtual:
		rtc, driver = "/pl031@9010000", "rtc-pl031"
		f.node(rtc, "arm,pl031", "arm,primecell")
		f.device("amba", "9010000.pl031", "platform/9010000.pl031", rtc, driver)
	default:
		rtc = f.ensure("qcom,pm8941-rtc", f.pmics(), "rtc-pm8xxx")
	}
	dir := f.class("rtc", "rtc0", f.devs[rtc])
	f.set(dir+"/name", driver+" "+path.Base(f.devs[rtc]))
	f.set(dir+"/since_epoch", strconv.FormatInt(f.epoch, 10))
	f.set(dir+"/wakealarm", "")
	f.wake(f.devs[rtc])
	if w := p.Watchdog; w != nil {
		dev, identity := "", "qcom_wdt"
		if p.Virtual {
			dev, identity = f.pci("i6300ESB timer", ""), "i6300ESB timer"
		} else {
			dev = f.devs[f.ensure("qcom,fake-wdt", "", "qcom_wdt")]
		}
		dir := f.class("watchdog", "watchdog0", dev)
		t := seconds(w.Runtime)
		if t == 0 {
			t = 30
		}
		f.set(dir+"/identity", identity)
		f.set(dir+"/timeout", strconv.Itoa(t))
		f.set(dir+"/max_timeout", strconv.Itoa(max(w.MaxTimeout, t)))
		f.set(dir+"/state", "active")
		if w.Pretimeout != "" {
			f.set(dir+"/pretimeout", strconv.Itoa(seconds(w.Pretimeout)))
		}
	}
	if dev, ok := strings.CutPrefix(p.NFC, "nci:"); ok {
		f.write(strings.TrimPrefix(dev, "/"), "")
	}
	if p.NFC == "netlink" || strings.HasPrefix(p.NFC, "netlink:") {
		name := "nfc0"
		if n, ok := strings.CutPrefix(p.NFC, "netlink:"); ok {
			name = n
		}
		f.class("nfc", name, f.devs[f.partOf("nfc")])
	}
	if dev, ok := strings.CutPrefix(p.NFCESE, "spi:"); ok {
		f.write(strings.TrimPrefix(dev, "/"), "")
	}
	for _, role := range sortedKeys(p.LEDs) {
		d := f.class("leds", p.LEDs[role], "")
		f.set(d+"/max_brightness", "255")
		f.set(d+"/brightness", "0")
	}
	if ls := p.LightSensor; ls != "" {
		dir := "virtual/iio/iio:device0"
		if dev := f.devs[f.partOf("light")]; dev != "" {
			dir = strings.TrimPrefix(dev, "sys/devices/") + "/iio:device0"
		}
		iio := f.device("iio", "iio:device0", dir, "", "")
		f.set(iio+"/name", ls)
		f.set(iio+"/in_illuminance_raw", "42")
		f.set(iio+"/in_proximity_raw", "3")
	}
	f.set("sys/power/state", "freeze mem")
	f.set("sys/power/mem_sleep", "[s2idle]")
	f.set("sys/power/suspend_stats/success", "0")
	f.set("sys/power/suspend_stats/fail", "0")
	f.set("sys/power/suspend_stats/last_failed_dev", "")
	if p.Virtual {
		return
	}
	for _, s := range []string{"aosd", "cxsd", "ddr"} {
		f.set("sys/kernel/debug/qcom_stats/"+s, "Count: 0\nLast Entered At: 0\nLast Exited At: 0\nAccumulated Duration: 0")
	}
}

// Press queues each key's press and release on the input device that
// reports it, the keypad's after its scan code, shift held around a key
// typed with it.
func (f *Fake) Press(keys ...string) error {
	for _, k := range keys {
		i := slices.IndexFunc(f.Plan.Keys, func(pk Key) bool { return pk.Key == k })
		if i < 0 {
			return fmt.Errorf("no key %s on %s", k, f.Plan.SKU)
		}
		pk := f.Plan.Keys[i]
		in := f.keyIn[pk.Code]
		if in == "" {
			return fmt.Errorf("no input device reports %s", k)
		}
		f.queue(in, pk.Code, pk.Shift)
	}
	return f.err
}

func (f *Fake) queue(in string, code int, shift bool) {
	var b []byte
	if shift {
		b = event(b, evKey, keyLeftShift, 1)
		b = event(b, evSyn, 0, 0)
	}
	if s, ok := f.scans[code]; ok && in == f.keypad {
		b = event(b, evMsc, mscScan, int32(s))
	}
	b = event(b, evKey, code, 1)
	b = event(b, evSyn, 0, 0)
	b = event(b, evKey, code, 0)
	b = event(b, evSyn, 0, 0)
	if shift {
		b = event(b, evKey, keyLeftShift, 0)
		b = event(b, evSyn, 0, 0)
	}
	f.evdata[in] = append(f.evdata[in], b...)
	f.write(f.events[in], string(f.evdata[in]))
}

func event(b []byte, typ, code int, val int32) []byte {
	ev := make([]byte, evSize)
	binary.NativeEndian.PutUint16(ev[evSize-8:], uint16(typ))
	binary.NativeEndian.PutUint16(ev[evSize-6:], uint16(code))
	binary.NativeEndian.PutUint32(ev[evSize-4:], uint32(val))
	return append(b, ev...)
}

func (h *FakeHW) Ask(bus, addr int) error {
	if h.Answer[[2]int{bus, addr}] {
		return nil
	}
	return errors.New("remote I/O error")
}

func (h *FakeHW) Controls(card int) ([]string, error) {
	c, ok := h.Ctl[card]
	if !ok {
		return nil, fmt.Errorf("no /dev/snd/controlC%d", card)
	}
	return c, nil
}

func (h *FakeHW) Services() ([]Service, error) { return h.Servers, h.ServicesErr }

func (h *FakeHW) Revision(node, port uint32) (string, error) {
	if h.RevErr != nil {
		return "", h.RevErr
	}
	return h.Rev, nil
}

func (h *FakeHW) Clocks() (mono, boot time.Duration) { return h.mono, h.boot }

// Suspend sleeps until the RTC alarm the probe set ("+N"): the boot clock
// moves on by it, the monotonic one does not; the SoC's sleep counts and
// suspend_stats count it.
func (h *FakeHW) Suspend(state string) error {
	if h.SuspendErr != nil {
		return h.SuspendErr
	}
	f := h.f
	alarm := f.read("sys/class/rtc/rtc0/wakealarm")
	secs, err := strconv.Atoi(strings.TrimPrefix(alarm, "+"))
	if err != nil || !strings.HasPrefix(alarm, "+") {
		return errors.New("no RTC alarm set: the board would sleep for good")
	}
	h.Suspends++
	h.boot += time.Duration(secs) * time.Second
	n, _ := strconv.Atoi(f.read("sys/power/suspend_stats/success"))
	f.set("sys/power/suspend_stats/success", strconv.Itoa(n+1))
	for _, s := range []string{"aosd", "cxsd", "ddr"} {
		rel := "sys/kernel/debug/qcom_stats/" + s
		first, rest, _ := strings.Cut(f.read(rel), "\n")
		c, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(first, "Count:")))
		f.set(rel, fmt.Sprintf("Count: %d\n%s", c+1, rest))
	}
	f.set("sys/power/pm_wakeup_irq", "193")
	return f.err
}

// ReadDirect reads the UFS LUN: a leaking host enables its clocks once
// more at each read, the crystal's too.
func (h *FakeHW) ReadDirect(dev string) error {
	h.Reads++
	if !h.LeakyUFS {
		return nil
	}
	f := h.f
	ents, _ := os.ReadDir(f.abs("sys/kernel/debug/clk"))
	for _, e := range ents {
		if n := e.Name(); strings.Contains(n, "ufs") || n == "bi_tcxo" {
			rel := "sys/kernel/debug/clk/" + n + "/clk_enable_count"
			c, _ := strconv.Atoi(f.read(rel))
			f.set(rel, strconv.Itoa(c+1))
		}
	}
	return f.err
}
