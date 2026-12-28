package shell

import (
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/ui"
)

// Thermal levels (28-battery.md §12). Every thermalEvery, with the
// housekeeping and off the loop (a battery's zone reads its fuel gauge
// over I2C), the Shell reads the kernel's thermal zones (/sys/class/
// thermal: each zone's type and temperature) and sorts them by type into
// kinds (the board's [thermal] first, SKUThermal, then thermalKind's name
// rules), each with its own limits (the board's, else thermalLimits);
// zones of no kind (the modem's, the PMIC's) are the kernel's alone. The
// phone's level is the
// highest any zone is at; a zone goes down a level only once it is
// thermalCoolBy degrees under the limit it crossed. A read that is a
// fault (thermalFault: a fuel gauge not calibrated, the wrong unit, the
// kernel's invalid -274, tsens' failed register read), logged once per
// zone, one more than thermalJumpC from the zone's last read that
// counted, until the next read agrees, and one that fails (a fuel gauge's
// I2C error), short of thermalFails (thermalCounted), do not count:
// the zone stays at its last read that did, and one with none sets no
// level, so a sensor wrong from boot never powers the phone off; the
// kernel's own trips stay in force under it.
//   - warm: no input boost (boost.go); apps' jobs, the contacts sync, the
//     automatic system update and the thumbnails made ahead wait as under
//     the battery saver (jobs.go, updateauto.go, thumbs.go);
//   - hot: also the renderer's frames at most thermalFPS a second (its
//     "fps"), the refresh rate at most ui.StandardHz (display.go), the
//     backlight thermalDimBy percent lower, the renderer off the GPU path
//     (gpuguard.go), the torch out (torch.go), and a toast once;
//   - critical: the screen lights with a notice, and the first read
//     thermalOffAfter later that is still critical powers the phone off
//     (systemctl poweroff), under the kernel's own critical trips (110
//     degrees on sdm845), which power it off with no notice. Simulated
//     zones (SetThermal) never power it off.
// The kernel's governors go on underneath (step_wise: the GPU's devfreq
// from 85 degrees on sdm845; the CPUs' LMh in hardware from 95), and so
// does the charger's own battery temperature control: the Shell slows
// itself down and never writes a cooling device or a charge current.

const (
	thermalEvery = 5 * time.Second
	// thermalOffEvery: the reads with the screen off while the phone is
	// at normal, which wake the CPU (and on the 6T the fuel gauge's I2C)
	// with the housekeeping; warm or hotter it reads every thermalEvery.
	thermalOffEvery = 30 * time.Second
	thermalCoolBy   = 3 // degrees
	thermalFPS      = 30
	thermalDimBy    = 20 // percent
	thermalOffAfter = 10 * time.Second
	thermalSys      = "/sys/class/thermal"
	thermalMinC     = -40.0 // degrees
	thermalMaxC     = 150.0
	thermalJumpC    = 20.0
	// thermalFails: failed reads since a zone's last read that counted
	// that leave it out.
	thermalFails = 3
	// thermalErrno: the kernel's MAX_ERRNO, here in millidegrees.
	thermalErrno = 4095
	// thermalWhy: why what a warm phone holds back waits (thermalHeld).
	thermalWhy = "the phone is "
)

type thermalLevel int

const (
	thermalNormal thermalLevel = iota
	thermalWarm
	thermalHot
	thermalCritical
)

func (l thermalLevel) String() string {
	return [...]string{"normal", "warm", "hot", "critical"}[l]
}

// Zone kinds; thermalIgnore: a zone the board's [thermal] leaves out,
// whatever its name.
const (
	thermalCPU     = "cpu"
	thermalGPU     = "gpu"
	thermalBattery = "battery"
	thermalSkin    = "skin"
	thermalIgnore  = "ignore"
)

// thermalKinds are the kinds in the order the log names their limits.
var thermalKinds = []string{thermalCPU, thermalGPU, thermalBattery, thermalSkin}

