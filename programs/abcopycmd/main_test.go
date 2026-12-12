package abcopycmd

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The OnePlus 6T's partitions as report 016 read them (gaps/in/016's
// ab-console.txt: /proc/partitions and each PARTNAME): the kernel's name,
// the GPT's, KiB. The pairs span four of its six UFS LUNs; xbl_a and xbl_b
// are on two.
const fajita = `
sda1 ssd 8
sda2 persist 32768
sda3 misc 1024
sda4 param 1024
sda5 keystore 512
sda6 frp 512
sda7 op2 262144
sda8 oem_dycnvbk 10240
sda9 oem_stanvbk 10240
sda10 reserve1 8096
sda11 reserve2 16192
sda12 config 512
sda13 system_a 2928640
sda14 system_b 2928640
sda15 odm_a 102400
sda16 odm_b 102400
sda17 userdata 115344108
sdb1 xbl_a 3584
sdb2 xbl_config_a 128
sdc1 xbl_b 3584
sdc2 xbl_config_b 128
sdd1 ALIGN_TO_128K_1 104
sdd2 cdt 128
sdd3 ddr 1024
sde1 aop_a 512
sde2 tz_a 2048
sde3 hyp_a 512
sde4 modem_a 122880
sde5 bluetooth_a 1024
sde6 mdtpsecapp_a 4096
sde7 mdtp_a 32768
sde8 abl_a 8192
sde9 dsp_a 32768
sde10 keymaster_a 512
sde11 boot_a 65536
sde12 cmnlib_a 512
sde13 cmnlib64_a 512
sde14 devcfg_a 128
sde15 qupfw_a 64
sde16 vendor_a 1048576
sde17 vbmeta_a 64
sde18 dtbo_a 8192
sde19 storsec_a 128
sde20 LOGO_a 16384
sde21 fw_4j1ed_a 2048
sde22 fw_4u1ea_a 2048
sde23 fw_ufs3_a 2048
sde24 fw_ufs4_a 2048
sde25 fw_ufs5_a 2048
sde26 fw_ufs6_a 2048
sde27 fw_ufs7_a 2048
sde28 fw_ufs8_a 2048
sde29 aop_b 512
sde30 tz_b 2048
sde31 hyp_b 512
sde32 modem_b 122880
sde33 bluetooth_b 1024
sde34 mdtpsecapp_b 4096
sde35 mdtp_b 32768
sde36 abl_b 8192
sde37 dsp_b 32768
sde38 keymaster_b 512
sde39 boot_b 65536
sde40 cmnlib_b 512
sde41 cmnlib64_b 512
sde42 devcfg_b 128
sde43 qupfw_b 64
sde44 vendor_b 1048576
sde45 vbmeta_b 64
sde46 dtbo_b 8192
sde47 storsec_b 128
sde48 LOGO_b 16384
sde49 fw_4j1ed_b 2048
sde50 fw_4u1ea_b 2048
sde51 fw_ufs3_b 2048
sde52 fw_ufs4_b 2048
sde53 fw_ufs5_b 2048
sde54 fw_ufs6_b 2048
sde55 fw_ufs7_b 2048
sde56 fw_ufs8_b 2048
sde57 minidump 102400
sde58 aging 65536
sde59 op1 102400
sde60 sec 16
sde61 devinfo 4
sde62 dip 1024
sde63 apdp 256
sde64 msadp 256
sde65 spunvm 8192
sde66 splash 33424
sde67 limits 4
sde68 toolsfv 1024
sde69 logfs 8192
sde70 sti 2048
sde71 logdump 65536
sde72 ImageFv 2048
sdf1 ALIGN_TO_128K_2 104
sdf2 modemst1 2048
sdf3 modemst2 2048
sdf4 fsg 2048
sdf5 fsc 128
`

// The pairs the 6T's slots should agree on: every pair but the system's five.
var firmware = []string{"LOGO", "abl", "aop", "bluetooth", "cmnlib", "cmnlib64", "devcfg", "dsp", "fw_4j1ed", "fw_4u1ea",
	"fw_ufs3", "fw_ufs4", "fw_ufs5", "fw_ufs6", "fw_ufs7", "fw_ufs8", "hyp", "keymaster", "mdtp", "mdtpsecapp", "modem",
	"odm", "qupfw", "storsec", "tz", "xbl", "xbl_config"}

// alike: the pairs whose two slots start out the same.
var alike = map[string]bool{"aop": true, "cmnlib": true, "fw_ufs5": true, "qupfw": true, "xbl_config": true}

type phone struct {
	t     *testing.T
	p     Paths
	dir   string
	devOf map[string]string
}

