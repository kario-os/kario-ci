package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/statefile"
)

// The store keeps the chats in the app's data dir: chats.json, the summary
// the list draws from (each chat's name, last message, unread count, read
// position and draft), and a log per chat in msgs/, a JSON record a line,
// appended to. The summary is the commit point: it names each chat's log
// and how many of its bytes count, so a crash between a log's append and
// the summary leaves the state before both (what lies past the count is
// cut off at the next append). A compaction writes the chat's log anew
// under a new name, which the summary then names; the old one goes after.

// storeVersion is the format of chats.json and the logs. A later format
// keeps "version", a number, in chats.json: a store whose version is higher
// than this is left as it is, and nothing is written to it.
const storeVersion = 1

// compactAt: a chat's log is written anew once it holds at least this
// many deleted messages and no fewer than it has left.
const compactAt = 64

// retryAfter is the writer's wait after a write failed (a full disk).
const retryAfter = 10 * time.Second

const summaryName = "chats.json"

// record is a line of a chat's log: a message, the deletion of one (Del),
// or the chat the log belongs to (its first line).
type record struct {
	ID int `json:"id,omitempty"`
	// SID is the server's id of the message and Seq the account's sequence
	// number of the change that brought it, both empty until a server
	// gives them.
	SID   string `json:"sid,omitempty"`
	Seq   int64  `json:"seq,omitempty"`
	From  string `json:"from,omitempty"`
	Text  string `json:"text,omitempty"`
	Img   string `json:"img,omitempty"`
	Voice string `json:"voice,omitempty"` // a file in the data dir
	At    int64  `json:"at,omitempty"`    // Unix milliseconds
	Del   bool   `json:"del,omitempty"`

	Chat *chatMeta `json:"chat,omitempty"`
}

type chatMeta struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon,omitempty"`
}

type chatSum struct {
	chatMeta
	Pinned bool    `json:"pinned,omitempty"`
	Unread int     `json:"unread,omitempty"`
	Read   int     `json:"read,omitempty"` // the last message seen
	Draft  string  `json:"draft,omitempty"`
	Last   *record `json:"last,omitempty"`
	Count  int     `json:"count"`
	Dead   int     `json:"dead,omitempty"` // messages deleted since the log was written
	Log    string  `json:"log,omitempty"`
	Size   int64   `json:"size,omitempty"`
}

type summary struct {
	Version int       `json:"version"`
	NextID  int       `json:"next_id"`
	NextLog int       `json:"next_log"`
	Chats   []chatSum `json:"chats"`
}

type opKind int

const (
	opPut     opKind = iota // records appended to the chat's log
	opRewrite               // the chat's log written anew with these records
	opDrop                  // the chat and its log go
)

type op struct {
	chat string
	kind opKind
	recs []record
}

type batch struct {
	sum     *summary
	ops     []op
	waiters []chan struct{}
}

type logState struct {
	name string
	size int64
}

var errNewer = errors.New("written by a newer version")

// Tests watch the store's reads and writes.
var (
	readFile     = os.ReadFile
	openFile     = os.Open
	writeFile    = statefile.Write
	beforeCommit = func() {}
)

type store struct {
	dir string
	// frozen: why nothing is written, nil when the store is (a newer
	// version's store, or one that does not read).
	frozen error

	mu      sync.Mutex
	pending batch
	closing bool
	wake    chan struct{}
	done    chan struct{}

	// The writer's: each chat's log as the last summary written names it.
	logs    map[string]logState
	nextLog int
}

// openStore reads the summary of the store in dir, nothing else (a chat's
// messages are read when it opens), and starts its writer. The summary's
// Version is 0 when the store is empty.
func openStore(dir string) (*store, *summary) {
	s := &store{dir: dir, wake: make(chan struct{}, 1), done: make(chan struct{}), logs: map[string]logState{}}
	sum, err := s.readSummary()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		sum = &summary{}
	case errors.Is(err, statefile.ErrDamaged):
		log.Printf("chat store: %v; read again from the chats' logs", err)
		sum = s.rebuild()
	case err != nil:
		log.Printf("chat store: %v: kept as it is, nothing is saved", err)
		s.frozen = err
		close(s.done)
		return s, &summary{Version: storeVersion}
	}
	for _, c := range sum.Chats {
		if c.Log != "" {
			s.logs[c.ID] = logState{c.Log, c.Size}
		}
	}
	s.nextLog = sum.NextLog
	go s.run()
	return s, sum
}

func (s *store) msgsDir() string { return filepath.Join(s.dir, "msgs") }