// thermalLimits are each kind's warm, hot and critical limits, in degrees:
// a core's and the GPU's under the kernel's passive trips on sdm845 (90
// and 85 for hot, LMh at 95) and its critical ones (110); a battery's
// under the 60 a lithium cell may discharge at; a skin sensor's, the case,
// where a hand feels 44 as hot.
var thermalLimits = map[string][3]float64{
	thermalCPU:     {80, 90, 105},
	thermalGPU:     {80, 90, 105},
	thermalBattery: {42, 47, 60},
	thermalSkin:    {40, 44, 55},
}

// thermalKind is a zone's kind by its type: the device tree's node name
// (cpu0-thermal, cluster1-thermal, gpu-top-thermal on sdm845), a fuel
// gauge's supply name (bq27411-0 on the 6T, "battery" for many), a board's
// skin sensor; "" for the others.
func thermalKind(typ string) string {
	t := strings.ToLower(typ)
	switch {
	case strings.Contains(t, "skin"):
		return thermalSkin
	case strings.Contains(t, "batt") || strings.HasPrefix(t, "bq27") || strings.HasPrefix(t, "bms"):
		return thermalBattery
	case strings.HasPrefix(t, "gpu"):
		return thermalGPU
	case strings.HasPrefix(t, "cpu") || strings.HasPrefix(t, "cluster"):
		return thermalCPU
	}
	return ""
}

// SKUThermal is the board file's [thermal] (tools/sku.py, 28-battery.md
// §12). Zones: a zone's kind, or thermalIgnore, by its type, exact or a
// glob of * and ? (an exact type before a glob, a longer glob before a
// shorter), before thermalKind's name rules. Limits: a kind's warm, hot
// and critical limits over thermalLimits'. The zero value: the name rules
// and thermalLimits alone.
type SKUThermal struct {
	Zones  map[string]string    `json:"zones,omitempty"`
	Limits map[string][]float64 `json:"limits,omitempty"`
}

// thermalGlob is a zone's type or a glob of one (tools/sku.py's
// THERMAL_ZONE).
var thermalGlob = regexp.MustCompile(`^[A-Za-z0-9_.*?-]+$`)

// check refuses a kind that is none, and limits that are not three
// rising ones within the degrees a read may be.
func (th SKUThermal) check() error {
	for pat, kind := range th.Zones {
		if !thermalGlob.MatchString(pat) {
			return fmt.Errorf("thermal: zone %q is not a zone's type or a glob of one", pat)
		}
		if _, ok := thermalLimits[kind]; !ok && kind != thermalIgnore {
			return fmt.Errorf("thermal: zone %s: kind %q is not cpu, gpu, battery, skin or ignore", pat, kind)
		}
	}
	for kind, lim := range th.Limits {
		if _, ok := thermalLimits[kind]; !ok {
			return fmt.Errorf("thermal: limits of %q, which is no kind", kind)
		}
		if len(lim) != 3 || lim[0] < thermalMinC || lim[0] >= lim[1] || lim[1] >= lim[2] || lim[2] > thermalMaxC {
			return fmt.Errorf("thermal: %s limits %v are not warm, hot and critical, rising, within %g..%g C", kind, lim, thermalMinC, thermalMaxC)
		}
	}
	return nil
}

// on: the board has a [thermal]; the log then says where each zone's kind
// and limits come from.
func (th SKUThermal) on() bool { return len(th.Zones) > 0 || len(th.Limits) > 0 }

// kind is a zone's kind by its type: the board's (board) where its Zones
// name the type, else thermalKind's.
func (th SKUThermal) kind(typ string) (kind string, board bool) {
	best := ""
	for pat := range th.Zones {
		if ok, _ := path.Match(pat, typ); ok && globBefore(pat, best) {
			best = pat
		}
	}
	if best == "" {
		return thermalKind(typ), false
	}
	return th.Zones[best], true
}

// globBefore: of two of the board's zones that name a type, a goes before
// b ("": none): exact before a glob, a longer glob before a shorter, then
// by their text, so that a table gives each type one kind.
func globBefore(a, b string) bool {
	ga, gb := strings.ContainsAny(a, "*?"), strings.ContainsAny(b, "*?")
	switch {
	case b == "":
		return true
	case ga != gb:
		return !ga
	case len(a) != len(b):
		return len(a) > len(b)
	}
	return a < b
}

