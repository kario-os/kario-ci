// phone-abcopy makes the other A/B slot's firmware the same as the slot
// running's (43-phone-partitions.md §3.7). A bootloader starting the other
// slot (a system update, or its fallback) runs that slot's boot chain and
// firmware too (xbl, abl, tz, modem...), which on a phone that ran Android
// may be another version. It copies every pair the GPT names <name>_a and
// <name>_b but the system's (boot, system, vendor, dtbo, vbmeta), and never
// what only this phone has (persist, modemst*, fsg, fsc). Nothing runs it by
// itself.
//
//	phone-abcopy           a dry run: each pair, its size, the same or not
//	phone-abcopy --write   copy the pairs that differ, each read back
//
// It refuses when a pair's two sizes differ or a partition to write is
// read-only or held, while a system update is under way, and unless the
// slot running is marked successful and boots next (phone-abslot), checked
// again before each pair: a copy cut short leaves the bootloader starting
// the slot it copies from, never a half-copied one.
package abcopycmd

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Paths are where it looks (tests point them elsewhere).
type Paths struct {
	Sys    string // the block devices in sysfs: partitions by their GPT name (PARTNAME)
	Dev    string // their device nodes
	Disk   string // only this disk's partitions ("": every disk's)
	State  string // the Shell's state directory: its record of an update under way
	BootID string // this boot's id
	Abslot string // phone-abslot: the slots where the bootloader keeps them
	Busctl string // busctl: asks RAUC whether it is installing
}

// System is the phone's.
func System() Paths {
	return Paths{Sys: "/sys/class/block", Dev: "/dev", State: "/var/lib/phone", BootID: "/proc/sys/kernel/random/boot_id",
		Abslot: "phone-abslot", Busctl: "busctl"}
}

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	os.Exit(run(os.Args[1:], os.Stdout, System()))
}

// system: the pairs each slot's system brings and writes itself (the flash
// script, RAUC, going back to Android), not firmware.
var system = []string{"boot", "dtbo", "system", "vbmeta", "vendor"}

// own: what only this phone has, never written whatever its name.
func own(base string) bool {
	return base == "persist" || base == "fsg" || base == "fsc" || strings.HasPrefix(base, "modemst")
}

type part struct {
	dev  string // the kernel's name, sde4
	size int64
}

type pair struct {
	base     string
	from, to part
	sum      [32]byte // from's
	same     bool
}

// beforeReadBack, when set, runs between a pair's write and its read-back (tests).
var beforeReadBack func(path string)