// newPhone: the 6T's partitions in a fake sysfs, each partition of a pair
// a file under dev (a 128th of its size, at most 256 KiB, so the two stay
// equal), slot a running, marked successful, booting next, RAUC idle.
func newPhone(t *testing.T) *phone {
	d := t.TempDir()
	ph := &phone{t: t, dir: d, devOf: map[string]string{}, p: Paths{Sys: filepath.Join(d, "sys"), Dev: filepath.Join(d, "dev"),
		State: filepath.Join(d, "state"), BootID: filepath.Join(d, "boot_id"), Abslot: filepath.Join(d, "bin", "phone-abslot"),
		Busctl: filepath.Join(d, "bin", "busctl")}}
	for _, dir := range []string{ph.p.Sys, ph.p.Dev, ph.p.State, filepath.Dir(ph.p.Abslot)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ph.write(ph.p.BootID, "boot-2\n")
	for _, l := range strings.Split(strings.TrimSpace(fajita), "\n") {
		f := strings.Fields(l)
		kib, _ := strconv.ParseInt(f[2], 10, 64)
		ph.add(f[0], f[1], kib)
	}
	for _, disk := range []string{"sda", "sdb", "sdc", "sdd", "sde", "sdf"} {
		ph.write(filepath.Join(ph.p.Sys, disk, "uevent"), "DEVNAME="+disk+"\nDEVTYPE=disk\n")
	}
	ph.write(ph.p.Abslot, `#!/bin/sh
. "${0%/*}/slots.env"
case $1 in
slots) printf 'slot=%s\ngood=%s\ntries=0\nbooted=%s\n' "$NEXT" "$RUN" "$RUN" ;;
get-state) eval echo "\$STATE_$2" ;;
*) exit 2 ;;
esac
`)
	ph.write(ph.p.Busctl, `#!/bin/sh
here=${0%/*}
n=$(($(cat "$here/busctl.n" 2>/dev/null || echo 0) + 1))
echo "$n" > "$here/busctl.n"
if [ -f "$here/installing-from" ] && [ "$n" -ge "$(cat "$here/installing-from")" ]; then
	echo 's "installing"'
else
	echo 's "idle"'
fi
`)
	for _, f := range []string{ph.p.Abslot, ph.p.Busctl} {
		if err := os.Chmod(f, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ph.slots("a", "a", "good", "bad")
	return ph
}

func (ph *phone) write(path, s string) {
	ph.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		ph.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		ph.t.Fatal(err)
	}
}

// add puts a partition in sysfs, and one of a pair under dev.
func (ph *phone) add(dev, name string, kib int64) {
	size := kib * 2 * 512
	base, slot := name, ""
	if b, ok := strings.CutSuffix(name, "_a"); ok {
		base, slot = b, "a"
	} else if b, ok := strings.CutSuffix(name, "_b"); ok {
		base, slot = b, "b"
	}
	if slot != "" {
		size = min(kib*8, 256<<10)
		content := make([]byte, size)
		seed := base
		if slot == "b" && !alike[base] {
			seed += "_b"
		}
		var h int64
		for _, c := range seed {
			h = h*31 + int64(c)
		}
		rand.New(rand.NewSource(h)).Read(content)
		ph.write(filepath.Join(ph.p.Dev, dev), string(content))
	}
	ph.devOf[name] = dev
	ph.write(filepath.Join(ph.p.Sys, dev, "uevent"), fmt.Sprintf("DEVNAME=%s\nDEVTYPE=partition\nPARTNAME=%s\n", dev, name))
	ph.write(filepath.Join(ph.p.Sys, dev, "size"), fmt.Sprintf("%d\n", size/512))
	ph.write(filepath.Join(ph.p.Sys, dev, "ro"), "0\n")
}

// slots: what phone-abslot says: the slot booting next, the one running,
// each one's state.
func (ph *phone) slots(next, run, a, b string) {
	ph.write(filepath.Join(filepath.Dir(ph.p.Abslot), "slots.env"), fmt.Sprintf("NEXT=%s RUN=%s STATE_a=%s STATE_b=%s\n", next, run, a, b))
}

func (ph *phone) read(name string) []byte {
	ph.t.Helper()
	raw, err := os.ReadFile(filepath.Join(ph.p.Dev, ph.devOf[name]))
	if err != nil {
		ph.t.Fatal(err)
	}
	return raw
}

// disk: every device file's hash by its partition's name.
func (ph *phone) disk() map[string][32]byte {
	out := map[string][32]byte{}
	for name, dev := range ph.devOf {
		if raw, err := os.ReadFile(filepath.Join(ph.p.Dev, dev)); err == nil {
			out[name] = sha256.Sum256(raw)
		}
	}
	return out
}

func (ph *phone) run(want int, args ...string) string {
	ph.t.Helper()
	var out bytes.Buffer
	if got := run(args, &out, ph.p); got != want {
		ph.t.Fatalf("phone-abcopy %v: exit %d, want %d\n%s", args, got, want, out.String())
	}
	return out.String()
}

// listed: the pairs a run lists, by name.
func listed(out string) []string {
	var names []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "  ") {
			names = append(names, strings.Fields(l)[0])
		}
	}
	return names
}

