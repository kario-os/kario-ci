package usbhost

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/kario-os/kario/hal"
)

// USB storage (27-usb-typec.md §2.1): the block devices the kernel made of
// an allowed mass storage device, what their first sectors say of the file
// system on them, and how the two the phone opens, FAT and exFAT, are
// mounted.

// DevDir is where the block devices' nodes are; tests point it at files of
// their own.
var DevDir = "/dev"

// The file systems the phone mounts (the rescue mode reads the same two,
// 43-phone-partitions.md §8.4), by the kernel's names.
const (
	FSVFAT  = "vfat"
	FSExFAT = "exfat"
)

// Disk is a block device of a USB device: a stick, or the card in a reader.
type Disk struct {
	// Name is its sysfs name ("sda").
	Name string
	// Size in bytes; 0: no medium (a card reader without its card).
	Size int64
	// ReadOnly: the medium is write-protected (a card's or a stick's
	// switch).
	ReadOnly bool
	// Parts are the partitions the kernel read in its table, by number;
	// none: it has no table.
	Parts []Part
}

// Part is a partition of a Disk.
type Part struct {
	Name string
	Num  int
	Size int64
}

func blocks() string { return filepath.Join(hal.SysRoot, "class", "block") }

// Disks are the block devices of the USB device name (bus-port), by name.
func Disks(name string) []Disk {
	ents, _ := os.ReadDir(blocks())
	byName := map[string]*Disk{}
	type part struct {
		disk string
		p    Part
	}
	var parts []part
	for _, e := range ents {
		dir := filepath.Join(blocks(), e.Name())
		target, err := filepath.EvalSymlinks(dir)
		if err != nil || !through(target, name) {
			continue
		}
		n, _ := strconv.ParseInt(read(dir, "size"), 10, 64)
		if num, err := strconv.Atoi(read(dir, "partition")); err == nil {
			parts = append(parts, part{filepath.Base(filepath.Dir(target)), Part{Name: e.Name(), Num: num, Size: n * 512}})
			continue
		}
		byName[e.Name()] = &Disk{Name: e.Name(), Size: n * 512, ReadOnly: read(dir, "ro") == "1"}
	}
	for _, p := range parts {
		if d := byName[p.disk]; d != nil {
			d.Parts = append(d.Parts, p.p)
		}
	}
	var out []Disk
	for _, d := range byName {
		slices.SortFunc(d.Parts, func(a, b Part) int { return a.Num - b.Num })
		out = append(out, *d)
	}
	slices.SortFunc(out, func(a, b Disk) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// through: a sysfs path goes through the USB device name, last of the USB
// devices on it (a device behind a hub lies under the hub's interface),
// as a SCSI disk of usb-storage's does.
func through(path, name string) bool {
	last := ""
	for _, s := range strings.Split(path, "/") {
		if deviceName.MatchString(s) {
			last = s
		}
	}
	return last == name
}

// Volume is what a block device's first sectors say of its file system.
type Volume struct {
	// FS: FSVFAT or FSExFAT; the name of another file system, one the
	// phone does not open ("NTFS", "ext4", "HFS+", "APFS"); "" for none
	// it knows.
	FS string
	// Label: the volume's label ("" without one); Serial: its serial
	// number as XXXX-XXXX ("" without one).
	Label, Serial string
	// Dirty: the file system says it was in use when it was last
	// unplugged (pulled out without being ejected).
	Dirty bool
}

// Opens: the phone mounts it.
func (v Volume) Opens() bool { return v.FS == FSVFAT || v.FS == FSExFAT }

var errShortVolume = errors.New("no boot sector")

// Probe reads the file system on the block device name (in DevDir).
func Probe(name string) (Volume, error) {
	f, err := os.Open(filepath.Join(DevDir, name))
	if err != nil {
		return Volume{}, err
	}
	defer f.Close()
	return ReadVolume(f)
}

// maxDirRead: as much of the root directory as is read for its label
// (the label is its first entries' business).
const maxDirRead = 64 << 10

// ReadVolume tells the file system from its boot sector, FAT and exFAT as
// the rescue mode does (by the signature and the type's name), and reads
// their label and state; the label is read from the root directory's
// first cluster, where Windows and mkfs keep it, the boot sector's copy
// otherwise. Nothing read is trusted: what lies outside what was read is
// not there.
func ReadVolume(r io.ReaderAt) (Volume, error) {
	b := make([]byte, 4096)
	n, err := r.ReadAt(b, 0)
	if n < 512 {
		if err == nil || errors.Is(err, io.EOF) {
			err = errShortVolume
		}
		return Volume{}, err
	}
	b = b[:n]
	at := func(off int, s string) bool { return len(b) >= off+len(s) && string(b[off:off+len(s)]) == s }
	switch {
	case at(3, "EXFAT   "):
		return exfatVolume(r, b), nil
	case binary.LittleEndian.Uint16(b[510:]) == 0xaa55 && (at(54, "FAT") || at(82, "FAT")):
		return fatVolume(r, b), nil
	case at(3, "NTFS    "):
		return Volume{FS: "NTFS"}, nil
	case len(b) >= 1082 && binary.LittleEndian.Uint16(b[1080:]) == 0xef53:
		return Volume{FS: "ext4"}, nil
	case at(1024, "H+") || at(1024, "HX"):
		return Volume{FS: "HFS+"}, nil
	case at(32, "NXSB"):
		return Volume{FS: "APFS"}, nil
	}
	return Volume{}, nil
}

func serial(n uint32) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%04X-%04X", n>>16, n&0xffff)
}

func fatVolume(r io.ReaderAt, b []byte) Volume {
	v := Volume{FS: FSVFAT}
	le16 := func(off int) int64 { return int64(binary.LittleEndian.Uint16(b[off:])) }
	le32 := func(off int) int64 { return int64(binary.LittleEndian.Uint32(b[off:])) }
	bps, spc, rsvd, fats := le16(11), int64(b[13]), le16(14), int64(b[16])
	fatSize, ext := le16(22), 36
	if fatSize == 0 {
		fatSize, ext = le32(36), 64
	}
	// The extended boot record: the drive, the state (bit 0 set while
	// mounted, by Linux and Windows alike), the signature, then the
	// serial and the label.
	v.Dirty = b[ext+1]&1 != 0
	if b[ext+2] == 0x29 {
		v.Serial = serial(binary.LittleEndian.Uint32(b[ext+3:]))
		v.Label = fatLabel(b[ext+7 : ext+18])
	}
	if bps < 512 || bps > 4096 || bps&(bps-1) != 0 || spc == 0 || fats == 0 {
		return v
	}
	var off, size int64
	if ext == 36 {
		off, size = (rsvd+fats*fatSize)*bps, le16(17)*32
	} else {
		root := le32(44)
		if root < 2 {
			return v
		}
		off, size = (rsvd+fats*fatSize+(root-2)*spc)*bps, spc*bps
	}
	if l, ok := dirLabel(r, off, size, fatEntryLabel); ok {
		v.Label = l
	}
	return v
}

// fatEntryLabel: a FAT directory entry's label, if it is the volume's;
// end: no entries follow.
func fatEntryLabel(e []byte) (label string, ok, end bool) {
	switch {
	case e[0] == 0:
		return "", false, true
	case e[0] == 0xe5 || e[11] == 0x0f:
		return "", false, false
	case e[11]&0x08 != 0 && e[11]&0x10 == 0:
		return fatLabel(e[:11]), true, true
	}
	return "", false, false
}

// fatLabel is an 11-byte label as text: in the OEM code page Windows wrote
// it in, ASCII or, on a Chinese Windows, GBK (the kernel reads short names
// in the same, MountArgs); "" for none, or one that is neither.
func fatLabel(raw []byte) string {
	raw = slices.Clone(raw)
	if raw[0] == 0x05 {
		raw[0] = 0xe5
	}
	s := strings.TrimRight(string(raw), " \x00")
	if s == "NO NAME" {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			gbk, err := simplifiedchinese.GBK.NewDecoder().String(s)
			if err != nil {
				return ""
			}
			s = gbk
			break
		}
	}
	return printable(s)
}

