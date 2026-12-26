package smsd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kario-os/kario/phonenum"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The store is a snapshot and an append-only log of the changes since: one
// JSON object a line, each synced before the change counts (a received
// message before telephonyd is told it may let it go). A line a crash cut
// short is dropped when the log is read; compaction writes a new snapshot,
// and a copy of it read when it is damaged, and empties the log. A change
// carries its sequence number, so a crash between the two does not apply
// it twice. Files are 0600 in a 0700 directory. No database: the volumes
// are a phone's. The parts of
// multimedia messages smsd keeps are files of their own (parts/), written
// before the change that names them; an outgoing one's PDU waits in
// outbox/ until the MMSC took it.

const (
	maxMessages  = 10000
	maxAlerts    = 500
	maxSeen      = 2000 // received ids remembered, for a message telephonyd reports again
	maxNotify    = 200  // new messages and alerts the shell has not shown
	maxSentIDs   = 256  // MMSC message IDs of sent multimedia messages, for their delivery reports
	maxReqs      = 256  // the shell's keys of the sends taken, for a request it sends again
	maxDrafts    = 500
	compactEvery = 256 // log lines
	// A repeat of an alert (same channel and serial number) within this
	// time is the same alert.
	alertRepeat = 24 * time.Hour
)

type change struct {
	Seq    int64        `json:"seq"`
	Op     string       `json:"op"` // add | import | state | read | delete | block | unblock | blockopts | only | word | unword | alert | notified | region | mms | job | sentid | media | draft
	Msgs   []*ui.SMS    `json:"msgs,omitempty"`
	IDs    []string     `json:"ids,omitempty"`
	State  string       `json:"state,omitempty"`
	At     int64        `json:"at,omitempty"` // a message sent again: when
	Thread string       `json:"thread,omitempty"`
	Alert  *ui.SMSAlert `json:"alert,omitempty"`
	// Seen: the received ids this change records (an alert's key too);
	// Notify: the new messages and alerts it gives the shell to show.
	Seen   []string `json:"seen,omitempty"`
	Notify []string `json:"notify,omitempty"`
	// Hidden and Unknown: the block list's switches (blockopts). Only:
	// minor mode's allowed numbers, with State "on" while it is (only).
	Hidden  *bool    `json:"hidden,omitempty"`
	Unknown *bool    `json:"unknown,omitempty"`
	Only    []string `json:"only,omitempty"`
	// Job: a multimedia message's download; MMSID an MMSC's message ID
	// (sentid); Index and Media a part put in the media library (media).
	Job   *mmsJob `json:"job,omitempty"`
	MMSID string  `json:"mms_id,omitempty"`
	Index int     `json:"index,omitempty"`
	Media string  `json:"media,omitempty"`
	// Draft: a conversation's draft, kept or (no text) dropped, by any
	// change; Word a word of the block list (word, unword).
	Draft *draft `json:"draft,omitempty"`
	Word  string `json:"word,omitempty"`
	// Req: the shell's key of the send that stored the message (add) or
	// sent it again (state), in the same line, so a repeat of the request
	// finds it after a crash.
	Req string `json:"req,omitempty"`
}

// sendReq is a send the shell asked for (svc.SMSSendReq's Req) and the
// message it gave.
type sendReq struct {
	Req string `json:"req"`
	ID  string `json:"id"`
}

// draft is what the user typed for a conversation and left (sms.draft).
type draft struct {
	Peer string `json:"peer"`
	Text string `json:"text,omitempty"`
	At   int64  `json:"at,omitempty"`
}

// mmsJob is a received multimedia message's download: where to fetch it
// (the notification's content location and transaction), until when the
// MMSC keeps it, its size, the tries so far and when to try next (Unix
// seconds); Force: the user asked (a message in the blocked folder).
type mmsJob struct {
	ID       string `json:"id"`
	Location string `json:"location"`
	TxID     string `json:"txid,omitempty"`
	Expiry   int64  `json:"expiry,omitempty"`
	Size     int64  `json:"size,omitempty"`
	Tries    int    `json:"tries,omitempty"`
	Next     int64  `json:"next,omitempty"`
	Force    bool   `json:"force,omitempty"`
}

type sentID struct {
	MMSID string `json:"mms_id"`
	ID    string `json:"id"`
}

type snapshot struct {
	Seq          int64         `json:"seq"`
	Msgs         []*ui.SMS     `json:"messages"`
	Alerts       []ui.SMSAlert `json:"alerts"`
	Blocked      []string      `json:"blocked"`
	Seen         []string      `json:"seen"`
	Notify       []string      `json:"notify"`
	Region       string        `json:"region,omitempty"`
	BlockHidden  bool          `json:"block_hidden,omitempty"`
	BlockUnknown bool          `json:"block_unknown,omitempty"`
	OnlyOn       bool          `json:"only_on,omitempty"`
	Only         []string      `json:"only,omitempty"`
	Jobs         []*mmsJob     `json:"jobs,omitempty"`
	Sent         []sentID      `json:"sent,omitempty"`
	Drafts       []draft       `json:"drafts,omitempty"`
	Words        []string      `json:"block_words,omitempty"`
	Reqs         []sendReq     `json:"reqs,omitempty"`
}

type store struct {
	dir     string
	msgs    []*ui.SMS // oldest first
	byID    map[string]*ui.SMS
	alerts  []ui.SMSAlert
	blocked map[string]bool // block list entries (ui.BlockEntry)
	hidden  bool
	unknown bool
	// onlyOn: minor mode is on, and only allows these numbers, as the
	// shell gave them (SMSOnly).
	onlyOn  bool
	only    []string
	seen    []string
	seenSet map[string]bool
	notify  []string // what the shell has not shown yet, oldest first
	region  string
	jobs    map[string]*mmsJob
	sent    []sentID
	reqs    []sendReq // oldest first
	drafts  []draft
	words   []string // the block list's words, as the user wrote them
	// known: the contacts' numbers (keys), which the shell hands over; nil
	// until it did.
	known  map[string]bool
	seq    int64
	log    *os.File
	logged int
	now    func() time.Time
	nextID int
	// sums: the conversations of the folder last asked, as summaries last
	// worked them out; nil after any change. summed counts the
	// conversations worked out.
	sums   *threadSums
	summed int
}

func (s *store) snapPath() string { return filepath.Join(s.dir, "snapshot.json") }
func (s *store) logPath() string  { return filepath.Join(s.dir, "log") }

