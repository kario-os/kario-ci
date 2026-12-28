// Package lp reads and writes Android's logical partition metadata (the
// super partition of dynamic partitions, AOSP liblp's format), as the build
// writes it (yocto/meta-phone/files/phone-lpmake.py) and phone-initramfs
// maps it (slot-super), and grows a root slot's logical partition for an
// update (43-phone-partitions.md §7.2, §8.8.3): into super's free space,
// within its group's maximum, over no other partition's extent. Written
// from the format's description (liblp's metadata_format.h); no AOSP code.
package lp

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
)

// SectorSize is the unit of extents and of the block devices' first
// logical sector.
const SectorSize = 512

const (
	reserved      = 4096
	geometrySize  = 4096
	geometryMagic = 0x616C4467
	headerMagic   = 0x414C5030
	majorVersion  = 10
	minorMax      = 2
	// Format 10.0's header; 10.2 adds flags and pads it to 256 bytes.
	headerV10      = 128
	headerV12      = 256
	geometryStruct = 52
	partitionEntry = 52
	extentEntry    = 24
	groupEntry     = 48
	deviceEntry    = 64
	nameLen        = 36
)

// Extent target types.
const (
	TargetLinear = 0
	TargetZero   = 1
)

// The partition attributes each minor version knows (READONLY,
// SLOT_SUFFIXED; then UPDATED, DISABLED).
var attrMask = [...]uint32{0: 0x3, 1: 0xF, 2: 0xF}

// Geometry is what the geometry block says of the metadata copies.
type Geometry struct {
	MetadataMaxSize   uint32
	MetadataSlotCount uint32
	LogicalBlockSize  uint32
}

// Offsets are the byte offsets of slot's primary copy of the metadata and
// of its backup: each slot's primary, then each one's backup.
func (g Geometry) Offsets(slot int) (primary, backup int64) {
	start := int64(reserved + 2*geometrySize)
	primary = start + int64(g.MetadataMaxSize)*int64(slot)
	backup = start + int64(g.MetadataMaxSize)*(int64(g.MetadataSlotCount)+int64(slot))
	return primary, backup
}

// Extent is one piece of a partition: Sectors of the block device Device
// from sector Target (linear), or zeros.
type Extent struct {
	Sectors uint64
	Type    uint32
	Target  uint64
	Device  uint32
}

// Partition is a logical partition; Group indexes Metadata.Groups.
type Partition struct {
	Name       string
	Attributes uint32
	Group      uint32
	Extents    []Extent
}

// Size is the partition's bytes.
func (p Partition) Size() uint64 {
	var n uint64
	for _, e := range p.Extents {
		n += e.Sectors
	}
	return n * SectorSize
}

// Group is a partition group; a MaximumSize of 0 has no maximum.
type Group struct {
	Name        string
	Flags       uint32
	MaximumSize uint64
}

// BlockDevice is a block device super spans; Kario's is the one super
// partition.
type BlockDevice struct {
	FirstLogicalSector uint64
	Alignment          uint32
	AlignmentOffset    uint32
	Size               uint64
	Name               string
	Flags              uint32
}

// Metadata is one copy of the metadata.
type Metadata struct {
	Major, Minor uint16
	// HeaderTail is the header past format 10.0's (10.2's flags and
	// reserved bytes), kept as read.
	HeaderTail   []byte
	Partitions   []Partition
	Groups       []Group
	BlockDevices []BlockDevice
}

// NoRoom is a partition that cannot grow to the size asked: its group's
// maximum or super's free space. Nothing was changed.
type NoRoom struct{ Reason string }

func (e *NoRoom) Error() string { return e.Reason }

var le = binary.LittleEndian

func sum(parts ...[]byte) [32]byte {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	var s [32]byte
	h.Sum(s[:0])
	return s
}

func name(b []byte) string { return string(bytes.TrimRight(b, "\x00")) }

func putName(b []byte, s string) { copy(b[:nameLen], s) }

// totalMetadata is the bytes before the first a partition may take: the
// reserved 4 KiB, the geometry and each metadata slot, all twice.
func (g Geometry) totalMetadata() uint64 {
	return reserved + (geometrySize+uint64(g.MetadataMaxSize)*uint64(g.MetadataSlotCount))*2
}

