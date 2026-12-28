package boardprobe

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// connector is a DRM connector: its card, status and modes.
type connector struct {
	name, status string
	modes        []string
}

// drmCard is a DRM card: its device (nil for a virtual one), connectors.
type drmCard struct {
	name  string
	dev   *device
	conns []connector
}

var (
	cardRe = regexp.MustCompile(`^card\d+$`)
	hwRe   = regexp.MustCompile(`^hw:(\d+)$`)
	pcmRe  = regexp.MustCompile(`^(?:plug)?hw:(\d+),(\d+)$`)
)

func (r *run) drmCards() []drmCard {
	var cards []drmCard
	all := r.e.names("sys/class/drm")
	for _, n := range all {
		if !cardRe.MatchString(n) {
			continue
		}
		c := drmCard{name: n, dev: r.d.of(r.e, "sys/class/drm", n)}
		for _, m := range all {
			if strings.HasPrefix(m, n+"-") {
				c.conns = append(c.conns, connector{name: m, status: r.e.read("sys/class/drm", m, "status"),
					modes: lines(r.e.read("sys/class/drm", m, "modes"))})
			}
		}
		cards = append(cards, c)
	}
	return cards
}

// prefers: the card's device, or one right under it, is bound to driver
// (6.18's virtio-gpu makes its card on the PCI device of the virtio device
// it binds), and its first connected connector prefers w x h (the kernel
// lists a connector's preferred mode first).
func (c drmCard) prefers(s *devices, driver string, w, h int) bool {
	if c.dev == nil || c.dev.driver != driver && !slices.ContainsFunc(s.all, func(d *device) bool {
		return d.driver == driver && filepath.Dir(d.dir) == c.dev.dir
	}) {
		return false
	}
	for _, k := range c.conns {
		if k.status == "connected" {
			return len(k.modes) > 0 && k.modes[0] == fmt.Sprintf("%dx%d", w, h)
		}
	}
	return false
}

// screen finds a connected connector with the mode w x h among cards.
func screen(cards []drmCard, w, h int) (Result, []string) {
	mode := fmt.Sprintf("%dx%d", w, h)
	res := Missing
	var ev []string
	for _, c := range cards {
		drv := "no device"
		if c.dev != nil {
			drv = c.dev.String()
		}
		ev = append(ev, c.name+": "+drv)
		for _, k := range c.conns {
			ev = append(ev, fmt.Sprintf("%s: %s, modes %s", k.name, k.status, strings.Join(most(k.modes, 4), " ")))
			switch {
			case k.status == "connected" && slices.Contains(k.modes, mode):
				res = Pass
			case res != Pass:
				res = Fail
			}
		}
	}
	if len(cards) == 0 {
		ev = append(ev, "no DRM card (/sys/class/drm): the display pipeline did not come up")
	}
	return res, ev
}