// limits are a kind's limits: the board's (board), else thermalLimits'.
func (th SKUThermal) limits(kind string) (lim [3]float64, board bool) {
	if l, ok := th.Limits[kind]; ok && len(l) == 3 {
		return [3]float64(l), true
	}
	return thermalLimits[kind], false
}

// thermalFrom names where a zone's kind or limits come from.
func thermalFrom(board bool) string {
	if board {
		return "board"
	}
	return "default"
}

// A thermalZone as read: its directory, type, kind and degrees; Failed:
// its temperature did not read, C is nothing.
type thermalZone struct {
	Name, Type, Kind string
	C                float64
	Failed           bool
}

// zoneKind is a zone's kind as the log names it: on a board with a
// [thermal], with where it comes from.
func (c *Core) zoneKind(z thermalZone) string {
	th := c.cfg.SKU.Thermal
	if !th.on() {
		return z.Kind
	}
	_, board := th.kind(z.Type)
	return z.Kind + ", " + thermalFrom(board)
}

// zoneText is a zone as the log names it, with its limits (on a board
// with a [thermal], with where they come from).
func (c *Core) zoneText(z thermalZone) string {
	th := c.cfg.SKU.Thermal
	lim, board := th.limits(z.Kind)
	s := fmt.Sprintf("%s (%s) at %.1f C, limits %g/%g/%g", z.Type, c.zoneKind(z), z.C, lim[0], lim[1], lim[2])
	if th.on() {
		s += " (" + thermalFrom(board) + ")"
	}
	return s
}

// readZones reads the zones under root that have a kind (th's); one
// whose temperature does not read (bq27xxx on an I2C error, a sensor not
// up, a driver answering EAGAIN) is Failed.
func readZones(root string, th SKUThermal) []thermalZone {
	dirs, _ := filepath.Glob(filepath.Join(root, "thermal_zone*"))
	var out []thermalZone
	for _, d := range dirs {
		typ := zoneAttr(filepath.Join(d, "type"))
		kind, _ := th.kind(typ)
		if kind == "" || kind == thermalIgnore {
			continue
		}
		milli, err := strconv.ParseInt(zoneAttr(filepath.Join(d, "temp")), 10, 64)
		out = append(out, thermalZone{Name: filepath.Base(d), Type: typ, Kind: kind, C: float64(milli) / 1000, Failed: err != nil})
	}
	return out
}

// zoneAttr is a zone's attribute, read as the HAL reads a device's
// (hal.ReadAttr): os.ReadFile parks for good on one that answers EAGAIN,
// and busy with it, so that no zone is read again.
func zoneAttr(path string) string {
	raw, _ := hal.ReadAttr(path)
	return strings.TrimSpace(string(raw))
}

// zoneLevel is the level of a zone at c degrees, with limits lim, that was
// at was: up as soon as it reaches a limit, down only once thermalCoolBy
// under the limit of the level it leaves.
func zoneLevel(c float64, lim [3]float64, was thermalLevel) thermalLevel {
	l := was
	for l < thermalCritical && c >= lim[l] {
		l++
	}
	for l > thermalNormal && c < lim[l-1]-thermalCoolBy {
		l--
	}
	return l
}

type thermalShell struct {
	// root: the simulated zones (SetThermal), "" for thermalSys; gen
	// changes with it, and a read of the zones before is not taken.
	root string
	gen  int
	// level: the phone's; zones each zone's by its directory; read the
	// zones as last read; top the one that set the level.
	level thermalLevel
	zones map[string]thermalLevel
	read  []thermalZone
	top   thermalZone
	// at: when the last read began; busy: it is on its way; watched: the
	// zones' types the log last named (logged: of these zones).
	at      time.Time
	busy    bool
	watched string
	logged  bool
	// faults: the zones whose fault the log named, by directory; last
	// each zone's last read that counted, jumps the read past
	// thermalJumpC of it held back, failed the reads each zone failed
	// since that one, raw the reads not counted in the last read of the
	// zones.
	faults map[string]bool
	last   map[string]float64
	jumps  map[string]float64
	failed map[string]int
	raw    map[string]float64
	// offAt: critical, when the phone powers off (zero: it does not);
	// notice the banner that says so.
	offAt  time.Time
	notice *banner
	// fps: the cap the renderer was told (0: none).
	fps int
}

