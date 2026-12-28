package cryptbench

import (
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
)

const (
	chunk = 1 << 20
	block = 4096
)

// meter measures a directory: a file of size bytes written and read in
// 1 MiB chunks, then random 4 KiB writes and reads of it, one at a time.
// Writes end with fsync; the caches are dropped before each read, so that
// it comes from the disk and is decrypted again.
type meter struct {
	env    *Env
	size   int64
	random int
	data   []byte
}

func newMeter(e *Env, size int64, random int) (*meter, error) {
	m := &meter{env: e, size: size, random: random, data: make([]byte, chunk)}
	if size < block {
		return nil, fmt.Errorf("a file of %d bytes is too small to measure", size)
	}
	if _, err := io.ReadFull(e.Rand, m.data); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *meter) op(where string, inline bool, path Path, op string, bytes int64, ops int, f func() error) (Measure, error) {
	e := m.env
	c0, o0, t0 := e.CPUBusy(), e.Own(), e.Now()
	err := f()
	me := Measure{Where: where, Inline: inline, Path: path, Op: op, Bytes: bytes, Ops: ops,
		Secs: e.Now().Sub(t0).Seconds(), CPU: (e.CPUBusy() - c0).Seconds(), Own: (e.Own() - o0).Seconds()}
	if err != nil {
		me.Err = err.Error()
	}
	return me, err
}

// dir measures the four ops in dir, whose files go through path; it stops
// at the first that fails.
func (m *meter) dir(where, dir string, inline bool, path Path) ([]Measure, error) {
	file := filepath.Join(dir, "seq")
	rnd := int64(m.random) * block
	steps := []struct {
		op    string
		ops   int
		bytes int64
		drop  bool
		f     func() error
	}{
		{SeqWrite, 0, m.size, false, func() error { return m.seqWrite(file) }},
		{SeqRead, 0, m.size, true, func() error { return m.seqRead(file) }},
		{RandWrite, m.random, rnd, false, func() error { return m.randWrite(file) }},
		{RandRead, m.random, rnd, true, func() error { return m.randRead(file) }},
	}
	var out []Measure
	for _, s := range steps {
		if s.bytes == 0 {
			continue
		}
		if s.drop {
			if err := m.env.DropCaches(); err != nil {
				return out, fmt.Errorf("dropping the caches: %w", err)
			}
		}
		me, err := m.op(where, inline, path, s.op, s.bytes, s.ops, s.f)
		out = append(out, me)
		if err != nil {
			return out, fmt.Errorf("%s %s: %w", where, s.op, err)
		}
	}
	return out, nil
}

func (m *meter) seqWrite(file string) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	for left := m.size; left > 0; left -= chunk {
		if _, err := f.Write(m.data[:min(left, chunk)]); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (m *meter) seqRead(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.CopyBuffer(io.Discard, f, make([]byte, chunk))
	if err == nil && n != m.size {
		err = fmt.Errorf("read %d bytes of %d", n, m.size)
	}
	return err
}

// offsets are the random ops' blocks, the same in every run.
func (m *meter) offsets() []int64 {
	r := rand.New(rand.NewPCG(0x6b6172696f, uint64(m.size)))
	off := make([]int64, m.random)
	for i := range off {
		off[i] = r.Int64N(m.size/block) * block
	}
	return off
}

func (m *meter) randWrite(file string) error {
	f, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	for i, off := range m.offsets() {
		b := (i % (chunk / block)) * block
		if _, err := f.WriteAt(m.data[b:b+block], off); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (m *meter) randRead(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := adviseRandom(f); err != nil {
		return err
	}
	buf := make([]byte, block)
	for _, off := range m.offsets() {
		if _, err := f.ReadAt(buf, off); err != nil {
			return err
		}
	}
	return nil
}