func (r *run) checkDisplay() {
	const sec = "display"
	d := r.p.Display
	if d == nil {
		return
	}
	if len(d.Compatible) > 0 {
		it := Item{ID: "display.panel", Section: sec, What: "the panel's node, bound to its driver (" + d.Compatible[0] + ")"}
		it.Result, it.Evidence = r.nodes(d.Compatible[0], "")
		r.confirm(&it, "display.panel")
		r.add(it)
	}
	cards := r.drmCards()
	inner := cards
	if o := r.p.Outer; o != nil {
		it := Item{ID: "display.outer", Section: sec, What: fmt.Sprintf("the outer display's card, connected at %dx%d", o.Width, o.Height)}
		var mine []drmCard
		how := ""
		if path := r.t.labelled("sku_outer"); path != "" {
			for _, dev := range r.d.byNode[path] {
				for _, c := range cards {
					if c.dev == dev {
						mine = append(mine, c)
					}
				}
			}
		} else if r.p.Virtual {
			how = fmt.Sprintf("no labels in the emulator's tree: the %s card whose connector prefers %dx%d, as phone-paint tells it",
				o.DRMDriver, o.Width, o.Height)
			for _, c := range cards {
				if c.prefers(r.d, o.DRMDriver, o.Width, o.Height) {
					mine = append(mine, c)
				}
			}
		}
		inner = slices.DeleteFunc(slices.Clone(cards), func(c drmCard) bool {
			return slices.ContainsFunc(mine, func(m drmCard) bool { return m.name == c.name })
		})
		if len(mine) == 0 {
			res, ev := Missing, []string(nil)
			if len(o.Compatible) > 0 {
				res, ev = r.nodes(o.Compatible[0], "")
			}
			if res == Pass {
				res = Fail
			}
			if how != "" {
				_, ev = screen(cards, o.Width, o.Height)
			}
			it.Result, it.Evidence = res, append(ev, "no DRM card of the outer display's device")
		} else {
			it.Result, it.Evidence = screen(mine, o.Width, o.Height)
		}
		if how != "" {
			it.Evidence = append([]string{how}, it.Evidence...)
		}
		r.add(it)
	}
	it := Item{ID: "display.screen", Section: sec, What: fmt.Sprintf("a connected connector with the panel's %dx%d", d.Width, d.Height)}
	it.Result, it.Evidence = screen(inner, d.Width, d.Height)
	r.add(it)
	if r.p.Virtual {
		return
	}
	bl := Item{ID: "display.backlight", Section: sec, What: "the panel's backlight"}
	name, have := r.p.Backlight, r.e.names("sys/class/backlight")
	if name == "" && len(have) > 0 {
		name = have[0]
	}
	switch {
	case name == "" || !r.e.exists("sys/class/backlight", name):
		bl.Result = Missing
		bl.Evidence = []string{fmt.Sprintf("no /sys/class/backlight/%s; there: %s", name, strings.Join(have, ", "))}
	default:
		bl.What += " " + name
		top, _ := r.e.num("sys/class/backlight", name, "max_brightness")
		bl.Evidence = []string{fmt.Sprintf("brightness %s of %d, bl_power %s", r.e.read("sys/class/backlight", name, "brightness"), top,
			r.e.read("sys/class/backlight", name, "bl_power"))}
		bl.Result = Fail
		if top > 0 {
			bl.Result = Pass
		}
		r.confirm(&bl, "backlight")
	}
	r.add(bl)
}

func firstOr(s []string, or string) string {
	if len(s) > 0 {
		return s[0]
	}
	return or
}

// labelled is the path a label names, "" without it (or a tree).
func (t *tree) labelled(label string) string {
	if t == nil {
		return ""
	}
	return t.labels[label]
}

func (r *run) keyName(code int) string {
	for _, k := range r.p.Keys {
		if k.Code == code {
			return k.Key
		}
	}
	return strconv.Itoa(code)
}

