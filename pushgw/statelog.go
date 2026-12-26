package pushgw

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/kario-os/kario/statefile"
)

// The state on the disk is a snapshot, the state file as json.Marshal
// makes it (written whole with its copy, statefile.WriteKeep), and beside
// it a log of the writes since (docs/21 §5): a first line naming the
// snapshot it follows (logFormat, then the snapshot's SHA-256 in hex),
// then a record a write: the payload's length and CRC-32C (big-endian, 4
// bytes each) and the payload, the sequence, the write's number, the
// number of the snapshot before the log's and the devices changed since
// the last write, each whole as the state file has it
// ({"seq":…,"write":…,"prev":…,"devices":{…}}). Every write, a record or
// a snapshot, is numbered one past the last, and a snapshot carries its
// number and the one of the snapshot before it. A load replays the
// records in order over the snapshot, up to the first one cut short or
// damaged. Of a log that follows another snapshot, written right after
// this one, it replays the records numbered past this one: a copy of the
// files made while the gateway ran (a backup) may pair a snapshot with the
// log of the next one, whose records are all newer. Other such logs are
// not replayed: the log a kill left beside a later snapshot, which holds
// what it does; a log left beside a state put back by hand; a log beside
// a snapshot written by a gateway that numbers no writes, or reads no
// log, after it. Once the log passes logLimit a snapshot is written and
// the log restarts after it.

const (
	logSuffix = ".log"
	logFormat = "pushgw-log 1"
	recHead   = 8
)

// A snapshot is due once the log passes logTimes the last one, but at
// least logMin and at most logMax (docs/21 §5 says why these).
var (
	logTimes int64 = 4
	logMin   int64 = 1 << 20
	logMax   int64 = 64 << 20
)

