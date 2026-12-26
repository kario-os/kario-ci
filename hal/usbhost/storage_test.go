package usbhost

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"golang.org/x/sys/unix"
	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/kario-os/kario/hal"
)

// label11 is a FAT label as the boot sector and a directory entry hold it.
func label11(s string) []byte {
	return []byte((s + strings.Repeat(" ", 11))[:11])
}

// fat16 is a FAT16 file system of 8192 sectors of 512 bytes: its boot
// sector with bpb as the label and state as its state byte, and a root
// directory with entries (32 bytes each) at its start.
func fat16(bpb string, state byte, entries ...[]byte) []byte {
	img := make([]byte, 8192*512)
	b := img[:512]
	copy(b[3:], "mkfs.fat")
	binary.LittleEndian.PutUint16(b[11:], 512)
	b[13] = 1
	binary.LittleEndian.PutUint16(b[14:], 1)
	b[16] = 2
	binary.LittleEndian.PutUint16(b[17:], 512)
	binary.LittleEndian.PutUint16(b[19:], 8192)
	b[21] = 0xf8
	binary.LittleEndian.PutUint16(b[22:], 32)
	b[36], b[37], b[38] = 0x80, state, 0x29
	binary.LittleEndian.PutUint32(b[39:], 0x1234abcd)
	copy(b[43:54], label11(bpb))
	copy(b[54:62], "FAT16   ")
	b[510], b[511] = 0x55, 0xaa
	root := (1 + 2*32) * 512
	for i, e := range entries {
		copy(img[root+32*i:], e)
	}
	return img
}

// dirEntry is a FAT directory entry: name (11 bytes), attributes.
func dirEntry(name []byte, attr byte) []byte {
	e := make([]byte, 32)
	copy(e, name)
	e[11] = attr
	return e
}

// fat32 is the start of a FAT32 file system: 32 reserved sectors, two FATs
// of 100 sectors, 8 sectors a cluster, the root directory in cluster 3
// with the volume label root.
func fat32(bpb, root string) []byte {
	img := make([]byte, (32+200+8*2)*512)
	b := img[:512]
	binary.LittleEndian.PutUint16(b[11:], 512)
	b[13] = 8
	binary.LittleEndian.PutUint16(b[14:], 32)
	b[16] = 2
	binary.LittleEndian.PutUint32(b[36:], 100)
	binary.LittleEndian.PutUint32(b[44:], 3)
	b[64], b[66] = 0x80, 0x29
	binary.LittleEndian.PutUint32(b[67:], 0xc0ffee42)
	copy(b[71:82], label11(bpb))
	copy(b[82:90], "FAT32   ")
	b[510], b[511] = 0x55, 0xaa
	dir := (32 + 200 + 8) * 512
	copy(img[dir:], dirEntry(label11(root), 0x08))
	return img
}

// exfat is the start of an exFAT file system: 512-byte sectors, 8 a
// cluster, the cluster heap at sector 64, the root directory in cluster
// 4 with the allocation bitmap's and the up-case table's entries, then the
// label's; flags its volume flags.
func exfat(label string, flags uint16) []byte {
	img := make([]byte, 128*512)
	b := img[:512]
	copy(b[3:], "EXFAT   ")
	binary.LittleEndian.PutUint32(b[88:], 64)
	binary.LittleEndian.PutUint32(b[96:], 4)
	binary.LittleEndian.PutUint32(b[100:], 0x5eed1234)
	binary.LittleEndian.PutUint16(b[106:], flags)
	b[108], b[109] = 9, 3
	b[510], b[511] = 0x55, 0xaa
	dir := (64 + 2*8) * 512
	img[dir], img[dir+32] = 0x81, 0x82
	if label != "" {
		u := utf16.Encode([]rune(label))
		e := img[dir+64:]
		e[0], e[1] = 0x83, byte(len(u))
		for i, c := range u {
			binary.LittleEndian.PutUint16(e[2+2*i:], c)
		}
	}
	return img
}