func (r *run) checkInput() {
	const sec = "keys"
	if kp := r.p.Keypad; kp != nil && len(kp.Codes) > 0 {
		it := Item{ID: "keys.keypad", Section: sec, What: "the keypad's input device reports each key of its matrix"}
		var in *input
		if kp.Bus != "" {
			if dev := r.i2cDevice(kp.Bus, kp.Address); dev != nil {
				in = r.inputOf(dev)
			}
		} else {
			in = r.inputWithMost(kp.Codes)
		}
		if in == nil {
			it.Result, it.Evidence = Missing, []string{"no input device of the keypad's chip (i2c.keypad)"}
		} else {
			var lack []string
			for _, c := range kp.Codes {
				if !in.keys[c] {
					lack = append(lack, r.keyName(c))
				}
			}
			it.Evidence = []string{fmt.Sprintf("%s %q: %s of the matrix's %d", in.event, in.name, plural(len(kp.Codes)-len(lack), "key", "keys"), len(kp.Codes))}
			it.Result = Pass
			if len(lack) > 0 {
				it.Result = Fail
				it.Evidence = append(it.Evidence, "not reported (its linux,keymap): "+strings.Join(lack, " "))
			}
		}
		r.add(it)
	}
	if len(r.p.Keys) > 0 {
		it := Item{ID: "keys.codes", Section: sec, What: "an input device reports each key the operator presses", Result: Pass}
		var none []string
		by := map[string][]string{}
		for _, k := range r.p.Keys {
			found := false
			for _, in := range r.inputs {
				if in.types(k) {
					found = true
					by[in.event+" "+strconv.Quote(in.name)] = append(by[in.event+" "+strconv.Quote(in.name)], k.Key)
				}
			}
			if !found {
				none = append(none, k.String())
			}
		}
		for _, dev := range slices.Sorted(maps.Keys(by)) {
			it.Evidence = append(it.Evidence, dev+": "+strings.Join(most(by[dev], 12), " "))
		}
		if len(none) > 0 {
			it.Result = Missing
			it.Evidence = append(it.Evidence, "no input device reports "+strings.Join(none, ", "))
		}
		r.add(it)
	}
	if len(r.p.Buttons) > 0 {
		it := Item{ID: "keys.buttons", Section: sec, What: "the board's button devices", Result: Pass}
		for _, b := range r.p.Buttons {
			if in := r.inputNamed(b); in != nil {
				it.Evidence = append(it.Evidence, fmt.Sprintf("%q: %s", b, in.event))
			} else {
				it.Result = Missing
				it.Evidence = append(it.Evidence, fmt.Sprintf("%q: no such input device", b))
			}
		}
		r.confirm(&it, "input.buttons")
		r.add(it)
	}
	for _, role := range sortedKeys(r.p.Switches) {
		name := r.p.Switches[role]
		it := Item{ID: "keys." + role, Section: sec, What: fmt.Sprintf("the %s switch's input device %q", role, name)}
		if in := r.inputNamed(name); in != nil {
			it.Result, it.Evidence = Pass, []string{in.event}
			r.confirm(&it, map[string]string{"lid": "input.lid", "sound": "input.sound_switch"}[role])
		} else {
			it.Result, it.Evidence = Missing, []string{"no such input device"}
		}
		r.add(it)
	}
	if len(r.p.Keys) > 0 {
		r.add(Item{ID: "keys.pressed", Section: sec, What: "each key pressed once", Result: Skip,
			Evidence: []string{"phone-boardprobe keys waits for each key and says which came"}})
	}
}

// i2cDevice is the client device at addr on the bus a label names.
func (r *run) i2cDevice(bus string, addr int) *device {
	if r.t == nil {
		return nil
	}
	p := r.t.labelled(bus)
	if p == "" {
		return nil
	}
	n := r.t.child(p, addr)
	if n == nil {
		return nil
	}
	if ds := r.d.byNode[n.path]; len(ds) > 0 {
		return ds[0]
	}
	return nil
}

// rproc is a remoteproc: its name, state, firmware, its device's node.
type rproc struct {
	id, name, state, firmware, node string
}

func (r *run) remoteprocs() []rproc {
	var out []rproc
	for _, n := range r.e.names("sys/class/remoteproc") {
		p := rproc{id: n, name: r.e.read("sys/class/remoteproc", n, "name"), state: r.e.read("sys/class/remoteproc", n, "state"),
			firmware: r.e.read("sys/class/remoteproc", n, "firmware")}
		if d := r.d.of(r.e, "sys/class/remoteproc", n); d != nil {
			p.node = d.node
		}
		out = append(out, p)
	}
	return out
}

func (p rproc) String() string {
	return fmt.Sprintf("%s (%s): %s, firmware %s", p.id, p.name, p.state, p.firmware)
}

// modemProc is the modem's remoteproc: the one of [firmware]'s
// remoteproc_mpss node, else of the modem part's, else the one whose node
// is a modem subsystem's (mss, mpss); nil without one.
func (r *run) modemProc(procs []rproc) *rproc {
	var want []string
	if r.p.Firmware != nil && r.p.Firmware.Files["remoteproc_mpss"] != "" {
		want = append(want, r.t.labelled("remoteproc_mpss"))
	}
	for _, pt := range r.p.Parts {
		if pt.has("modem") && pt.Compatible != "" && r.t != nil {
			for _, n := range r.t.with(pt.Compatible, "") {
				want = append(want, n.path)
			}
		}
	}
	for i, p := range procs {
		if p.node != "" && slices.Contains(want, p.node) {
			return &procs[i]
		}
	}
	for i, p := range procs {
		if n := r.t.node(p.node); n != nil && slices.ContainsFunc(n.compatible, func(c string) bool {
			return strings.Contains(c, "-mss-") || strings.Contains(c, "-mpss-")
		}) {
			return &procs[i]
		}
	}
	return nil
}

// node is the node at path, nil without it (or a tree).
func (t *tree) node(path string) *node {
	if t == nil || path == "" {
		return nil
	}
	return t.nodes[path]
}