func logLimit(snapshot int) int64 {
	return min(max(logTimes*int64(snapshot), logMin), logMax)
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// errLog: the log is there but this gateway cannot read it, or it is of a
// format it does not know. New fails rather than lose what it holds.
var errLog = errors.New("its log")

// readState is the state saved at path: the snapshot, from its copy when
// it is damaged (bak) or is the snapshot written right after it, and the
// log after it replayed (records: how many it applied). WriteKeep writes
// the file before its copy, so only a copy of the files made while the
// gateway ran has a later copy: the file read before a snapshot, its copy
// after it. A later copy that is not the next snapshot is not read: the
// file was put back by hand (or copied two snapshots before its copy).
// st.Write is the highest number read, the copy's too, so that the
// gateway numbers its next write past them all.
func readState(path string) (st savedState, bak bool, records int, err error) {
	raw, bak, err := statefile.Read(path, func(raw []byte) error {
		st = savedState{}
		return json.Unmarshal(raw, &st)
	})
	if err != nil {
		return savedState{}, false, 0, err
	}
	var kept struct {
		Write int64 `json:"write"`
		Prev  int64 `json:"prev"`
	}
	if !bak {
		k, err := os.ReadFile(path + statefile.Bak)
		switch {
		case err != nil || json.Unmarshal(k, &kept) != nil || st.Write == 0 || kept.Write <= st.Write:
		case kept.Prev != st.Write:
			log.Printf("state %s: its copy is a later snapshot (write %d) but not the one after the file's (write %d): the file was put back by hand, or copied two snapshots before its copy; read the file", path, kept.Write, st.Write)
		default:
			var later savedState
			if json.Unmarshal(k, &later) == nil {
				log.Printf("state %s: its copy is the next snapshot (write %d, the file's %d: a copy of the state made while the gateway ran); read from it", path, kept.Write, st.Write)
				raw, st = k, later
			}
		}
	}
	st.snap = st.Write
	records, err = replay(path, sha256.Sum256(raw), &st)
	if err != nil {
		return savedState{}, false, 0, err
	}
	st.Write = max(st.Write, kept.Write)
	return st, bak, records, nil
}

// replay applies to st, the snapshot at path whose SHA-256 is sum, the
// records of the log beside it that it does not hold, and returns how
// many: every one of a log that follows it; of a log that follows the
// snapshot written right after st (its records' prev is st's number),
// those numbered past st when st is numbered. st's number becomes the
// highest of the log's whole records, applied or not, so that the gateway
// numbers its next write past every one of them.
func replay(path string, sum [sha256.Size]byte, st *savedState) (int, error) {
	lp := path + logSuffix
	raw, err := os.ReadFile(lp)
	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && len(raw) == 0:
		return 0, nil
	case err != nil:
		return 0, fmt.Errorf("%w %s: %w", errLog, lp, err)
	}
	first, body, _ := bytes.Cut(raw, []byte("\n"))
	format, follows, _ := bytes.Cut(first, []byte(" sha256:"))
	switch {
	case bytes.HasPrefix(format, []byte("pushgw-log ")) && string(format) != logFormat:
		return 0, fmt.Errorf("%w %s: %q, a format this gateway does not read", errLog, lp, format)
	case string(format) != logFormat:
		log.Printf("state %s: its log's first line is damaged; not replayed", path)
		return 0, nil
	}
	all, past := string(follows) == hex.EncodeToString(sum[:]), st.Write
	if !all && past == 0 {
		log.Printf("state %s: its log follows another snapshot (one written after it holds what it did); not replayed", path)
	}
	if st.Devices == nil {
		st.Devices = map[string]*device{}
	}
	n := 0
	for at, i := 0, 1; at < len(body); i++ {
		rest := body[at:]
		size := 0
		if len(rest) >= recHead {
			size = int(binary.BigEndian.Uint32(rest))
		}
		if len(rest) < recHead || size > len(rest)-recHead {
			log.Printf("state %s: the last record of its log is cut short (a kill or a power cut in its write); not replayed", path)
			break
		}
		payload := rest[recHead : recHead+size]
		var rec savedState
		if crc32.Checksum(payload, castagnoli) != binary.BigEndian.Uint32(rest[4:]) || json.Unmarshal(payload, &rec) != nil {
			if after := len(rest) - recHead - size; after > 0 {
				log.Printf("state %s: record %d of its log is damaged; it and the %d bytes after it not replayed", path, i, after)
			} else {
				log.Printf("state %s: the last record of its log is damaged (a power cut in its write); not replayed", path)
			}
			break
		}
		at += recHead + size
		st.Write = max(st.Write, rec.Write)
		if !all && (past == 0 || rec.Prev != past || rec.Write <= past) {
			continue
		}
		maps.Copy(st.Devices, rec.Devices)
		st.Seq = max(st.Seq, rec.Seq)
		n++
	}
	switch {
	case all || past == 0:
	case n > 0:
		log.Printf("state %s: its log follows the next snapshot, which is not here (a copy of the state made while the gateway ran); its %d records numbered past this one's write %d replayed", path, n, past)
	default:
		log.Printf("state %s: its log follows another snapshot and has no record of the one after this one's write %d (this one holds what the log did, or was put back by hand); not replayed", path, past)
	}
	return n, nil
}

// whole is the state file: the key, the sequence, the numbers and every
// device's entry.
func (o *stateOut) whole(key string, seq int) []byte {
	buf := append(o.buf[:0], `{"key":"`...)
	buf = append(buf, key...)
	buf = append(buf, `","seq":`...)
	buf = strconv.AppendInt(buf, int64(seq), 10)
	buf = o.numbers(buf)
	buf = append(buf, `,"devices":{`...)
	for i, id := range o.ids {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = append(buf, o.entries[id]...)
	}
	o.buf = append(buf, "}}"...)
	return o.buf
}

// numbers appends the write's number and the snapshot before the last
// one's, as json.Marshal does savedState's (prev omitted when 0).
func (o *stateOut) numbers(buf []byte) []byte {
	buf = append(buf, `,"write":`...)
	buf = strconv.AppendInt(buf, o.writes, 10)
	if o.prev > 0 {
		buf = append(buf, `,"prev":`...)
		buf = strconv.AppendInt(buf, o.prev, 10)
	}
	return buf
}

// next numbers a snapshot: one past the last write, after the last
// snapshot.
func (o *stateOut) next() {
	o.writes++
	o.prev, o.snap = o.snap, o.writes
}