// A stick's file system as its first sectors say: FAT (12/16 and 32) and
// exFAT with their label (the root directory's, which Windows renames,
// before the boot sector's), serial and whether they were left in use;
// a Chinese Windows' GBK label; the other file systems sticks come with
// named; nothing known, a partition table, and too little to read.
// Values that point outside what is there leave the label out.
func TestReadVolume(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("\u7167\u7247"))
	ntfs := make([]byte, 4096)
	copy(ntfs[3:], "NTFS    ")
	ext4 := make([]byte, 4096)
	binary.LittleEndian.PutUint16(ext4[1080:], 0xef53)
	hfs := make([]byte, 4096)
	copy(hfs[1024:], "H+")
	apfs := make([]byte, 4096)
	copy(apfs[32:], "NXSB")
	mbr := make([]byte, 4096)
	mbr[446+4], mbr[510], mbr[511] = 0x0c, 0x55, 0xaa
	wild := fat16("WILD", 0)
	binary.LittleEndian.PutUint16(wild[11:], 4096)
	binary.LittleEndian.PutUint16(wild[14:], 0xffff)
	binary.LittleEndian.PutUint16(wild[22:], 0xffff)
	for _, c := range []struct {
		name string
		img  []byte
		want Volume
	}{
		{"FAT16, the label in the root directory", fat16("NO NAME", 0, dirEntry(label11("KARIO"), 0x08)),
			Volume{FS: FSVFAT, Label: "KARIO", Serial: "1234-ABCD"}},
		{"FAT16 renamed on Windows: the root directory's label wins", fat16("OLD", 0,
			dirEntry(append([]byte{0xe5}, label11("GONE")[1:]...), 0x08), dirEntry([]byte("A\x00b\x00c"), 0x0f),
			dirEntry([]byte("README  TXT"), 0x20), dirEntry(label11("NEW NAME"), 0x08)),
			Volume{FS: FSVFAT, Label: "NEW NAME", Serial: "1234-ABCD"}},
		{"FAT16 pulled out while mounted, the boot sector's label", fat16("BOOTLABEL", 1), Volume{FS: FSVFAT, Label: "BOOTLABEL", Serial: "1234-ABCD", Dirty: true}},
		{"FAT16 without a label", fat16("NO NAME", 0), Volume{FS: FSVFAT, Serial: "1234-ABCD"}},
		{"a GBK label", fat16("NO NAME", 0, dirEntry(label11(string(gbk)), 0x08)), Volume{FS: FSVFAT, Label: "\u7167\u7247", Serial: "1234-ABCD"}},
		{"a label of control characters", fat16("NO NAME", 0, dirEntry([]byte("AB\x01"), 0x08)), Volume{FS: FSVFAT, Serial: "1234-ABCD"}},
		{"FAT32", fat32("NO NAME", "STICK32"), Volume{FS: FSVFAT, Label: "STICK32", Serial: "C0FF-EE42"}},
		{"exFAT, its label and its dirty flag", exfat("U\u76d8", 2), Volume{FS: FSExFAT, Label: "U\u76d8", Serial: "5EED-1234", Dirty: true}},
		{"exFAT without a label", exfat("", 0), Volume{FS: FSExFAT, Serial: "5EED-1234"}},
		{"NTFS", ntfs, Volume{FS: "NTFS"}},
		{"ext4", ext4, Volume{FS: "ext4"}},
		{"HFS+", hfs, Volume{FS: "HFS+"}},
		{"APFS", apfs, Volume{FS: "APFS"}},
		{"a partition table", mbr, Volume{}},
		{"zeros", make([]byte, 8192), Volume{}},
		{"FAT whose root directory lies past its end", wild, Volume{FS: FSVFAT, Label: "WILD", Serial: "1234-ABCD"}},
	} {
		got, err := ReadVolume(bytes.NewReader(c.img))
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", c.name, got, err, c.want)
		}
		if got.Opens() != (c.want.FS == FSVFAT || c.want.FS == FSExFAT) {
			t.Errorf("%s: opens %v", c.name, got.Opens())
		}
	}
	if _, err := ReadVolume(bytes.NewReader(make([]byte, 100))); err == nil {
		t.Error("100 bytes read as a file system")
	}
}