// row: a pair's line in a run's list, its fields one space apart.
func row(out, base string) string {
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); strings.HasPrefix(l, "  ") && f[0] == base {
			return strings.Join(f, " ")
		}
	}
	return ""
}

func TestDryRunListsTheFirmwarePairs(t *testing.T) {
	ph := newPhone(t)
	before := ph.disk()
	out := ph.run(0)
	if got := listed(out); strings.Join(got, " ") != strings.Join(firmware, " ") {
		t.Fatalf("pairs listed:\n%v\nwant\n%v\n%s", got, firmware, out)
	}
	for base, want := range map[string]string{
		"xbl":   "xbl 28 KiB sdb1 to sdc1 differs",
		"modem": "modem 256 KiB sde4 to sde32 differs",
		"aop":   "aop 4 KiB sde1 to sde29 the same",
		"qupfw": "qupfw 0.5 KiB sde15 to sde43 the same",
	} {
		if got := row(out, base); got != want {
			t.Fatalf("%s: %q, want %q\n%s", base, got, want, out)
		}
	}
	for _, want := range []string{
		"phone-abcopy: slot a runs; its firmware goes to slot b\n",
		"not copied, each slot's system writes them: boot dtbo system vbmeta vendor\n",
		"a dry run, nothing written: 22 of 27 differ (1.4 MiB); phone-abcopy --write copies them\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in\n%s", want, out)
		}
	}
	for _, own := range []string{"persist", "modemst", "fsg", "fsc", "userdata", "never copied"} {
		if strings.Contains(out, own) {
			t.Fatalf("%q in\n%s", own, out)
		}
	}
	if after := ph.disk(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatal("a dry run changed a partition")
	}
}

func TestWriteCopiesTheDifferingPairs(t *testing.T) {
	ph := newPhone(t)
	before := ph.disk()
	out := ph.run(0, "--write")
	for _, want := range []string{
		"phone-abcopy: copied xbl_a to xbl_b (28 KiB), read back the same\n",
		"phone-abcopy: copied modem_a to modem_b (256 KiB), read back the same\n",
		"phone-abcopy: copied odm_a to odm_b (256 KiB), read back the same\n",
		"phone-abcopy: slot b's firmware is slot a's: 22 copied, 5 the same already\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "copied aop_a") {
		t.Fatalf("a pair already the same was written:\n%s", out)
	}
	after := ph.disk()
	for name, sum := range before {
		base, isB := strings.CutSuffix(name, "_b")
		switch {
		case isB && contains(firmware, base):
			if !bytes.Equal(ph.read(name), ph.read(base+"_a")) {
				t.Errorf("%s is not %s_a", name, base)
			}
		case after[name] != sum:
			t.Errorf("%s changed", name)
		}
	}
	if !strings.Contains(ph.run(0), "0 of 27 differ") {
		t.Fatal("a dry run after the copy finds pairs that differ")
	}
	again := ph.disk()
	if out := ph.run(0, "--write"); !strings.Contains(out, ": 0 copied, 27 the same already") || strings.Contains(out, "copied xbl") {
		t.Fatalf("a second write:\n%s", out)
	}
	if fmt.Sprint(ph.disk()) != fmt.Sprint(again) {
		t.Fatal("a second write changed a partition")
	}
}

// In the A/B layout slot b's root is open: b's firmware goes to a.
func TestSlotBRunningCopiesToA(t *testing.T) {
	ph := newPhone(t)
	ph.write(filepath.Join(ph.p.Sys, "dm-0", "dm", "name"), "root_b\n")
	ph.slots("b", "b", "bad", "good")
	before := ph.disk()
	out := ph.run(0, "--write")
	if !strings.Contains(out, "slot b runs; its firmware goes to slot a\n") || !strings.Contains(out, "copied tz_b to tz_a") {
		t.Fatalf("%s", out)
	}
	for _, base := range firmware {
		if !bytes.Equal(ph.read(base+"_a"), ph.read(base+"_b")) {
			t.Errorf("%s_a is not %s_b", base, base)
		}
		if ph.disk()[base+"_b"] != before[base+"_b"] {
			t.Errorf("%s_b changed", base)
		}
	}
	for _, base := range system {
		if ph.disk()[base+"_a"] != before[base+"_a"] {
			t.Errorf("%s_a changed", base)
		}
	}
}