// printable is s, or "" when it has anything but letters, digits,
// punctuation and spaces.
func printable(s string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	for _, r := range s {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return ""
		}
	}
	return strings.TrimSpace(s)
}

func exfatVolume(r io.ReaderAt, b []byte) Volume {
	v := Volume{FS: FSExFAT, Serial: serial(binary.LittleEndian.Uint32(b[100:])), Dirty: binary.LittleEndian.Uint16(b[106:])&2 != 0}
	bpsShift, spcShift := int64(b[108]), int64(b[109])
	if bpsShift < 9 || bpsShift > 12 || bpsShift+spcShift > 25 {
		return v
	}
	heap, root := int64(binary.LittleEndian.Uint32(b[88:])), int64(binary.LittleEndian.Uint32(b[96:]))
	if root < 2 {
		return v
	}
	off := (heap + (root-2)<<spcShift) << bpsShift
	if l, ok := dirLabel(r, off, int64(1)<<(bpsShift+spcShift), exfatEntryLabel); ok {
		v.Label = l
	}
	return v
}

// exfatEntryLabel: the volume label entry (0x83): its length in UTF-16
// units, at most 11, and the text.
func exfatEntryLabel(e []byte) (label string, ok, end bool) {
	switch e[0] {
	case 0:
		return "", false, true
	case 0x83:
		n := min(int(e[1]), 11)
		u := make([]uint16, n)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(e[2+2*i:])
		}
		return printable(string(utf16.Decode(u))), true, true
	}
	return "", false, false
}