// snapshot writes the whole state, then starts a log that follows it. The
// log before is not appended to again whatever happens: a WriteKeep that
// fails may have replaced the file already (its copy not), and a load
// replays no log over a snapshot it does not follow. Without a log the
// next write is a snapshot again.
func (o *stateOut) snapshot(path, key string, seq int) {
	o.closeLog()
	o.next()
	buf := o.whole(key, seq)
	if err := statefile.WriteKeep(path, buf, 0o600); err != nil {
		log.Printf("saving state: %v", err)
		return
	}
	o.key = key
	sum := sha256.Sum256(buf)
	first := []byte(logFormat + " sha256:" + hex.EncodeToString(sum[:]) + "\n")
	lp := path + logSuffix
	if err := statefile.Write(lp, first, 0o600); err != nil {
		log.Printf("saving state: %v", err)
		return
	}
	f, err := os.OpenFile(lp, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		log.Printf("saving state: %v", err)
		return
	}
	o.log, o.logged, o.limit = f, int64(len(first)), logLimit(len(buf))
}

// logChanges appends a record of the devices changed and syncs the log. A
// failure closes the log, so the next write is a snapshot, which holds
// what the record did; a load stops at what the failure left of it.
func (o *stateOut) logChanges(changed map[string]*device, seq int) {
	o.writes++
	rec := append(o.rec[:0], make([]byte, recHead)...)
	rec = append(rec, `{"seq":`...)
	rec = strconv.AppendInt(rec, int64(seq), 10)
	rec = o.numbers(rec)
	rec = append(rec, `,"devices":{`...)
	for i, id := range slices.Sorted(maps.Keys(changed)) {
		if i > 0 {
			rec = append(rec, ',')
		}
		rec = append(rec, o.entries[id]...)
	}
	rec = append(rec, "}}"...)
	binary.BigEndian.PutUint32(rec, uint32(len(rec)-recHead))
	binary.BigEndian.PutUint32(rec[4:], crc32.Checksum(rec[recHead:], castagnoli))
	o.rec = rec
	_, err := o.log.Write(rec)
	if err == nil {
		err = statefile.SyncFile(o.log.Name())
	}
	if err != nil {
		log.Printf("saving state: %v", err)
		o.closeLog()
		return
	}
	o.logged += int64(len(rec))
}

func (o *stateOut) closeLog() {
	if o.log != nil {
		_ = o.log.Close()
		o.log = nil
	}
}

// fold writes the whole state and removes the log.
func (o *stateOut) fold(path, key string, seq int) error {
	o.closeLog()
	o.next()
	if err := statefile.WriteKeep(path, o.whole(key, seq), 0o600); err != nil {
		return err
	}
	o.key = key
	return removeLog(path)
}

func removeLog(path string) error {
	if err := os.Remove(path + logSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	statefile.SyncDir(filepath.Dir(path))
	return nil
}

// Fold writes the whole state at once and removes the log, so that the
// state file alone holds it. A gateway calls it as it stops, after its
// last change: one that reads no log (any from before 2026-12-23) may
// start on the file next (docs/21 §5). Changes after it are saved as
// before, the next write a whole one.
func (g *Gateway) Fold() error {
	if g.statePath == "" {
		return nil
	}
	g.wmu.Lock()
	defer g.wmu.Unlock()
	g.mu.Lock()
	b := g.pending
	g.pending = nil
	changed, key, seq := g.take()
	g.mu.Unlock()
	g.out.update(changed)
	err := g.out.fold(g.statePath, key, seq)
	if b != nil {
		close(b.done)
	}
	return err
}

// FoldState folds the log of the state file at path into it, for a program
// that moves the file before a gateway opens it (statefile.MoveAtStart
// moves the file and its copy only). Without a log, or without a state
// file, it does nothing.
func FoldState(path string) error {
	if _, err := os.Lstat(path + logSuffix); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	st, _, records, err := readState(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	if records > 0 {
		st.Write, st.Prev = st.Write+1, st.snap
		raw, err := json.Marshal(st)
		if err != nil {
			return err
		}
		if err := statefile.WriteKeep(path, raw, 0o600); err != nil {
			return err
		}
	}
	return removeLog(path)
}