func TestRefusesWritingNothing(t *testing.T) {
	for _, c := range []struct {
		name, want string
		set        func(ph *phone)
	}{
		{"the other slot boots next", "refused, nothing written: slot b boots next, not slot a, which runs: restart first",
			func(ph *phone) { ph.slots("b", "a", "good", "bad") }},
		{"the slot running not marked successful", "slot a is not marked successful (bad)",
			func(ph *phone) { ph.slots("a", "a", "bad", "good") }},
		{"the bootloader names another slot than the root open", "slot b's system runs (root_b), but the bootloader names slot a",
			func(ph *phone) { ph.write(filepath.Join(ph.p.Sys, "dm-0", "dm", "name"), "root_b\n") }},
		{"the Shell installing in this boot", "the Shell has a system update under way",
			func(ph *phone) {
				ph.write(filepath.Join(ph.p.State, "shell", "update-installing.json"), `{"version":"0.2","slot":"b","boot":"boot-2"}`)
			}},
		{"the Shell's record unreadable", "the Shell has a system update under way",
			func(ph *phone) { ph.write(filepath.Join(ph.p.State, "shell", "update-installing.json"), `{"vers`) }},
		{"RAUC installing", `RAUC is installing a system update (Operation s "installing")`,
			func(ph *phone) { ph.write(filepath.Join(ph.dir, "bin", "installing-from"), "1") }},
		{"a pair's sizes differ", "tz_a is 16384 bytes and tz_b 32768; nothing written",
			func(ph *phone) { ph.add("sde30", "tz_b", 4096) }},
		{"a device not the size sysfs says", "sde10 is 4096 bytes, not the 131072 sysfs says; nothing written",
			func(ph *phone) {
				ph.write(filepath.Join(ph.p.Sys, ph.devOf["keymaster_b"], "size"), "256\n")
				ph.write(filepath.Join(ph.p.Sys, ph.devOf["keymaster_a"], "size"), "256\n")
			}},
		{"two partitions of one name", "more than one partition is named abl_a or abl_b; nothing written",
			func(ph *phone) { ph.add("sdf9", "abl_b", 8192) }},
		{"a partition to write read-only (the last but one)", "sdc1 (xbl_b) is read-only",
			func(ph *phone) { ph.write(filepath.Join(ph.p.Sys, "sdc1", "ro"), "1\n") }},
		{"no phone-abslot", "phone-abslot slots:",
			func(ph *phone) { ph.p.Abslot = filepath.Join(ph.dir, "none", "phone-abslot") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			ph := newPhone(t)
			c.set(ph)
			before := ph.disk()
			if out := ph.run(1, "--write"); !strings.Contains(out, c.want) || strings.Contains(out, "copied ") {
				t.Fatalf("no %q in\n%s", c.want, out)
			}
			if fmt.Sprint(ph.disk()) != fmt.Sprint(before) {
				t.Fatal("a partition changed")
			}
			if out := ph.run(1); !strings.Contains(out, c.want) && !strings.Contains(out, "--write would refuse now: ") {
				t.Fatalf("the dry run does not refuse:\n%s", out)
			}
		})
	}
}

// --write opens every partition it is to write before the first: one the
// kernel will not open stops it with nothing written.
func TestRefusesWhenAPartitionWillNotOpen(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root opens a file whatever its mode")
	}
	ph := newPhone(t)
	if err := os.Chmod(filepath.Join(ph.p.Dev, "sdc1"), 0o444); err != nil {
		t.Fatal(err)
	}
	before := ph.disk()
	if out := ph.run(1, "--write"); !strings.Contains(out, "refused, nothing written: xbl_b: open ") || strings.Contains(out, "copied ") {
		t.Fatalf("%s", out)
	}
	if fmt.Sprint(ph.disk()) != fmt.Sprint(before) {
		t.Fatal("a partition changed")
	}
	ph.run(0)
}

