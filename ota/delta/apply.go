package delta

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"
	"time"

	"github.com/kario-os/kario/ota/delta/bsdiff"
	"github.com/kario-os/kario/ota/delta/xz"
	"github.com/kario-os/kario/ota/verity"
)

// Device is where a slot is written: a partition, or a file in tests.
type Device interface {
	io.ReaderAt
	io.WriterAt
	Sync() error
}

// ApplyConfig is what a payload is applied with.
type ApplyConfig struct {
	// Source is the running slot, on a phone read through its dm-verity
	// device so that every block read is verified; SourceSize its bytes.
	Source     io.ReaderAt
	SourceSize int64
	// SourceDesc is the running slot's descriptor. With it, and a root hash
	// in the manifest, the two root hashes must agree; otherwise the source
	// is hashed whole against the manifest.
	SourceDesc *verity.Descriptor
	// Target is the slot written, TargetSize its bytes.
	Target     Device
	TargetSize int64
	// TargetDesc is the target's signed descriptor: the manifest must
	// describe the same, and the slot written must come to its root hash.
	TargetDesc verity.Descriptor
	// Checkpoint, if set, is the file that records how far the install
	// got, for the next install of the payload to resume (resume.go);
	// CheckpointBytes, what is written between two (0: 32 MiB).
	Checkpoint      string
	CheckpointBytes uint64
	// Stop, if set, is asked before each operation and each piece: true
	// ends the install there with ErrStopped, its checkpoint recorded.
	Stop func() bool
	Log  func(format string, args ...any)
}

// Result is what an application did.
type Result struct {
	Ops      int
	Data     uint64 // payload bytes after the manifest
	Written  uint64 // slot bytes written, the hash tree included
	Duration time.Duration
	// Resumed: the operation the install resumed at (0: from the start),
	// and the piece of it (an operation in pieces stopped part way);
	// Skipped: the payload data before that, not read.
	Resumed      int
	ResumedPiece int
	Skipped      uint64
}

