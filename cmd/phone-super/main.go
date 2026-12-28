// phone-super grows an update's root slot in the super partition (Android's
// dynamic partitions, package ota/lp; 43-phone-partitions.md §8.8.3), from
// the update bundle's slot hook, before RAUC measures and opens the slot:
//
//	phone-super grow (-size BYTES | -verity DESC) [-super DEVICE] /dev/mapper/system_b
//
// The image is BYTES (a full bundle's, RAUC_IMAGE_SIZE), or the slot the
// verity descriptor DESC describes, its data and hash tree (an incremental
// bundle's: its payload is not the slot). When the image is bigger than the
// slot's device-mapper device, the slot's logical partition grows: from the
// running slot's copy of the metadata (liblp keeps one per slot), its
// extents as they are and new ones in super's free space, within its
// group's maximum, over no extent of the running slot or any other
// partition; then that metadata becomes the target slot's copy (primary
// and backup: phone-initramfs maps each slot from its own copy, slot-super)
// and the device is loaded with the new extents. The running slot's copy
// is never written. Super is the device the slot is mapped on, or DEVICE.
//
// Exit status 3: the image does not fit (its group's maximum, super's free
// space), nothing changed, the reason on stderr; 1: any other failure.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kario-os/kario/ota/lp"
	"github.com/kario-os/kario/ota/verity"
)

// exitNoRoom is an image that does not fit, nothing changed.
const exitNoRoom = 3

func main() {
	if len(os.Args) < 2 || os.Args[1] != "grow" {
		usage()
	}
	msg, err := grow(os.Args[2:], deviceMapper{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "phone-super:", err)
		os.Exit(exitCode(err))
	}
	fmt.Println("phone-super:", msg)
}

func exitCode(err error) int {
	var room *lp.NoRoom
	if errors.As(err, &room) {
		return exitNoRoom
	}
	return 1
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: phone-super grow (-size BYTES | -verity DESC) [-super DEVICE] SLOT_DEVICE")
	os.Exit(2)
}

// target is a line of a device-mapper table: sectors from start, of kind
// (linear, zero) with its parameters (linear: MAJOR:MINOR SECTOR).
type target struct {
	start, length uint64
	kind, params  string
}

// mapper is the kernel's device mapper: the live table of a device, and
// a new table loaded and made live.
type mapper interface {
	table(name string) ([]target, error)
	reload(name string, t []target) error
}

// tableOf is the device-mapper table of p over the block device dev
// (MAJOR:MINOR), as slot-super maps it.
func tableOf(p *lp.Partition, dev string) []target {
	var t []target
	var at uint64
	for _, e := range p.Extents {
		if e.Type == lp.TargetZero {
			t = append(t, target{at, e.Sectors, "zero", ""})
		} else {
			t = append(t, target{at, e.Sectors, "linear", fmt.Sprintf("%s %d", dev, e.Target)})
		}
		at += e.Sectors
	}
	return t
}

// onDevice is the block device (MAJOR:MINOR) every linear target of t is
// on, and t's bytes.
func onDevice(t []target) (dev string, size uint64, err error) {
	for _, x := range t {
		size += x.length * lp.SectorSize
		if x.kind != "linear" {
			continue
		}
		d, _, _ := strings.Cut(x.params, " ")
		if dev != "" && d != dev {
			return "", 0, fmt.Errorf("extents on %s and %s", dev, d)
		}
		dev = d
	}
	if dev == "" {
		return "", 0, errors.New("no extent on a block device")
	}
	return dev, size, nil
}

func sameTable(a, b []target) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// devicePath is the node of the block device MAJOR:MINOR (sysfs names it).
func devicePath(dev string) (string, error) {
	raw, err := os.ReadFile(filepath.Join("/sys/dev/block", dev, "uevent"))
	if err != nil {
		return "", err
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if n, ok := strings.CutPrefix(l, "DEVNAME="); ok && n != "" {
			return "/dev/" + n, nil
		}
	}
	return "", fmt.Errorf("sysfs names no node for block device %s", dev)
}

// imageSize is the bytes the slot must hold: -size, or the data and hash
// tree of the slot -verity describes.
func imageSize(size uint64, descPath string) (uint64, error) {
	if descPath == "" {
		return size, nil
	}
	raw, err := os.ReadFile(descPath)
	if err != nil {
		return 0, err
	}
	d, err := verity.ParseDescriptor(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", descPath, err)
	}
	return d.HashOffset + verity.TreeSize(d.DataBlocks), nil
}