func (r *run) checkModem() {
	const sec = "modem"
	if r.p.Virtual || r.p.Modem == "" || r.p.Modem == "sim" {
		return
	}
	procs := r.remoteprocs()
	it := Item{ID: "modem.remoteproc", Section: sec, What: "the modem's remoteproc runs"}
	if m := r.modemProc(procs); m == nil {
		it.Result, it.Evidence = Missing, []string{"no remoteproc of the modem's node in /sys/class/remoteproc"}
	} else {
		it.Evidence = []string{m.String()}
		it.Result = Pass
		if m.state != "running" {
			it.Result = Fail
			if m.firmware != "" && r.firmwareFile(m.firmware) == "" {
				it.Evidence = append(it.Evidence, "its firmware "+m.firmware+" is not under /lib/firmware")
			}
		}
	}
	r.add(it)
	q := Item{ID: "modem.qrtr", Section: sec, What: "the modem's QMI services on QRTR"}
	svcs, err := r.e.HW.Services()
	var dms *Service
	switch {
	case err != nil && len(svcs) == 0:
		q.Result, q.Evidence = Fail, []string{"QRTR's name service: " + err.Error()}
	default:
		nodes := map[uint32][]Service{}
		for _, s := range svcs {
			nodes[s.Node] = append(nodes[s.Node], s)
			if s.Service == 2 && dms == nil {
				dms = &s
			}
		}
		for _, n := range slices.Sorted(maps.Keys(nodes)) {
			var names []string
			for _, s := range nodes[n] {
				names = append(names, s.String())
			}
			q.Evidence = append(q.Evidence, fmt.Sprintf("node %d: %s", n, strings.Join(names, ", ")))
		}
		if dms == nil {
			q.Result = Fail
			q.Evidence = append(q.Evidence, "no node offers DMS (2): the modem's QMI services are not up")
			break
		}
		var lack []string
		for _, want := range modemServices {
			if !slices.ContainsFunc(nodes[dms.Node], func(s Service) bool { return s.Service == want }) {
				lack = append(lack, fmt.Sprintf("%s (%d)", qmiNames[want], want))
			}
		}
		q.Result = Pass
		if len(lack) > 0 {
			q.Result = Fail
			q.Evidence = append(q.Evidence, fmt.Sprintf("the modem (node %d) lacks %s, which ModemManager needs", dms.Node, strings.Join(lack, ", ")))
		}
	}
	r.add(q)
	v := Item{ID: "modem.qmi", Section: sec, What: "the modem answers QMI (DMS Get Revision)"}
	if r.skips(v.ID) {
		v.Result = Skip
	} else if dms == nil {
		v.Result, v.Evidence = Skip, []string{"no DMS service to ask"}
	} else if rev, err := r.e.HW.Revision(dms.Node, dms.Port); err != nil {
		v.Result, v.Evidence = Fail, []string{fmt.Sprintf("DMS at %d:%d: %v", dms.Node, dms.Port, err)}
	} else {
		v.Result, v.Evidence = Pass, []string{"firmware revision " + rev}
	}
	r.add(v)
}

func (r *run) checkDSPs() {
	const sec = "dsp"
	if r.p.Virtual {
		return
	}
	procs := r.remoteprocs()
	if fw := r.p.Firmware; fw != nil {
		for _, label := range sortedKeys(fw.Files) {
			if !strings.HasPrefix(label, "remoteproc_") || label == "remoteproc_mpss" {
				continue
			}
			name := strings.TrimPrefix(label, "remoteproc_")
			it := Item{ID: "dsp." + name, Section: sec, What: "the " + strings.ToUpper(name) + "'s remoteproc runs"}
			path := r.t.labelled(label)
			i := slices.IndexFunc(procs, func(p rproc) bool { return path != "" && p.node == path })
			switch {
			case i < 0:
				it.Result, it.Evidence = Missing, []string{"no remoteproc of " + label + " (" + path + ")"}
			case procs[i].state != "running":
				it.Result, it.Evidence = Fail, []string{procs[i].String()}
			default:
				it.Result, it.Evidence = Pass, []string{procs[i].String()}
			}
			r.add(it)
		}
		return
	}
	it := Item{ID: "dsp.remoteprocs", Section: sec, What: "every coprocessor's remoteproc runs", Result: Pass}
	modem := r.modemProc(procs)
	for _, p := range procs {
		if modem != nil && p.id == modem.id {
			continue
		}
		if p.state != "running" {
			it.Result = Fail
		}
		it.Evidence = append(it.Evidence, p.String())
	}
	if len(it.Evidence) == 0 {
		it.Result, it.Evidence = Missing, []string{"no remoteproc in /sys/class/remoteproc"}
	}
	r.add(it)
}