func parseGeometry(b []byte) (Geometry, error) {
	var g Geometry
	if len(b) < geometryStruct || le.Uint32(b) != geometryMagic {
		return g, errors.New("no geometry magic")
	}
	size := le.Uint32(b[4:])
	if size > geometryStruct {
		return g, fmt.Errorf("geometry of %d bytes has fields this reader does not know", size)
	}
	if size < 40 || sum(b[:8], make([]byte, 32), b[40:size]) != [32]byte(b[8:40]) {
		return g, errors.New("the geometry's checksum does not match")
	}
	if size != geometryStruct {
		return g, fmt.Errorf("geometry of %d bytes", size)
	}
	g = Geometry{MetadataMaxSize: le.Uint32(b[40:]), MetadataSlotCount: le.Uint32(b[44:]), LogicalBlockSize: le.Uint32(b[48:])}
	if g.MetadataSlotCount == 0 || g.MetadataMaxSize == 0 || g.MetadataMaxSize%SectorSize != 0 || g.LogicalBlockSize%SectorSize != 0 {
		return g, errors.New("the geometry's slot count, metadata size or block size is not usable")
	}
	return g, nil
}

// ReadGeometry reads the primary geometry, or else its backup, checked as
// liblp checks it.
func ReadGeometry(r io.ReaderAt) (Geometry, error) {
	var errs []error
	for _, at := range []int64{reserved, reserved + geometrySize} {
		b := make([]byte, geometrySize)
		if _, err := r.ReadAt(b, at); err != nil {
			errs = append(errs, fmt.Errorf("geometry at %d: %w", at, err))
			continue
		}
		g, err := parseGeometry(b)
		if err == nil {
			return g, nil
		}
		errs = append(errs, fmt.Errorf("geometry at %d: %w", at, err))
	}
	return Geometry{}, errors.Join(errs...)
}

// ParseMetadata reads one copy of the metadata, checked as liblp checks it:
// versions 10.0 to 10.2, the header's and the tables' checksums, the
// tables' bounds and entry sizes, every index in range, the metadata before
// the first sector partitions may take.
func ParseMetadata(raw []byte, g Geometry) (*Metadata, error) {
	if len(raw) < headerV10 {
		return nil, errors.New("metadata cut short")
	}
	if le.Uint32(raw) != headerMagic {
		return nil, errors.New("no metadata header magic")
	}
	m := &Metadata{Major: le.Uint16(raw[4:]), Minor: le.Uint16(raw[6:])}
	if m.Major != majorVersion || m.Minor > minorMax {
		return nil, fmt.Errorf("metadata version %d.%d", m.Major, m.Minor)
	}
	hsize, want := le.Uint32(raw[8:]), uint32(headerV10)
	if m.Minor >= 2 {
		want = headerV12
	}
	if hsize != want || len(raw) < int(hsize) {
		return nil, fmt.Errorf("a header of %d bytes for version %d.%d", hsize, m.Major, m.Minor)
	}
	if sum(raw[:12], make([]byte, 32), raw[44:hsize]) != [32]byte(raw[12:44]) {
		return nil, errors.New("the metadata header's checksum does not match")
	}
	tsize := le.Uint32(raw[44:])
	type desc struct{ off, n, size uint32 }
	var descs [4]desc
	for i, entry := range []uint32{partitionEntry, extentEntry, groupEntry, deviceEntry} {
		d := desc{le.Uint32(raw[80+12*i:]), le.Uint32(raw[84+12*i:]), le.Uint32(raw[88+12*i:])}
		if d.off > tsize || uint64(tsize-d.off) < uint64(d.n)*uint64(d.size) {
			return nil, errors.New("a table is out of bounds")
		}
		if d.size != entry {
			return nil, errors.New("a table's entry size")
		}
		descs[i] = d
	}
	if tsize > g.MetadataMaxSize {
		return nil, errors.New("the tables are larger than a metadata slot")
	}
	if uint64(len(raw)) < uint64(hsize)+uint64(tsize) {
		return nil, errors.New("metadata cut short")
	}
	body := raw[hsize : hsize+tsize]
	if sum(body) != [32]byte(raw[48:80]) {
		return nil, errors.New("the metadata tables' checksum does not match")
	}
	m.HeaderTail = slices.Clone(raw[headerV10:hsize])
	entry := func(d desc, i uint32) []byte { return body[d.off+i*d.size : d.off+(i+1)*d.size] }
	var extents []Extent
	for i := range descs[1].n {
		b := entry(descs[1], i)
		extents = append(extents, Extent{Sectors: le.Uint64(b), Type: le.Uint32(b[8:]), Target: le.Uint64(b[12:]), Device: le.Uint32(b[20:])})
	}
	for i := range descs[2].n {
		b := entry(descs[2], i)
		m.Groups = append(m.Groups, Group{Name: name(b[:nameLen]), Flags: le.Uint32(b[36:]), MaximumSize: le.Uint64(b[40:])})
	}
	for i := range descs[3].n {
		b := entry(descs[3], i)
		m.BlockDevices = append(m.BlockDevices, BlockDevice{FirstLogicalSector: le.Uint64(b), Alignment: le.Uint32(b[8:]),
			AlignmentOffset: le.Uint32(b[12:]), Size: le.Uint64(b[16:]), Name: name(b[24:60]), Flags: le.Uint32(b[60:])})
	}
	for i := range descs[0].n {
		b := entry(descs[0], i)
		p := Partition{Name: name(b[:nameLen]), Attributes: le.Uint32(b[36:]), Group: le.Uint32(b[48:])}
		first, n := le.Uint32(b[40:]), le.Uint32(b[44:])
		if p.Attributes&^attrMask[m.Minor] != 0 || uint64(first)+uint64(n) > uint64(len(extents)) || p.Group >= uint32(len(m.Groups)) {
			return nil, fmt.Errorf("partition %s: attributes, extents or group out of range", p.Name)
		}
		p.Extents = slices.Clone(extents[first : first+n])
		m.Partitions = append(m.Partitions, p)
	}
	for _, e := range extents {
		if e.Type == TargetLinear && e.Device >= uint32(len(m.BlockDevices)) {
			return nil, errors.New("an extent on no block device")
		}
	}
	if len(m.BlockDevices) == 0 {
		return nil, errors.New("no super block device")
	}
	if g.totalMetadata() > m.BlockDevices[0].FirstLogicalSector*SectorSize {
		return nil, errors.New("the metadata overlaps the partitions")
	}
	return m, nil
}