// checkThermal runs with the housekeeping: a read of the zones every
// thermalEvery, every thermalOffEvery with the screen off at normal.
func (c *Core) checkThermal() {
	t := &c.thermal
	every := thermalEvery
	if c.screen.off && t.level == thermalNormal {
		every = thermalOffEvery
	}
	if t.busy || time.Since(t.at) < every {
		return
	}
	t.busy, t.at = true, time.Now()
	root, gen, th := firstNonEmpty(t.root, thermalSys), t.gen, c.cfg.SKU.Thermal
	go func() {
		zones := readZones(root, th)
		c.Post(func() {
			t.busy = false
			if gen == t.gen {
				c.thermalRead(zones)
			}
		})
	}()
}

// thermalRead takes a read of the zones: each zone's level, the phone's,
// and the power-off of a phone critical for thermalOffAfter.
func (c *Core) thermalRead(zones []thermalZone) {
	t := &c.thermal
	c.thermalWatched(zones)
	zones = c.thermalCounted(zones)
	levels := map[string]thermalLevel{}
	level, top := thermalNormal, thermalZone{}
	for _, z := range zones {
		lim, _ := c.cfg.SKU.Thermal.limits(z.Kind)
		l := zoneLevel(z.C, lim, t.zones[z.Name])
		levels[z.Name] = l
		if l > level {
			level, top = l, z
		}
	}
	t.zones, t.read, t.top = levels, zones, top
	if level != t.level {
		c.thermalLevel(level)
	}
	if level == thermalCritical && !t.offAt.IsZero() && !time.Now().Before(t.offAt) {
		t.offAt = time.Time{}
		if t.root != "" {
			c.log.Printf("thermal: critical for %s (%s); simulated zones power nothing off", thermalOffAfter, c.zoneText(top))
			return
		}
		c.log.Printf("thermal: critical for %s (%s): powering off", thermalOffAfter, c.zoneText(top))
		c.powerOff("poweroff")
	}
}

// thermalFault: a read of c degrees is no temperature: outside
// thermalMinC..thermalMaxC, or a failed register read that tsens hands up
// as the temperature (get_temp_tsens_valid: a negative errno, in
// millidegrees). tsens v2 and a power supply's zone (a fuel gauge's) read
// whole tenths of a degree, so a tenth between two errnos is a reading.
func thermalFault(c float64) bool {
	m := math.Round(c * 1000)
	return c < thermalMinC || c > thermalMaxC || m < 0 && m >= -thermalErrno && math.Mod(m, 100) != 0
}