func hexSum(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Apply rebuilds the target slot from the source slot and the payload, read
// once from start to end. On an error the target holds no usable slot;
// nothing here marks a slot for boot.
func Apply(payload io.Reader, c ApplyConfig) (*Result, error) {
	start := time.Now()
	logf := c.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	id := sha256.New()
	m, err := ReadManifest(io.TeeReader(payload, id))
	if err != nil {
		if errors.As(err, new(readError)) {
			stalledBeforeManifest(c.Checkpoint, logf)
		}
		return nil, err
	}
	want, _ := m.Descriptor()
	if !want.Equal(c.TargetDesc) {
		return nil, errors.New("delta: the payload is not for the slot image the signed descriptor describes")
	}
	tree := verity.TreeSize(want.DataBlocks)
	if c.TargetSize < int64(want.HashOffset+tree) {
		return nil, fmt.Errorf("delta: the target (%d bytes) is too small for the slot (%d bytes)", c.TargetSize, want.HashOffset+tree)
	}
	if c.SourceSize < int64(m.Source.Size) {
		return nil, errors.New("delta: the payload is for another system version than the one running (the slot is smaller)")
	}
	if err := checkSource(m, c); err != nil {
		return nil, err
	}
	logf("applying %d operations (%d bytes of data) from %s to %s", len(m.Ops), m.DataSize(), orUnknown(m.Source.Version), orUnknown(m.Target.Version))
	res := &Result{Ops: len(m.Ops), Data: m.DataSize()}
	cp, err := resume(m, hexSum(id), c, payload, res, logf)
	if err != nil {
		return nil, err
	}
	for i := res.Resumed; i < len(m.Ops); i++ {
		op := m.Ops[i]
		var err error
		if c.Stop != nil && c.Stop() {
			err = ErrStopped
		} else if len(op.Pieces) > 0 {
			first := 0
			if i == res.Resumed {
				first = res.ResumedPiece
			}
			err = applyPieces(i, op, first, payload, c, cp, res)
		} else if err = applyOp(op, payload, c); err == nil {
			res.Written += blocks(op.Dst) * BlockSize
		}
		if err != nil {
			cp.failed(err)
			if errors.Is(err, ErrStopped) {
				return nil, err
			}
			return nil, fmt.Errorf("delta: operation %d (%s): %w", i, op.Type, err)
		}
		if err := cp.done(i+1, 0, res.Written, i+1 == len(m.Ops)); err != nil {
			cp.finished()
			return nil, err
		}
	}
	// Whatever the read-back finds, nothing is left to resume.
	defer cp.finished()
	if err := c.Target.Sync(); err != nil {
		return nil, fmt.Errorf("delta: %w", err)
	}
	// Read back from the device, not the page cache, what the tree is built over.
	dropCache(c.Target)
	h, whole := verity.NewHasher(want.Salt, want.DataBlocks), sha256.New()
	buf := make([]byte, 1<<20)
	for off := uint64(0); off < m.Target.Size; {
		n := min(uint64(len(buf)), m.Target.Size-off)
		if _, err := c.Target.ReadAt(buf[:n], int64(off)); err != nil {
			return nil, fmt.Errorf("delta: reading the slot back: %w", err)
		}
		_, _ = h.Write(buf[:n])
		whole.Write(buf[:n])
		off += n
	}
	if hexSum(whole) != m.Target.SHA256 {
		return nil, errors.New("delta: the slot written is not the target image (SHA-256)")
	}
	t, root, err := h.Tree()
	if err != nil {
		return nil, fmt.Errorf("delta: %w", err)
	}
	if root != want.RootHash {
		return nil, errors.New("delta: the slot's verity root hash is not the signed one")
	}
	if _, err := c.Target.WriteAt(t, int64(want.HashOffset)); err != nil {
		return nil, fmt.Errorf("delta: writing the hash tree: %w", err)
	}
	if err := c.Target.Sync(); err != nil {
		return nil, fmt.Errorf("delta: %w", err)
	}
	res.Written += uint64(len(t))
	res.Duration = time.Since(start)
	logf("slot written: %d bytes in %s, root hash %x", res.Written, res.Duration.Round(time.Millisecond), root)
	return res, nil
}

func orUnknown(v string) string {
	if v == "" {
		return "(unnamed)"
	}
	return v
}

func checkSource(m *Manifest, c ApplyConfig) error {
	wrong := errors.New("delta: the payload is for another system version than the one running")
	if c.SourceDesc != nil && m.Source.RootHash != "" {
		if hex.EncodeToString(c.SourceDesc.RootHash[:]) != m.Source.RootHash || c.SourceDesc.DataBlocks*BlockSize != m.Source.Size {
			return wrong
		}
		return nil
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(c.Source, 0, int64(m.Source.Size))); err != nil {
		return fmt.Errorf("delta: reading the source: %w", err)
	}
	if hexSum(h) != m.Source.SHA256 {
		return wrong
	}
	return nil
}

// extentReader reads the stream over a list of extents, anywhere in it.
type extentReader struct {
	dev   io.ReaderAt
	ext   []Extent
	start []uint64 // where in the stream each extent begins
	size  int64
}

func newExtentReader(dev io.ReaderAt, ext []Extent) *extentReader {
	r := &extentReader{dev: dev, ext: ext, start: make([]uint64, len(ext))}
	var at uint64
	for i, e := range ext {
		r.start[i], at = at, at+e[1]*BlockSize
	}
	r.size = int64(at)
	return r
}

func (r *extentReader) ReadAt(p []byte, off int64) (int, error) {
	switch {
	case off < 0:
		return 0, errors.New("before its extents")
	case off >= r.size && len(p) > 0:
		return 0, io.EOF
	case len(p) == 0:
		return 0, nil
	}
	i, _ := slices.BinarySearch(r.start, uint64(off))
	if i == len(r.start) || r.start[i] > uint64(off) {
		i--
	}
	n := 0
	for ; len(p) > 0 && i < len(r.ext); i++ {
		e, in := r.ext[i], uint64(off)-r.start[i]
		k := min(uint64(len(p)), e[1]*BlockSize-in)
		if m, err := r.dev.ReadAt(p[:k], int64(e[0]*BlockSize+in)); uint64(m) < k {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return n + m, err
		}
		n, p, off = n+int(k), p[k:], off+int64(k)
	}
	if len(p) > 0 {
		return n, io.EOF
	}
	return n, nil
}

// checkedSource is op's source, its hash checked, to read as the
// operation needs it: a patch reads its old file through windows and
// never holds it whole. It is read twice, the second time without its
// hash: on a phone it is the running slot's dm-verity device, whose every
// block the kernel verifies, and the operation's result has its own hash.
func checkedSource(op Op, c ApplyConfig) (*extentReader, error) {
	r := newExtentReader(c.Source, op.Src)
	h := sha256.New()
	if err := hashExtents(c.Source, op.Src, uint64(r.size), h); err != nil {
		return nil, fmt.Errorf("reading the source: %w", err)
	}
	if hexSum(h) != op.SrcSHA256 {
		return nil, errors.New("the source blocks do not match their hash")
	}
	return r, nil
}

// extentWriter writes a stream over a list of extents.
type extentWriter struct {
	dev io.WriterAt
	ext []Extent
	off uint64 // into ext[0]
}

func (w *extentWriter) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		if len(w.ext) == 0 {
			return n, errors.New("more data than its destination")
		}
		e := w.ext[0]
		k := min(uint64(len(p)), e[1]*BlockSize-w.off)
		if _, err := w.dev.WriteAt(p[:k], int64(e[0]*BlockSize+w.off)); err != nil {
			return n, err
		}
		n += int(k)
		p = p[k:]
		if w.off += k; w.off == e[1]*BlockSize {
			w.ext, w.off = w.ext[1:], 0
		}
	}
	return n, nil
}