// ReadSlot reads slot's copy of the metadata: its primary, or else its
// backup (backup true).
func ReadSlot(r io.ReaderAt, g Geometry, slot int) (m *Metadata, backup bool, err error) {
	if slot < 0 || slot >= int(g.MetadataSlotCount) {
		return nil, false, fmt.Errorf("no metadata slot %d (%d slots)", slot, g.MetadataSlotCount)
	}
	var errs []error
	primary, second := g.Offsets(slot)
	for i, at := range []int64{primary, second} {
		b := make([]byte, g.MetadataMaxSize)
		if _, err := r.ReadAt(b, at); err != nil {
			errs = append(errs, fmt.Errorf("metadata at %d: %w", at, err))
			continue
		}
		m, err := ParseMetadata(b, g)
		if err == nil {
			return m, i == 1, nil
		}
		errs = append(errs, fmt.Errorf("metadata at %d: %w", at, err))
	}
	return nil, false, errors.Join(errs...)
}

// Marshal is the metadata as liblp serializes it: the header, then the
// tables of partitions, extents, groups and block devices back to back,
// each partition's extents together in the partitions' order.
func (m *Metadata) Marshal() []byte {
	var parts, exts, groups, devs []byte
	var nExt uint32
	for _, p := range m.Partitions {
		b := make([]byte, partitionEntry)
		putName(b, p.Name)
		le.PutUint32(b[36:], p.Attributes)
		le.PutUint32(b[40:], nExt)
		le.PutUint32(b[44:], uint32(len(p.Extents)))
		le.PutUint32(b[48:], p.Group)
		parts = append(parts, b...)
		for _, e := range p.Extents {
			x := make([]byte, extentEntry)
			le.PutUint64(x, e.Sectors)
			le.PutUint32(x[8:], e.Type)
			le.PutUint64(x[12:], e.Target)
			le.PutUint32(x[20:], e.Device)
			exts = append(exts, x...)
			nExt++
		}
	}
	for _, g := range m.Groups {
		b := make([]byte, groupEntry)
		putName(b, g.Name)
		le.PutUint32(b[36:], g.Flags)
		le.PutUint64(b[40:], g.MaximumSize)
		groups = append(groups, b...)
	}
	for _, d := range m.BlockDevices {
		b := make([]byte, deviceEntry)
		le.PutUint64(b, d.FirstLogicalSector)
		le.PutUint32(b[8:], d.Alignment)
		le.PutUint32(b[12:], d.AlignmentOffset)
		le.PutUint64(b[16:], d.Size)
		copy(b[24:60], d.Name)
		le.PutUint32(b[60:], d.Flags)
		devs = append(devs, b...)
	}
	body := slices.Concat(parts, exts, groups, devs)
	h := make([]byte, headerV10+len(m.HeaderTail))
	le.PutUint32(h, headerMagic)
	le.PutUint16(h[4:], m.Major)
	le.PutUint16(h[6:], m.Minor)
	le.PutUint32(h[8:], uint32(len(h)))
	le.PutUint32(h[44:], uint32(len(body)))
	bs := sum(body)
	copy(h[48:80], bs[:])
	at := 0
	for i, t := range []struct {
		b    []byte
		size int
	}{{parts, partitionEntry}, {exts, extentEntry}, {groups, groupEntry}, {devs, deviceEntry}} {
		le.PutUint32(h[80+12*i:], uint32(at))
		le.PutUint32(h[84+12*i:], uint32(len(t.b)/t.size))
		le.PutUint32(h[88+12*i:], uint32(t.size))
		at += len(t.b)
	}
	copy(h[headerV10:], m.HeaderTail)
	hs := sum(h)
	copy(h[12:44], hs[:])
	return append(h, body...)
}