// thermalCounted is the zones as they count: a fault, logged the first
// time, a read more than thermalJumpC from the zone's last that counted
// and a read that failed leave the zone at that last one (a zone with
// none is left out); the jump counts once the next read is past
// thermalJumpC of it on the same side too. The thermalFails-th read that
// failed since the zone's last that counted leaves the zone out, logged,
// until a read counts again. A sensor's one wrong or failed read (a fuel
// gauge's word over I2C) then neither sets a level nor takes one away,
// nor starts a critical's power-off again. Simulated zones count as they
// are set.
func (c *Core) thermalCounted(zones []thermalZone) []thermalZone {
	t := &c.thermal
	if t.last == nil {
		t.faults, t.last, t.jumps, t.failed = map[string]bool{}, map[string]float64{}, map[string]float64{}, map[string]int{}
	}
	t.raw = map[string]float64{}
	var out []thermalZone
	for _, z := range zones {
		last, had := t.last[z.Name]
		jump, jumped := t.jumps[z.Name]
		delete(t.jumps, z.Name)
		switch {
		case z.Failed:
			t.failed[z.Name]++
			if t.failed[z.Name] == thermalFails {
				c.log.Printf("thermal: %s (%s) did not read %d times: left out until a read counts", z.Type, c.zoneKind(z), thermalFails)
			}
		case thermalFault(z.C):
			if !t.faults[z.Name] {
				t.faults[z.Name] = true
				c.log.Printf("thermal: %s (%s) reads %g C, not a temperature: not counted", z.Type, c.zoneKind(z), z.C)
			}
		case !had || t.root != "" || math.Abs(z.C-last) <= thermalJumpC || jumped && (jump > last) == (z.C > last):
			t.last[z.Name] = z.C
			delete(t.failed, z.Name)
			out = append(out, z)
			continue
		default:
			t.jumps[z.Name] = z.C
			c.log.Printf("thermal: %s (%s) went from %.1f to %.1f C in one read: counted once the next read agrees", z.Type, c.zoneKind(z), last, z.C)
		}
		if had && t.failed[z.Name] < thermalFails {
			if !z.Failed {
				t.raw[z.Name] = z.C
			}
			z.C = last
			out = append(out, z)
		}
	}
	return out
}

// thermalWatched logs the zones watched when they change (a zone may
// come with its driver after the Shell); on a board with a [thermal],
// with their kinds' limits.
func (c *Core) thermalWatched(zones []thermalZone) {
	t := &c.thermal
	var names []string
	kinds := map[string]bool{}
	for _, z := range zones {
		names = append(names, z.Type+" ("+c.zoneKind(z)+")")
		kinds[z.Kind] = true
	}
	w := strings.Join(names, ", ")
	if th := c.cfg.SKU.Thermal; th.on() && w != "" {
		var lims []string
		for _, k := range thermalKinds {
			if kinds[k] {
				lim, board := th.limits(k)
				lims = append(lims, fmt.Sprintf("%s %g/%g/%g (%s)", k, lim[0], lim[1], lim[2], thermalFrom(board)))
			}
		}
		w += "; limits " + strings.Join(lims, ", ")
	}
	if t.logged && w == t.watched {
		return
	}
	t.logged, t.watched = true, w
	if w == "" {
		c.log.Printf("thermal: no zone of a kind the Shell watches under %s; the kernel's trips alone", firstNonEmpty(t.root, thermalSys))
		return
	}
	c.log.Printf("thermal: watching %s", w)
}

// thermalLevel puts a new level in force.
func (c *Core) thermalLevel(level thermalLevel) {
	t := &c.thermal
	was := t.level
	t.level = level
	if level == thermalNormal {
		c.log.Printf("thermal: normal (was %s): every zone under its limits", was)
	} else {
		c.log.Printf("thermal: %s (was %s): %s", level, was, c.zoneText(t.top))
	}
	switch {
	case level == thermalCritical:
		t.offAt = time.Now().Add(thermalOffAfter)
		t.notice = &banner{title: tr.T("Phone too hot"), body: tr.T("Powering off to cool down"), until: t.offAt.Add(thermalEvery)}
		c.banner = t.notice
		c.Wake("thermal")
	case was == thermalCritical:
		t.offAt = time.Time{}
		if c.banner == t.notice {
			c.banner = nil
		}
		t.notice = nil
		c.log.Printf("thermal: cooled under critical; not powering off")
	}
	if level == thermalHot && was < thermalHot {
		c.showToast(tr.T("Phone is hot: slowing down to cool"))
	}
	c.torchCheck()
	c.boostSync()
	c.applyBrightness()
	c.thermalRenderer()
	c.gpuHeat()
	c.checkDisplay()
	if level < thermalWarm {
		// The automatic system update looks again in the next tick, as
		// once the battery saver ends (saverChanged).
		c.update.auto.tried, c.update.pausedAt = time.Time{}, time.Time{}
		c.runJobs()
	}
}

// thermalWarm: the phone is warm or hotter.
func (c *Core) thermalWarm() bool { return c.thermal.level >= thermalWarm }

