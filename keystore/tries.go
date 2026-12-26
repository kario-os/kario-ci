package keystore

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"strings"
	"syscall"

	"github.com/kario-os/kario/statefile"
)

// A PIN's counter file, beside its file (lock.tries beside lock.json),
// holds the software backend's count of its wrong tries in two slots of
// triesSlot bytes written in turn: "KPT1", the write's number and the
// count, little-endian, then the first 16 bytes of the SHA-256 of those.
// The newest whole slot is the count; a write cut short leaves the other.
// The file is made whole when the PIN is set (makeTries) and afterwards
// only overwritten in place (putTries): a new file and its rename, as
// statefile writes, need blocks a full disk does not have, and the count
// must reach the disk before the PIN is checked all the same. It is
// smaller than the PINs' files, so that a limit on file sizes refusing
// those (statefiletest.FailPast) stands for a full disk.
const (
	triesSlot = 32
	triesSize = 2 * triesSlot
)

var triesMagic = []byte("KPT1")

var errTriesSize = errors.New("not a counter file")

// triesPath is the counter file of the PIN whose file is at pinPath.
func triesPath(pinPath string) string { return strings.TrimSuffix(pinPath, ".json") + ".tries" }

func encodeTries(seq uint64, failures int) []byte {
	b := make([]byte, triesSlot)
	copy(b, triesMagic)
	binary.LittleEndian.PutUint64(b[4:], seq)
	binary.LittleEndian.PutUint32(b[12:], uint32(failures))
	sum := sha256.Sum256(b[:16])
	copy(b[16:], sum[:16])
	return b
}

// newestTries is the newest whole slot of a counter file's bytes, its
// number and its count; ok is false when neither slot is whole.
func newestTries(b []byte) (slot int, seq uint64, failures int, ok bool) {
	for i := 0; i < 2 && len(b) >= (i+1)*triesSlot; i++ {
		s := b[i*triesSlot : (i+1)*triesSlot]
		sum := sha256.Sum256(s[:16])
		if !bytes.Equal(s[:4], triesMagic) || !bytes.Equal(s[16:], sum[:16]) {
			continue
		}
		if n := binary.LittleEndian.Uint64(s[4:]); !ok || n > seq {
			slot, seq, failures, ok = i, n, int(binary.LittleEndian.Uint32(s[12:])), true
		}
	}
	return slot, seq, failures, ok
}

// readTries is the count in the counter file at path; ok is false when
// it is not there, not of its size or has no whole slot.
func readTries(path string) (failures int, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) != triesSize {
		return 0, false
	}
	_, _, failures, ok = newestTries(b)
	return failures, ok
}

// putTries writes failures into the counter file at path in place, into
// the slot that is not the newest whole one and numbered past it, and
// syncs it before it returns.
func putTries(path string, failures int) error {
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	b := make([]byte, triesSize+1)
	if n, _ := f.ReadAt(b, 0); n != triesSize {
		return errTriesSize
	}
	slot, seq, _, ok := newestTries(b[:triesSize])
	next := 0
	if ok && slot == 0 {
		next = 1
	}
	if _, err := f.WriteAt(encodeTries(seq+1, failures), int64(next*triesSlot)); err != nil {
		return err
	}
	return statefile.SyncFile(path)
}

// makeTries writes the counter file at path anew, whole, failures in its
// first slot.
func makeTries(path string, failures int) error {
	b := make([]byte, triesSize)
	copy(b, encodeTries(1, failures))
	return statefile.Write(path, b, 0o600)
}

// keepTries writes failures into the counter file at path: in place, or
// anew where there is none of its size to write into (a symbolic link is
// replaced, not written through).
func keepTries(path string, failures int) error {
	err := putTries(path, failures)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errTriesSize) || errors.Is(err, syscall.ELOOP) {
		err = makeTries(path, failures)
	}
	return err
}
