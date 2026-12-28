package boardprobe

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/hal"
)

// run is one probe of a board.
type run struct {
	e      *Env
	p      *Plan
	t      *tree
	d      *devices
	inputs []*input
	items  []Item
	ids    map[string]int
}

func newRun(e *Env, p *Plan) *run {
	if e.Sleep == nil {
		e.Sleep = time.Sleep
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	r := &run{e: e, p: p, t: readTree(e), d: readDevices(e), ids: map[string]int{}}
	r.inputs = readInputs(e, r.d)
	return r
}

// Probe checks the running board against the plan, section by section.
func Probe(e *Env, p *Plan) *Report {
	r := newRun(e, p)
	for _, check := range []func(){
		r.checkTree, r.checkParts, r.checkI2C, r.checkPMIC, r.checkDisplay, r.checkInput, r.checkModem,
		r.checkDSPs, r.checkAudio, r.checkUSB, r.checkPower, r.checkRTC, r.checkWatchdog, r.checkStorage,
		r.checkNFC, r.checkMisc, r.checkWakeup, r.checkCycle,
	} {
		check()
	}
	return r.report("probe")
}

func (r *run) report(mode string) *Report {
	rep := &Report{Tool: "phone-boardprobe", Mode: mode, SKU: r.p.SKU, Board: r.p.Board, Name: r.p.Name,
		Time: r.e.Now().UTC().Format(time.RFC3339), Kernel: r.e.read("proc/sys/kernel/osrelease"), Items: r.items}
	if r.t != nil {
		rep.Model = r.t.model
	}
	if rep.Items == nil {
		rep.Items = []Item{}
	}
	rep.count()
	return rep
}

// add answers an item; one the options skip is SKIP whatever it found.
func (r *run) add(it Item) {
	if skipped(r.e.Skip, it.ID) {
		it.Result, it.Evidence, it.Confirms = Skip, []string{"skipped (--skip)"}, nil
	}
	if it.Result != Pass {
		it.Confirms = nil
	}
	r.items = append(r.items, it)
}

// skips: --skip leaves the item out; a check that acts on the board (asks a
// chip, sends QMI, reads the disk, suspends) asks before acting.
func (r *run) skips(id string) bool { return skipped(r.e.Skip, id) }

// confirm adds the fields the plan has unverified to what the item
// confirms if it passes.
func (r *run) confirm(it *Item, fields ...string) {
	for _, f := range fields {
		if r.p.unverified(f) {
			it.Confirms = append(it.Confirms, f)
		}
	}
}

// id is base, numbered from its second use on.
func (r *run) id(base string) string {
	r.ids[base]++
	if n := r.ids[base]; n > 1 {
		return fmt.Sprintf("%s-%d", base, n)
	}
	return base
}

// slug names a part's items: its first kind, a camera's facing.
func slug(p *Part) string {
	s := "part"
	if len(p.Kind) > 0 {
		s = p.Kind[0]
	}
	if p.Facing != "" {
		s += "-" + p.Facing
	}
	return s
}

func sortedKeys(m map[string]string) []string { return slices.Sorted(maps.Keys(m)) }

func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// most keeps at most n lines, saying how many more there were.
func most(ls []string, n int) []string {
	if len(ls) <= n {
		return ls
	}
	return append(ls[:n:n], fmt.Sprintf("... %d more", len(ls)-n))
}

func (r *run) checkTree() {
	const sec = "dt"
	t := r.t
	if t == nil {
		r.add(Item{ID: "dt.tree", Section: sec, What: "the running device tree is the board's", Result: Missing,
			Evidence: []string{"no /sys/firmware/devicetree/base: the kernel runs without a device tree"}})
		return
	}
	it := Item{ID: "dt.tree", Section: sec, What: "the running device tree is the board's", Result: Pass,
		Evidence: []string{fmt.Sprintf("model %q", t.model), "compatible " + strings.Join(t.compat, " ")}}
	if r.p.Compatible != "" && !slices.Contains(t.compat, r.p.Compatible) {
		it.Result = Fail
		it.Evidence = append(it.Evidence, "the board file's compatible is "+r.p.Compatible)
	}
	if r.p.DTB != "" && r.p.Compatible == "" {
		it.Evidence = append(it.Evidence, fmt.Sprintf("the board's tree: %s with the SKU's overlay (phone-sku-%s.dtb)", r.p.DTB, r.p.SKU))
	}
	if len(t.labels) == 0 {
		it.Evidence = append(it.Evidence, "no __symbols__ (a tree built without -@): no label can be looked up")
	} else {
		it.Evidence = append(it.Evidence, fmt.Sprintf("%s, %s", plural(len(t.paths), "node", "nodes"), plural(len(t.labels), "label", "labels")))
	}
	r.add(it)
	if len(r.p.Overlay) > 0 {
		it := Item{ID: "dt.overlay", Section: sec, What: "the SKU's overlay is in the running tree", Result: Pass}
		for _, l := range r.p.Overlay {
			if p, ok := t.labels[l]; ok {
				it.Evidence = append(it.Evidence, l+" at "+p)
			} else {
				it.Result = Fail
				it.Evidence = append(it.Evidence, l+": no such label")
			}
		}
		if it.Result == Fail {
			it.Evidence = append(it.Evidence, fmt.Sprintf("the boot image's tree is not phone-sku-%s.dtb (the overlay merged into %s)", r.p.SKU, r.p.DTB))
		}
		r.add(it)
	}
	r.checkFirmware()
	r.checkDeferred()
}

func (r *run) checkFirmware() {
	fw := r.p.Firmware
	if fw == nil {
		return
	}
	it := Item{ID: "dt.firmware", Section: "dt", What: "each coprocessor's firmware, named in the tree, in /lib/firmware", Result: Pass}
	absent := 0
	for _, label := range sortedKeys(fw.Files) {
		file := fw.Dir + "/" + fw.Files[label]
		path, ok := r.t.labels[label]
		if !ok {
			it.Result = Fail
			it.Evidence = append(it.Evidence, label+": no such node")
			continue
		}
		if names := r.e.prop(path, "firmware-name"); len(names) == 0 || names[0] != file {
			it.Result = Fail
			it.Evidence = append(it.Evidence, fmt.Sprintf("%s: firmware-name %q, the board's is %q", label, strings.Join(names, " "), file))
			continue
		}
		if where := r.firmwareFile(file); where != "" {
			it.Evidence = append(it.Evidence, label+": "+where)
		} else {
			absent++
			it.Evidence = append(it.Evidence, fmt.Sprintf("%s: no %s under /lib/firmware", label, file))
		}
	}
	if absent > 0 && it.Result == Pass {
		it.Result = Missing
		it.Evidence = append(it.Evidence, "the open image has none of the module's signed firmware: install Quectel's (46-qcm6490-checklist.md §1.1)")
	}
	r.confirm(&it, "firmware.files")
	r.add(it)
}

// firmwareFile is where the kernel's loader finds file, with its size; ""
// where it finds it nowhere.
func (r *run) firmwareFile(file string) string {
	dirs := []string{"lib/firmware/updates", "lib/firmware"}
	if rel := r.e.read("proc/sys/kernel/osrelease"); rel != "" {
		dirs = []string{"lib/firmware/updates/" + rel, "lib/firmware/updates", "lib/firmware/" + rel, "lib/firmware"}
	}
	for _, d := range dirs {
		if fi, err := os.Stat(r.e.path(d, file)); err == nil && fi.Mode().IsRegular() {
			return fmt.Sprintf("/%s/%s, %d bytes", d, file, fi.Size())
		}
	}
	return ""
}

func (r *run) checkDeferred() {
	it := Item{ID: "dt.deferred", Section: "dt", What: "no device waits on another's probe (debugfs devices_deferred)"}
	b, err := hal.ReadAttr(r.e.path("sys/kernel/debug/devices_deferred"))
	switch {
	case err != nil:
		it.Result, it.Evidence = Skip, []string{"no /sys/kernel/debug/devices_deferred: mount -t debugfs none /sys/kernel/debug"}
	case len(lines(string(b))) == 0:
		it.Result, it.Evidence = Pass, []string{"none"}
	default:
		it.Result, it.Evidence = Fail, most(lines(string(b)), 20)
	}
	r.add(it)
}

// nodes answers whether the live nodes with compatible c (under within if
// not "") each have a device bound to a driver.
func (r *run) nodes(c, within string) (Result, []string) {
	if r.t == nil {
		return Missing, []string{"no device tree"}
	}
	ns := r.t.with(c, within)
	if len(ns) == 0 {
		return Missing, []string{fmt.Sprintf("no node with compatible %q in the tree", c)}
	}
	res, live := Pass, 0
	var ev []string
	for _, n := range ns {
		if !r.t.live(n) {
			ev = append(ev, n.path+": disabled")
			continue
		}
		live++
		ds := r.d.byNode[n.path]
		if len(ds) == 0 {
			res = Fail
			ev = append(ev, n.path+": no device (its bus or parent's driver made none)")
		}
		for _, d := range ds {
			if d.driver == "" {
				res = Fail
			}
			ev = append(ev, n.path+": "+d.String())
		}
	}
	if live == 0 {
		res = Fail
		ev = append(ev, "each node with it is disabled (status)")
	}
	return res, ev
}

func drivers(p *Part) string {
	if len(p.Drivers) == 0 {
		return "no mainline driver"
	}
	return "mainline driver: " + strings.Join(p.Drivers, " ")
}

func (r *run) checkParts() {
	for i := range r.p.Parts {
		pt := &r.p.Parts[i]
		if pt.onI2C() && (pt.Address != 0 || pt.Compatible != "") {
			continue
		}
		it := Item{ID: r.id("part." + slug(pt)), Section: "parts", What: pt.Name}
		switch {
		case pt.Bus == "virtual":
			it.Result, it.Evidence = r.virtualPart(pt)
		case pt.Compatible == "":
			it.Result, it.Evidence = Skip, []string{"no mainline driver (driver = \"none\"): no node to look for"}
		default:
			within := ""
			if l := pt.On["spi"]; l != "" && r.t != nil {
				within = r.t.labels[l]
			}
			it.Result, it.Evidence = r.nodes(pt.Compatible, within)
			if it.Result != Pass {
				it.Evidence = append(it.Evidence, drivers(pt))
			}
		}
		r.add(it)
	}
}

// virtualPart finds a device the emulator's kernel makes by its class.
func (r *run) virtualPart(p *Part) (Result, []string) {
	class := map[string]string{"wifi": "ieee80211", "bluetooth": "bluetooth", "camera": "video4linux", "sound-card": "sound"}
	for _, k := range p.Kind {
		c, ok := class[k]
		if !ok {
			continue
		}
		var have []string
		for _, n := range r.e.names("sys/class", c) {
			if c == "sound" && !strings.HasPrefix(n, "card") {
				continue
			}
			if name := r.e.read("sys/class", c, n, "name"); name != "" {
				n += " (" + name + ")"
			}
			have = append(have, n)
		}
		if len(have) == 0 {
			return Missing, []string{"nothing in /sys/class/" + c}
		}
		return Pass, []string{"/sys/class/" + c + ": " + strings.Join(have, ", ")}
	}
	return Skip, []string{"a virtual device of no class the probe looks in"}
}

func (r *run) checkI2C() {
	if kp := r.p.Keypad; kp != nil && kp.Bus != "" {
		r.add(r.i2cItem("i2c.keypad", "the keypad's "+kp.Chip, kp.Bus, kp.Address, kp.Compatible, nil))
	}
	for i := range r.p.Parts {
		pt := &r.p.Parts[i]
		if pt.onI2C() && (pt.Address != 0 || pt.Compatible != "") {
			r.add(r.i2cItem(r.id("i2c."+slug(pt)), pt.Name, pt.i2c(), pt.Address, pt.Compatible, pt))
		}
	}
	if d := r.p.Display; d != nil && d.Touchscreen != "" && !r.p.Virtual {
		it := r.i2cItem("i2c.touchscreen", "the touchscreen", "", 0, d.Touchscreen, nil)
		r.confirm(&it, "display.touchscreen")
		r.add(it)
	}
}

// adapter is the number of the I2C adapter of the bus node at path, -1
// without one (its controller has no driver).
func (r *run) adapter(path string) int {
	for _, d := range r.d.byNode[path] {
		var n int
		if d.bus == "i2c" && strings.HasPrefix(d.name, "i2c-") {
			if _, err := fmt.Sscanf(d.name, "i2c-%d", &n); err == nil {
				return n
			}
		}
	}
	return -1
}

// ask asks the chip at addr on adapter: whether something answers there.
func (r *run) ask(adapter, addr int) []string {
	switch {
	case addr == 0:
		return nil
	case r.e.NoAsk:
		return []string{"the chip not asked (--no-ask)"}
	case adapter < 0:
		return []string{"no I2C adapter to ask the chip on"}
	case !r.e.exists("dev", fmt.Sprintf("i2c-%d", adapter)):
		return []string{fmt.Sprintf("the chip not asked: no /dev/i2c-%d (i2c-dev)", adapter)}
	}
	if err := r.e.HW.Ask(adapter, addr); err != nil {
		return []string{fmt.Sprintf("nothing answers at 0x%02x on i2c-%d (%v): its power, reset or wiring", addr, adapter, err)}
	}
	return []string{fmt.Sprintf("a chip answers at 0x%02x on i2c-%d: it is there", addr, adapter)}
}

// i2cItem finds an I2C client: its node by its bus and address (or by its
// compatible), its client device bound to a driver; where the tree has
// no node or no driver binds it, the chip is asked at its address.
func (r *run) i2cItem(id, what, bus string, addr int, compat string, pt *Part) Item {
	if addr != 0 {
		what += fmt.Sprintf(" at 0x%02x", addr)
	}
	if bus != "" {
		what += " on " + bus
	}
	it := Item{ID: id, Section: "i2c", What: what}
	if r.skips(id) {
		return it
	}
	fail := func(res Result, ev ...string) Item {
		it.Result, it.Evidence = res, append(it.Evidence, ev...)
		if pt != nil && res != Pass {
			it.Evidence = append(it.Evidence, drivers(pt))
		}
		return it
	}
	if r.t == nil {
		return fail(Missing, "no device tree")
	}
	busPath := ""
	if bus != "" {
		p, ok := r.t.labels[bus]
		if !ok {
			return fail(Fail, "no label "+bus+" in the tree")
		}
		busPath = p
		if n := r.t.nodes[p]; n != nil && !r.t.live(n) {
			return fail(Fail, fmt.Sprintf("%s (%s) is disabled", bus, p))
		}
	}
	var n *node
	if busPath != "" && addr != 0 {
		n = r.t.child(busPath, addr)
	}
	if n == nil && compat != "" {
		if ns := r.t.with(compat, busPath); len(ns) > 0 {
			n = ns[0]
		}
	}
	adapter := -1
	if busPath != "" {
		adapter = r.adapter(busPath)
	}
	if n == nil {
		where := "the tree has no node for it"
		if busPath != "" && addr != 0 {
			where = fmt.Sprintf("the tree has no node at 0x%02x under %s", addr, busPath)
		} else if compat != "" {
			where = fmt.Sprintf("no node with compatible %q in the tree", compat)
		}
		return fail(Missing, append([]string{where}, r.ask(adapter, addr)...)...)
	}
	it.Evidence = append(it.Evidence, n.path+": "+strings.Join(n.compatible, " "))
	if compat != "" && !slices.Contains(n.compatible, compat) {
		return fail(Fail, "the board file's part is "+compat)
	}
	if !r.t.live(n) {
		return fail(Fail, "the node is disabled")
	}
	if adapter < 0 {
		adapter = r.adapter(filepath.Dir(n.path))
	}
	if addr == 0 && len(n.reg) > 0 {
		addr = int(n.reg[0])
	}
	ds := r.d.byNode[n.path]
	switch {
	case len(ds) == 0 && adapter < 0:
		return fail(Fail, "no I2C adapter for "+filepath.Dir(n.path)+": its controller has no driver")
	case len(ds) == 0:
		return fail(Fail, append([]string{fmt.Sprintf("no client for it on i2c-%d", adapter)}, r.ask(adapter, addr)...)...)
	case ds[0].driver == "":
		return fail(Fail, append([]string{ds[0].String()}, r.ask(adapter, addr)...)...)
	}
	it.Result = Pass
	it.Evidence = append(it.Evidence, ds[0].String())
	return it
}

func (r *run) checkPMIC() {
	spmi := false
	for _, pt := range r.p.Parts {
		spmi = spmi || pt.Bus == "spmi"
	}
	if r.t == nil || !spmi && len(r.t.with("qcom,spmi-pmic", "")) == 0 {
		return
	}
	it := Item{ID: "pmic", Section: "pmic", What: "the PMICs on SPMI, each bound (this SoC's PMICs are on SPMI, not I2C)", Result: Pass}
	for _, p := range r.t.paths {
		n := r.t.nodes[p]
		arb := slices.ContainsFunc(n.compatible, func(c string) bool { return strings.HasSuffix(c, "spmi-pmic-arb") })
		if !arb && !slices.Contains(n.compatible, "qcom,spmi-pmic") || !r.t.live(n) {
			continue
		}
		what := n.path + " (" + n.compatible[0] + ")"
		ds := r.d.byNode[p]
		if len(ds) == 0 {
			it.Result = Fail
			it.Evidence = append(it.Evidence, what+": no device")
		}
		for _, d := range ds {
			if d.driver == "" {
				it.Result = Fail
			}
			it.Evidence = append(it.Evidence, what+": "+d.String())
		}
	}
	if len(r.t.with("qcom,spmi-pmic", "")) == 0 {
		it.Result = Missing
		it.Evidence = append(it.Evidence, "no node with compatible \"qcom,spmi-pmic\" in the tree")
	}
	r.add(it)
}