// simple are the suffixes alsa-lib's simple mixer drops from a control's
// name (amixer sset names it without them).
var simple = []string{"Volume", "Switch", "Playback Volume", "Playback Switch", "Capture Volume", "Capture Switch"}

func hasControl(have []string, want string) bool {
	for _, n := range have {
		if n == want {
			return true
		}
		if rest, ok := strings.CutPrefix(n, want+" "); ok && slices.Contains(simple, rest) {
			return true
		}
	}
	return false
}

func (r *run) checkAudio() {
	const sec = "audio"
	a := r.p.Audio
	if a == nil {
		return
	}
	card := 0
	if m := hwRe.FindStringSubmatch(a.Card); m != nil {
		card, _ = strconv.Atoi(m[1])
	}
	dir := fmt.Sprintf("card%d", card)
	it := Item{ID: "audio.card", Section: sec, What: fmt.Sprintf("the sound card %d", card)}
	id := r.e.read("sys/class/sound", dir, "id")
	if id == "" {
		it.Result = Missing
		var have []string
		for _, n := range r.e.names("sys/class/sound") {
			if strings.HasPrefix(n, "card") {
				have = append(have, n+" "+r.e.read("sys/class/sound", n, "id"))
			}
		}
		it.Evidence = []string{fmt.Sprintf("no card %d; cards: %s (ADSP up? dsp.adsp)", card, strings.Join(have, ", "))}
	} else {
		it.Result = Pass
		it.Evidence = []string{"id " + id}
		for _, l := range lines(r.e.read("proc/asound/cards")) {
			if strings.HasPrefix(l, strconv.Itoa(card)+" ") {
				it.Evidence = append(it.Evidence, l)
			}
		}
	}
	r.add(it)
	if len(a.PCMs) > 0 {
		p := Item{ID: "audio.pcm", Section: sec, What: "the PCMs phone-audiod plays on", Result: Pass}
		for _, pcm := range a.PCMs {
			m := pcmRe.FindStringSubmatch(pcm)
			if m == nil {
				continue
			}
			if r.e.exists("sys/class/sound", "pcmC"+m[1]+"D"+m[2]+"p") {
				p.Evidence = append(p.Evidence, pcm+": pcmC"+m[1]+"D"+m[2]+"p")
			} else {
				p.Result = Missing
				p.Evidence = append(p.Evidence, pcm+": no playback device pcmC"+m[1]+"D"+m[2]+"p")
			}
		}
		for _, l := range lines(r.e.read("proc/asound/pcm")) {
			if strings.HasPrefix(l, fmt.Sprintf("%02d-", card)) {
				p.Evidence = append(p.Evidence, l)
			}
		}
		r.add(p)
	}
	c := Item{ID: "audio.controls", Section: sec, What: "the mixer controls the board and its UCM profile set"}
	have, err := r.e.HW.Controls(card)
	switch {
	case err != nil:
		c.Result, c.Evidence = Missing, []string{fmt.Sprintf("controlC%d: %v", card, err)}
	default:
		c.Result = Pass
		c.Evidence = []string{plural(len(have), "control", "controls") + " on the card"}
		var lack []string
		for _, w := range a.Controls {
			if !hasControl(have, w) {
				lack = append(lack, strconv.Quote(w))
			}
		}
		if len(lack) > 0 {
			c.Result = Fail
			c.Evidence = append(c.Evidence, fmt.Sprintf("%d of %d not on the card:", len(lack), len(a.Controls)))
			c.Evidence = append(c.Evidence, most(lack, 15)...)
		} else if len(a.Controls) > 0 {
			c.Evidence = append(c.Evidence, fmt.Sprintf("each of the %d the board sets", len(a.Controls)))
		}
	}
	r.confirm(&c, "audio", "audio.quiet_controls", "audio.call_controls", "audio.call_mute")
	r.add(c)
}