func (s *store) readSummary() (*summary, error) {
	path := filepath.Join(s.dir, summaryName)
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	var head struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return nil, fmt.Errorf("%w: %s", statefile.ErrDamaged, path)
	}
	if head.Version > storeVersion {
		return nil, fmt.Errorf("%s: %w (%d, this one reads %d)", path, errNewer, head.Version, storeVersion)
	}
	var sum summary
	if json.Unmarshal(raw, &sum) != nil || sum.Version < 1 {
		return nil, fmt.Errorf("%w: %s", statefile.ErrDamaged, path)
	}
	return &sum, nil
}

// rebuild makes the summary again from the chats' logs, each read whole,
// when chats.json does not read; the damaged file is set aside.
func (s *store) rebuild() *summary {
	path := filepath.Join(s.dir, summaryName)
	if err := os.Rename(path, path+".damaged"); err != nil {
		log.Printf("chat store: %v", err)
	}
	sum := &summary{Version: storeVersion}
	ents, _ := os.ReadDir(s.msgsDir())
	newest := map[string]int{}
	for _, e := range ents {
		n, err := strconv.Atoi(strings.TrimSuffix(e.Name(), ".log"))
		if err != nil || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		sum.NextLog = max(sum.NextLog, n+1)
		f, err := openFile(filepath.Join(s.msgsDir(), e.Name()))
		if err != nil {
			continue
		}
		meta, recs, size, dead := parseLog(f)
		f.Close()
		if meta == nil || (newest[meta.ID] > n) {
			continue
		}
		newest[meta.ID] = n
		c := chatSum{chatMeta: *meta, Count: len(recs), Dead: dead, Log: e.Name(), Size: size}
		if len(recs) > 0 {
			last := recs[len(recs)-1]
			c.Last, c.Read = &last, last.ID
			sum.NextID = max(sum.NextID, last.ID)
		}
		i := 0
		for i < len(sum.Chats) && sum.Chats[i].ID != meta.ID {
			i++
		}
		if i == len(sum.Chats) {
			sum.Chats = append(sum.Chats, c)
		} else {
			sum.Chats[i] = c
		}
	}
	return sum
}

// parseLog reads a log's records: the chat it belongs to, its messages
// left, in order, the length of the records that read whole (a crash can
// cut the last one short) and how many it deletes.
func parseLog(r io.Reader) (meta *chatMeta, msgs []record, size int64, dead int) {
	br := bufio.NewReader(r)
	at := map[int]int{}
	gone := map[int]bool{}
	for {
		line, err := br.ReadBytes('\n')
		var rec record
		if err != nil || json.Unmarshal(line, &rec) != nil {
			break
		}
		size += int64(len(line))
		switch {
		case rec.Chat != nil:
			meta = rec.Chat
		case rec.Del:
			if _, ok := at[rec.ID]; ok && !gone[rec.ID] {
				gone[rec.ID] = true
				dead++
			}
		default:
			at[rec.ID] = len(msgs)
			msgs = append(msgs, rec)
		}
	}
	if len(gone) > 0 {
		live := msgs[:0]
		for _, m := range msgs {
			if !gone[m.ID] {
				live = append(live, m)
			}
		}
		msgs = live
	}
	return meta, msgs, size, dead
}

