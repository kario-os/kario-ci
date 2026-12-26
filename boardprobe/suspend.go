package boardprobe

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/hal"
)

// attr is an attribute's text at an absolute path, "" when it cannot be
// read.
func attr(p ...string) string {
	b, err := hal.ReadAttr(filepath.Join(p...))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

var (
	diskRe = regexp.MustCompile(`^(sd[a-z]+|mmcblk\d+|vd[a-z]+|nvme\d+n\d+)$`)
	// crystalRe are the clocks of the SoC's crystal and its buffers (RPMh's
	// names); their _ao halves count only while awake.
	crystalRe = regexp.MustCompile(`^(bi_tcxo|ln_bb_clk|lnbb_clk|rf_clk|rfclk)`)
)

// disk is a block device: its size, model, the device the tree describes
// it hangs off (its host controller).
type disk struct {
	name, size, model string
	host              *device
}

func (r *run) disks() []disk {
	var out []disk
	for _, n := range r.e.names("sys/block") {
		if !diskRe.MatchString(n) {
			continue
		}
		k := disk{name: n, model: r.e.read("sys/block", n, "device", "model")}
		if s, ok := r.e.num("sys/block", n, "size"); ok {
			k.size = fmt.Sprintf("%.1f GB", float64(s)*512/1e9)
		}
		if dir := r.e.real("sys/block", n, "device"); dir != "" {
			k.host = r.hostOf(dir)
		}
		out = append(out, k)
	}
	return out
}

// hostOf is the nearest device at or above dir that the tree describes.
func (r *run) hostOf(dir string) *device {
	for d := dir; d != "/" && d != "." && d != ""; d = filepath.Dir(d) {
		if v := r.d.byDir[d]; v != nil && v.node != "" {
			return v
		}
	}
	return nil
}

func (r *run) checkStorage() {
	const sec = "storage"
	disks := r.disks()
	it := Item{ID: "storage", Section: sec, What: "the storage the phone boots from", Result: Pass}
	for _, k := range disks {
		ev := k.name
		if k.size != "" {
			ev += ": " + k.size
		}
		if k.model != "" {
			ev += ", " + k.model
		}
		if k.host != nil {
			ev += ", on " + k.host.String()
		}
		it.Evidence = append(it.Evidence, ev)
	}
	var host *device
	lun := ""
	if r.t != nil {
		for _, n := range r.t.with("qcom,ufshc", "") {
			if !r.t.live(n) {
				continue
			}
			if ds := r.d.byNode[n.path]; len(ds) > 0 {
				host = ds[0]
			}
			for _, k := range disks {
				if host != nil && k.host == host {
					lun = k.name
					break
				}
			}
			switch {
			case host == nil:
				it.Result = Fail
				it.Evidence = append(it.Evidence, "UFS host "+n.path+": no device")
			case host.driver == "":
				it.Result = Fail
				it.Evidence = append(it.Evidence, "UFS host "+host.String())
			case lun == "":
				it.Result = Fail
				it.Evidence = append(it.Evidence, "no disk on the UFS host "+host.String()+": its link did not come up")
			}
			break
		}
	}
	if len(disks) == 0 && it.Result == Pass {
		it.Result, it.Evidence = Missing, []string{"no disk in /sys/block"}
	}
	r.add(it)
	if host != nil && host.driver != "" && lun != "" && !r.p.Virtual {
		r.checkLeak(host, lun)
	}
}

// leakReads is how many reads the leak check makes, each after the UFS
// clocks gated.
const leakReads = 5

// checkLeak reads a UFS LUN a few times with the host's clocks gated in
// between: each read ungates them, and a driver enabling them more often
// than it disables them leaves their enable counts higher each time, the
// crystal then on through every suspend.
func (r *run) checkLeak(host *device, lun string) {
	it := Item{ID: "storage.clocks", Section: "storage", What: "the UFS clocks' enable counts come back after reads (no leak)"}
	if r.skips(it.ID) {
		r.add(it)
		return
	}
	const clk = "sys/kernel/debug/clk"
	var watch []string
	for _, n := range r.e.names(clk) {
		if !strings.HasSuffix(n, "_ao") && (strings.Contains(n, "ufs") || crystalRe.MatchString(n)) && r.e.exists(clk, n, "clk_enable_count") {
			watch = append(watch, n)
		}
	}
	if len(watch) == 0 {
		it.Result, it.Evidence = Skip, []string{"no UFS clock in /sys/kernel/debug/clk: mount -t debugfs none /sys/kernel/debug"}
		r.add(it)
		return
	}
	delay, err := strconv.Atoi(attr(host.dir, "clkgate_delay_ms"))
	if err != nil {
		delay = 150
	}
	gap := time.Duration(delay)*time.Millisecond + 250*time.Millisecond
	counts := func() map[string]int64 {
		m := map[string]int64{}
		for _, n := range watch {
			if v, ok := r.e.num(clk, n, "clk_enable_count"); ok {
				m[n] = v
			}
		}
		return m
	}
	settled := func() map[string]int64 {
		a := counts()
		r.e.Sleep(gap)
		for n, v := range counts() {
			if old, ok := a[n]; !ok || v < old {
				a[n] = v
			}
		}
		return a
	}
	before := settled()
	dev := "/dev/" + lun
	var readErr error
	for range leakReads {
		if readErr = r.e.HW.ReadDirect(dev); readErr != nil {
			break
		}
		r.e.Sleep(gap)
	}
	after := settled()
	it.Evidence = []string{fmt.Sprintf("%d direct reads of %s, %d ms apart (the host gates its clocks after %d ms idle)", leakReads, dev, gap.Milliseconds(), delay)}
	if attr(host.dir, "clkgate_enable") == "0" {
		it.Evidence = append(it.Evidence, "clock gating is off (clkgate_enable 0): the clocks never ungate")
	}
	if readErr != nil {
		it.Result = Fail
		it.Evidence = append(it.Evidence, "reading "+dev+": "+readErr.Error())
		r.add(it)
		return
	}
	var bad, all []string
	for _, n := range watch {
		b, a := before[n], after[n]
		line := fmt.Sprintf("%s %d -> %d", n, b, a)
		all = append(all, line)
		if a-b >= 2 || a >= 100 {
			bad = append(bad, line)
		}
	}
	if len(bad) > 0 {
		it.Result = Fail
		it.Evidence = append(it.Evidence, "enabled more often than disabled: the crystal stays on through every suspend, the SoC out of AOSS sleep "+
			"(the UFS lane clocks' leak, kernel fix f07317a8d57f, 39-oneplus-6t.md §16.16):")
		it.Evidence = append(it.Evidence, most(bad, 12)...)
	} else {
		it.Result = Pass
		it.Evidence = append(it.Evidence, most(all, 8)...)
	}
	r.add(it)
}

// wakers are the devices that must wake the phone from suspend: the RTC
// (for alarms), the power key, the keypad, the lid.
func (r *run) wakers() (what []string, devs []*device) {
	if d := r.d.of(r.e, "sys/class/rtc/rtc0"); d != nil {
		what, devs = append(what, "the RTC"), append(devs, d)
	}
	if in := r.inputFor(Key{Key: "power", Code: 116}); in != nil && in.dev != nil {
		what, devs = append(what, "the power key"), append(devs, in.dev)
	}
	if kp := r.p.Keypad; kp != nil && kp.Bus != "" {
		if d := r.i2cDevice(kp.Bus, kp.Address); d != nil {
			what, devs = append(what, "the keypad"), append(devs, d)
		}
	}
	if name := r.p.Switches["lid"]; name != "" {
		if in := r.inputNamed(name); in != nil && in.dev != nil {
			what, devs = append(what, "the lid"), append(devs, in.dev)
		}
	}
	return what, devs
}

func (r *run) checkWakeup() {
	if r.p.Virtual || !r.p.Suspend {
		return
	}
	it := Item{ID: "suspend.wakeup", Section: "suspend", What: "the RTC, the power key, the keypad and the lid can wake the phone", Result: Pass}
	if s := r.e.read("sys/power/mem_sleep"); s != "" {
		it.Evidence = append(it.Evidence, "mem_sleep: "+s)
	}
	if !strings.Contains(" "+r.e.read("sys/power/state")+" ", " mem ") {
		it.Result = Fail
		it.Evidence = append(it.Evidence, "no mem in /sys/power/state: the kernel cannot suspend")
	}
	what, devs := r.wakers()
	for i, d := range devs {
		switch attr(d.dir, "power", "wakeup") {
		case "enabled":
			it.Evidence = append(it.Evidence, fmt.Sprintf("%s (%s): wakeup enabled, %s so far", what[i], d.name, plural(atoi(attr(d.dir, "power", "wakeup_count")), "wakeup", "wakeups")))
		case "":
			it.Result = Fail
			it.Evidence = append(it.Evidence, fmt.Sprintf("%s (%s) cannot wake the phone: no power/wakeup (its node has no wakeup-source)", what[i], d.name))
		default:
			it.Result = Fail
			it.Evidence = append(it.Evidence, fmt.Sprintf("%s (%s): power/wakeup disabled", what[i], d.name))
		}
	}
	if len(devs) == 0 {
		it.Result = Missing
		it.Evidence = append(it.Evidence, "none of them found")
	}
	r.add(it)
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// sleepStats are the SoC's sleep counts (debugfs qcom_stats: aosd, cxsd,
// ddr and the subsystems' "Count: N").
func (r *run) sleepStats() map[string]int64 {
	m := map[string]int64{}
	for _, n := range r.e.names("sys/kernel/debug/qcom_stats") {
		for _, l := range lines(r.e.read("sys/kernel/debug/qcom_stats", n)) {
			if v, ok := strings.CutPrefix(l, "Count:"); ok {
				if c, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
					m[n] = c
				}
				break
			}
		}
	}
	return m
}

func (r *run) checkCycle() {
	it := Item{ID: "suspend.cycle", Section: "suspend", What: "a short suspend, woken by the RTC, and resume"}
	const alarm = "sys/class/rtc/rtc0/wakealarm"
	switch {
	case r.skips(it.ID):
		it.Result = Skip
	case r.p.Virtual:
		it.Result, it.Evidence = Skip, []string{"the emulator is not suspended: its RTC wakes it, but the resume never ends: " +
			"QEMU's xHCI cannot restore its state, and the USB keyboard's and tablet's resume waits forever " +
			"for a device slot from it (28-battery.md §5); the Shell's sleep there is simulated"}
	case !r.p.Suspend:
		it.Result, it.Evidence = Skip, []string{"the board file has suspend = false: the board is not suspended"}
	case r.e.NoSuspend:
		it.Result, it.Evidence = Skip, []string{"--no-suspend"}
	case len(strings.Fields(r.e.read("sys/power/wake_lock"))) > 0:
		it.Result, it.Evidence = Skip, []string{"wake locks held: " + r.e.read("sys/power/wake_lock"),
			"phone-bringup's: a computer is on the USB console, whose link a suspend drops; " +
				"on the debug serial console: systemctl stop phone-bringup-awake, then the probe"}
	case !r.e.exists(alarm):
		it.Result, it.Evidence = Skip, []string{"no RTC alarm to wake it (rtc)"}
	}
	if it.Result != "" {
		r.add(it)
		return
	}
	d := r.e.SuspendFor
	if d <= 0 {
		d = 5 * time.Second
	}
	secs := int((d + time.Second - 1) / time.Second)
	stats := r.sleepStats()
	ok0, _ := r.e.num("sys/power/suspend_stats/success")
	if r.e.Log != nil {
		fmt.Fprintf(r.e.Log, "phone-boardprobe: suspending for %d s (the RTC wakes it)\n", secs)
	}
	hal.WriteAttr(r.e.path(alarm), []byte("0"))
	if err := hal.WriteAttr(r.e.path(alarm), []byte("+"+strconv.Itoa(secs))); err != nil {
		it.Result, it.Evidence = Fail, []string{"setting the RTC alarm: " + err.Error()}
		r.add(it)
		return
	}
	mono0, boot0 := r.e.HW.Clocks()
	err := r.e.HW.Suspend("mem")
	mono1, boot1 := r.e.HW.Clocks()
	hal.WriteAttr(r.e.path(alarm), []byte("0"))
	slept := (boot1 - boot0) - (mono1 - mono0)
	ok1, _ := r.e.num("sys/power/suspend_stats/success")
	it.Evidence = []string{fmt.Sprintf("slept %.1f s of the alarm's %d s (CLOCK_BOOTTIME less CLOCK_MONOTONIC)", slept.Seconds(), secs),
		fmt.Sprintf("suspend_stats: success %d -> %d, fail %s", ok0, ok1, r.e.read("sys/power/suspend_stats/fail"))}
	if irq := r.e.read("sys/power/pm_wakeup_irq"); irq != "" {
		it.Evidence = append(it.Evidence, "woken by IRQ "+irq)
	}
	after := r.sleepStats()
	var soc []string
	for _, n := range []string{"aosd", "cxsd", "ddr"} {
		if b, ok := stats[n]; ok {
			soc = append(soc, fmt.Sprintf("%s %d -> %d", n, b, after[n]))
		}
	}
	if len(soc) > 0 {
		it.Evidence = append(it.Evidence, "qcom_stats: "+strings.Join(soc, ", "))
	}
	switch {
	case err != nil:
		it.Result = Fail
		it.Evidence = append(it.Evidence, "writing mem to /sys/power/state: "+err.Error())
		if dev := r.e.read("sys/power/suspend_stats/last_failed_dev"); dev != "" {
			it.Evidence = append(it.Evidence, "last failed device: "+dev)
		}
	case slept < d/2:
		it.Result = Fail
		it.Evidence = append(it.Evidence, "it did not stay asleep: something woke it at once (pm_wakeup_irq, /sys/class/wakeup)")
	case len(soc) > 0 && after["cxsd"] <= stats["cxsd"] && after["aosd"] <= stats["aosd"]:
		it.Result = Fail
		it.Evidence = append(it.Evidence, "the SoC reached neither CX collapse nor AOSS sleep (cxsd, aosd): a vote held it awake")
	default:
		it.Result = Pass
		if _, ok := stats["aosd"]; ok && after["aosd"] <= stats["aosd"] {
			it.Evidence = append(it.Evidence, "no AOSS sleep (aosd): a crystal clock held through the suspend (storage.clocks)")
		}
	}
	r.add(it)
}