// skip moves the stream n bytes on without writing.
func (w *extentWriter) skip(n uint64) {
	for n > 0 && len(w.ext) > 0 {
		k := min(n, w.ext[0][1]*BlockSize-w.off)
		n -= k
		if w.off += k; w.off == w.ext[0][1]*BlockSize {
			w.ext, w.off = w.ext[1:], 0
		}
	}
}

// hashExtents hashes the first n bytes of the stream over ext on dev.
func hashExtents(dev io.ReaderAt, ext []Extent, n uint64, h hash.Hash) error {
	buf := make([]byte, 1<<20)
	for _, e := range ext {
		for off := uint64(0); off < e[1]*BlockSize && n > 0; {
			k := min(uint64(len(buf)), e[1]*BlockSize-off, n)
			if _, err := dev.ReadAt(buf[:k], int64(e[0]*BlockSize+off)); err != nil {
				return err
			}
			h.Write(buf[:k])
			off, n = off+k, n-k
		}
	}
	return nil
}

// applyPieces applies an operation in pieces as they arrive, from piece
// first on, checking each piece's hash before it is used; after each a
// checkpoint may record it done. A resumed operation hashes the result of
// the pieces before first back from the target, which the install that
// stopped wrote and synced before its checkpoint; their data is not read,
// so only the pieces' own hashes vouch for the data.
func applyPieces(i int, op Op, first int, payload io.Reader, c ApplyConfig, cp *checkpointer, res *Result) error {
	src, err := checkedSource(op, c)
	if err != nil {
		return err
	}
	dst := &extentWriter{dev: c.Target, ext: op.Dst}
	h, data := sha256.New(), sha256.New()
	if first > 0 {
		done := uint64(first) * op.Piece
		if err := hashExtents(c.Target, op.Dst, done, h); err != nil {
			return fmt.Errorf("reading back the pieces done: %w", err)
		}
		dst.skip(done)
		data = nil
	}
	out := io.MultiWriter(dst, h)
	patch := bsdiff.NewPatcher(src, src.size)
	var buf []byte
	for k := first; k < len(op.Pieces); k++ {
		if k > first && c.Stop != nil && c.Stop() {
			return ErrStopped
		}
		p := op.Pieces[k]
		buf = slices.Grow(buf[:0], int(p.Length))
		piece := buf[:p.Length]
		if _, err := io.ReadFull(payload, piece); err != nil {
			return readError{fmt.Errorf("reading piece %d: %w", k, err)}
		}
		if sum(piece) != p.SHA256 {
			return fmt.Errorf("piece %d does not match its hash", k)
		}
		if data != nil {
			data.Write(piece)
		}
		share := pieceShare(op, k)
		if err := patch.Apply(piece, int(share), out); err != nil {
			return fmt.Errorf("piece %d: %w", k, err)
		}
		res.Written += share
		if k+1 < len(op.Pieces) {
			if err := cp.done(i, k+1, res.Written, false); err != nil {
				return err
			}
		}
	}
	if len(dst.ext) != 0 {
		return errors.New("its result is shorter than its destination")
	}
	if hexSum(h) != op.DstSHA256 {
		return errors.New("its result does not match its hash")
	}
	if data != nil && hexSum(data) != op.DataSHA256 {
		return errors.New("its data does not match its hash")
	}
	return nil
}