func run(args []string, out io.Writer, p Paths) int {
	say := func(f string, a ...any) { fmt.Fprintf(out, "phone-abcopy: "+f+"\n", a...) }
	fs := flag.NewFlagSet("phone-abcopy", flag.ContinueOnError)
	fs.SetOutput(out)
	write := fs.Bool("write", false, "copy the pairs that differ (without it, a dry run)")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		say("[--write]")
		return 2
	}
	parts, verity, err := scan(p)
	if err != nil {
		say("%v", err)
		return 1
	}
	s, err := readSlots(p)
	if err != nil {
		say("%v", err)
		return 1
	}
	from := s.run
	if verity != "" {
		from = verity
	}
	to := map[string]string{"a": "b", "b": "a"}[from]
	pairs, notes, err := plan(parts, from, to)
	if err != nil {
		say("%v; nothing written", err)
		return 1
	}
	why := refusal(p, s, verity)
	if *write && why != "" {
		say("refused, nothing written: %s", why)
		return 1
	}
	for i := range pairs {
		c := &pairs[i]
		if c.sum, err = sum(p, c.from); err == nil {
			var other [32]byte
			other, err = sum(p, c.to)
			c.same = other == c.sum
		}
		if err != nil {
			say("%v; nothing written", err)
			return 1
		}
	}
	say("slot %s runs; its firmware goes to slot %s", from, to)
	var differ []pair
	var total int64
	for _, c := range pairs {
		state := "the same"
		if !c.same {
			state = "differs"
			differ = append(differ, c)
			total += c.from.size
		}
		fmt.Fprintf(out, "  %-14s %9s  %s to %s  %s\n", c.base, human(c.from.size), c.from.dev, c.to.dev, state)
	}
	for _, n := range notes {
		say("%s", n)
	}
	if why == "" {
		if err := writable(p, differ, to, *write); err != nil {
			why = err.Error()
		}
	}
	if !*write {
		if why != "" {
			say("a dry run, nothing written: %d of %d differ; --write would refuse now: %s", len(differ), len(pairs), why)
			return 1
		}
		say("a dry run, nothing written: %d of %d differ (%s); phone-abcopy --write copies them", len(differ), len(pairs), human(total))
		return 0
	}
	if why != "" {
		say("refused, nothing written: %s", why)
		return 1
	}
	for i, c := range differ {
		err := ready(p, verity)
		partly := false
		if err == nil {
			partly, err = copyPair(p, c)
		}
		if err == nil {
			say("copied %s_%s to %s_%s (%s), read back the same", c.base, from, c.base, to, human(c.from.size))
			continue
		}
		say("stopped: %v", err)
		if i == 0 && !partly {
			say("nothing written")
		} else {
			if partly {
				say("%s_%s is partly written", c.base, to)
			}
			say("%d of %d copied: slot %s's firmware is part slot %s's now; do not start slot %s before phone-abcopy --write has copied the rest", i, len(differ), to, from, to)
		}
		return 1
	}
	say("slot %s's firmware is slot %s's: %d copied, %d the same already", to, from, len(differ), len(pairs)-len(differ))
	return 0
}

// scan: the partitions by their GPT name, and the slot whose root
// dm-verity has open (the A/B layout's initramfs opens root_a or root_b).
func scan(p Paths) (map[string][]part, string, error) {
	ents, err := os.ReadDir(p.Sys)
	if err != nil {
		return nil, "", err
	}
	parts, verity := map[string][]part{}, ""
	for _, e := range ents {
		dir := filepath.Join(p.Sys, e.Name())
		if raw, err := os.ReadFile(filepath.Join(dir, "dm", "name")); err == nil {
			if n := strings.TrimSpace(string(raw)); n == "root_a" || n == "root_b" {
				verity = n[len(n)-1:]
			}
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, "uevent"))
		if err != nil {
			continue
		}
		name := ""
		for _, l := range strings.Split(string(raw), "\n") {
			if v, ok := strings.CutPrefix(l, "PARTNAME="); ok {
				name = v
			}
		}
		if name == "" || (p.Disk != "" && diskOf(dir) != p.Disk) {
			continue
		}
		raw, _ = os.ReadFile(filepath.Join(dir, "size"))
		sectors, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil {
			return nil, "", fmt.Errorf("%s (%s): no size in sysfs", e.Name(), name)
		}
		parts[name] = append(parts[name], part{dev: e.Name(), size: sectors * 512})
	}
	return parts, verity, nil
}

func diskOf(dir string) string {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return ""
	}
	return filepath.Base(filepath.Dir(real))
}