func (r *run) checkUSB() {
	const sec = "usb"
	u := r.p.USB
	if u.Device != "" && u.Device != "none" {
		it := Item{ID: "usb.device", Section: sec, What: "the port's device controller, bound, with its UDC"}
		it.Result, it.Evidence = r.nodes(u.Device, "")
		udcs := r.e.names("sys/class/udc")
		for _, c := range udcs {
			it.Evidence = append(it.Evidence, "UDC "+c+": "+r.e.read("sys/class/udc", c, "state"))
		}
		switch {
		case len(udcs) == 0:
			it.Evidence = append(it.Evidence, "no UDC in /sys/class/udc: no gadget side (the USB console's)")
			if it.Result == Pass {
				it.Result = Fail
			}
		case u.Controller != "" && !slices.Contains(udcs, u.Controller):
			it.Evidence = append(it.Evidence, "no UDC "+u.Controller+" (the board file's usb.controller)")
			if it.Result == Pass {
				it.Result = Fail
			}
		}
		r.confirm(&it, "usb.device")
		r.add(it)
	}
	if u.PHY != "" {
		it := Item{ID: "usb.phy", Section: sec, What: "the port's high-speed PHY, bound"}
		it.Result, it.Evidence = r.nodes(u.PHY, "")
		r.confirm(&it, "usb.phy")
		r.add(it)
	}
	if u.Host {
		it := Item{ID: "usb.host", Section: sec, What: "the port can be a host (a role switch or a Type-C port)"}
		switches := 0
		for _, s := range r.e.names("sys/class/usb_role") {
			switches++
			it.Evidence = append(it.Evidence, "role switch "+s+": "+r.e.read("sys/class/usb_role", s, "role"))
		}
		for _, p := range r.e.names("sys/class/typec") {
			if !strings.Contains(p, "-") {
				switches++
				it.Evidence = append(it.Evidence, fmt.Sprintf("Type-C %s: data %s, power %s", p, r.e.read("sys/class/typec", p, "data_role"),
					r.e.read("sys/class/typec", p, "power_role")))
			}
		}
		var hubs []string
		for _, d := range r.e.names("sys/bus/usb/devices") {
			if strings.HasPrefix(d, "usb") {
				hubs = append(hubs, d)
			}
		}
		if len(hubs) > 0 {
			it.Evidence = append(it.Evidence, "host controllers' root hubs: "+strings.Join(hubs, " "))
		}
		it.Result = Pass
		if switches == 0 && !(r.p.Virtual && len(hubs) > 0) {
			it.Result = Fail
			it.Evidence = append(it.Evidence, "no USB role switch or Type-C port: the port cannot turn host")
		}
		r.confirm(&it, "usb.host")
		r.add(it)
	}
}

func (r *run) checkPower() {
	const sec = "power"
	if r.p.Virtual {
		return
	}
	var bat, chg []string
	online, discharging := false, false
	for _, s := range r.e.names("sys/class/power_supply") {
		at := func(f string) string { return r.e.read("sys/class/power_supply", s, f) }
		switch typ := at("type"); {
		case typ == "Battery" && at("scope") != "Device":
			uv, _ := strconv.ParseFloat(at("voltage_now"), 64)
			bat = append(bat, fmt.Sprintf("%s: %.2f V, %s %%, %s, %s", s, uv/1e6, at("capacity"), at("status"), at("technology")))
			discharging = discharging || at("status") == "Discharging"
		case typ != "Battery" && typ != "":
			chg = append(chg, fmt.Sprintf("%s: %s, online %s", s, typ, at("online")))
			online = online || at("online") == "1"
		}
	}
	it := Item{ID: "power.battery", Section: sec, What: "the battery's power supply", Result: Pass, Evidence: bat}
	if len(bat) == 0 {
		it.Result, it.Evidence = Missing, []string{"no Battery in /sys/class/power_supply (battmgr makes it once the ADSP is up: dsp.adsp)"}
	}
	r.add(it)
	c := Item{ID: "power.charger", Section: sec, What: "the charger's power supply", Result: Pass, Evidence: chg}
	switch {
	case len(chg) == 0:
		c.Result, c.Evidence = Missing, []string{"no charger in /sys/class/power_supply"}
	case online && discharging:
		c.Result = Fail
		c.Evidence = append(c.Evidence, "a charger is online and the battery discharges")
	}
	r.add(c)
	glink := slices.ContainsFunc(r.p.Parts, func(p Part) bool { return strings.Contains(p.Compatible, "pmic-glink") })
	if !glink {
		return
	}
	g := Item{ID: "power.glink", Section: sec, What: "pmic_glink's clients (battery manager, UCSI, alt mode), bound", Result: Pass}
	for _, d := range r.d.all {
		if d.bus == "auxiliary" && strings.HasPrefix(d.name, "pmic_glink.") {
			if d.driver == "" {
				g.Result = Fail
			}
			g.Evidence = append(g.Evidence, d.String())
		}
	}
	if len(g.Evidence) == 0 {
		g.Result, g.Evidence = Missing, []string{"no pmic_glink.* auxiliary device: pmic_glink did not probe (part.charger)"}
	}
	r.add(g)
}