// Partition is the partition called name.
func (m *Metadata) Partition(name string) (*Partition, bool) {
	for i := range m.Partitions {
		if m.Partitions[i].Name == name {
			return &m.Partitions[i], true
		}
	}
	return nil, false
}

func (m *Metadata) clone() *Metadata {
	c := *m
	c.HeaderTail = slices.Clone(m.HeaderTail)
	c.Groups = slices.Clone(m.Groups)
	c.BlockDevices = slices.Clone(m.BlockDevices)
	c.Partitions = slices.Clone(m.Partitions)
	for i := range c.Partitions {
		c.Partitions[i].Extents = slices.Clone(m.Partitions[i].Extents)
	}
	return &c
}

type span struct{ from, to uint64 }

// used is every linear extent on super's first block device, sorted, each
// within the sectors partitions may take and none over another.
func (m *Metadata) used() ([]span, error) {
	d := m.BlockDevices[0]
	end := d.Size / SectorSize
	var spans []span
	for _, p := range m.Partitions {
		for _, e := range p.Extents {
			if e.Type != TargetLinear {
				continue
			}
			if e.Device != 0 || e.Target < d.FirstLogicalSector || e.Target+e.Sectors > end || e.Target+e.Sectors < e.Target {
				return nil, fmt.Errorf("%s: an extent off super's sectors %d to %d (sectors %d to %d of block device %d)",
					p.Name, d.FirstLogicalSector, end, e.Target, e.Target+e.Sectors, e.Device)
			}
			spans = append(spans, span{e.Target, e.Target + e.Sectors})
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	for i := 1; i < len(spans); i++ {
		if spans[i].from < spans[i-1].to {
			return nil, fmt.Errorf("two extents overlap at sector %d", spans[i].from)
		}
	}
	return spans, nil
}

// unit is the sectors new extents start on and are made of: the block
// device's alignment, else a 4 KiB logical block.
func (m *Metadata) unit() uint64 {
	if a := m.BlockDevices[0].Alignment; a >= SectorSize {
		return uint64(a) / SectorSize
	}
	return 4096 / SectorSize
}

// free is super's free space as new extents may take it: each gap between
// the extents from its first aligned sector, in whole units.
func (m *Metadata) free() ([]span, error) {
	used, err := m.used()
	if err != nil {
		return nil, err
	}
	d := m.BlockDevices[0]
	unit, off := m.unit(), uint64(d.AlignmentOffset)/SectorSize%m.unit()
	var gaps []span
	at := d.FirstLogicalSector
	for _, s := range append(used, span{d.Size / SectorSize, d.Size / SectorSize}) {
		from := at
		if r := (from + unit - off) % unit; r != 0 {
			from += unit - r
		}
		if s.from > from && (s.from-from)/unit > 0 {
			gaps = append(gaps, span{from, from + (s.from-from)/unit*unit})
		}
		at = max(at, s.to)
	}
	return gaps, nil
}

// Free is the bytes new extents may take in super.
func (m *Metadata) Free() (uint64, error) {
	gaps, err := m.free()
	var n uint64
	for _, g := range gaps {
		n += g.to - g.from
	}
	return n * SectorSize, err
}

// Grow is a copy of m in which the partition name holds at least size
// bytes, rounded up to whole units of the block device's alignment: its
// extents as they are, then new ones from the lowest free space of super
// (the last one extended where the new one follows it). A partition that
// holds the size already stays as it is. The partition's group must hold
// it (NoRoom), and super have the room (NoRoom); no extent of another
// partition is taken.
func (m *Metadata) Grow(name string, size uint64) (*Metadata, error) {
	c := m.clone()
	p, ok := c.Partition(name)
	if !ok {
		return nil, fmt.Errorf("no logical partition %s", name)
	}
	unit := c.unit() * SectorSize
	want := (size + unit - 1) / unit * unit
	have := p.Size()
	if want <= have {
		return c, nil
	}
	g := c.Groups[p.Group]
	if g.MaximumSize > 0 {
		var others uint64
		for _, q := range c.Partitions {
			if q.Group == p.Group && q.Name != name {
				others += q.Size()
			}
		}
		if others+want > g.MaximumSize {
			reason := fmt.Sprintf("%s would be %d bytes, its group %s may hold %d", name, want, g.Name, g.MaximumSize)
			if others > 0 {
				reason += fmt.Sprintf(" with its other partitions' %d", others)
			}
			return nil, &NoRoom{reason}
		}
	}
	gaps, err := c.free()
	if err != nil {
		return nil, err
	}
	var free uint64
	for _, s := range gaps {
		free += (s.to - s.from) * SectorSize
	}
	if free < want-have {
		return nil, &NoRoom{fmt.Sprintf("%s would be %d bytes, %d more than now: super has %d bytes free", name, want, want-have, free)}
	}
	left := (want - have) / SectorSize
	for _, s := range gaps {
		if left == 0 {
			break
		}
		n := min(left, s.to-s.from)
		if k := len(p.Extents) - 1; k >= 0 && p.Extents[k].Type == TargetLinear && p.Extents[k].Device == 0 &&
			p.Extents[k].Target+p.Extents[k].Sectors == s.from {
			p.Extents[k].Sectors += n
		} else {
			p.Extents = append(p.Extents, Extent{Sectors: n, Type: TargetLinear, Target: s.from})
		}
		left -= n
	}
	if _, err := c.used(); err != nil {
		return nil, err
	}
	return c, nil
}

// File is super: a partition's device, or an image of it.
type File interface {
	io.ReaderAt
	io.WriterAt
	Sync() error
}

// WriteSlot writes blob as slot's copy of the metadata, its primary and
// its backup: first the one of the two that does not check out now (the
// backup when both do), then the other, each synced before the next, so
// that a write cut short leaves a copy that checks out, the old or the new,
// wherever one did before.
func WriteSlot(f File, g Geometry, slot int, blob []byte) error {
	if slot < 0 || slot >= int(g.MetadataSlotCount) {
		return fmt.Errorf("no metadata slot %d (%d slots)", slot, g.MetadataSlotCount)
	}
	if len(blob) > int(g.MetadataMaxSize) {
		return fmt.Errorf("the metadata is %d bytes, more than a slot's %d", len(blob), g.MetadataMaxSize)
	}
	primary, backup := g.Offsets(slot)
	order := []int64{backup, primary}
	b := make([]byte, g.MetadataMaxSize)
	if _, err := f.ReadAt(b, primary); err == nil {
		if _, err := ParseMetadata(b, g); err != nil {
			order = []int64{primary, backup}
		}
	}
	for _, at := range order {
		if _, err := f.WriteAt(blob, at); err != nil {
			return fmt.Errorf("writing metadata slot %d's copy at %d: %w", slot, at, err)
		}
		if err := f.Sync(); err != nil {
			return fmt.Errorf("syncing metadata slot %d's copy at %d: %w", slot, at, err)
		}
	}
	return nil
}