// plan: the firmware pairs from one slot to the other, by name, and what
// it leaves alone; an error for a pair whose two sizes differ or a name
// two partitions have.
func plan(parts map[string][]part, from, to string) ([]pair, []string, error) {
	var names []string
	for n := range parts {
		names = append(names, n)
	}
	sort.Strings(names)
	var pairs []pair
	var kept, never, lone, bad []string
	for _, n := range names {
		base, ok := strings.CutSuffix(n, "_"+from)
		if !ok {
			continue
		}
		other, ok := parts[base+"_"+to]
		switch {
		case own(base):
			never = append(never, base)
			continue
		case !ok:
			lone = append(lone, n)
			continue
		case len(parts[n]) > 1 || len(other) > 1:
			bad = append(bad, fmt.Sprintf("more than one partition is named %s_a or %s_b", base, base))
			continue
		}
		if contains(system, base) {
			kept = append(kept, base)
			continue
		}
		if parts[n][0].size != other[0].size {
			bad = append(bad, fmt.Sprintf("%s is %d bytes and %s %d", n, parts[n][0].size, base+"_"+to, other[0].size))
			continue
		}
		pairs = append(pairs, pair{base: base, from: parts[n][0], to: other[0]})
	}
	if len(bad) > 0 {
		return nil, nil, errors.New(strings.Join(bad, "; "))
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].base < pairs[j].base })
	var notes []string
	if len(kept) > 0 {
		notes = append(notes, "not copied, each slot's system writes them: "+strings.Join(kept, " "))
	}
	if len(never) > 0 {
		notes = append(notes, "never copied, only this phone has them: "+strings.Join(never, " "))
	}
	if len(lone) > 0 {
		notes = append(notes, "no pair, left alone: "+strings.Join(lone, " "))
	}
	return pairs, notes, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// sum: the SHA-256 of a partition, checking that its device is as big as
// sysfs says.
func sum(p Paths, d part) ([32]byte, error) {
	f, err := os.Open(filepath.Join(p.Dev, d.dev))
	if err != nil {
		return [32]byte{}, err
	}
	defer f.Close()
	n, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return [32]byte{}, err
	}
	if n != d.size {
		return [32]byte{}, fmt.Errorf("%s is %d bytes, not the %d sysfs says", f.Name(), n, d.size)
	}
	return hashFrom(f, d.size)
}

func hashFrom(f *os.File, size int64) ([32]byte, error) {
	var s [32]byte
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return s, err
	}
	h := sha256.New()
	n, err := io.CopyBuffer(h, io.LimitReader(f, size), make([]byte, 1<<20))
	if err == nil && n != size {
		err = fmt.Errorf("%d of %d bytes", n, size)
	}
	if err != nil {
		return s, fmt.Errorf("reading %s: %v", f.Name(), err)
	}
	copy(s[:], h.Sum(nil))
	return s, nil
}

// writable: an error when a partition to be written is read-only, or,
// opening them (--write), one the kernel will not let it write; so that a
// write-protected LUN stops it before the first pair, not midway.
func writable(p Paths, differ []pair, to string, open bool) error {
	for _, c := range differ {
		if raw, err := os.ReadFile(filepath.Join(p.Sys, c.to.dev, "ro")); err == nil && strings.TrimSpace(string(raw)) != "0" {
			return fmt.Errorf("%s (%s_%s) is read-only", c.to.dev, c.base, to)
		}
		if !open {
			continue
		}
		f, err := os.OpenFile(filepath.Join(p.Dev, c.to.dev), os.O_RDWR|os.O_EXCL, 0)
		if err != nil {
			return fmt.Errorf("%s_%s: %v", c.base, to, err)
		}
		f.Close()
	}
	return nil
}

// copyPair writes one pair's partition over the other's and reads it back
// from the device; true once it has begun writing. O_EXCL: the kernel
// refuses a block device mounted or held by another.
func copyPair(p Paths, c pair) (bool, error) {
	src, err := os.Open(filepath.Join(p.Dev, c.from.dev))
	if err != nil {
		return false, err
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(p.Dev, c.to.dev), os.O_RDWR|os.O_EXCL, 0)
	if err != nil {
		return false, err
	}
	defer dst.Close()
	h := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(dst, h), io.LimitReader(src, c.from.size), make([]byte, 1<<20))
	if err == nil && n != c.from.size {
		err = fmt.Errorf("%d of %d bytes", n, c.from.size)
	}
	if err != nil {
		return true, fmt.Errorf("copying %s to %s: %v", src.Name(), dst.Name(), err)
	}
	var got [32]byte
	copy(got[:], h.Sum(nil))
	if got != c.sum {
		return true, fmt.Errorf("%s changed while it was read", src.Name())
	}
	if err := dst.Sync(); err != nil {
		return true, fmt.Errorf("%s: %v", dst.Name(), err)
	}
	dropCache(dst)
	if beforeReadBack != nil {
		beforeReadBack(dst.Name())
	}
	back, err := hashFrom(dst, c.to.size)
	if err != nil {
		return true, err
	}
	if back != c.sum {
		return true, fmt.Errorf("%s read back is not what was written", dst.Name())
	}
	return true, dst.Close()
}

