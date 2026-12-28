package cryptbench

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
)

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseMountinfo(t *testing.T) {
	ms, err := ParseMountinfo(`22 1 254:2 / / rw,relatime shared:1 - ext4 /dev/vda2 rw
36 22 254:3 / /var/lib/phone rw,nosuid,nodev,noatime shared:5 master:2 - ext4 /dev/vda3 rw,inlinecrypt
37 22 254:3 /apps /mnt/with\040space rw - ext4 /dev/vda3 rw,inlinecrypt
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 3 {
		t.Fatalf("%d mounts", len(ms))
	}
	m := ms[1]
	if m.Major != 254 || m.Minor != 3 || m.Point != "/var/lib/phone" || m.FSType != "ext4" || m.Source != "/dev/vda3" ||
		!slices.Equal(m.Opts, []string{"rw", "nosuid", "nodev", "noatime"}) || !m.Inline() || ms[0].Inline() {
		t.Errorf("%+v", m)
	}
	if ms[2].Point != "/mnt/with space" {
		t.Errorf("%q", ms[2].Point)
	}
	for _, c := range []struct {
		maj, min uint32
		path     string
		want     string
	}{
		{254, 2, "/usr/bin", "/"},
		{254, 3, "/var/lib/phone/cryptbench", "/var/lib/phone"},
		{254, 3, "/var/lib/phone", "/var/lib/phone"},
		{254, 3, "/mnt/with space/x", "/mnt/with space"},
		{254, 3, "/var/lib/phonex", ""},
		{8, 1, "/", ""},
	} {
		got, ok := MountOf(ms, c.maj, c.min, c.path)
		if !ok && c.want != "" || ok && got.Point != c.want {
			t.Errorf("MountOf(%d:%d, %s) = %q %v, want %q", c.maj, c.min, c.path, got.Point, ok, c.want)
		}
	}
	for _, bad := range []string{"22 1 254:2 / / rw", "22 1 x / / rw - ext4 /dev/vda2 rw"} {
		if _, err := ParseMountinfo(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// sysfs makes a block device under root: a disk, or a partition of
// parent, with its major:minor link and, for a disk, /sys/block's.
func sysfs(t *testing.T, root, name, parent string, maj, min uint32, partname string, sectors int64) {
	t.Helper()
	dir := filepath.Join(root, "sys", "devices", "platform", "soc", name)
	if parent != "" {
		dir = filepath.Join(root, "sys", "devices", "platform", "soc", parent, name)
		write(t, filepath.Join(dir, "partition"), "1\n")
	}
	write(t, filepath.Join(dir, "uevent"), fmt.Sprintf("MAJOR=%d\nMINOR=%d\nDEVNAME=%s\nDEVTYPE=disk\nPARTNAME=%s\n", maj, min, name, partname))
	write(t, filepath.Join(dir, "size"), fmt.Sprintln(sectors))
	link := filepath.Join(root, "sys", "dev", "block", fmt.Sprintf("%d:%d", maj, min))
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if parent == "" {
		os.MkdirAll(filepath.Join(root, "sys", "block"), 0o755)
		if err := os.Symlink(dir, filepath.Join(root, "sys", "block", name)); err != nil {
			t.Fatal(err)
		}
	}
}

// engine gives disk an inline encryption engine.
func engine(t *testing.T, root, disk, xts string, dunBits, slots int) {
	dir := filepath.Join(root, "sys", "block", disk, "queue", "crypto")
	write(t, filepath.Join(dir, "max_dun_bits"), fmt.Sprintln(dunBits))
	write(t, filepath.Join(dir, "num_keyslots"), fmt.Sprintln(slots))
	write(t, filepath.Join(dir, "modes", "AES-256-XTS"), xts+"\n")
	write(t, filepath.Join(dir, "modes", "AES-128-CBC-ESSIV"), "0x1000\n")
}

func TestBlockAndDiskCrypto(t *testing.T) {
	root := t.TempDir()
	sysfs(t, root, "sda", "", 8, 0, "", 1<<30)
	sysfs(t, root, "sda5", "sda", 8, 5, "metadata", 32768)
	sysfs(t, root, "loop0", "", 7, 0, "", 131072)
	engine(t, root, "sda", "0x1000", 64, 64)

	b, err := BlockOf(root, 8, 5)
	if err != nil || b != (Block{Name: "sda5", Disk: "sda", PartName: "metadata", Sectors: 32768}) {
		t.Errorf("BlockOf(8:5) = %+v, %v", b, err)
	}
	if b, err := BlockOf(root, 7, 0); err != nil || b.Name != "loop0" || b.Disk != "loop0" || b.PartName != "" {
		t.Errorf("BlockOf(7:0) = %+v, %v", b, err)
	}
	if _, err := BlockOf(root, 9, 9); err == nil {
		t.Error("BlockOf(9:9): no error")
	}

	c, err := ReadDiskCrypto(root, "sda")
	if err != nil {
		t.Fatal(err)
	}
	if !c.Has || c.MaxDunBits != 64 || c.Keyslots != 64 || c.Modes["AES-256-XTS"] != 0x1000 {
		t.Errorf("%+v", c)
	}
	if want := "sda: modes AES-128-CBC-ESSIV 0x1000, AES-256-XTS 0x1000, max_dun_bits 64, num_keyslots 64"; c.String() != want {
		t.Errorf("%s, want %s", c, want)
	}
	for _, s := range []struct {
		mode    string
		du      uint64
		dunBits int
		want    bool
	}{
		{ContentsMode, DataUnit, 64, true},
		{ContentsMode, DataUnit, 32, true},
		{ContentsMode, 512, 64, false},
		{"AES-256-HCTR2", DataUnit, 64, false},
	} {
		if got := c.Supports(s.mode, s.du, s.dunBits); got != s.want {
			t.Errorf("Supports(%s, %d, %d) = %v", s.mode, s.du, s.dunBits, got)
		}
	}
	c.MaxDunBits = 32
	if c.Supports(ContentsMode, DataUnit, 64) || !c.Supports(ContentsMode, DataUnit, 32) {
		t.Error("32 DUN bits take IV_INO_LBLK_32 only")
	}
	c.Keyslots = 0
	if c.Supports(ContentsMode, DataUnit, 32) {
		t.Error("no keyslot, no engine")
	}

	if c, err := ReadDiskCrypto(root, "loop0"); err != nil || c.Has || c.Supports(ContentsMode, DataUnit, 64) {
		t.Errorf("loop0: %+v, %v", c, err)
	}
	write(t, filepath.Join(root, "sys", "block", "loop0", "queue", "crypto", "max_dun_bits"), "x\n")
	if _, err := ReadDiskCrypto(root, "loop0"); err == nil {
		t.Error("a bad max_dun_bits: no error")
	}
}

func TestFallback(t *testing.T) {
	config := func(t *testing.T, root, text string) {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		io.WriteString(z, text)
		z.Close()
		write(t, filepath.Join(root, "proc", "config.gz"), b.String())
	}
	root := t.TempDir()
	if got, _ := Fallback(root); got != Unknown {
		t.Errorf("nothing to read: %s", got)
	}
	write(t, filepath.Join(root, "proc", "kallsyms"), "ffffffc0 T blk_crypto_init\n")
	if got, where := Fallback(root); got != No || where != "/proc/kallsyms" {
		t.Errorf("kallsyms without it: %s %s", got, where)
	}
	write(t, filepath.Join(root, "proc", "kallsyms"), "ffffffc0 T blk_crypto_init\nffffffc8 T blk_crypto_fallback_bio_prep\n")
	if got, _ := Fallback(root); got != Yes {
		t.Errorf("kallsyms with it: %s", got)
	}
	config(t, root, "CONFIG_BLK_INLINE_ENCRYPTION=y\n# CONFIG_BLK_INLINE_ENCRYPTION_FALLBACK is not set\n")
	if got, where := Fallback(root); got != No || where != "/proc/config.gz" {
		t.Errorf("config without it: %s %s", got, where)
	}
	config(t, root, "CONFIG_BLK_INLINE_ENCRYPTION=y\nCONFIG_BLK_INLINE_ENCRYPTION_FALLBACK=y\n")
	if got, _ := Fallback(root); got != Yes {
		t.Errorf("config with it: %s", got)
	}
}

func TestExpected(t *testing.T) {
	ice := DiskCrypto{Disk: "sda", Has: true, Modes: map[string]uint64{ContentsMode: 0x1000}, MaxDunBits: 64, Keyslots: 64}
	narrow := ice
	narrow.MaxDunBits = 32
	none := DiskCrypto{Disk: "loop0"}
	for _, c := range []struct {
		inline   bool
		disk     DiskCrypto
		fallback Tristate
		crypt    string
		want     Path
	}{
		{false, ice, Yes, "iv_ino_lblk_64", PathCPU},
		{true, ice, No, "iv_ino_lblk_64", PathNative},
		{true, narrow, No, "iv_ino_lblk_32", PathNative},
		{true, narrow, No, "iv_ino_lblk_64", PathCPU},
		{true, narrow, Yes, "iv_ino_lblk_64", PathFallback},
		{true, none, Yes, "iv_ino_lblk_64", PathFallback},
		{true, none, No, "iv_ino_lblk_64", PathCPU},
		{true, none, Unknown, "iv_ino_lblk_64", PathUnknown},
	} {
		if got := Expected(c.inline, c.disk, c.fallback, c.crypt); got != c.want {
			t.Errorf("Expected(%v, %s, fallback %s, %s) = %s, want %s", c.inline, c.disk, c.fallback, c.crypt, got, c.want)
		}
	}
}

const (
	cpuLine      = `fscrypt: AES-256-XTS using implementation "xts-aes-ce"`
	namesLine    = `fscrypt: AES-256-CBC-CTS using implementation "cts(cbc(aes-ce))"`
	nativeLine   = `fscrypt: AES-256-XTS using blk-crypto (native)`
	fallbackLine = `fscrypt: AES-256-XTS using blk-crypto-fallback`
)

func TestLoggedAndPathItem(t *testing.T) {
	logged := Logged([]string{"[    3.120000] " + cpuLine, namesLine, "<6>[   40.5] " + fallbackLine, "EXT4-fs (vda3): mounted filesystem"})
	if len(logged) != 2 || logged[PathCPU] != cpuLine || logged[PathFallback] != fallbackLine {
		t.Fatalf("%q", logged)
	}
	for _, c := range []struct {
		want   Path
		logged map[Path]string
		result Result
		what   string
	}{
		{PathCPU, logged, Pass, "x: the contents through cpu"},
		{PathFallback, logged, Pass, "x: the contents through fallback"},
		{PathNative, logged, Fail, "x: the contents through native, but fscrypt logged no use of it"},
		{PathCPU, map[Path]string{}, Skip, "x: the contents through cpu, but the kernel log has no fscrypt line for it (rotated out?)"},
		{PathUnknown, logged, Pass, "x: the contents through fallback"},
		{PathUnknown, map[Path]string{PathCPU: cpuLine}, Skip, "x: the contents through unknown: fscrypt logged no inline path, the fallback could not be read"},
	} {
		it := PathItem("path.x", "x", c.want, c.logged)
		if it.ID != "path.x" || it.Result != c.result || it.What != c.what {
			t.Errorf("want %s: %s %q", c.want, it.Result, it.What)
		}
	}
	if it := PathItem("path.x", "x", PathNative, logged); !slices.Equal(it.Evidence, []string{cpuLine, fallbackLine}) {
		t.Errorf("a FAIL shows what fscrypt did log: %q", it.Evidence)
	}
}

func TestICEDriver(t *testing.T) {
	root := t.TempDir()
	found := "qcom-ice 1d88000.crypto: Found QC Inline Crypto Engine (ICE) v3.2.0"
	raw := "qcom-ice 1d88000.crypto: A supported HWKM is not present. Supporting raw keys only."
	it := ICEDriver([]string{"Booting Linux", found, raw}, root)
	if it.Result != Pass || !slices.Equal(it.Evidence, []string{found, raw}) {
		t.Errorf("found: %+v", it)
	}
	os.MkdirAll(filepath.Join(root, "sys", "bus", "platform", "drivers", "qcom-ice", "1d88000.crypto"), 0o755)
	write(t, filepath.Join(root, "sys", "bus", "platform", "drivers", "qcom-ice", "bind"), "")
	if it := ICEDriver([]string{found}, root); it.Evidence[len(it.Evidence)-1] != "qcom-ice bound: 1d88000.crypto" {
		t.Errorf("bound: %q", it.Evidence)
	}
	for _, bad := range []string{
		"qcom-ice 1d88000.crypto: ICE SCM interface not found",
		"ufshcd-qcom 1d84000.ufshc: Disabling inline encryption support",
		"qcom-ice 1d88000.crypto: Unsupported ICE version: v2.1.44",
		"qcom-ice 1d88000.crypto: Fuses are blown; ICE is unusable!",
	} {
		if it := ICEDriver([]string{found, bad}, root); it.Result != Fail || !slices.Contains(it.Evidence, bad) {
			t.Errorf("%q: %+v", bad, it)
		}
	}
	if it := ICEDriver([]string{"Booting Linux", cpuLine}, t.TempDir()); it.Result != Skip || len(it.Evidence) != 0 {
		t.Errorf("no ICE: %+v", it)
	}
}

func TestICEModes(t *testing.T) {
	ice := DiskCrypto{Disk: "sda", Has: true, Modes: map[string]uint64{ContentsMode: 0x1000}, MaxDunBits: 64, Keyslots: 64}
	if it := ICEModes(ice, "iv_ino_lblk_64", No, "/proc/config.gz"); it.Result != Pass ||
		it.What != "sda's engine takes AES-256-XTS with 4096-byte data units and 64-bit DUNs (iv_ino_lblk_64)" {
		t.Errorf("%+v", it)
	}
	small := ice
	small.Modes = map[string]uint64{ContentsMode: 0x200}
	if it := ICEModes(small, "iv_ino_lblk_64", No, "/proc/config.gz"); it.Result != Fail ||
		!slices.Equal(it.Evidence, []string{"sda: modes AES-256-XTS 0x200, max_dun_bits 64, num_keyslots 64", "the kernel has no blk-crypto-fallback (/proc/config.gz)"}) {
		t.Errorf("%+v", it)
	}
	if it := ICEModes(DiskCrypto{Disk: "vda"}, "iv_ino_lblk_64", Yes, "/proc/kallsyms"); it.Result != Skip ||
		it.What != "vda has no inline encryption engine (no queue/crypto)" {
		t.Errorf("%+v", it)
	}
}

func TestLocked(t *testing.T) {
	nokey := &fs.PathError{Op: "open", Path: "x", Err: syscall.ENOKEY}
	for _, c := range []struct {
		names []string
		err   error
		want  Result
		why   string
	}{
		{[]string{"AbCdEfGh0123456789abcdefghij"}, nokey, Pass, ""},
		{[]string{"seq"}, nil, Fail, "seq is listed in plain"},
		{[]string{"AbCdEfGh0123456789abcdefghij"}, nil, Fail, "did not refuse with ENOKEY"},
		{[]string{"AbCdEfGh0123456789abcdefghij"}, fs.ErrPermission, Fail, "did not refuse with ENOKEY"},
		{nil, nil, Fail, "lists nothing"},
	} {
		it := Locked(c.names, "seq", c.err)
		if it.ID != "crypt.locked" || it.Result != c.want || !strings.Contains(it.What, c.why) {
			t.Errorf("%q %v: %s %q", c.names, c.err, it.Result, it.What)
		}
	}
}

func TestMeasureLine(t *testing.T) {
	for _, c := range []struct {
		m    Measure
		want string
	}{
		{Measure{Where: "data/plain", Path: PathNone, Op: SeqWrite, Bytes: 256 << 20, Secs: 2, CPU: 0.5, Own: 0.25},
			"measure data/plain inlinecrypt=off path=none seq-write 134.2 MB/s 2.00 s cpu 0.50 s own 0.25 s"},
		{Measure{Where: "data/device-class", Inline: true, Path: PathNative, Op: RandRead, Bytes: 4096 * 4096, Ops: 4096, Secs: 0.5, CPU: 0.1},
			"measure data/device-class inlinecrypt=on path=native rand-read 8192 IOPS 0.50 s cpu 0.10 s own 0.00 s"},
		{Measure{Where: "scratch/device-class", Path: PathCPU, Op: SeqRead, Bytes: 1 << 20},
			"measure scratch/device-class inlinecrypt=off path=cpu seq-read - - 0.00 s cpu 0.00 s own 0.00 s"},
		{Measure{Where: "data/plain", Path: PathNone, Op: SeqWrite, Err: "no space left on device"},
			"measure data/plain inlinecrypt=off path=none seq-write failed: no space left on device"},
	} {
		if got := c.m.Line(); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
}

// fake is a phone: procfs and sysfs under root, the data file system a
// directory on 254:3, a scratch device mounted at at on its own number.
type fake struct {
	root, at  string
	k         *datacrypttest.Kernel
	env       *Env
	mounts    []string
	log       []string
	devs      map[string][2]uint32
	remounts  int
	mkfs      []string
	discarded []string
	detached  int
	free      int64
}

func newFake(t *testing.T) *fake {
	f := &fake{root: t.TempDir(), at: filepath.Join(t.TempDir(), "scratch"), k: datacrypttest.New(), free: 1 << 40,
		devs: map[string][2]uint32{"/dev/loop7": {7, 7}, "/dev/sda5": {8, 5}, "/dev/sda17": {8, 17}}}
	write(t, filepath.Join(f.root, "proc", "stat"), "cpu  100 0 50 1000 20 0 5 0 0 0\ncpu0 100 0 50 1000 20 0 5 0 0 0\n")
	write(t, filepath.Join(f.root, "proc", "sys", "kernel", "osrelease"), "6.12.20-test\n")
	write(t, filepath.Join(f.root, "proc", "sys", "kernel", "random", "boot_id"), "c0ffee00-1111-2222-3333-444455556666\n")
	write(t, filepath.Join(f.root, "proc", "device-tree", "model"), "Test board\x00")
	write(t, filepath.Join(f.root, "usr", "share", "phone", "sku.json"), `{"id": "test-t9", "form": "t9"}`)
	write(t, filepath.Join(f.root, "proc", "kallsyms"), "ffffffc8 T blk_crypto_fallback_bio_prep\n")
	sysfs(t, f.root, "vda", "", 254, 0, "", 1<<22)
	sysfs(t, f.root, "vda3", "vda", 254, 3, "userdata", 1<<21)
	sysfs(t, f.root, "loop7", "", 7, 7, "", 32<<11)
	sysfs(t, f.root, "sda", "", 8, 0, "", 1<<26)
	sysfs(t, f.root, "sda5", "sda", 8, 5, "metadata", 8<<11)
	sysfs(t, f.root, "sda17", "sda", 8, 17, "userdata", 1<<24)
	f.mounts = []string{"22 1 254:3 / / rw,relatime - ext4 /dev/vda3 rw"}
	f.log = []string{"Booting Linux on physical CPU 0x0", cpuLine, fallbackLine}
	f.writeMounts(t)
	f.env = &Env{
		Root:       f.root,
		Kernel:     f.k,
		Log:        io.Discard,
		KernelLog:  func() ([]string, error) { return f.log, nil },
		DropCaches: func() error { return nil },
		Free:       func(string) (int64, error) { return f.free, nil },
		Dev: func(path string) (uint32, uint32, error) {
			for _, l := range f.mounts {
				fl := strings.Fields(l)
				if fl[4] == f.at && (path == f.at || strings.HasPrefix(path, f.at+"/")) {
					var maj, min uint32
					fmt.Sscanf(fl[2], "%d:%d", &maj, &min)
					return maj, min, nil
				}
			}
			return 254, 3, nil
		},
		Rdev: func(dev string) (uint32, uint32, error) {
			d, ok := f.devs[dev]
			if !ok {
				return 0, 0, &fs.PathError{Op: "stat", Path: dev, Err: fs.ErrNotExist}
			}
			return d[0], d[1], nil
		},
		Mount: func(dev, dir, data string) error {
			d := f.devs[dev]
			super := "rw"
			if data != "" {
				super += "," + data
			}
			f.mounts = append(f.mounts, fmt.Sprintf("%d 22 %d:%d / %s rw,nosuid,nodev,relatime - ext4 %s %s", 30+len(f.mounts), d[0], d[1], dir, dev, super))
			f.writeMounts(t)
			return nil
		},
		Remount: func(m Mount, data string) error {
			f.remounts++
			for i, l := range f.mounts {
				if fl := strings.Fields(l); fl[4] == m.Point {
					f.mounts[i] = l + "," + data
				}
			}
			f.writeMounts(t)
			return nil
		},
		Unmount: func(dir string) error {
			n := len(f.mounts)
			f.mounts = slices.DeleteFunc(f.mounts, func(l string) bool { return strings.Fields(l)[4] == dir })
			if len(f.mounts) == n {
				return fmt.Errorf("%s: not mounted", dir)
			}
			f.writeMounts(t)
			return nil
		},
		Mkfs: func(dev string) error { f.mkfs = append(f.mkfs, dev); return nil },
		Loop: func(string) (string, func() error, error) {
			return "/dev/loop7", func() error { f.detached++; return nil }, nil
		},
		Discard: func(dev string) error { f.discarded = append(f.discarded, dev); return nil },
		Own:     func() time.Duration { return 0 },
		Now:     time.Now,
		Rand:    rand.NewChaCha8([32]byte{1}),
	}
	return f
}

func (f *fake) writeMounts(t *testing.T) {
	write(t, filepath.Join(f.root, "proc", "self", "mountinfo"), strings.Join(f.mounts, "\n")+"\n")
}

func options(dir, at string) Options {
	return Options{Dir: dir, Size: 1 << 20, Random: 32, Ref: 1 << 20, Crypt: "iv_ino_lblk_64", ScratchAt: at}
}

func results(r *Report) []string {
	var s []string
	for _, it := range r.Items {
		s = append(s, string(it.Result)+" "+it.ID)
	}
	return s
}

func text(r *Report) string {
	var b strings.Builder
	r.WriteText(&b)
	return b.String()
}

func TestRunWithALoopDevice(t *testing.T) {
	f := newFake(t)
	dir := filepath.Join(t.TempDir(), "cryptbench")
	o := options(dir, f.at)
	o.Loop = 32 << 20
	rep := Run(f.env, o)
	want := []string{
		"SKIP ice.driver", "SKIP ice.modes", "SKIP records", "PASS crypt.policy",
		"PASS path.data", "FAIL crypt.locked", "PASS records.left",
		"PASS scratch.made", "PASS path.scratch", "PASS scratch.remount", "PASS path.scratch-inline", "PASS inline.same",
		"SKIP ice.reset",
	}
	if got := results(rep); !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q\n%s", got, want, text(rep))
	}
	// The fake kernel hides no name: crypt.locked is the one FAIL a
	// real kernel would make PASS.
	if it := rep.Item("crypt.locked"); it.What != "without the key the file's name is hidden and its contents refused: seq is listed in plain" {
		t.Errorf("%q", it.What)
	}
	var lines []string
	for _, m := range rep.Measures {
		lines = append(lines, fmt.Sprintf("%s %s %s %s", m.Where, onOff(m.Inline), m.Path, m.Op))
	}
	ops := []string{SeqWrite, SeqRead, RandWrite, RandRead}
	var wantLines []string
	for _, w := range []string{"data/plain off none", "data/device-class off cpu", "scratch/device-class off cpu", "scratch/device-class on fallback"} {
		for _, op := range ops {
			wantLines = append(wantLines, w+" "+op)
		}
	}
	if !slices.Equal(lines, wantLines) {
		t.Errorf("measured\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(wantLines, "\n"))
	}
	for _, m := range rep.Measures {
		if m.Err != "" || m.Op == RandRead && (m.Ops != 32 || m.Bytes != 32*block) || m.Op == SeqRead && m.Bytes != 1<<20 {
			t.Errorf("%+v", m)
		}
	}
	if it := rep.Item("inline.same"); it.What != "1 MiB written through cpu read back through fallback, and the other way" ||
		!strings.HasPrefix(it.Evidence[0], "ref-cpu written through cpu, read through fallback: the same (sha256 ") ||
		!strings.HasPrefix(it.Evidence[1], "ref-inline written through fallback, read through cpu: the same (sha256 ") {
		t.Errorf("%+v", it)
	}
	if !slices.Equal(f.mkfs, []string{"/dev/loop7"}) || f.detached != 1 || len(f.discarded) != 0 || f.remounts != 1 || len(f.mounts) != 1 {
		t.Errorf("mkfs %q, detached %d, discarded %q, remounts %d, mounts %q", f.mkfs, f.detached, f.discarded, f.remounts, f.mounts)
	}
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{keyFile, refsDir, refsList}) {
		t.Errorf("left in %s: %q", dir, names)
	}
	key, _ := os.ReadFile(filepath.Join(dir, keyFile))
	if f.k.Key(keyID(t, key)) != nil {
		t.Error("the run's key is left in the kernel")
	}
	head := text(rep)
	for _, s := range []string{"Linux 6.12.20-test, model \"Test board\", SKU test-t9, boot c0ffee00", "AES-256-XTS, names AES-256-CTS, PAD_32, IV_INO_LBLK_64",
		"1 MiB sequential", "32 random 4 KiB ops", "data file system: / (ext4 on /dev/vda3, rw,relatime, inlinecrypt off), vda3 on disk vda",
		"disk vda: no inline encryption (no queue/crypto); blk-crypto-fallback yes (/proc/kallsyms)"} {
		if !strings.Contains(head, s) {
			t.Errorf("no %q in\n%s", s, head)
		}
	}
	if !strings.HasSuffix(head, "\n8 PASS, 1 FAIL, 4 SKIP\n") {
		t.Errorf("counts:\n%s", head)
	}
}

func keyID(t *testing.T, hexKey []byte) datacrypt.Identifier {
	t.Helper()
	raw, err := hex.DecodeString(strings.TrimSpace(string(hexKey)))
	if err != nil || len(raw) != datacrypt.MaxKeySize {
		t.Fatalf("key %q: %v", hexKey, err)
	}
	return datacrypt.KeyIdentifier(raw)
}

func TestRecordsAcrossRuns(t *testing.T) {
	f := newFake(t)
	dir := filepath.Join(t.TempDir(), "cryptbench")
	o := options(dir, f.at)
	Run(f.env, o)
	f.k.Boot()
	rep := Run(f.env, o)
	it := rep.Item("records")
	if it.Result != Pass || it.What != "1 references of earlier runs read back through cpu, 0 of them across the engine and the CPU: all the same" ||
		!strings.HasPrefix(it.Evidence[0], "ref-1 written through cpu (inlinecrypt off, boot c0ffee00, ") || !strings.HasSuffix(it.Evidence[0], "read through cpu: the same") {
		t.Errorf("%+v", it)
	}
	if it := rep.Item("records.left"); it.Result != Pass || !strings.HasPrefix(it.What, "ref-2 (1 MiB) left through cpu") {
		t.Errorf("%+v", it)
	}
	list, _ := os.ReadFile(filepath.Join(dir, refsList))
	refs, err := parseRefs(string(list))
	if err != nil || len(refs) != 2 || refs[1].Name != "ref-2" || refs[1].Boot != "c0ffee00-1111-2222-3333-444455556666" || refs[1].Path != PathCPU || refs[1].Inline != "off" {
		t.Fatalf("%+v %v", refs, err)
	}

	// A reference read back differently is the engine and the CPU not
	// agreeing, or a reset losing the keys.
	b, _ := os.ReadFile(filepath.Join(dir, refsDir, "ref-1"))
	b[100] ^= 1
	write(t, filepath.Join(dir, refsDir, "ref-1"), string(b))
	os.Remove(filepath.Join(dir, refsDir, "ref-2"))
	rep = Run(f.env, o)
	if it := rep.Item("records"); it.Result != Fail || !strings.HasSuffix(it.What, ": 2 differ or are unreadable") ||
		!strings.HasSuffix(it.Evidence[0], ": differs") || !strings.Contains(it.Evidence[1], ": unreadable: ") {
		t.Errorf("%+v", it)
	}

	write(t, filepath.Join(dir, refsList), "ref-1 sha256=abc\n")
	if it := Run(f.env, o).Item("records"); it.Result != Fail || it.What != "the references' list is unreadable" {
		t.Errorf("%+v", it)
	}
}

func TestKeepKey(t *testing.T) {
	f := newFake(t)
	dir := filepath.Join(t.TempDir(), "cryptbench")
	o := options(dir, f.at)
	o.KeepKey = true
	Run(f.env, o)
	key, _ := os.ReadFile(filepath.Join(dir, keyFile))
	id := keyID(t, key)
	if f.k.Key(id) == nil {
		t.Fatal("--keep-key: the key is gone")
	}
	added := f.k.Added
	if it := Run(f.env, o).Item("records"); it.Result != Pass {
		t.Errorf("%+v", it)
	}
	// crypt.locked removes and adds it; the references are read without.
	if f.k.Added != added+1 || f.k.Key(id) == nil {
		t.Errorf("added %d keys, the key kept: %v", f.k.Added-added, f.k.Key(id) != nil)
	}
	o.KeepKey = false
	added = f.k.Added
	Run(f.env, o)
	if f.k.Added != added+2 || f.k.Key(id) != nil {
		t.Errorf("without --keep-key: added %d keys, the key kept: %v", f.k.Added-added, f.k.Key(id) != nil)
	}
}

func TestRemountInlineOnAnEngine(t *testing.T) {
	f := newFake(t)
	engine(t, f.root, "vda", "0x1000", 64, 32)
	f.log = []string{cpuLine, nativeLine}
	dir := filepath.Join(t.TempDir(), "cryptbench")
	o := options(dir, f.at)
	Run(f.env, o)
	o.RemountInline = true
	rep := Run(f.env, o)
	want := []string{
		"SKIP ice.driver", "PASS ice.modes", "PASS records", "PASS crypt.policy", "PASS path.data", "FAIL crypt.locked",
		"PASS data.remount", "PASS records.inline", "PASS path.data-inline", "PASS records.left", "SKIP ice.reset",
	}
	if got := results(rep); !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q\n%s", got, want, text(rep))
	}
	if it := rep.Item("records.inline"); it.What != "1 references of earlier runs read back through native, 1 of them across the engine and the CPU: all the same" {
		t.Errorf("%+v", it)
	}
	last := rep.Measures[len(rep.Measures)-1]
	if last.Where != "data-inline/device-class" || !last.Inline || last.Path != PathNative || len(rep.Measures) != 12 {
		t.Errorf("%d measures, the last %+v", len(rep.Measures), last)
	}
	if it := rep.Item("records.left"); !strings.HasPrefix(it.What, "ref-2 (1 MiB) left through native") {
		t.Errorf("%+v", it)
	}

	rep = Run(f.env, o)
	if it := rep.Item("data.remount"); it.Result != Skip || f.remounts != 1 {
		t.Errorf("inlinecrypt already: %+v, %d remounts", it, f.remounts)
	}
	if it := rep.Item("path.data"); it.Result != Pass || it.What != "data/device-class: the contents through native" {
		t.Errorf("%+v", it)
	}
}

func TestRemountInlineChangesNothingWithoutAWay(t *testing.T) {
	f := newFake(t)
	write(t, filepath.Join(f.root, "proc", "kallsyms"), "ffffffc8 T blk_crypto_init\n")
	o := options(filepath.Join(t.TempDir(), "cryptbench"), f.at)
	o.RemountInline = true
	if it := Run(f.env, o).Item("data.remount"); it.Result != Skip || f.remounts != 0 {
		t.Errorf("%+v", it)
	}
}

func TestScratchPartition(t *testing.T) {
	f := newFake(t)
	engine(t, f.root, "sda", "0x1000", 64, 64)
	f.log = []string{"qcom-ice 1d88000.crypto: Found QC Inline Crypto Engine (ICE) v3.2.0", cpuLine, nativeLine}
	o := options(filepath.Join(t.TempDir(), "cryptbench"), f.at)
	o.Scratch = "/dev/sda5"
	o.Size, o.Ref = 4<<20, 2<<20
	rep := Run(f.env, o)
	for id, want := range map[string]Result{"ice.driver": Pass, "ice.modes": Skip, "scratch.made": Pass, "path.scratch": Pass, "path.scratch-inline": Pass, "inline.same": Pass} {
		if it := rep.Item(id); it == nil || it.Result != want {
			t.Errorf("%s: %+v, want %s\n%s", id, it, want, text(rep))
		}
	}
	it := rep.Item("inline.same")
	if it.What != "1 MiB written through cpu read back through native, and the other way: the engine and the CPU agree (43-phone-partitions.md §11.7)" {
		t.Errorf("%q", it.What)
	}
	if !slices.Equal(f.discarded, []string{"/dev/sda5"}) || f.detached != 0 || len(f.mounts) != 1 {
		t.Errorf("discarded %q, detached %d, mounts %q", f.discarded, f.detached, f.mounts)
	}
	if m := rep.Measures[len(rep.Measures)-1]; m.Where != "scratch/device-class" || m.Path != PathNative || m.Bytes != 32*block {
		t.Errorf("%+v", m)
	}
	if m := rep.Measures[len(rep.Measures)-3]; m.Op != SeqRead || m.Bytes != 2<<20 {
		t.Errorf("an 8 MiB partition: 1 MiB references and 2 MiB measured: %+v", m)
	}
}

// plainData's data file system takes no encryption, the scratch one at at
// does: a board whose file has no crypt.
type plainData struct {
	*datacrypttest.Kernel
	at string
}

func (k plainData) AddKey(mnt string, raw []byte) (datacrypt.Identifier, error) {
	if mnt != k.at {
		return datacrypt.Identifier{}, fmt.Errorf("%s: %w", mnt, datacrypt.ErrUnsupported)
	}
	return k.Kernel.AddKey(mnt, raw)
}

func TestScratchOnABoardWithoutCrypt(t *testing.T) {
	f := newFake(t)
	f.env.Kernel = plainData{f.k, f.at}
	engine(t, f.root, "sda", "0x1000", 64, 64)
	f.log = []string{"qcom-ice 1d88000.crypto: Found QC Inline Crypto Engine (ICE) v3.2.0", cpuLine, nativeLine}
	o := options(filepath.Join(t.TempDir(), "cryptbench"), f.at)
	o.Scratch = "/dev/sda5"
	o.Size, o.Ref = 4<<20, 2<<20
	rep := Run(f.env, o)
	want := []string{"PASS ice.driver", "SKIP ice.modes", "SKIP records", "SKIP crypt.policy",
		"PASS scratch.made", "PASS path.scratch", "PASS scratch.remount", "PASS path.scratch-inline", "PASS inline.same", "SKIP ice.reset"}
	if got := results(rep); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q\n%s", got, want, text(rep))
	}
	if len(rep.Measures) != 12 || rep.Measures[0].Where != "data/plain" || rep.Measures[11].Where != "scratch/device-class" {
		t.Errorf("%d measures\n%s", len(rep.Measures), text(rep))
	}
}

func TestScratchIsRefused(t *testing.T) {
	f := newFake(t)
	o := options(filepath.Join(t.TempDir(), "cryptbench"), f.at)
	o.Scratch = "/dev/sda17"
	if it := Run(f.env, o).Item("scratch.made"); it.Result != Fail || !strings.Contains(it.Evidence[0], `is neither a loop device nor the metadata partition`) {
		t.Errorf("%+v", it)
	}
	f.mounts = append(f.mounts, "40 22 8:5 / /mnt rw - ext4 /dev/sda5 rw")
	f.writeMounts(t)
	o.Scratch = "/dev/sda5"
	if it := Run(f.env, o).Item("scratch.made"); it.Result != Fail || it.Evidence[0] != "/dev/sda5 is mounted at /mnt: not wiped" {
		t.Errorf("%+v", it)
	}
	o.Scratch = "/dev/nothing"
	if it := Run(f.env, o).Item("scratch.made"); it.Result != Fail {
		t.Errorf("%+v", it)
	}
	if len(f.mkfs) != 0 || len(f.discarded) != 0 {
		t.Errorf("mkfs %q, discarded %q", f.mkfs, f.discarded)
	}
}

func TestNoEncryptionOrSpace(t *testing.T) {
	f := newFake(t)
	f.k.Unsupported = true
	o := options(filepath.Join(t.TempDir(), "cryptbench"), f.at)
	rep := Run(f.env, o)
	if it := rep.Item("crypt.policy"); it == nil || it.Result != Skip || !strings.Contains(it.Evidence[0], datacrypt.ErrUnsupported.Error()) {
		t.Errorf("%+v", it)
	}
	if _, err := os.Stat(filepath.Join(o.Dir, classDir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the device class's directory is left: %v", err)
	}
	if len(rep.Measures) != 4 || rep.Item("records.left") != nil || rep.Failed() {
		t.Errorf("a plain directory is measured, nothing more: %d measures\n%s", len(rep.Measures), text(rep))
	}

	f = newFake(t)
	f.free = 68 << 20
	rep = Run(f.env, o)
	if it := rep.Item("data.space"); it == nil || it.Result != Fail || it.What != "the run needs 69 MiB free on the data file system, and leaves 64 MiB to the phone" ||
		it.Evidence[0] != "free: 68 MiB" || len(rep.Measures) != 0 {
		t.Errorf("%+v\n%s", it, text(rep))
	}
	f.free = 69 << 20
	if rep := Run(f.env, o); rep.Item("data.space") != nil {
		t.Errorf("%s", text(rep))
	}
}

func TestCPUBusy(t *testing.T) {
	f := newFake(t)
	if got := f.env.CPUBusy(); got != 1550*time.Millisecond {
		t.Errorf("%s", got)
	}
}

func TestMain(t *testing.T) {
	f := newFake(t)
	dir := filepath.Join(t.TempDir(), "cryptbench")
	for _, args := range [][]string{
		{"--dir", dir, "--size", "0"}, {"--dir", dir, "--loop", "8"}, {"--dir", dir, "--loop", "32", "--scratch", "/dev/loop7"},
		{"--dir", dir, "extra"}, {"--nope"}, {"remount-inline"}, {"remount-inline", dir, dir},
	} {
		if got := MainEnv(f.env, args, io.Discard, io.Discard); got != 2 {
			t.Errorf("%q: exit %d", args, got)
		}
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a wrong flag made %s: %v", dir, err)
	}
	args := []string{"--dir", dir, "--size", "1", "--random", "16", "--ref", "1", "--scratch-at", f.at}
	var out, errs bytes.Buffer
	if got := MainEnv(f.env, args, &out, &errs); got != 1 {
		t.Errorf("exit %d (crypt.locked FAILs on the fake)\n%s", got, errs.String())
	}
	MainEnv(f.env, args, io.Discard, io.Discard)
	b, err := os.ReadFile(filepath.Join(dir, "report.txt"))
	if err != nil || strings.Count(string(b), "phone-cryptbench ") != 2 || !strings.HasPrefix(string(b), out.String()) {
		t.Errorf("report.txt: %v\n%s", err, b)
	}
	if !strings.Contains(errs.String(), "added to "+filepath.Join(dir, "report.txt")+": send it back") {
		t.Errorf("%s", errs.String())
	}
	MainEnv(f.env, append(args, "--out", "-"), io.Discard, io.Discard)
	if b2, _ := os.ReadFile(filepath.Join(dir, "report.txt")); len(b2) != len(b) {
		t.Error("--out -: the report was added")
	}

	out.Reset()
	if got := MainEnv(f.env, []string{"remount-inline", dir}, &out, io.Discard); got != 0 || f.remounts != 1 || !strings.Contains(out.String(), "inlinecrypt on") {
		t.Errorf("exit %d, %d remounts: %s", got, f.remounts, out.String())
	}
	if got := MainEnv(f.env, []string{"remount-inline", dir}, io.Discard, io.Discard); got != 0 || f.remounts != 1 {
		t.Errorf("again: exit %d, %d remounts", got, f.remounts)
	}
}