// thermalHeld is why what the phone holds back while warm waits, in the
// log and Settings (pauseText).
func (c *Core) thermalHeld() string { return thermalWhy + c.thermal.level.String() }

// thermalHot: the phone is hot or hotter.
func (c *Core) thermalHot() bool { return c.thermal.level >= thermalHot }

// thermalDim is the backlight's level l while the phone is hot:
// thermalDimBy percent lower, not under ui.MinBrightness.
func (c *Core) thermalDim(l int) int {
	if !c.thermalHot() {
		return l
	}
	return max(min(l, ui.MinBrightness), l*(100-thermalDimBy)/100)
}

// thermalCap is the most frames a second the renderer may show: thermalFPS
// while the phone is hot, 0 (no cap) otherwise.
func (c *Core) thermalCap() int {
	if c.thermalHot() {
		return thermalFPS
	}
	return 0
}

// thermalRenderer tells the renderer its thermalCap. A renderer started
// again starts with no cap (displayRenderer).
func (c *Core) thermalRenderer() {
	t := &c.thermal
	fps := c.thermalCap()
	if g := c.gui; g != nil && g.info.Has("fps") && fps != t.fps {
		t.fps = fps
		g.FPS(fps)
	}
}

// SetThermal stands in for the thermal zones (selftest): a zone of type
// typ at celsius degrees among the simulated ones, read at once.
func (c *Core) SetThermal(typ string, celsius float64) error {
	t := &c.thermal
	root := filepath.Join(c.cfg.RunDir, "thermal-sim")
	zones, _ := filepath.Glob(filepath.Join(root, "thermal_zone*"))
	dir := filepath.Join(root, "thermal_zone"+strconv.Itoa(len(zones)))
	for _, z := range zones {
		if cgRead(filepath.Join(z, "type")) == typ {
			dir = z
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "type"), []byte(typ+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "temp"), []byte(strconv.Itoa(int(celsius*1000))+"\n"), 0o644); err != nil {
		return err
	}
	if t.root != root {
		t.root, t.zones, t.logged, t.last = root, nil, false, nil
		t.gen++
	}
	c.thermalRead(readZones(root, c.cfg.SKU.Thermal))
	return nil
}

// ThermalReal goes back to the phone's own zones (selftest), read with the
// next housekeeping.
func (c *Core) ThermalReal() {
	t := &c.thermal
	if t.root != "" {
		_ = os.RemoveAll(t.root)
	}
	t.root, t.zones, t.at, t.logged, t.last = "", nil, time.Time{}, false, nil
	t.gen++
}

// ThermalLevel is the phone's thermal level by name (selftest).
func (c *Core) ThermalLevel() string { return c.thermal.level.String() }

// thermalReport is the dump's "thermal": the level, the zones as last read
// (their kind and limits, and whether those are the board's or the
// Shell's own; their degrees as they count; "read": a read that did not;
// "failed": the reads that failed since the last that counted) and the
// renderer's cap.
func (c *Core) thermalReport() map[string]any {
	t := &c.thermal
	th := c.cfg.SKU.Thermal
	zones := map[string]any{}
	for _, z := range t.read {
		_, kindBoard := th.kind(z.Type)
		lim, limBoard := th.limits(z.Kind)
		zone := map[string]any{"kind": z.Kind, "kind_from": thermalFrom(kindBoard), "limits": lim, "limits_from": thermalFrom(limBoard),
			"c": z.C, "level": t.zones[z.Name].String()}
		if raw, ok := t.raw[z.Name]; ok {
			zone["read"] = raw
		}
		if n := t.failed[z.Name]; n > 0 {
			zone["failed"] = n
		}
		zones[z.Type] = zone
	}
	r := map[string]any{"level": t.level.String(), "zones": zones, "fps": t.fps, "simulated": t.root != ""}
	if !t.offAt.IsZero() {
		r["off_in_ms"] = time.Until(t.offAt).Milliseconds()
	}
	if c.thermalHot() {
		r["refresh_cap"] = ui.StandardHz
	}
	return r
}