type slots struct{ run, next, state string }

// readSlots asks phone-abslot (the board's BSP) which slot runs, which
// boots next and whether the one running is marked successful.
func readSlots(p Paths) (slots, error) {
	var s slots
	out, err := exec.Command(p.Abslot, "slots").Output()
	if err != nil {
		return s, fmt.Errorf("%s slots: %v", p.Abslot, cmdErr(err))
	}
	for _, l := range strings.Split(string(out), "\n") {
		switch k, v, _ := strings.Cut(l, "="); k {
		case "slot":
			s.next = v
		case "booted":
			s.run = v
		}
	}
	if s.run != "a" && s.run != "b" {
		return s, fmt.Errorf("%s slots does not say which slot runs: %q", p.Abslot, out)
	}
	out, err = exec.Command(p.Abslot, "get-state", s.run).Output()
	if err != nil {
		return s, fmt.Errorf("%s get-state %s: %v", p.Abslot, s.run, cmdErr(err))
	}
	s.state = strings.TrimSpace(string(out))
	return s, nil
}

// ready: nil when a pair may be written now, asking phone-abslot again.
func ready(p Paths, verity string) error {
	s, err := readSlots(p)
	if err != nil {
		return err
	}
	if why := refusal(p, s, verity); why != "" {
		return errors.New(why)
	}
	return nil
}

func cmdErr(err error) string {
	var e *exec.ExitError
	if errors.As(err, &e) && len(e.Stderr) > 0 {
		return strings.TrimSpace(string(e.Stderr))
	}
	return err.Error()
}

// refusal: why --write must not go ahead now, "" when it may.
func refusal(p Paths, s slots, verity string) string {
	switch {
	case verity != "" && verity != s.run:
		return fmt.Sprintf("slot %s's system runs (root_%s), but the bootloader names slot %s: an update waits for a restart", verity, verity, s.run)
	case s.next != s.run:
		return fmt.Sprintf("slot %s boots next, not slot %s, which runs: restart first", s.next, s.run)
	case s.state != "good":
		return fmt.Sprintf("slot %s is not marked successful (%s): the bootloader may still fall back to the other slot", s.run, s.state)
	}
	path := filepath.Join(p.State, "shell", "update-installing.json")
	if raw, err := os.ReadFile(path); err == nil {
		var rec struct {
			Boot string `json:"boot"`
		}
		boot, _ := os.ReadFile(p.BootID)
		if json.Unmarshal(raw, &rec) != nil || rec.Boot == strings.TrimSpace(string(boot)) {
			return "the Shell has a system update under way (" + path + ")"
		}
	}
	// Without RAUC's service running (busctl fails) nothing installs.
	out, err := exec.Command(p.Busctl, "--system", "--auto-start=no", "get-property",
		"de.pengutronix.rauc", "/", "de.pengutronix.rauc.Installer", "Operation").Output()
	if err == nil && !strings.Contains(string(out), `"idle"`) {
		return "RAUC is installing a system update (Operation " + strings.TrimSpace(string(out)) + ")"
	}
	return ""
}

func human(n int64) string {
	v, unit := float64(n)/(1<<10), " KiB"
	if n >= 1<<20 {
		v, unit = float64(n)/(1<<20), " MiB"
	}
	return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0") + unit
}