// messages reads the first size bytes of a chat's log: its messages as the
// summary counted them.
func (s *store) messages(name string, size int64) ([]record, error) {
	f, err := openFile(filepath.Join(s.msgsDir(), name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	_, recs, n, _ := parseLog(io.LimitReader(f, size))
	if n != size {
		return recs, fmt.Errorf("%s: %d of %d bytes read whole", name, n, size)
	}
	return recs, nil
}

// save hands the writer the chats as they are now and the changes to their
// logs that led there; it never waits for the disk.
func (s *store) save(sum summary, ops ...op) {
	if s.frozen != nil {
		return
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return
	}
	s.pending.sum = &sum
	s.pending.ops = append(s.pending.ops, ops...)
	s.mu.Unlock()
	s.poke()
}

func (s *store) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// flush waits until what was saved so far is on the disk (or the writer
// has given up on it as it ends).
func (s *store) flush() {
	if s.frozen != nil {
		return
	}
	w := make(chan struct{})
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		<-s.done
		return
	}
	s.pending.waiters = append(s.pending.waiters, w)
	s.mu.Unlock()
	s.poke()
	<-w
}

// close writes what is saved and ends the writer.
func (s *store) close() {
	if s.frozen != nil {
		return
	}
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.poke()
	<-s.done
}

func (s *store) run() {
	defer close(s.done)
	s.sweep()
	for range s.wake {
		s.mu.Lock()
		b, closing := s.pending, s.closing
		s.pending = batch{}
		s.mu.Unlock()
		if b.sum != nil {
			if err := s.write(b); err != nil {
				log.Printf("chat store: %v", err)
				if !closing {
					s.mu.Lock()
					later := s.pending
					s.pending = batch{sum: b.sum, ops: append(b.ops, later.ops...), waiters: append(b.waiters, later.waiters...)}
					if later.sum != nil {
						s.pending.sum = later.sum
					}
					s.mu.Unlock()
					time.AfterFunc(retryAfter, s.poke)
					continue
				}
			}
		}
		for _, w := range b.waiters {
			close(w)
		}
		if closing {
			s.mu.Lock()
			for _, w := range s.pending.waiters {
				close(w)
			}
			s.mu.Unlock()
			return
		}
	}
}

// sweep removes what in msgs/ the summary does not name: the logs of a
// batch whose summary a crash kept from being written, the old log of a
// compaction, a deleted chat's.
func (s *store) sweep() {
	ents, err := os.ReadDir(s.msgsDir())
	if err != nil {
		return
	}
	named := map[string]bool{}
	for _, l := range s.logs {
		named[l.name] = true
	}
	for _, e := range ents {
		if e.Type().IsRegular() && !named[e.Name()] {
			_ = os.Remove(filepath.Join(s.msgsDir(), e.Name()))
		}
	}
}

func appendRecs(buf []byte, recs []record) []byte {
	for _, r := range recs {
		raw, _ := json.Marshal(r)
		buf = append(append(buf, raw...), '\n')
	}
	return buf
}

// write puts a batch on the disk: the logs first, then the summary that
// counts them.
func (s *store) write(b batch) error {
	logs, nextLog := maps.Clone(s.logs), s.nextLog
	var gone []string
	type change struct {
		fresh bool
		buf   []byte
	}
	changes := map[string]*change{}
	var order []string
	for _, o := range b.ops {
		ch := changes[o.chat]
		if ch == nil {
			ch = &change{}
			changes[o.chat] = ch
			order = append(order, o.chat)
		}
		switch o.kind {
		case opPut:
			ch.buf = appendRecs(ch.buf, o.recs)
		case opRewrite:
			ch.fresh, ch.buf = true, appendRecs(nil, o.recs)
		case opDrop:
			if l, ok := logs[o.chat]; ok {
				gone = append(gone, l.name)
				delete(logs, o.chat)
			}
			ch.fresh, ch.buf = false, nil
		}
	}
	metas := map[string]chatMeta{}
	for _, c := range b.sum.Chats {
		metas[c.ID] = c.chatMeta
	}
	if err := os.MkdirAll(s.msgsDir(), 0o700); err != nil {
		return err
	}
	for _, id := range order {
		ch := changes[id]
		l, ok := logs[id]
		if ok && !ch.fresh && len(ch.buf) > 0 {
			err := appendLog(filepath.Join(s.msgsDir(), l.name), l.size, ch.buf)
			if err == nil {
				l.size += int64(len(ch.buf))
				logs[id] = l
				continue
			}
			if !errors.Is(err, errShort) {
				return err
			}
			log.Printf("chat store: %s: %v: written anew", l.name, err)
			ch.fresh = true
		}
		if !ch.fresh && (ok || ch.buf == nil) {
			continue
		}
		meta, known := metas[id]
		if !known {
			meta = chatMeta{ID: id}
		}
		data := append(appendRecs(nil, []record{{Chat: &meta}}), ch.buf...)
		name := strconv.Itoa(nextLog) + ".log"
		nextLog++
		if err := writeFile(filepath.Join(s.msgsDir(), name), data, 0o600); err != nil {
			return err
		}
		if ok {
			gone = append(gone, l.name)
		}
		logs[id] = logState{name, int64(len(data))}
	}
	sum := *b.sum
	sum.Version, sum.NextLog = storeVersion, nextLog
	sum.Chats = append([]chatSum(nil), b.sum.Chats...)
	for i := range sum.Chats {
		l := logs[sum.Chats[i].ID]
		sum.Chats[i].Log, sum.Chats[i].Size = l.name, l.size
	}
	raw, err := json.Marshal(sum)
	if err != nil {
		return err
	}
	beforeCommit()
	if err := writeFile(filepath.Join(s.dir, summaryName), raw, 0o600); err != nil {
		return err
	}
	s.logs, s.nextLog = logs, nextLog
	for _, name := range gone {
		_ = os.Remove(filepath.Join(s.msgsDir(), name))
	}
	return nil
}

// errShort: a log is shorter than its summary counts (gone, or cut by
// something else); it is written anew.
var errShort = errors.New("shorter than counted")

// appendLog writes buf at size, the end of what the summary counts, and
// cuts off whatever lay past it (a record a crash cut short, or one the
// summary never counted).
func appendLog(path string, size int64, buf []byte) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return errShort
	}
	if err != nil {
		return err
	}
	if fi, err := f.Stat(); err != nil || fi.Size() < size {
		f.Close()
		return errShort
	}
	_, err = f.WriteAt(buf, size)
	if err == nil {
		err = f.Truncate(size + int64(len(buf)))
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