// dirLabel reads the directory at off, at most size bytes of it (and
// maxDirRead), and gives the label of the first entry entry says is one.
func dirLabel(r io.ReaderAt, off, size int64, entry func([]byte) (string, bool, bool)) (string, bool) {
	if off <= 0 || size <= 0 {
		return "", false
	}
	b := make([]byte, min(size, maxDirRead))
	n, _ := r.ReadAt(b, off)
	for i := 0; i+32 <= n; i += 32 {
		l, ok, end := entry(b[i : i+32])
		if ok {
			return l, l != ""
		}
		if end {
			break
		}
	}
	return "", false
}

// MountArgs are mount(2)'s flags and data for a stick of file system fs:
// nothing on it runs, is a device or raises privileges (nosuid, nodev,
// noexec); its files are root's alone, as the Shell hands them to apps one
// by one (17-app-sandbox.md); names are UTF-8, a FAT name kept only as a
// short (8.3) name is read in code page 936, as a Chinese Windows writes
// it (an ASCII one reads the same as in 437), a FAT stick is written out
// early (a stick is pulled out more often than ejected), and one the
// kernel finds damaged goes read-only; ro: the medium is write-protected.
func MountArgs(fs string, ro bool) (uintptr, string) {
	flags := uintptr(unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC)
	if ro {
		flags |= unix.MS_RDONLY
	}
	data := "uid=0,gid=0,fmask=0177,dmask=0077,errors=remount-ro"
	if fs == FSVFAT {
		data += ",codepage=936,utf8=1,shortname=mixed,flush"
	}
	return flags, data
}

// Mount is a mount point: Dir, where; Source, what is mounted (a device, or
// the name a tmpfs was given); FS, its file system.
type Mount struct{ Dir, Source, FS string }

// MountsUnder are the mounts at dir or below it in mountinfo (as
// /proc/self/mountinfo has them), the deepest first.
func MountsUnder(mountinfo io.Reader, dir string) []Mount {
	dir = filepath.Clean(dir)
	var out []Mount
	s := bufio.NewScanner(mountinfo)
	s.Buffer(make([]byte, 64<<10), 1<<20)
	for s.Scan() {
		// ID, parent, device, root, mount point, options, optional
		// fields, "-", file system, source, its options.
		f := strings.Fields(s.Text())
		if len(f) < 7 {
			continue
		}
		sep := slices.Index(f[6:], "-") + 6
		if sep < 6 || sep+2 >= len(f) {
			continue
		}
		if p := unescapeMount(f[4]); p == dir || strings.HasPrefix(p, dir+"/") {
			out = append(out, Mount{Dir: p, Source: unescapeMount(f[sep+2]), FS: f[sep+1]})
		}
	}
	slices.SortStableFunc(out, func(a, b Mount) int { return strings.Count(b.Dir, "/") - strings.Count(a.Dir, "/") })
	return out
}

// unescapeMount undoes mountinfo's octal escapes (\040 for a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