// The disks of a USB device and their partitions, by sysfs: a stick's
// table read by the kernel, in its partitions' order, its write-protect
// switch; not another stick's, nor one behind a hub at that port, nor the
// phone's own disk.
func TestDisks(t *testing.T) {
	root := t.TempDir()
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	usb := filepath.Join(root, "devices", "platform", "a600000.usb", "xhci-hcd.0.auto", "usb1")
	disk := func(name string, path ...string) string {
		dir := filepath.Join(append(append([]string{usb}, path...), "host0", "target0:0:0", "0:0:0:0", "block", name)...)
		os.MkdirAll(dir, 0o755)
		return dir
	}
	link := func(name, target string, attrs map[string]string) {
		os.MkdirAll(target, 0o755)
		for k, v := range attrs {
			os.WriteFile(filepath.Join(target, k), []byte(v+"\n"), 0o644)
		}
		os.MkdirAll(filepath.Join(root, "class", "block"), 0o755)
		if err := os.Symlink(target, filepath.Join(root, "class", "block", name)); err != nil {
			t.Fatal(err)
		}
	}
	sda := disk("sda", "1-2", "1-2:1.0")
	link("sda", sda, map[string]string{"size": "16384", "ro": "1"})
	link("sda2", filepath.Join(sda, "sda2"), map[string]string{"partition": "2", "size": "100"})
	link("sda1", filepath.Join(sda, "sda1"), map[string]string{"partition": "1", "size": "8192"})
	link("sdb", disk("sdb", "1-3", "1-3:1.0"), map[string]string{"size": "64", "ro": "0"})
	link("sdc", disk("sdc", "1-2", "1-2:1.0", "1-2.1", "1-2.1:1.0"), map[string]string{"size": "0", "ro": "0"})
	link("vda", filepath.Join(root, "devices", "platform", "a003e00.virtio_mmio", "virtio1", "block", "vda"), map[string]string{"size": "999"})
	got := Disks("1-2")
	want := []Disk{{Name: "sda", Size: 16384 * 512, ReadOnly: true, Parts: []Part{{"sda1", 1, 8192 * 512}, {"sda2", 2, 100 * 512}}}}
	if len(got) != 1 || got[0].Name != want[0].Name || got[0].Size != want[0].Size || !got[0].ReadOnly || !slices.Equal(got[0].Parts, want[0].Parts) {
		t.Errorf("1-2: %+v, want %+v", got, want)
	}
	if got := Disks("1-2.1"); len(got) != 1 || got[0].Name != "sdc" || got[0].Size != 0 || len(got[0].Parts) != 0 {
		t.Errorf("behind the hub: %+v", got)
	}
	if got := Disks("1-4"); len(got) != 0 {
		t.Errorf("nothing plugged in at 1-4: %+v", got)
	}
}

// A FAT stick is mounted with nothing on it running, being a device or
// raising privileges, its files root's, names in UTF-8, short names in
// code page 936 and written out early; exFAT the same but for FAT's own
// options; a write-protected one read-only.
func TestMountArgs(t *testing.T) {
	flags, data := MountArgs(FSVFAT, false)
	if flags != unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC || data != "uid=0,gid=0,fmask=0177,dmask=0077,errors=remount-ro,codepage=936,utf8=1,shortname=mixed,flush" {
		t.Errorf("vfat: %#x %q", flags, data)
	}
	flags, data = MountArgs(FSExFAT, true)
	if flags != unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC|unix.MS_RDONLY || data != "uid=0,gid=0,fmask=0177,dmask=0077,errors=remount-ro" {
		t.Errorf("exfat, read-only: %#x %q", flags, data)
	}
}

// The mounts at a directory and under it, the deepest first, with what is
// mounted there, past the optional fields; a name with a space unescaped;
// not a directory that only starts the same, nor a line cut short.
func TestMountsUnder(t *testing.T) {
	info := strings.Join([]string{
		"22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/vda rw",
		"30 22 0:25 / /run rw,nosuid shared:5 - tmpfs tmpfs rw",
		"40 30 0:40 / /run/media rw,nosuid,nodev,noexec shared:20 master:3 - tmpfs kario-media rw,mode=700",
		"41 40 8:1 / /run/media/sda1 rw,nosuid,nodev,noexec shared:21 - vfat /dev/sda1 rw",
		`42 40 8:17 / /run/media/my\040stick rw - exfat /dev/sdb1 rw`,
		"43 30 0:41 / /run/media-other rw - tmpfs tmpfs rw",
		"44 40 0:42 / /run/media/cut rw -",
		"short",
	}, "\n")
	got := MountsUnder(strings.NewReader(info), "/run/media/")
	want := []Mount{{"/run/media/sda1", "/dev/sda1", FSVFAT}, {"/run/media/my stick", "/dev/sdb1", FSExFAT}, {"/run/media", "kario-media", "tmpfs"}}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