func applyOp(op Op, payload io.Reader, c ApplyConfig) error {
	var data []byte
	if op.DataLength > 0 {
		data = make([]byte, op.DataLength)
		if _, err := io.ReadFull(payload, data); err != nil {
			return readError{fmt.Errorf("reading its data: %w", err)}
		}
		if sum(data) != op.DataSHA256 {
			return errors.New("its data does not match its hash")
		}
	}
	var src *extentReader
	if len(op.Src) > 0 {
		var err error
		if src, err = checkedSource(op, c); err != nil {
			return err
		}
	}
	size := blocks(op.Dst) * BlockSize
	dst := &extentWriter{dev: c.Target, ext: op.Dst}
	h := sha256.New()
	out := io.MultiWriter(dst, h)
	var err error
	switch op.Type {
	case Replace:
		if op.Compression == CompressXZ {
			if data, err = xz.DecodeTo(make([]byte, 0, size), data, int(size)); err != nil {
				return err
			}
		}
		_, err = out.Write(data)
	case SourceCopy:
		_, err = io.CopyBuffer(out, io.NewSectionReader(src, 0, src.size), make([]byte, min(src.size, 1<<20)))
	case SourceBsdiff:
		if n, perr := bsdiff.Size(data); perr != nil || uint64(n) != size {
			return errors.New("the patch is not for its destination")
		}
		err = bsdiff.ApplyAt(src, src.size, data, out)
	case Zero:
		zero := make([]byte, min(size, 1<<20))
		for left := size; left > 0 && err == nil; left -= min(left, uint64(len(zero))) {
			_, err = out.Write(zero[:min(left, uint64(len(zero)))])
		}
	}
	if err != nil {
		return err
	}
	if len(dst.ext) != 0 {
		return errors.New("its result is shorter than its destination")
	}
	if hexSum(h) != op.DstSHA256 {
		return errors.New("its result does not match its hash")
	}
	return nil
}

// memDevice is a slot in memory (the generator's own check of a payload).
type memDevice struct{ b []byte }

func (d *memDevice) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > int64(len(d.b)) {
		return 0, io.EOF
	}
	return copy(p, d.b[off:]), nil
}

func (d *memDevice) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > int64(len(d.b)) {
		return 0, errors.New("write outside the device")
	}
	return copy(d.b[off:], p), nil
}

func (d *memDevice) Sync() error { return nil }