// fileName is an id as a file name: ids are telephonyd's and smsd's own,
// but a name never leaves the directory whatever they hold.
func fileName(id string) string {
	ok := id != ""
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			ok = false
		}
	}
	if ok && len(id) <= 64 {
		return id
	}
	h := fnv.New64a()
	h.Write([]byte(id))
	return fmt.Sprintf("h%016x", h.Sum64())
}

func (s *store) partPath(id string, i int) string {
	return filepath.Join(s.dir, "parts", fileName(id)+"."+strconv.Itoa(i))
}

func (s *store) outboxPath(id string) string {
	return filepath.Join(s.dir, "outbox", fileName(id)+".pdu")
}

func openStore(dir string) (*store, error) {
	s := &store{dir: dir, byID: map[string]*ui.SMS{}, blocked: map[string]bool{}, seenSet: map[string]bool{}, jobs: map[string]*mmsJob{}, now: time.Now}
	for _, d := range []string{dir, filepath.Join(dir, "parts"), filepath.Join(dir, "outbox")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	// snapshot.json.tmp is the temporary file of the writer before
	// statefile; those it left in parts/ and outbox/ sweepFiles removes.
	statefile.SweepOld(time.Now(), log.Printf, statefile.Old{Dir: dir, Name: "snapshot.json.tmp"})
	var snap snapshot
	bak, err := statefile.ReadJSON(s.snapPath(), &snap)
	var unread *fs.PathError
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case errors.Is(err, statefile.ErrDamaged) && !errors.As(err, &unread):
		// Without a store smsd would take no message again, and telephonyd's
		// queue and the SIM's storage would fill up.
		if aerr := setAside(s.snapPath()); aerr != nil {
			return nil, fmt.Errorf("%s: %w; setting it aside: %w", s.snapPath(), err, aerr)
		}
		log.Printf("%s: %v; set aside as *.damaged, smsd starts without the messages in it", s.snapPath(), err)
	case err != nil:
		return nil, fmt.Errorf("%s: %w", s.snapPath(), err)
	default:
		if bak {
			log.Printf("%s was damaged; read the copy kept of it", s.snapPath())
		}
		s.seq, s.region, s.hidden, s.unknown, s.sent = snap.Seq, snap.Region, snap.BlockHidden, snap.BlockUnknown, snap.Sent
		s.onlyOn, s.only = snap.OnlyOn, snap.Only
		s.drafts, s.words, s.reqs = snap.Drafts, snap.Words, snap.Reqs
		s.apply(change{Op: "add", Msgs: snap.Msgs, Seen: snap.Seen, Notify: snap.Notify})
		for _, a := range snap.Alerts {
			s.apply(change{Op: "alert", Alert: &a})
		}
		for _, b := range snap.Blocked {
			s.blocked[b] = true
		}
		for _, j := range snap.Jobs {
			s.jobs[j.ID] = j
		}
	}
	f, err := os.OpenFile(s.logPath(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	s.log = f
	if err := s.replay(); err != nil {
		f.Close()
		return nil, err
	}
	s.rekey()
	s.sweepFiles()
	s.compactDue()
	return s, nil
}

// logLine is a line of the log as replay reads it: ok when it decodes, end
// its offset after it.
type logLine struct {
	c   change
	ok  bool
	end int64
}

// replay applies the log after the snapshot, and cuts off the lines after
// the last that decodes: a crash leaves a last line unfinished. Lines that
// decode after one that does not mean the storage gave other bytes back:
// the log is copied aside (log.damaged) and the later lines are applied as
// long as their sequence numbers follow on, a bad line standing for at
// most one change (a torn line's number is used again by the next write).
// Lines that do not follow on are dropped: what they change may depend on
// changes lost before them in an order the log no longer shows.
func (s *store) replay() error {
	r := bufio.NewReader(s.log)
	var lines []logLine
	var at int64
	last := -1
	for {
		raw, err := r.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if len(raw) == 0 {
			break
		}
		at += int64(len(raw))
		l := logLine{end: at}
		l.ok = err == nil && json.Unmarshal(bytes.TrimSpace(raw), &l.c) == nil
		if l.ok {
			last = len(lines)
		}
		lines = append(lines, l)
		if err == io.EOF {
			break
		}
	}
	var keep int64
	prev, gap, bad, applied, dropped := s.seq, 0, 0, 0, 0
	for i, l := range lines[:last+1] {
		switch {
		case !l.ok:
			gap++
			bad++
			continue
		case l.c.Seq <= s.seq:
			gap = 0
		case bad > 0 && l.c.Seq > prev+1+int64(gap):
			dropped = last + 1 - i
		default:
			prev, gap = l.c.Seq, 0
			s.seq = l.c.Seq
			s.apply(l.c)
			if bad > 0 {
				applied++
			}
		}
		if dropped > 0 {
			break
		}
		keep = l.end
		s.logged++
	}
	if bad > 0 {
		if err := s.setLogAside(at); err != nil {
			return err
		}
		log.Printf("%s: %d damaged lines; copied aside as log.damaged; %d changes after them applied, %d that do not follow on dropped",
			s.logPath(), bad, applied, dropped)
		// Compacted at the end of openStore, which leaves the damage out of
		// the log; until then the next start reads the same lines alike.
		s.logged = max(s.logged, compactEvery)
	}
	if err := s.log.Truncate(keep); err != nil {
		return err
	}
	_, err := s.log.Seek(keep, io.SeekStart)
	return err
}

// setLogAside copies the log's first n bytes to log.damaged, for what the
// damaged lines held to be dug out by hand.
func (s *store) setLogAside(n int64) error {
	raw := make([]byte, n)
	if _, err := s.log.ReadAt(raw, 0); err != nil {
		return err
	}
	return os.WriteFile(s.logPath()+".damaged", raw, 0o600)
}

// sweepFiles removes part and outbox files no message needs: written for a
// change a crash kept from the log, or left by a delete.
func (s *store) sweepFiles() {
	need := map[string]bool{}
	for _, m := range s.msgs {
		for i, p := range m.Parts {
			if p.Local {
				need[s.partPath(m.ID, i)] = true
			}
		}
		if m.Kind == ui.SMSKindMMS && m.Dir == "out" && m.State != ui.SMSSent && m.State != ui.SMSDelivered {
			need[s.outboxPath(m.ID)] = true
		}
	}
	for _, d := range []string{"parts", "outbox"} {
		names, _ := filepath.Glob(filepath.Join(s.dir, d, "*"))
		for _, n := range names {
			if !need[n] {
				_ = os.Remove(n)
			}
		}
	}
}

func (s *store) close() error { return s.log.Close() }

// logWrite appends to the log, snapWrite writes the snapshot and its copy
// (tests make them fail as a full disk does).
var (
	logWrite  = (*os.File).Write
	snapWrite = statefile.WriteKeep
)

// setAside moves a snapshot that is damaged, and its copy, out of the way
// (*.damaged), for what is left of the messages to be dug out by hand.
func setAside(path string) error {
	for _, p := range []string{path, path + statefile.Bak} {
		if err := os.Rename(p, p+".damaged"); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// commit makes a change durable, then applies it. A write that fails (the
// disk full) is cut off the log again: the next line appended to a torn one
// would not parse, and replay drops every line from there on.
func (s *store) commit(c change) error {
	c.Seq = s.seq + 1
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	at, err := s.log.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if _, err = logWrite(s.log, append(raw, '\n')); err == nil {
		err = s.log.Sync()
	}
	if err != nil {
		if terr := s.log.Truncate(at); terr == nil {
			_, _ = s.log.Seek(at, io.SeekStart)
		}
		return err
	}
	s.seq = c.Seq
	s.apply(c)
	s.logged++
	s.compactDue()
	return nil
}

// compactDue compacts once the log is long enough. A compaction that
// fails (the snapshot does not fit on a full disk) leaves the log as it
// is and is tried again with the next change: the changes are durable in
// the log already, so it fails neither them nor smsd's start.
func (s *store) compactDue() {
	if s.logged < compactEvery {
		return
	}
	if err := s.compact(); err != nil {
		log.Printf("compacting the store (%d changes in the log): %v", s.logged, err)
	}
}

func (s *store) compact() error {
	snap := snapshot{Seq: s.seq, Msgs: s.msgs, Alerts: s.alerts, Seen: s.seen, Notify: s.notify, Blocked: s.blockedList(),
		Region: s.region, BlockHidden: s.hidden, BlockUnknown: s.unknown, OnlyOn: s.onlyOn, Only: s.only, Sent: s.sent, Drafts: s.drafts, Words: s.words,
		Reqs: s.reqs}
	for _, j := range s.jobs {
		snap.Jobs = append(snap.Jobs, j)
	}
	sort.Slice(snap.Jobs, func(i, j int) bool { return snap.Jobs[i].ID < snap.Jobs[j].ID })
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	if err := snapWrite(s.snapPath(), raw, 0o600); err != nil {
		return err
	}
	if err := s.log.Truncate(0); err != nil {
		return err
	}
	if _, err := s.log.Seek(0, io.SeekStart); err != nil {
		return err
	}
	s.logged = 0
	return s.log.Sync()
}

// apply changes the state in memory; applying a change twice is harmless.
func (s *store) apply(c change) {
	s.sums = nil
	for _, id := range c.Seen {
		s.remember(id)
	}
	for _, id := range c.Notify {
		if !slices.Contains(s.notify, id) {
			s.notify = append(s.notify, id)
		}
	}
	if n := len(s.notify) - maxNotify; n > 0 {
		s.notify = append([]string(nil), s.notify[n:]...)
	}
	if c.Op == "read" || c.Op == "delete" || c.Op == "notified" {
		s.notify = slices.DeleteFunc(s.notify, func(id string) bool { return slices.Contains(c.IDs, id) })
	}
	if c.Job != nil {
		j := *c.Job
		s.jobs[j.ID] = &j
	}
	if d := c.Draft; d != nil {
		t := s.thread(d.Peer)
		s.drafts = slices.DeleteFunc(s.drafts, func(x draft) bool { return s.thread(x.Peer) == t })
		if d.Text != "" {
			s.drafts = append(s.drafts, *d)
		}
		if n := len(s.drafts) - maxDrafts; n > 0 {
			s.drafts = append([]draft(nil), s.drafts[n:]...)
		}
	}
	if c.Req != "" && s.byReq(c.Req) == "" {
		id := ""
		if len(c.Msgs) == 1 {
			id = c.Msgs[0].ID
		} else if len(c.IDs) == 1 {
			id = c.IDs[0]
		}
		if id != "" {
			s.reqs = append(s.reqs, sendReq{Req: c.Req, ID: id})
			if n := len(s.reqs) - maxReqs; n > 0 {
				s.reqs = append([]sendReq(nil), s.reqs[n:]...)
			}
		}
	}
	switch c.Op {
	case "add", "import":
		for _, m := range c.Msgs {
			if s.byID[m.ID] != nil {
				continue
			}
			m.Thread = s.threadOf(m)
			s.byID[m.ID] = m
			if c.Op == "add" {
				s.msgs = append(s.msgs, m)
				continue
			}
			// Imported messages are older than most: each goes in by its
			// time, before the first one later than it, the others staying
			// in the order they came.
			i := slices.IndexFunc(s.msgs, func(o *ui.SMS) bool { return o.At > m.At })
			if i < 0 {
				i = len(s.msgs)
			}
			s.msgs = slices.Insert(s.msgs, i, m)
		}
		if n := len(s.msgs) - maxMessages; n > 0 {
			for _, m := range s.msgs[:n] {
				s.forget(m)
			}
			s.msgs = append([]*ui.SMS(nil), s.msgs[n:]...)
		}
	case "state":
		for _, id := range c.IDs {
			if m := s.byID[id]; m != nil {
				m.State = c.State
				if c.At != 0 {
					// Sent again or as scheduled: it is the conversation's
					// latest now.
					m.At = c.At
					if i := slices.Index(s.msgs, m); i >= 0 {
						s.msgs = append(slices.Delete(s.msgs, i, i+1), m)
					}
				}
			}
		}
	case "read":
		for _, id := range c.IDs {
			if m := s.byID[id]; m != nil {
				m.Read = true
			}
		}
	case "delete":
		gone := map[string]bool{}
		for _, id := range c.IDs {
			if m := s.byID[id]; m != nil {
				gone[id] = true
				s.forget(m)
			}
		}
		if len(gone) > 0 {
			keep := s.msgs[:0]
			for _, m := range s.msgs {
				if !gone[m.ID] {
					keep = append(keep, m)
				}
			}
			s.msgs = keep
		}
	case "block":
		s.blocked[c.Thread] = true
	case "unblock":
		delete(s.blocked, c.Thread)
	case "word", "unword":
		k := ui.WordKey(c.Word)
		s.words = slices.DeleteFunc(s.words, func(w string) bool { return ui.WordKey(w) == k })
		if c.Op == "word" && k != "" {
			s.words = append(s.words, c.Word)
		}
	case "blockopts":
		if c.Hidden != nil {
			s.hidden = *c.Hidden
		}
		if c.Unknown != nil {
			s.unknown = *c.Unknown
		}
	case "only":
		s.onlyOn, s.only = c.State == "on", c.Only
	case "region":
		s.region = c.State
		s.rekey()
	case "mms":
		for _, u := range c.Msgs {
			m := s.byID[u.ID]
			if m == nil {
				continue
			}
			m.Peer, m.Text, m.Subject, m.Parts, m.Members, m.MMS, m.Code, m.At = u.Peer, u.Text, u.Subject, u.Parts, u.Members, u.MMS, u.Code, u.At
			if u.Folder != "" {
				m.Folder, m.Read = u.Folder, true
			}
			m.Thread = s.threadOf(m)
			if m.MMS == "" || m.MMS == ui.MMSExpired {
				delete(s.jobs, m.ID)
			}
		}
	case "media":
		if len(c.IDs) == 1 {
			if m := s.byID[c.IDs[0]]; m != nil && c.Index >= 0 && c.Index < len(m.Parts) {
				m.Parts[c.Index].Media, m.Parts[c.Index].Local = c.Media, false
				_ = os.Remove(s.partPath(m.ID, c.Index))
			}
		}
	case "sentid":
		if len(c.IDs) == 1 && !slices.ContainsFunc(s.sent, func(x sentID) bool { return x.MMSID == c.MMSID }) {
			s.sent = append(s.sent, sentID{MMSID: c.MMSID, ID: c.IDs[0]})
			if n := len(s.sent) - maxSentIDs; n > 0 {
				s.sent = append([]sentID(nil), s.sent[n:]...)
			}
		}
	case "alert":
		for _, a := range s.alerts {
			if a.ID == c.Alert.ID {
				return
			}
		}
		s.alerts = append(s.alerts, *c.Alert)
		if n := len(s.alerts) - maxAlerts; n > 0 {
			s.alerts = append([]ui.SMSAlert(nil), s.alerts[n:]...)
		}
	}
}

// forget drops a message from the index, with its download and its files.
func (s *store) forget(m *ui.SMS) {
	delete(s.byID, m.ID)
	delete(s.jobs, m.ID)
	for i, p := range m.Parts {
		if p.Local {
			_ = os.Remove(s.partPath(m.ID, i))
		}
	}
	if m.Kind == ui.SMSKindMMS && m.Dir == "out" {
		_ = os.Remove(s.outboxPath(m.ID))
	}
}

func (s *store) remember(id string) {
	if s.seenSet[id] {
		return
	}
	s.seen = append(s.seen, id)
	s.seenSet[id] = true
	if n := len(s.seen) - maxSeen; n > 0 {
		for _, old := range s.seen[:n] {
			delete(s.seenSet, old)
		}
		s.seen = append([]string(nil), s.seen[n:]...)
	}
}

// reg is the region numbers written nationally are read in: the shell's
// (SMSRegion), else the default.
func (s *store) reg() string {
	if s.region != "" {
		return s.region
	}
	return phonenum.DefaultRegion
}

// key is how smsd compares numbers (phonenum.Key in its region): E.164
// for a number of a length its country uses, a short code's digits, a
// sender with letters lower-cased.
func (s *store) key(number string) string { return phonenum.Key(number, s.reg()) }

// splitPeers is a recipient list (commas or semicolons between numbers).
func splitPeers(peer string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(peer, func(r rune) bool { return r == ',' || r == ';' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// thread is a conversation's key: one number's key, or a group's keys,
// sorted and joined by commas.
func (s *store) thread(peer string) string {
	peers := splitPeers(peer)
	if len(peers) <= 1 {
		return s.key(peer)
	}
	var keys []string
	for _, p := range peers {
		if k := s.key(p); k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

func (s *store) threadOf(m *ui.SMS) string {
	if len(m.Members) > 1 {
		return s.thread(strings.Join(m.Members, ","))
	}
	return s.thread(m.Peer)
}

// rekey reads every number again in the region (it changed, or the store
// comes from before E.164 keys).
func (s *store) rekey() {
	for _, m := range s.msgs {
		m.Thread = s.threadOf(m)
	}
	old := s.blocked
	s.blocked = map[string]bool{}
	for e := range old {
		if !strings.HasSuffix(e, "*") {
			e = s.key(e)
		}
		if e != "" {
			s.blocked[e] = true
		}
	}
}

func (s *store) setRegion(region string) error {
	region = strings.ToUpper(strings.TrimSpace(region))
	if region == "" || region == s.region {
		return nil
	}
	return s.commit(change{Op: "region", State: region})
}

func (s *store) blockList() ui.BlockList {
	return ui.BlockList{Numbers: s.blockedList(), Hidden: s.hidden, Unknown: s.unknown, Words: append([]string(nil), s.words...)}
}

// blockedFor is why a received message goes to the blocked folder: its
// sender (blockedWhy), or a word of the list in its subject or text; "".
func (s *store) blockedFor(m ui.SMS) string {
	if why := s.blockedWhy(m.Peer); why != "" {
		return why
	}
	bl := ui.BlockList{Words: s.words}
	if bl.BlockedText(m.Subject) != "" || bl.BlockedText(m.Text) != "" {
		return ui.BlockedWord
	}
	return ""
}

// blockedWhy is why messages from number go to the blocked folder, "".
func (s *store) blockedWhy(number string) string {
	var known func(string) bool
	if s.known != nil {
		known = func(n string) bool { return s.known[s.key(n)] }
	}
	if why := s.blockList().Blocked(number, s.reg(), known); why != "" {
		return why
	}
	if s.onlyOn && !slices.ContainsFunc(s.only, func(n string) bool { return s.key(n) == s.key(number) }) {
		return ui.BlockedMinor
	}
	return ""
}

// setOnly is SMSOnly: minor mode on with the numbers it allows, or off.
func (s *store) setOnly(on bool, numbers []string) error {
	if !on {
		numbers = nil
	}
	if on == s.onlyOn && slices.Equal(numbers, s.only) {
		return nil
	}
	return s.commit(change{Op: "only", State: map[bool]string{true: "on"}[on], Only: numbers})
}

// receive stores a received message unless it already did; nil when it
// did. A blocked sender's goes to the blocked folder.
func (s *store) receive(m ui.SMS) (*ui.SMS, error) {
	if s.seenSet[m.ID] || s.byID[m.ID] != nil {
		return nil, nil
	}
	m.Dir, m.Read, m.State, m.Name = "in", false, "", ""
	if s.blockedFor(m) != "" {
		m.Folder, m.Read = ui.SMSFolderBlocked, true
	}
	m.Code = findCode(m.Text)
	c := change{Op: "add", Msgs: []*ui.SMS{&m}, Seen: []string{m.ID}}
	if m.Folder == "" {
		c.Notify = []string{m.ID}
	}
	if err := s.commit(c); err != nil {
		return nil, err
	}
	return s.byID[m.ID], nil
}

// receiveMMS stores a multimedia message's notification, to be
// downloaded (job); nil for one it has (the same id, or the same content
// location offered again). Nothing is notified before the download.
func (s *store) receiveMMS(m ui.SMS, job mmsJob) (*ui.SMS, error) {
	if s.seenSet[m.ID] || s.byID[m.ID] != nil {
		return nil, nil
	}
	for _, j := range s.jobs {
		if j.Location == job.Location {
			return nil, s.commit(change{Op: "add", Seen: []string{m.ID}})
		}
	}
	m.Dir, m.Read, m.State, m.Name, m.Kind, m.MMS = "in", false, "", "", ui.SMSKindMMS, ui.MMSPending
	if s.blockedFor(m) != "" {
		m.Folder, m.Read = ui.SMSFolderBlocked, true
	}
	job.ID = m.ID
	if err := s.commit(change{Op: "add", Msgs: []*ui.SMS{&m}, Seen: []string{m.ID}, Job: &job}); err != nil {
		return nil, err
	}
	return s.byID[m.ID], nil
}

// mmsUpdate records a received multimedia message's content or download
// state (u: its fields), and the job's next try; notify gives the shell
// the message to show.
func (s *store) mmsUpdate(u ui.SMS, job *mmsJob, notify bool) (*ui.SMS, error) {
	m := s.byID[u.ID]
	if m == nil {
		return nil, errors.New("no such message")
	}
	c := change{Op: "mms", Msgs: []*ui.SMS{&u}, Job: job}
	if notify && m.Folder == "" && u.Folder == "" {
		c.Notify = []string{u.ID}
	}
	if err := s.commit(c); err != nil {
		return nil, err
	}
	return m, nil
}

// dueJobs are the downloads to try now: due, of a message still waiting
// and not in the blocked folder unless the user asked.
func (s *store) dueJobs(now int64) []mmsJob {
	var out []mmsJob
	for _, j := range s.jobs {
		m := s.byID[j.ID]
		if m == nil || j.Next > now || (m.MMS != ui.MMSPending && m.MMS != ui.MMSDownloading) || (m.Folder != "" && !j.Force) {
			continue
		}
		out = append(out, *j)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// jobsToTry counts the downloads dueJobs gives now or later.
func (s *store) jobsToTry() int {
	n := 0
	for _, j := range s.jobs {
		if m := s.byID[j.ID]; m != nil && (m.MMS == ui.MMSPending || m.MMS == ui.MMSDownloading) && (m.Folder == "" || j.Force) {
			n++
		}
	}
	return n
}

func (s *store) waitingJobs() int {
	n := 0
	for _, j := range s.jobs {
		if m := s.byID[j.ID]; m != nil && (m.MMS == ui.MMSPending || m.MMS == ui.MMSDownloading) {
			n++
		}
	}
	return n
}

// addOutgoing stores a message going out, sending or, with a due time,
// scheduled, for the shell's request req; the conversation's draft goes.
func (s *store) addOutgoing(to, text string, due int64, zone, req string) (*ui.SMS, error) {
	s.nextID++
	now := s.now()
	m := &ui.SMS{ID: "o" + strconv.FormatInt(now.UnixNano(), 36) + "-" + strconv.Itoa(s.nextID), Peer: to, Dir: "out", Text: text,
		At: now.Unix(), Read: true, State: ui.SMSSending}
	scheduled(m, due, zone)
	if err := s.commit(change{Op: "add", Msgs: []*ui.SMS{m}, Draft: &draft{Peer: to}, Req: req}); err != nil {
		return nil, err
	}
	return m, nil
}

func scheduled(m *ui.SMS, due int64, zone string) {
	if due > 0 {
		m.State, m.Due, m.Zone = ui.SMSScheduled, due, zone
	}
}

// addOutgoingMMS stores a multimedia message going out, and its PDU (pdu
// gets the message's ID) until the MMSC takes it.
func (s *store) addOutgoingMMS(to []string, text, subject string, parts []ui.SMSPart, due int64, zone, req string, pdu func(id string) ([]byte, error)) (*ui.SMS, error) {
	s.nextID++
	now := s.now()
	m := &ui.SMS{ID: "o" + strconv.FormatInt(now.UnixNano(), 36) + "-" + strconv.Itoa(s.nextID), Peer: strings.Join(to, ", "), Dir: "out",
		Text: text, Subject: subject, Parts: parts, Kind: ui.SMSKindMMS, At: now.Unix(), Read: true, State: ui.SMSSending}
	if len(to) > 1 {
		m.Members = to
	}
	scheduled(m, due, zone)
	raw, err := pdu(m.ID)
	if err != nil {
		return nil, err
	}
	if err := statefile.Write(s.outboxPath(m.ID), raw, 0o600); err != nil {
		return nil, err
	}
	if err := s.commit(change{Op: "add", Msgs: []*ui.SMS{m}, Draft: &draft{Peer: m.Peer}, Req: req}); err != nil {
		_ = os.Remove(s.outboxPath(m.ID))
		return nil, err
	}
	return m, nil
}

func (s *store) recordSent(mmsID, id string) error {
	if mmsID == "" {
		return nil
	}
	return s.commit(change{Op: "sentid", MMSID: mmsID, IDs: []string{id}})
}

// byReq is the message a send the shell asked for gave, "" for a request
// smsd has not taken.
func (s *store) byReq(req string) string {
	for _, x := range s.reqs {
		if x.Req == req {
			return x.ID
		}
	}
	return ""
}

func (s *store) bySentID(mmsID string) string {
	for _, x := range s.sent {
		if x.MMSID == mmsID {
			return x.ID
		}
	}
	return ""
}

func (s *store) setPartMedia(id string, index int, media string) error {
	m := s.byID[id]
	if m == nil || index < 0 || index >= len(m.Parts) || !m.Parts[index].Local {
		return errors.New("no such part")
	}
	if !strings.HasPrefix(media, ui.MediaPrefix) {
		return errors.New("not a library photo")
	}
	return s.commit(change{Op: "media", IDs: []string{id}, Index: index, Media: media})
}

// importOld takes over messages telephonyd kept before smsd, in one
// change; it skips those it has. One left sending never will be sent.
func (s *store) importOld(old []ui.SMS) (int, error) {
	var add []*ui.SMS
	for i := range old {
		m := old[i]
		if m.ID == "" || s.byID[m.ID] != nil {
			continue
		}
		m.Name, m.Folder, m.Kind, m.Parts, m.Members, m.MMS = "", "", "", nil, nil, ""
		if m.Dir == "in" {
			m.State = ""
			m.Code = findCode(m.Text)
		} else if m.State == ui.SMSSending || m.State == "" {
			m.State = ui.SMSFailed
		}
		add = append(add, &m)
	}
	if len(add) == 0 {
		return 0, nil
	}
	return len(add), s.commit(change{Op: "add", Msgs: add})
}

// importMessages stores messages another phone kept (the switch receiver,
// docs/36; a backup restored): read or unread as they were, sent ones as
// sent (or not sent), marked imported, in one change that notifies
// nothing. A multimedia message keeps its subject, its text and a group's
// members. It gives each one's new ID, "" for one it left out: unreadable,
// or one it has already (the same conversation, direction, time and text).
func (s *store) importMessages(in []ui.SMS) ([]string, error) {
	type key struct {
		thread, dir, text string
		at                int64
	}
	have := map[key]bool{}
	for _, m := range s.msgs {
		have[key{m.Thread, m.Dir, m.Text, m.At}] = true
	}
	ids := make([]string, len(in))
	var add []*ui.SMS
	now := s.now()
	for i, x := range in {
		peer := strings.TrimSpace(x.Peer)
		m := &ui.SMS{Peer: peer, Dir: x.Dir, Text: limitText(x.Text, maxMMSText), At: x.At, Read: x.Read || x.Dir == "out", Imported: true}
		if x.Kind == ui.SMSKindMMS {
			m.Kind, m.Subject = ui.SMSKindMMS, limitText(strings.TrimSpace(x.Subject), 200)
			for _, p := range x.Members {
				if p = strings.TrimSpace(p); p != "" && utf8.RuneCountInString(p) <= 20 && len(m.Members) < ui.MaxGroup {
					m.Members = append(m.Members, p)
				}
			}
			if len(m.Members) < 2 {
				m.Members = nil
			}
		}
		k := key{s.threadOf(m), x.Dir, m.Text, x.At}
		if peer == "" || (strings.TrimSpace(m.Text) == "" && m.Subject == "") || (x.Dir != "in" && x.Dir != "out") || x.At <= 0 || have[k] {
			continue
		}
		have[k] = true
		s.nextID++
		m.ID = "i" + strconv.FormatInt(now.UnixNano(), 36) + "-" + strconv.Itoa(s.nextID)
		if m.Dir == "out" {
			m.State = ui.SMSSent
			if x.State == ui.SMSFailed {
				m.State = ui.SMSFailed
			}
		} else {
			m.Code = findCode(m.Text)
			if s.blockedFor(*m) != "" {
				m.Folder, m.Read = ui.SMSFolderBlocked, true
			}
		}
		ids[i] = m.ID
		add = append(add, m)
	}
	if len(add) == 0 {
		return ids, nil
	}
	if err := s.commit(change{Op: "import", Msgs: add}); err != nil {
		return nil, err
	}
	return ids, nil
}

// removeImported deletes the imported messages among ids (an import
// undone); the others are left alone.
func (s *store) removeImported(ids []string) (int, error) {
	var gone []string
	for _, id := range ids {
		if m := s.byID[id]; m != nil && m.Imported {
			gone = append(gone, id)
		}
	}
	if len(gone) == 0 {
		return 0, nil
	}
	return len(gone), s.commit(change{Op: "delete", IDs: gone})
}

var stateRank = map[string]int{ui.SMSScheduled: -1, ui.SMSSending: 0, ui.SMSSent: 1, ui.SMSDelivered: 2, ui.SMSFailed: 2}

// setState records an outgoing message's progress; reports that come late
// or twice do not take it back. resend allows sending again after failed
// (for the shell's request req).
func (s *store) setState(id, state string, resend bool, req string) (*ui.SMS, error) {
	m := s.byID[id]
	if m == nil || m.Dir != "out" || m.State == state {
		return nil, nil
	}
	if r, ok := stateRank[state]; !ok || (!resend && r < stateRank[m.State]) {
		return nil, nil
	}
	c := change{Op: "state", IDs: []string{id}, State: state}
	if resend {
		c.At, c.Req = s.now().Unix(), req
	}
	if err := s.commit(c); err != nil {
		return nil, err
	}
	return m, nil
}

// markRead marks a conversation's received messages read.
func (s *store) markRead(peer string) (int, error) {
	t := s.thread(peer)
	var ids []string
	for _, m := range s.msgs {
		if m.Thread == t && m.Dir == "in" && !m.Read {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return len(ids), s.commit(change{Op: "read", IDs: ids})
}

func (s *store) remove(ids []string, peer string) ([]string, error) {
	var gone []string
	if peer != "" {
		t := s.thread(peer)
		for _, m := range s.msgs {
			if m.Thread == t {
				gone = append(gone, m.ID)
			}
		}
	}
	for _, id := range ids {
		if s.byID[id] != nil {
			gone = append(gone, id)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	if err := s.commit(change{Op: "delete", IDs: gone}); err != nil {
		return nil, err
	}
	return gone, nil
}

func (s *store) block(number string, on bool) error {
	e := ui.BlockEntry(number, s.reg())
	if e == "" {
		return errors.New("no number")
	}
	if s.blocked[e] == on {
		return nil
	}
	op := "unblock"
	if on {
		op = "block"
	}
	return s.commit(change{Op: op, Thread: e})
}

// setBlock is block.set: a number or prefix, a word, and the two switches.
func (s *store) setBlock(a ui.BlockSetArgs) error {
	if strings.TrimSpace(a.Number) != "" {
		if err := s.block(a.Number, a.On); err != nil {
			return err
		}
	}
	if strings.TrimSpace(a.Word) != "" {
		if err := s.blockWord(a.Word, a.On); err != nil {
			return err
		}
	}
	if (a.Hidden != nil && *a.Hidden != s.hidden) || (a.Unknown != nil && *a.Unknown != s.unknown) {
		return s.commit(change{Op: "blockopts", Hidden: a.Hidden, Unknown: a.Unknown})
	}
	return nil
}

// blockWord puts a word on the block list or takes it off; words that
// match alike (ui.WordKey) are one.
func (s *store) blockWord(word string, on bool) error {
	word = strings.Join(strings.Fields(word), " ")
	k := ui.WordKey(word)
	switch {
	case k == "":
		return errors.New("a word needs letters or digits")
	case utf8.RuneCountInString(word) > ui.MaxBlockWord:
		return fmt.Errorf("at most %d characters a word", ui.MaxBlockWord)
	}
	i := slices.IndexFunc(s.words, func(w string) bool { return ui.WordKey(w) == k })
	switch {
	case on == (i >= 0):
		return nil
	case on && len(s.words) >= ui.MaxBlockWords:
		return fmt.Errorf("at most %d words", ui.MaxBlockWords)
	case on:
		return s.commit(change{Op: "word", Word: word})
	}
	return s.commit(change{Op: "unword", Word: s.words[i]})
}

func (s *store) blockedList() []string {
	out := []string{}
	for b := range s.blocked {
		out = append(out, b)
	}
	sort.Strings(out)
	return out
}

// addAlert stores an emergency alert (a.ID is telephonyd's); one it has,
// or a repeat (the network sends an alert again and again while it
// lasts), gives nil.
func (s *store) addAlert(a ui.SMSAlert, serial int) (*ui.SMSAlert, error) {
	if s.seenSet[a.ID] {
		return nil, nil
	}
	key := fmt.Sprintf("cb:%d:%d", a.Channel, serial)
	for i := len(s.alerts) - 1; i >= 0; i-- {
		if old := s.alerts[i]; alertKey(old) == key && time.Duration(a.At-old.At)*time.Second < alertRepeat {
			return nil, nil
		}
	}
	tel := a.ID
	a.ID = alertID(a.Channel, serial, tel)
	if err := s.commit(change{Op: "alert", Alert: &a, Seen: []string{tel}, Notify: []string{a.ID}}); err != nil {
		return nil, err
	}
	return &s.alerts[len(s.alerts)-1], nil
}

// unnotified is what the shell has not shown yet.
func (s *store) unnotified() (msgs []ui.SMS, alerts []ui.SMSAlert) {
	msgs, alerts = []ui.SMS{}, []ui.SMSAlert{}
	for _, id := range s.notify {
		if m := s.byID[id]; m != nil {
			msgs = append(msgs, *m)
			continue
		}
		for _, a := range s.alerts {
			if a.ID == id {
				alerts = append(alerts, a)
			}
		}
	}
	return msgs, alerts
}

func (s *store) notified(ids []string) error {
	var known []string
	for _, id := range ids {
		if slices.Contains(s.notify, id) {
			known = append(known, id)
		}
	}
	if len(known) == 0 {
		return nil
	}
	return s.commit(change{Op: "notified", IDs: known})
}

// alertID is the ID addAlert gives an alert of telephonyd's ID tel.
func alertID(channel, serial int, tel string) string {
	return fmt.Sprintf("cb:%d:%d:%s", channel, serial, tel)
}

// alertKey is the channel and serial number an alert's ID starts with.
func alertKey(a ui.SMSAlert) string {
	f := strings.SplitN(a.ID, ":", 4)
	if len(f) < 3 {
		return ""
	}
	return strings.Join(f[:3], ":")
}

func (s *store) alertList() []ui.SMSAlert {
	out := make([]ui.SMSAlert, 0, len(s.alerts))
	for i := len(s.alerts) - 1; i >= 0; i-- {
		out = append(out, s.alerts[i])
	}
	return out
}

// list answers sms.list, oldest first. Paged (Limit, Before) it walks back
// from the newest end and copies only the page: scheduled messages first,
// as they go after all others, then the others. Offset starts the page
// that many further on, each message on it with how many of the list come
// before it in that order (Newer).
func (s *store) list(a ui.SMSListArgs) []ui.SMS {
	out := []ui.SMS{}
	t, q := s.thread(a.Peer), strings.ToLower(strings.TrimSpace(a.Query))
	d := digitsOf(q)
	match := func(m *ui.SMS) bool {
		if m.Folder != a.Folder || (a.Peer != "" && m.Thread != t) {
			return false
		}
		return q == "" || strings.Contains(strings.ToLower(m.Text), q) || strings.Contains(strings.ToLower(m.Subject), q) ||
			strings.Contains(m.Peer, q) || strings.Contains(m.Thread, d)
	}
	if a.Limit <= 0 && a.Before == "" && a.Offset <= 0 {
		for _, m := range s.msgs {
			if match(m) {
				out = append(out, *m)
			}
		}
		return out
	}
	limit := a.Limit
	if limit <= 0 {
		limit = len(s.msgs)
	}
	schedTo, plainTo := len(s.msgs), len(s.msgs)
	if b := s.byID[a.Before]; b != nil {
		i := slices.Index(s.msgs, b)
		if b.State == ui.SMSScheduled {
			schedTo = i
		} else {
			schedTo, plainTo = 0, i
		}
	}
	// newer: how many of the list come before the page, Before and
	// those Offset skips.
	skip, newer := max(a.Offset, 0), 0
	if skip > 0 {
		for i := schedTo; i < len(s.msgs); i++ {
			if m := s.msgs[i]; m.State == ui.SMSScheduled && match(m) {
				newer++
			}
		}
		for i := plainTo; i < len(s.msgs); i++ {
			if m := s.msgs[i]; m.State != ui.SMSScheduled && match(m) {
				newer++
			}
		}
	}
	var page []*ui.SMS // newest first
	take := func(m *ui.SMS) {
		if skip > 0 {
			skip--
			newer++
			return
		}
		page = append(page, m)
	}
	for i := schedTo - 1; i >= 0 && len(page) < limit; i-- {
		if m := s.msgs[i]; m.State == ui.SMSScheduled && match(m) {
			take(m)
		}
	}
	for i := plainTo - 1; i >= 0 && len(page) < limit; i-- {
		if m := s.msgs[i]; m.State != ui.SMSScheduled && match(m) {
			take(m)
		}
	}
	out = make([]ui.SMS, 0, len(page))
	for i := len(page) - 1; i >= 0; i-- {
		out = append(out, *page[i])
		if a.Offset > 0 {
			out[len(out)-1].Newer = newer + i
		}
	}
	return out
}

func digitsOf(s string) string {
	d := strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
	if len(d) < 3 {
		return "\x00"
	}
	return d
}

// threadSum is a conversation as sms.threads gives it, with its last
// message (nil: none, or none after time 0) where the store keeps it.
type threadSum struct {
	thread, peer  string
	last          *ui.SMS
	count, unread int
	blocked       bool
	draft         string
	draftAt       int64
}

// threadSums are a folder's conversations, newest first.
type threadSums struct {
	folder string
	list   []threadSum
}

func (t *threadSum) lastAt() int64 {
	if t.last == nil {
		return 0
	}
	return t.last.At
}

func (t *threadSum) conv() ui.SMSThread {
	c := ui.SMSThread{Thread: t.thread, Peer: t.peer, Count: t.count, Unread: t.unread, Blocked: t.blocked, Draft: t.draft, DraftAt: t.draftAt}
	if t.last != nil {
		c.Last = *t.last
	}
	return c
}

// summaries are folder's conversations, newest first, worked out once
// until the next change: the pages of a folder read meanwhile do not each
// go through all its messages (up to maxMessages) and sort them.
func (s *store) summaries(folder string) *threadSums {
	if s.sums != nil && s.sums.folder == folder {
		return s.sums
	}
	by := map[string]*threadSum{}
	for _, m := range s.msgs {
		if m.Folder != folder {
			continue
		}
		t := by[m.Thread]
		if t == nil {
			t = &threadSum{thread: m.Thread}
			by[m.Thread] = t
		}
		t.count++
		if m.Dir == "in" && !m.Read {
			t.unread++
		}
		if m.At >= t.lastAt() {
			t.last, t.peer = m, m.Peer
			if len(m.Members) > 1 {
				t.peer = strings.Join(m.Members, ", ")
			}
		}
	}
	if folder == "" {
		for _, d := range s.drafts {
			k := s.thread(d.Peer)
			t := by[k]
			if t == nil {
				t = &threadSum{thread: k, peer: d.Peer}
				by[k] = t
			}
			t.draft, t.draftAt = d.Text, d.At
		}
	}
	// What blockedWhy says of a number or a prefix; the contacts and minor
	// mode only come after them.
	bl, reg := s.blockList(), s.reg()
	list := make([]threadSum, 0, len(by))
	for _, t := range by {
		why := bl.Blocked(t.peer, reg, nil)
		t.blocked = why == ui.BlockedNumber || why == ui.BlockedPrefix
		list = append(list, *t)
	}
	when := func(t *threadSum) int64 { return max(t.lastAt(), t.draftAt) }
	sort.Slice(list, func(i, j int) bool {
		if a, b := when(&list[i]), when(&list[j]); a != b {
			return a > b
		}
		return list[i].thread < list[j].thread
	})
	s.summed += len(list)
	s.sums = &threadSums{folder: folder, list: list}
	return s.sums
}

// threads answers sms.threads, newest first. A group's Peer is its
// members, as sms.list and sms.send take them.
func (s *store) threads(folder string) []ui.SMSThread {
	out, _ := s.threadsPage(ui.SMSListArgs{Folder: folder})
	return out
}

// threadsPage answers sms.threads. Paged (Limit, Before) it gives the
// newest Limit conversations after the one whose thread Before is, as
// sms.list's pages do messages: fewer than Limit is the last page. Offset
// starts the page that many further on, each conversation on it with how
// many come before it (Newer).
func (s *store) threadsPage(a ui.SMSListArgs) ([]ui.SMSThread, error) {
	list := s.summaries(a.Folder).list
	from := 0
	if a.Before != "" {
		i := slices.IndexFunc(list, func(t threadSum) bool { return t.thread == a.Before })
		if i < 0 {
			return nil, errors.New("no such conversation")
		}
		from = i + 1
	}
	from += min(max(a.Offset, 0), len(list)-from)
	to := len(list)
	if a.Limit > 0 {
		to = from + min(a.Limit, to-from)
	}
	out := make([]ui.SMSThread, 0, to-from)
	for i := from; i < to; i++ {
		t := list[i].conv()
		if a.Offset > 0 {
			t.Newer = i
		}
		out = append(out, t)
	}
	return out, nil
}

// setDraft keeps a conversation's draft; empty text drops it.
func (s *store) setDraft(peer, text string) error {
	peer = strings.TrimSpace(peer)
	if s.thread(peer) == "" {
		return errors.New("enter a number")
	}
	if utf8.RuneCountInString(text) > maxMMSText {
		return errors.New("the draft is too long")
	}
	if strings.TrimSpace(text) == "" {
		text = ""
	}
	if s.draftOf(peer) == text {
		return nil
	}
	return s.commit(change{Op: "draft", Draft: &draft{Peer: peer, Text: text, At: s.now().Unix()}})
}

func (s *store) draftOf(peer string) string {
	t := s.thread(peer)
	for _, d := range s.drafts {
		if s.thread(d.Peer) == t {
			return d.Text
		}
	}
	return ""
}

// dueScheduled are the scheduled messages due by now, and when the next
// one is (0: none).
func (s *store) dueScheduled(now int64) (ids []string, next int64) {
	for _, m := range s.msgs {
		switch {
		case m.State != ui.SMSScheduled:
		case m.Due <= now:
			ids = append(ids, m.ID)
		case next == 0 || m.Due < next:
			next = m.Due
		}
	}
	return ids, next
}

func (s *store) countScheduled() int {
	n := 0
	for _, m := range s.msgs {
		if m.State == ui.SMSScheduled {
			n++
		}
	}
	return n
}

// stale is outgoing messages left sending since before cutoff: telephonyd
// went away while sending them (ModemManager gives up after two minutes).
func (s *store) stale(cutoff int64) []string {
	var ids []string
	for _, m := range s.msgs {
		if m.Dir == "out" && m.State == ui.SMSSending && m.At < cutoff {
			ids = append(ids, m.ID)
		}
	}
	return ids
}