func (r *run) checkRTC() {
	it := Item{ID: "rtc", Section: "rtc", What: "the RTC ticks and can wake the phone"}
	const dir = "sys/class/rtc/rtc0"
	if !r.e.exists(dir) {
		it.Result, it.Evidence = Missing, []string{"no /sys/class/rtc/rtc0"}
		r.add(it)
		return
	}
	t0 := r.e.Now()
	a, ok := r.e.num(dir, "since_epoch")
	r.e.Sleep(1100 * time.Millisecond)
	b, ok2 := r.e.num(dir, "since_epoch")
	took := r.e.Now().Sub(t0)
	it.Evidence = []string{"rtc0 " + r.e.read(dir, "name"), fmt.Sprintf("since_epoch %d, %.1f s later %d", a, took.Seconds(), b)}
	if d := r.d.of(r.e, dir); d != nil {
		it.Evidence = append(it.Evidence, "device "+d.String())
	}
	it.Result = Pass
	// The sleep can take longer than asked (an emulator's starved vCPU):
	// whole seconds read either side of it are a second apart at most.
	if !ok || !ok2 || b-a < 1 || b-a > int64(took/time.Second)+1 {
		it.Result = Fail
		it.Evidence = append(it.Evidence, "it does not tick")
	}
	if !r.e.exists(dir, "wakealarm") {
		it.Result = Fail
		it.Evidence = append(it.Evidence, "no wakealarm: it cannot wake the phone")
	}
	if r.p.RTC.ReadOnly {
		it.Evidence = append(it.Evidence, "read-only on this board: the time is kept as an offset to it")
	}
	r.add(it)
}

// seconds is a systemd time span of the board file in whole seconds (0:
// off, default or none).
func seconds(s string) int {
	d, err := time.ParseDuration(strings.Replace(s, "min", "m", 1))
	if err != nil {
		return 0
	}
	return int(d / time.Second)
}

func (r *run) checkWatchdog() {
	w := r.p.Watchdog
	if w == nil {
		return
	}
	it := Item{ID: "watchdog", Section: "watchdog", What: "the hardware watchdog, as systemd runs it"}
	const dir = "sys/class/watchdog/watchdog0"
	if !r.e.exists(dir) {
		it.Result, it.Evidence = Missing, []string{"no watchdog0: systemd runs without one (Failed to open any watchdog device)"}
		r.add(it)
		return
	}
	timeout, _ := r.e.num(dir, "timeout")
	it.Evidence = []string{fmt.Sprintf("%q, timeout %d s, %s", r.e.read(dir, "identity"), timeout, r.e.read(dir, "state"))}
	it.Result = Pass
	if top, ok := r.e.num(dir, "max_timeout"); ok {
		it.Evidence = append(it.Evidence, fmt.Sprintf("max_timeout %d s (the board file's %d)", top, w.MaxTimeout))
		if run := seconds(w.Runtime); run > 0 && int64(run) > top {
			it.Result = Fail
			it.Evidence = append(it.Evidence, "systemd's runtime "+w.Runtime+" is longer: it disarms the watchdog")
		}
	}
	if run := seconds(w.Runtime); run > 0 {
		if timeout != int64(run) || r.e.read(dir, "state") != "active" {
			it.Result = Fail
			it.Evidence = append(it.Evidence, "systemd's RuntimeWatchdogSec="+w.Runtime+" did not arm it")
		}
	}
	if w.Pretimeout != "" && !r.e.exists(dir, "pretimeout") {
		it.Evidence = append(it.Evidence, "no pre-timeout: the board file's "+w.Pretimeout+" is not taken")
	} else if w.Pretimeout != "" {
		r.confirm(&it, "watchdog.pretimeout")
	}
	r.confirm(&it, "watchdog.runtime")
	r.add(it)
}