func TestGoesAheadWithoutAnUpdateUnderWay(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(ph *phone)
	}{
		{"the Shell's record of an earlier boot", func(ph *phone) {
			ph.write(filepath.Join(ph.p.State, "shell", "update-installing.json"), `{"version":"0.2","slot":"b","boot":"boot-1"}`)
		}},
		{"no RAUC service", func(ph *phone) {
			ph.write(ph.p.Busctl, "#!/bin/sh\necho 'Failed to get property Operation: The name is not activatable' >&2\nexit 1\n")
		}},
		{"no busctl", func(ph *phone) { ph.p.Busctl = filepath.Join(ph.dir, "none", "busctl") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			ph := newPhone(t)
			c.set(ph)
			if out := ph.run(0, "--write"); !strings.Contains(out, ": 22 copied, 5 the same already") {
				t.Fatalf("%s", out)
			}
		})
	}
}

// Whatever their names, what only this phone has is never written.
func TestNeverCopiesThePhonesOwn(t *testing.T) {
	ph := newPhone(t)
	for i, n := range []string{"persist", "modemst1", "modemst2", "fsg", "fsc"} {
		ph.add(fmt.Sprintf("sdg%d", 2*i+1), n+"_a", 64)
		ph.add(fmt.Sprintf("sdg%d", 2*i+2), n+"_b", 64)
	}
	before := ph.disk()
	out := ph.run(0, "--write")
	if !strings.Contains(out, "never copied, only this phone has them: fsc fsg modemst1 modemst2 persist\n") {
		t.Fatalf("%s", out)
	}
	if got := listed(out); strings.Join(got, " ") != strings.Join(firmware, " ") {
		t.Fatalf("pairs listed: %v", got)
	}
	for _, n := range []string{"persist", "modemst1", "modemst2", "fsg", "fsc"} {
		if ph.disk()[n+"_b"] != before[n+"_b"] || ph.disk()[n+"_a"] != before[n+"_a"] {
			t.Errorf("%s changed", n)
		}
	}
}

// An update starting while it copies: it stops before the next pair, the
// pairs copied whole, the rest as they were.
func TestStopsWhenAnUpdateStartsMidway(t *testing.T) {
	ph := newPhone(t)
	// The first question is before any pair, then one before each.
	ph.write(filepath.Join(ph.dir, "bin", "installing-from"), "4")
	before := ph.disk()
	out := ph.run(1, "--write")
	var copied []string
	for _, base := range firmware {
		if !alike[base] && strings.Contains(out, "copied "+base+"_a to ") {
			copied = append(copied, base)
		}
	}
	if len(copied) != 2 || !strings.Contains(out, "stopped: RAUC is installing a system update") ||
		!strings.Contains(out, "2 of 22 copied: slot b's firmware is part slot a's now; do not start slot b before phone-abcopy --write has copied the rest") {
		t.Fatalf("%v\n%s", copied, out)
	}
	for _, base := range firmware {
		same := bytes.Equal(ph.read(base+"_a"), ph.read(base+"_b"))
		if want := alike[base] || contains(copied, base); same != want {
			t.Errorf("%s: the same %v, want %v", base, same, want)
		}
		if !contains(copied, base) && ph.disk()[base+"_b"] != before[base+"_b"] {
			t.Errorf("%s_b changed", base)
		}
	}
}

func TestReadBackNotWhatWasWritten(t *testing.T) {
	ph := newPhone(t)
	beforeReadBack = func(path string) {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		raw[100] ^= 1
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { beforeReadBack = nil }()
	out := ph.run(1, "--write")
	if !strings.Contains(out, "stopped: "+filepath.Join(ph.p.Dev, ph.devOf["LOGO_b"])+" read back is not what was written\n") ||
		!strings.Contains(out, "LOGO_b is partly written\n") || !strings.Contains(out, "0 of 22 copied: ") {
		t.Fatalf("%s", out)
	}
}

func TestUsage(t *testing.T) {
	ph := newPhone(t)
	for _, args := range [][]string{{"write"}, {"--frob"}, {"--write", "a"}} {
		if out := ph.run(2, args...); !strings.Contains(out, "phone-abcopy: [--write]") {
			t.Fatalf("%v: %s", args, out)
		}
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
	if !regexp.MustCompile(`for b in [^;]* phone-abcopy[ ;]`).MatchString(read("scripts/stage.sh")) {
		t.Error("stage.sh does not link phone-abcopy to kario-system")
	}
	if !regexp.MustCompile(`"phone-abcopy": +abcopycmd\.Main,`).MatchString(read("cmd/kario-system/main.go")) {
		t.Error("kario-system does not run phone-abcopy")
	}
}

func TestHuman(t *testing.T) {
	var got []string
	for _, n := range []int64{512, 64 << 10, 3584 << 10, 120 << 20, 1460224} {
		got = append(got, human(n))
	}
	if strings.Join(got, ", ") != "0.5 KiB, 64 KiB, 3.5 MiB, 120 MiB, 1.4 MiB" {
		t.Fatal(got)
	}
}