// slots are the target's name, its metadata slot (liblp's: _a 0, _b 1)
// and the running slot's name and metadata slot.
func slots(device string) (name string, slot int, running string, runningSlot int, err error) {
	name = filepath.Base(device)
	base, suffix := name[:max(len(name)-2, 0)], name[max(len(name)-2, 0):]
	switch suffix {
	case "_a":
		return name, 0, base + "_b", 1, nil
	case "_b":
		return name, 1, base + "_a", 0, nil
	}
	return "", 0, "", 0, fmt.Errorf("%s is not a slot's logical partition (no _a or _b)", device)
}

func grow(args []string, dm mapper) (string, error) {
	fl := flag.NewFlagSet("grow", flag.ExitOnError)
	sizeFlag := fl.Uint64("size", 0, "the image's bytes (RAUC_IMAGE_SIZE)")
	descPath := fl.String("verity", "", "the target slot's verity descriptor: the image is its data and hash tree")
	superPath := fl.String("super", "", "the super partition (default: the block device the slot is mapped on)")
	_ = fl.Parse(args)
	if fl.NArg() != 1 || (*sizeFlag == 0) == (*descPath == "") {
		usage()
	}
	name, slot, running, runningSlot, err := slots(fl.Arg(0))
	if err != nil {
		return "", err
	}
	need, err := imageSize(*sizeFlag, *descPath)
	if err != nil {
		return "", err
	}
	live, err := dm.table(name)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	dev, have, err := onDevice(live)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if need <= have {
		return fmt.Sprintf("%s (%d bytes) holds the image of %d bytes: not resized", name, have, need), nil
	}
	path := *superPath
	if path == "" {
		if path, err = devicePath(dev); err != nil {
			return "", err
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	g, err := lp.ReadGeometry(f)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	from, backup, err := lp.ReadSlot(f, g, runningSlot)
	if err != nil {
		return "", fmt.Errorf("%s: the running slot's metadata: %w", path, err)
	}
	if size := from.BlockDevices[0].Size; size > uint64(end) {
		return "", fmt.Errorf("%s: its metadata says super is %d bytes, the partition is %d", path, size, end)
	}
	// The running slot runs on what its copy says: anything else, and
	// this copy cannot say what is free.
	rp, ok := from.Partition(running)
	if !ok {
		return "", fmt.Errorf("%s: the running slot's metadata has no %s", path, running)
	}
	if mapped, err := dm.table(running); err != nil {
		return "", fmt.Errorf("%s: %w", running, err)
	} else if !sameTable(mapped, tableOf(rp, dev)) {
		return "", fmt.Errorf("%s is not mapped as the running slot's metadata says: nothing to grow %s from", running, name)
	}
	grown, err := from.Grow(name, need)
	if err != nil {
		return "", err
	}
	blob := grown.Marshal()
	if err := lp.WriteSlot(f, g, slot, blob); err != nil {
		return "", err
	}
	if back, _, err := lp.ReadSlot(f, g, slot); err != nil || string(back.Marshal()) != string(blob) {
		return "", fmt.Errorf("%s: the metadata written for %s does not read back: %v", path, name, err)
	}
	p, _ := grown.Partition(name)
	if err := dm.reload(name, tableOf(p, dev)); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if live, err = dm.table(name); err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	if _, now, err := onDevice(live); err != nil || now < need {
		return "", fmt.Errorf("%s is %d bytes after its reload, not the %d of its metadata: %v", name, now, p.Size(), err)
	}
	free, _ := grown.Free()
	var ext []string
	for _, e := range p.Extents {
		ext = append(ext, strconv.FormatUint(e.Sectors, 10)+" sectors at "+strconv.FormatUint(e.Target, 10))
	}
	copied := "slot " + running[len(running)-1:] + "'s copy"
	if backup {
		copied += " (its backup)"
	}
	return fmt.Sprintf("%s grown from %d to %d bytes for the image of %d, from %s: %s; super has %d bytes free",
		name, have, p.Size(), need, copied, strings.Join(ext, ", "), free), nil
}