func (r *run) checkNFC() {
	const sec = "nfc"
	n := r.p.NFC
	switch {
	case strings.HasPrefix(n, "nci:"):
		r.add(r.devItem(sec, "nfc", "the NFC controller's node, phone-nfcd's", strings.TrimPrefix(n, "nci:"), "nfc"))
	case strings.HasPrefix(n, "netlink"):
		it := Item{ID: "nfc", Section: sec, What: "the NFC controller in the kernel's NFC subsystem"}
		have := r.e.names("sys/class/nfc")
		want, named := strings.CutPrefix(n, "netlink:")
		switch {
		case named && !slices.Contains(have, want):
			it.Result, it.Evidence = Missing, []string{"no " + want + " in /sys/class/nfc"}
		case len(have) == 0:
			it.Result, it.Evidence = Missing, []string{"no NFC device in /sys/class/nfc"}
		default:
			it.Result, it.Evidence = Pass, []string{"/sys/class/nfc: " + strings.Join(have, " ")}
		}
		r.add(it)
	}
	if e := r.p.NFCESE; strings.HasPrefix(e, "spi:") {
		r.add(r.devItem(sec, "nfc.ese", "the eSE's node on SPI", strings.TrimPrefix(e, "spi:"), "nfc_ese"))
	}
}

// devItem finds a device node of /dev.
func (r *run) devItem(sec, id, what, dev, field string) Item {
	it := Item{ID: id, Section: sec, What: what + " " + dev}
	fi, err := os.Stat(r.e.path(dev))
	if err != nil {
		it.Result, it.Evidence = Missing, []string{"no " + dev + ": its driver is not loaded or did not probe"}
		return it
	}
	kind := "a file"
	if fi.Mode()&os.ModeCharDevice != 0 {
		kind = "a character device"
	}
	it.Result, it.Evidence = Pass, []string{dev + " is " + kind}
	r.confirm(&it, field)
	return it
}

func (r *run) checkMisc() {
	const sec = "misc"
	fields := map[string]string{"notify": "leds.notify", "torch": "leds.torch", "keyboard": "keyboard_backlight"}
	for _, role := range sortedKeys(r.p.LEDs) {
		name := r.p.LEDs[role]
		it := Item{ID: "led." + role, Section: sec, What: fmt.Sprintf("the %s LED %s", role, name)}
		if top, ok := r.e.num("sys/class/leds", name, "max_brightness"); ok {
			it.Result, it.Evidence = Pass, []string{fmt.Sprintf("brightness %s of %d", r.e.read("sys/class/leds", name, "brightness"), top)}
			r.confirm(&it, fields[role])
		} else {
			it.Result, it.Evidence = Missing, []string{"no /sys/class/leds/" + name}
		}
		r.add(it)
	}
	if ls := r.p.LightSensor; ls != "" {
		it := Item{ID: "sensor.light", Section: sec, What: "the light sensor " + ls + " on IIO", Result: Missing,
			Evidence: []string{"no IIO device named " + ls}}
		for _, d := range r.e.names("sys/bus/iio/devices") {
			if r.e.read("sys/bus/iio/devices", d, "name") != ls {
				continue
			}
			it.Result, it.Evidence = Pass, []string{d}
			for _, a := range []string{"in_illuminance_raw", "in_illuminance_input", "in_proximity_raw"} {
				if v := r.e.read("sys/bus/iio/devices", d, a); v != "" {
					it.Evidence = append(it.Evidence, a+" "+v)
				}
			}
			r.confirm(&it, "light_sensor")
			break
		}
		r.add(it)
	}
}
