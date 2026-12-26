package smsd

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

func reopen(t *testing.T, s *store) *store {
	t.Helper()
	dir := s.dir
	if err := s.close(); err != nil {
		t.Fatal(err)
	}
	n, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The temporary file of the writer before statefile (snapshot.json.tmp,
// the messages in it) that a killed phone-smsd left goes as the next one
// opens the store.
func TestOldTemporarySnapshotGoesAtStart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "smsd")
	stale := filepath.Join(dir, "snapshot.json.tmp")
	statefiletest.LeaveOld(t, stale, []byte(`{"msgs":[{"id":"m1","body":"code 1234"}]}`))
	s, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	statefiletest.Gone(t, stale)
}

func TestThreadNormalizesNumbers(t *testing.T) {
	s := &store{}
	for in, want := range map[string]string{"+86 138-0013-8000": "+8613800138000", "008613800138000": "+8613800138000",
		"13800138000": "+8613800138000", "(010) 6552 9988": "+861065529988", "10086": "10086", "+1 650 555 0100": "+16505550100",
		"Kario Bank": "kario bank", "13900000002, +86 138 0013 8000; 13900000002": "+8613800138000,+8613900000002"} {
		if got := s.thread(in); got != want {
			t.Errorf("thread(%q) = %q, want %q", in, got, want)
		}
	}
	s.region = "ES"
	if got := s.thread("612 34 56 78"); got != "+34612345678" {
		t.Errorf("a Spanish number read in Spain: %q", got)
	}
}

func TestStoreSurvivesRestartsAndTornWrites(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	if m, err := s.receive(ui.SMS{ID: "m1", Peer: "+8613800000001", Text: "hi", At: 10}); err != nil || m == nil || m.Thread != "+8613800000001" {
		t.Fatalf("receive: %+v %v", m, err)
	}
	if m, _ := s.receive(ui.SMS{ID: "m1", Peer: "13800000001", Text: "hi", At: 10}); m != nil {
		t.Fatal("the same message stored twice")
	}
	out, err := s.addOutgoing("138 0000 0001", "hello", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := s.setState(out.ID, ui.SMSDelivered, false, ""); m == nil {
		t.Fatal("delivered not recorded")
	}
	if m, _ := s.setState(out.ID, ui.SMSSent, false, ""); m != nil || s.byID[out.ID].State != ui.SMSDelivered {
		t.Fatal("a late report took the state back")
	}
	for _, p := range []string{s.dir, s.logPath()} {
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s: %v %v", p, st.Mode(), err)
		}
	}
	// A crash in the middle of writing the next line.
	if _, err := s.log.WriteString(`{"seq":99,"op":"delete","ids":["m1"`); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	threads := s.threads("")
	if len(threads) != 1 || threads[0].Count != 2 || threads[0].Unread != 1 || threads[0].Last.ID != out.ID {
		t.Fatalf("threads after a restart: %+v", threads)
	}
	if m, _ := s.receive(ui.SMS{ID: "m1", Peer: "13800000001", Text: "hi"}); m != nil {
		t.Fatal("a message received before the restart stored again")
	}
	if n, err := s.markRead("+86 13800000001"); n != 1 || err != nil {
		t.Fatalf("markRead: %d %v", n, err)
	}
	if got := s.list(ui.SMSListArgs{Query: "HELL"}); len(got) != 1 || got[0].ID != out.ID {
		t.Fatalf("search: %+v", got)
	}
	if gone, _ := s.remove(nil, "13800000001"); len(gone) != 2 || len(s.threads("")) != 0 {
		t.Fatalf("delete the conversation: %v", gone)
	}
	s = reopen(t, s)
	if len(s.msgs) != 0 {
		t.Fatalf("deleted messages back: %+v", s.msgs)
	}
}

func TestStoreCompacts(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < compactEvery+10; i++ {
		if _, err := s.receive(ui.SMS{ID: fmt.Sprint("m", i), Peer: "10086", Text: fmt.Sprint("n", i), At: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if s.logged != 10 {
		t.Fatalf("%d lines in the log after compaction", s.logged)
	}
	if st, err := os.Stat(s.snapPath()); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot: %v %v", st, err)
	}
	s = reopen(t, s)
	if len(s.msgs) != compactEvery+10 || s.threads("")[0].Last.Text != fmt.Sprint("n", compactEvery+9) {
		t.Fatalf("%d messages after compaction and a restart", len(s.msgs))
	}
}

// A damaged snapshot (the storage gave other bytes back) is read from the
// copy compaction keeps. With the copy damaged too, both are set aside
// (*.damaged) and smsd starts without them, the log's later changes
// applied, and goes on storing messages. Before, smsd did not start at
// all: it took no message again, and telephonyd's queue and the SIM's
// storage filled up.
func TestDamagedSnapshot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "smsd")
	s, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range compactEvery {
		if _, err := s.receive(ui.SMS{ID: fmt.Sprint("m", i), Peer: "10086", Text: fmt.Sprint("n", i), At: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.receive(ui.SMS{ID: "later", Peer: "10086", Text: "after the snapshot", At: 1000}); err != nil || s.logged != 1 {
		t.Fatalf("a change after the compaction: %v, %d in the log", err, s.logged)
	}
	snap, spoilt := s.snapPath(), []byte(`{"seq":`)
	s.close()
	if err := os.WriteFile(snap, spoilt, 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err = openStore(dir); err != nil {
		t.Fatalf("the snapshot damaged, its copy whole: %v", err)
	}
	if len(s.msgs) != compactEvery+1 || s.byID["later"] == nil {
		t.Fatalf("from the copy: %d messages", len(s.msgs))
	}
	s.close()

	for _, p := range []string{snap, snap + statefile.Bak} {
		if err := os.WriteFile(p, spoilt, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if s, err = openStore(dir); err != nil {
		t.Fatalf("the snapshot and its copy damaged: %v", err)
	}
	if len(s.msgs) != 1 || s.byID["later"] == nil {
		t.Fatalf("without the snapshot: %d messages, the later one %v", len(s.msgs), s.byID["later"] != nil)
	}
	for _, p := range []string{snap, snap + statefile.Bak} {
		if raw, err := os.ReadFile(p + ".damaged"); err != nil || string(raw) != string(spoilt) {
			t.Errorf("%s not set aside: %q %v", p, raw, err)
		}
	}
	if m, err := s.receive(ui.SMS{ID: "new", Peer: "10086", Text: "stored again", At: 2000}); err != nil || m == nil {
		t.Fatalf("a message after starting without the snapshot: %v %v", m, err)
	}
	s = reopen(t, s)
	defer s.close()
	if len(s.msgs) != 2 || s.byID["new"] == nil {
		t.Fatalf("after a restart: %d messages", len(s.msgs))
	}
}

func TestBlockedSendersGoToTheirFolder(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.block("+86 10690000", true); err != nil {
		t.Fatal(err)
	}
	m, err := s.receive(ui.SMS{ID: "m1", Peer: "10690000", Text: "Win a prize", At: 5})
	if err != nil || m.Folder != ui.SMSFolderBlocked || !m.Read {
		t.Fatalf("blocked sender's message: %+v %v", m, err)
	}
	if len(s.threads("")) != 0 || len(s.threads(ui.SMSFolderBlocked)) != 1 || !s.threads(ui.SMSFolderBlocked)[0].Blocked {
		t.Fatal("the blocked folder")
	}
	if len(s.list(ui.SMSListArgs{})) != 0 || len(s.list(ui.SMSListArgs{Folder: ui.SMSFolderBlocked})) != 1 {
		t.Fatal("sms.list shows blocked messages outside their folder")
	}
	s = reopen(t, s)
	if got := s.blockedList(); len(got) != 1 || got[0] != "10690000" {
		t.Fatalf("block list after a restart: %v", got)
	}
	_ = s.block("10690000", false)
	if m, _ := s.receive(ui.SMS{ID: "m2", Peer: "10690000", Text: "Again"}); m.Folder != "" {
		t.Fatal("unblocked sender still blocked")
	}
}

// Minor mode lets messages through only from the numbers it allows,
// whichever way they are written, across a restart (one arriving before
// the shell is up is held too); off, everyone's come in again.
func TestMinorModeAllowsOnlyItsNumbers(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setOnly(true, []string{"13900001111", "110"}); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	for i, c := range []struct {
		peer, folder string
	}{{"+86 139 0000 1111", ""}, {"110", ""}, {"13700000088", ui.SMSFolderBlocked}, {"10086", ui.SMSFolderBlocked}} {
		m, err := s.receive(ui.SMS{ID: fmt.Sprint("m", i), Peer: c.peer, Text: "hi"})
		if err != nil || m.Folder != c.folder {
			t.Errorf("from %s: %+v %v", c.peer, m, err)
		}
	}
	if why := s.blockedWhy("13700000088"); why != ui.BlockedMinor {
		t.Fatalf("why %q", why)
	}
	if err := s.setOnly(false, []string{"13900001111"}); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	if m, _ := s.receive(ui.SMS{ID: "m9", Peer: "13700000088", Text: "hi"}); m.Folder != "" {
		t.Fatalf("minor mode off: %+v", m)
	}
}

// What the shell has not shown waits for it, across restarts, until it
// says it showed it (or the message was read or deleted).
func TestUnnotifiedWaitsForTheShell(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	_ = s.block("10690000", true)
	for _, m := range []ui.SMS{{ID: "m1", Peer: "10086", Text: "a"}, {ID: "m2", Peer: "10010", Text: "b"}, {ID: "m3", Peer: "10690000", Text: "spam"}} {
		if _, err := s.receive(m); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := s.addAlert(ui.SMSAlert{ID: "b1", Level: ui.AlertPresidential, Channel: 4370, Text: "Drill", At: 1}, 1)
	s = reopen(t, s)
	msgs, alerts := s.unnotified()
	if len(msgs) != 2 || msgs[0].ID != "m1" || len(alerts) != 1 || alerts[0].ID != a.ID {
		t.Fatalf("unnotified: %+v %+v", msgs, alerts)
	}
	_ = s.notified([]string{"m1", a.ID, "unknown"})
	_, _ = s.markRead("10010")
	if msgs, alerts := s.unnotified(); len(msgs) != 0 || len(alerts) != 0 {
		t.Fatalf("still unnotified: %+v %+v", msgs, alerts)
	}
}

// Messages from another phone go in by their time, read or unread as they
// were, marked imported and announced to nobody; the same ones again are
// left out; undoing deletes only imported ones; all of it across restarts.
func TestImportMessages(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.receive(ui.SMS{ID: "m1", Peer: "13655550101", Text: "today", At: 1000}); err != nil {
		t.Fatal(err)
	}
	_ = s.block("10690000", true)
	var events []svc.SMSEvent
	sv := newService(s, func(ev svc.SMSEvent) { events = append(events, ev) })
	in := []ui.SMS{
		{Peer: "+86 136 5555 0101", Dir: "in", Text: "last week, code 482913", At: 500, Read: false},
		{Peer: "13655550101", Dir: "out", Text: "ok", At: 600},
		{Peer: "10690000", Dir: "in", Text: "spam", At: 700, Read: false},
		{Peer: "", Dir: "in", Text: "no sender", At: 1},
		{Peer: "13655550101", Dir: "sideways", Text: "x", At: 1},
	}
	raw, _ := json.Marshal(svc.SMSImportArgs{Messages: in})
	out, err := sv.handle(svc.SMSImport, raw)
	if err != nil {
		t.Fatal(err)
	}
	ids := out.(svc.SMSImportRes).IDs
	if len(ids) != 5 || ids[0] == "" || ids[1] == "" || ids[2] == "" || ids[3] != "" || ids[4] != "" {
		t.Fatalf("ids %q", ids)
	}
	if len(events) != 1 || events[0].Event != svc.SMSEventChanged {
		t.Fatalf("events %+v", events)
	}
	if msgs, _ := s.unnotified(); len(msgs) != 1 || msgs[0].ID != "m1" {
		t.Fatalf("imported messages to notify: %+v", msgs)
	}
	conv := s.list(ui.SMSListArgs{Peer: "13655550101"})
	if len(conv) != 3 || conv[0].ID != ids[0] || conv[1].ID != ids[1] || conv[2].ID != "m1" {
		t.Fatalf("by time: %+v", conv)
	}
	if m := conv[0]; !m.Imported || m.Read || m.Code != "482913" || m.Thread != "+8613655550101" || m.Dir != "in" {
		t.Fatalf("imported in: %+v", m)
	}
	if m := conv[1]; !m.Imported || !m.Read || m.State != ui.SMSSent {
		t.Fatalf("imported out: %+v", m)
	}
	if m := s.byID[ids[2]]; m.Folder != ui.SMSFolderBlocked {
		t.Fatalf("a blocked sender's: %+v", m)
	}
	again, _ := s.importMessages(in[:2])
	if again[0] != "" || again[1] != "" {
		t.Fatalf("imported twice: %q", again)
	}
	s = reopen(t, s)
	if conv := s.list(ui.SMSListArgs{Peer: "13655550101"}); len(conv) != 3 || conv[0].ID != ids[0] || !conv[0].Imported {
		t.Fatalf("after a restart: %+v", conv)
	}
	if n, err := s.removeImported([]string{ids[0], ids[1], ids[2], "m1", "nope"}); n != 3 || err != nil {
		t.Fatalf("undo: %d %v", n, err)
	}
	s = reopen(t, s)
	if len(s.msgs) != 1 || s.msgs[0].ID != "m1" {
		t.Fatalf("left: %+v", s.msgs)
	}
}

func TestAlertsAndImport(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	a, err := s.addAlert(ui.SMSAlert{ID: "b1", Level: ui.AlertExtreme, Channel: 4371, Text: "Flood", At: now}, 7)
	if err != nil || a == nil {
		t.Fatal("alert not stored", err)
	}
	if a, _ := s.addAlert(ui.SMSAlert{ID: "b2", Channel: 4371, Text: "Flood", At: now + 60}, 7); a != nil {
		t.Fatal("a repeat stored as a new alert")
	}
	if a, _ := s.addAlert(ui.SMSAlert{ID: "b1", Channel: 4371, Text: "Flood", At: now}, 7); a != nil {
		t.Fatal("an alert offered again stored twice")
	}
	if a, _ := s.addAlert(ui.SMSAlert{ID: "b3", Channel: 4371, Text: "Flood, update", At: now + 60}, 8); a == nil {
		t.Fatal("an update (new serial) dropped")
	}
	n, err := s.importOld([]ui.SMS{{ID: "s1", Peer: "10086", Dir: "in", Text: "old", At: 1}, {ID: "s2", Peer: "10086", Dir: "out", Text: "q", State: "sending"}})
	if n != 2 || err != nil || s.byID["s2"].State != ui.SMSFailed {
		t.Fatalf("import: %d %v", n, err)
	}
	if n, _ := s.importOld([]ui.SMS{{ID: "s1", Peer: "10086", Dir: "in", Text: "old"}}); n != 0 {
		t.Fatal("imported twice")
	}
	s = reopen(t, s)
	if got := s.alertList(); len(got) != 2 || got[0].Text != "Flood, update" {
		t.Fatalf("alerts after a restart: %+v", got)
	}
}

// A compaction the full disk refuses (the snapshot is the biggest write)
// fails neither the change that made the log long enough, which is in the
// log already, nor smsd's start; it is done once space is back. Before,
// the change was reported as not stored (a received message was not
// notified, a message sent was shown as failed but stayed sending) and
// smsd did not start again.
func TestCompactionOnAFullDisk(t *testing.T) {
	dir := t.TempDir()
	s, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for range compactEvery - 1 {
		if _, err := s.addOutgoing("10086", "x", 0, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	snapWrite = func(string, []byte, os.FileMode) error { return syscall.ENOSPC }
	defer func() { snapWrite = statefile.WriteKeep }()
	m, err := s.receive(ui.SMS{ID: "in1", Peer: "10086", Text: "hello"})
	if err != nil || m == nil || s.byID["in1"] == nil {
		t.Fatalf("the change that fills the log: %v %v", m, err)
	}
	s.close()
	s, err = openStore(dir)
	if err != nil {
		t.Fatalf("opening on a full disk: %v", err)
	}
	if len(s.msgs) != compactEvery || s.byID["in1"] == nil {
		t.Fatalf("after a restart: %d messages", len(s.msgs))
	}
	snapWrite = statefile.WriteKeep
	if _, err := s.addOutgoing("10086", "y", 0, "", ""); err != nil || s.logged != 0 {
		t.Fatalf("once space is back: %v, %d in the log", err, s.logged)
	}
	s = reopen(t, s)
	defer s.close()
	if len(s.msgs) != compactEvery+1 {
		t.Fatalf("after compacting: %d messages", len(s.msgs))
	}
}

// A log write the full disk cuts short is taken off the log again, so the
// messages stored once space is back are still there after a restart.
// Before, the next line went after the torn one, and replay dropped it and
// every later one.
func TestTornWriteKeepsLaterMessages(t *testing.T) {
	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.addOutgoing("10086", "before", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	logWrite = func(f *os.File, b []byte) (int, error) {
		n, _ := f.Write(b[:len(b)/2])
		return n, syscall.ENOSPC
	}
	_, err = s.addOutgoing("10086", "full", 0, "", "")
	logWrite = (*os.File).Write
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("full disk: %v", err)
	}
	later, err := s.addOutgoing("10086", "after", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	defer s.close()
	if s.byID[first.ID] == nil || s.byID[later.ID] == nil || len(s.msgs) != 2 {
		t.Fatalf("after a restart: %d messages, first %v, later %v", len(s.msgs), s.byID[first.ID] != nil, s.byID[later.ID] != nil)
	}
}

// spoilLog stores four received messages m1-m4 in a new store, one log
// line each, then gives the log back with its second line damaged (the
// storage returning other bytes) and the fourth line's sequence number
// set to seq4, and returns what the log held then.
func spoilLog(t *testing.T, dir, seq4 string) []byte {
	t.Helper()
	s, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		if _, err := s.receive(ui.SMS{ID: fmt.Sprint("m", i), Peer: "10086", Text: fmt.Sprint("n", i), At: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	path := s.logPath()
	s.close()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(raw, []byte("\n"))
	if len(lines) != 5 || !bytes.Contains(lines[3], []byte(`"seq":4,`)) {
		t.Fatalf("the log: %q", raw)
	}
	lines[1] = append(bytes.Repeat([]byte{0xe5}, len(lines[1])-1), '\n')
	lines[3] = bytes.Replace(lines[3], []byte(`"seq":4,`), []byte(`"seq":`+seq4+`,`), 1)
	raw = bytes.Join(lines, nil)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func openLogged(t *testing.T, dir string) (*store, string) {
	t.Helper()
	var got bytes.Buffer
	out := log.Writer()
	log.SetOutput(&got)
	s, err := openStore(dir)
	log.SetOutput(out)
	if err != nil {
		t.Fatal(err)
	}
	return s, got.String()
}

// A damaged line in the middle of the log no longer takes every later
// change with it: the log is copied aside (log.damaged), the later lines
// whose sequence numbers follow on are applied, the store is compacted at
// once (the damage out of the log), and smsd says how many lines it lost.
// A later line that does not follow on is dropped with what comes after
// it. Before, replay stopped at the damaged line and cut the log there:
// m3 and m4, received and acknowledged to telephonyd, were gone.
func TestDamagedLogLineInTheMiddle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "smsd")
	spoilt := spoilLog(t, dir, "4")
	s, said := openLogged(t, dir)
	if len(s.msgs) != 3 || s.byID["m1"] == nil || s.byID["m2"] != nil || s.byID["m3"] == nil || s.byID["m4"] == nil {
		t.Fatalf("after the damage: %d messages %v", len(s.msgs), s.msgs)
	}
	if !strings.Contains(said, "1 damaged lines") || !strings.Contains(said, "2 changes after them applied, 0 ") {
		t.Fatalf("the log said %q", said)
	}
	if raw, err := os.ReadFile(s.logPath() + ".damaged"); err != nil || !bytes.Equal(raw, spoilt) {
		t.Fatalf("not copied aside: %v", err)
	}
	if st, err := os.Stat(s.logPath()); err != nil || st.Size() != 0 || s.logged != 0 {
		t.Fatalf("not compacted: %v %v, %d in the log", st, err, s.logged)
	}
	if _, err := s.receive(ui.SMS{ID: "m5", Peer: "10086", Text: "n5", At: 5}); err != nil {
		t.Fatal(err)
	}
	s = reopen(t, s)
	if len(s.msgs) != 4 || s.byID["m5"] == nil || s.byID["m4"] == nil {
		t.Fatalf("after a restart: %d messages", len(s.msgs))
	}
	s.close()

	dir = filepath.Join(t.TempDir(), "smsd")
	spoilLog(t, dir, "9")
	s, said = openLogged(t, dir)
	defer s.close()
	if len(s.msgs) != 2 || s.byID["m1"] == nil || s.byID["m3"] == nil {
		t.Fatalf("a later line that does not follow on: %d messages %v", len(s.msgs), s.msgs)
	}
	if !strings.Contains(said, "1 changes after them applied, 1 ") {
		t.Fatalf("the log said %q", said)
	}
	if s.seq != 3 {
		t.Fatalf("sequence %d after the dropped line", s.seq)
	}
}

// sms.list reads a conversation by pages from its newest end, among the
// most messages smsd keeps: a page is Limit messages, oldest first, and
// Before pages back from a page's first message down to the first of the
// conversation without a gap or a repeat. The newest page carries the
// scheduled messages at its end, wherever they are in the store; without
// Limit and Before the answer is the whole conversation as before.
func TestListByPages(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	var msgs []*ui.SMS
	var want, sched []string // the conversation with 13800000001 as pages give it
	for i := range maxMessages {
		m := &ui.SMS{ID: fmt.Sprint("s", i), Peer: "13800000001", Dir: "in", Text: fmt.Sprint("n", i), At: 1700000000 + int64(i), Read: true}
		switch {
		case i%4 == 3:
			m.Peer = "13900000002"
		case i == 10 || i == 5000:
			m.Dir, m.State, m.Due = "out", ui.SMSScheduled, 1800000000
			sched = append(sched, m.ID)
		default:
			want = append(want, m.ID)
		}
		msgs = append(msgs, m)
	}
	want = append(want, sched...)
	if err := s.commit(change{Op: "add", Msgs: msgs}); err != nil {
		t.Fatal(err)
	}
	sv := newService(s, func(svc.SMSEvent) {})
	list := func(a ui.SMSListArgs) ([]string, error) {
		raw, _ := json.Marshal(a)
		out, err := sv.handle(svc.SMSList, raw)
		page, _ := out.([]ui.SMS)
		ids := []string{}
		for _, m := range page {
			ids = append(ids, m.ID)
		}
		return ids, err
	}
	if all, _ := list(ui.SMSListArgs{Peer: "138 0000 0001"}); len(all) != len(want) || all[8] != "s10" || all[len(all)-1] != "s9998" {
		t.Fatalf("the whole conversation: %d messages, %v ... %v", len(all), all[:9], all[len(all)-1])
	}
	const limit = 64
	var got []string
	for before, pages := "", 0; ; pages++ {
		page, err := list(ui.SMSListArgs{Peer: "+86 138 0000 0001", Limit: limit, Before: before})
		if err != nil {
			t.Fatal(err)
		}
		if pages == 0 && (len(page) != limit || !slices.Equal(page[limit-3:], []string{"s9998", "s10", "s5000"})) {
			t.Fatalf("the newest page: %d messages, ends %v", len(page), page[max(0, len(page)-3):])
		}
		got = append(page, got...)
		if len(page) < limit {
			break
		}
		if before = page[0]; pages > len(want)/limit {
			t.Fatalf("still paging back after %d pages", pages)
		}
	}
	if !slices.Equal(got, want) {
		i := 0
		for i < min(len(got), len(want)) && got[i] == want[i] {
			i++
		}
		t.Fatalf("paged back: %d messages, %d wanted, apart from the %dth: %v", len(got), len(want), i, got[i:min(len(got), i+3)])
	}
	for _, c := range []struct {
		args ui.SMSListArgs
		want []string
	}{
		{ui.SMSListArgs{Peer: "13800000001", Before: "s20"}, []string{"s0", "s1", "s2", "s4", "s5", "s6", "s8", "s9", "s12", "s13", "s14", "s16", "s17", "s18"}},
		{ui.SMSListArgs{Peer: "13800000001", Limit: 3, Before: "s5000"}, []string{"s9997", "s9998", "s10"}},
		{ui.SMSListArgs{Peer: "13900000002", Limit: 3}, []string{"s9991", "s9995", "s9999"}},
		{ui.SMSListArgs{Query: "n999", Limit: 2}, []string{"s9998", "s9999"}},
	} {
		if got, err := list(c.args); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%+v: %v %v, want %v", c.args, got, err, c.want)
		}
	}
	if _, err := list(ui.SMSListArgs{Peer: "13800000001", Limit: 3, Before: "gone"}); err == nil {
		t.Error("a page before a message smsd does not have")
	}
}

// sms.threads reads by pages as sms.list does: a page is the newest Limit
// conversations after the one whose thread Before is, newest first, and
// Before paging on from each page's last goes down to the oldest without
// a gap or a repeat, a page short of Limit the last. A phone that blocked
// each spam number as it came holds about as many blocked conversations
// as messages, which were all one answer. Without Limit and Before the
// answer is all of them, the same bytes as before.
func TestThreadsByPages(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	now := time.Unix(1700000000, 0)
	s.now = func() time.Time { return now }
	if err := s.commit(change{Op: "add", Msgs: []*ui.SMS{
		{ID: "a1", Peer: "13800000001", Dir: "in", Text: "see you", At: 1699999000},
		{ID: "a2", Peer: "+86 138 0000 0001", Dir: "out", State: ui.SMSDelivered, Text: "at 8", At: 1699999100, Read: true},
		{ID: "g1", Peer: "13900000002", Members: []string{"13900000002", "13900000003"}, Kind: ui.SMSKindMMS, Dir: "in", Text: "lunch?", At: 1699999200},
		{ID: "b1", Peer: "10690000", Folder: ui.SMSFolderBlocked, Dir: "in", Text: "Win a prize", At: 1699999300, Read: true},
		{ID: "b2", Peer: "10690001", Folder: ui.SMSFolderBlocked, Dir: "in", Text: "Cheap loans", At: 1699999300, Read: true},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := s.setDraft("13700000007", "call me"); err != nil {
		t.Fatal(err)
	}
	if err := s.block("10690000", true); err != nil {
		t.Fatal(err)
	}
	sv := newService(s, func(svc.SMSEvent) {})
	threads := func(a any) (string, []string, error) {
		raw, _ := json.Marshal(a)
		out, err := sv.handle(svc.SMSThreads, raw)
		b, _ := json.Marshal(out)
		page, _ := out.([]ui.SMSThread)
		keys := []string{}
		for _, th := range page {
			keys = append(keys, th.Thread)
		}
		return string(b), keys, err
	}
	// The answers phone-smsd gave before sms.threads had pages.
	wantAll := `[{"thread":"+8613700000007","peer":"13700000007","last":{"id":"","peer":"","dir":"","text":"","at":0,"read":false},"count":0,"unread":0,"draft":"call me","draft_at":1700000000},` +
		`{"thread":"+8613900000002,+8613900000003","peer":"13900000002, 13900000003","last":{"id":"g1","peer":"13900000002","dir":"in","text":"lunch?","at":1699999200,"read":false,"thread":"+8613900000002,+8613900000003","kind":"mms","members":["13900000002","13900000003"]},"count":1,"unread":1},` +
		`{"thread":"+8613800000001","peer":"+86 138 0000 0001","last":{"id":"a2","peer":"+86 138 0000 0001","dir":"out","text":"at 8","at":1699999100,"read":true,"state":"delivered","thread":"+8613800000001"},"count":2,"unread":1}]`
	wantBlocked := `[{"thread":"10690000","peer":"10690000","last":{"id":"b1","peer":"10690000","dir":"in","text":"Win a prize","at":1699999300,"read":true,"thread":"10690000","folder":"blocked"},"count":1,"unread":0,"blocked":true},` +
		`{"thread":"10690001","peer":"10690001","last":{"id":"b2","peer":"10690001","dir":"in","text":"Cheap loans","at":1699999300,"read":true,"thread":"10690001","folder":"blocked"},"count":1,"unread":0}]`
	for _, c := range []struct {
		args any
		want string
	}{{nil, wantAll}, {ui.SMSListArgs{}, wantAll}, {ui.SMSListArgs{Folder: ui.SMSFolderBlocked}, wantBlocked}} {
		if got, _, err := threads(c.args); err != nil || got != c.want {
			t.Errorf("%+v: %s %v, want %s", c.args, got, err, c.want)
		}
	}
	group := "+8613900000002,+8613900000003"
	for _, c := range []struct {
		args ui.SMSListArgs
		want []string
	}{
		{ui.SMSListArgs{Limit: 2}, []string{"+8613700000007", group}},
		{ui.SMSListArgs{Limit: 2, Before: group}, []string{"+8613800000001"}},
		{ui.SMSListArgs{Before: "+8613700000007"}, []string{group, "+8613800000001"}},
		{ui.SMSListArgs{Folder: ui.SMSFolderBlocked, Limit: 1}, []string{"10690000"}},
		{ui.SMSListArgs{Folder: ui.SMSFolderBlocked, Limit: 1, Before: "10690000"}, []string{"10690001"}},
		{ui.SMSListArgs{Folder: ui.SMSFolderBlocked, Limit: 1, Before: "10690001"}, []string{}},
	} {
		if b, got, err := threads(c.args); err != nil || !slices.Equal(got, c.want) || len(got) == 0 && b != "[]" {
			t.Errorf("%+v: %s %v, want %v", c.args, b, err, c.want)
		}
	}
	for _, a := range []ui.SMSListArgs{{Limit: 1, Before: "gone"}, {Folder: ui.SMSFolderBlocked, Limit: 1, Before: "+8613800000001"}} {
		if _, _, err := threads(a); err == nil {
			t.Errorf("%+v: a page after a conversation the folder does not have", a)
		}
	}

	var spam []*ui.SMS
	for i := range maxMessages - len(s.msgs) {
		spam = append(spam, &ui.SMS{ID: fmt.Sprint("x", i), Peer: fmt.Sprintf("1069%07d", i%7000), Folder: ui.SMSFolderBlocked,
			Dir: "in", Text: fmt.Sprint("Loan offer ", i), At: 1700000000 + int64(i/2), Read: true})
	}
	if err := s.commit(change{Op: "add", Msgs: spam}); err != nil {
		t.Fatal(err)
	}
	whole, all, _ := threads(ui.SMSListArgs{Folder: ui.SMSFolderBlocked})
	if len(all) != 7002 {
		t.Fatalf("the whole blocked folder: %d conversations", len(all))
	}
	const limit = 64
	var got, parts []string
	for before, pages := "", 0; ; pages++ {
		b, page, err := threads(ui.SMSListArgs{Folder: ui.SMSFolderBlocked, Limit: limit, Before: before})
		if err != nil || len(page) > limit {
			t.Fatalf("page %d: %d conversations, %d asked, %v", pages, len(page), limit, err)
		}
		got = append(got, page...)
		if len(page) > 0 {
			parts = append(parts, b[1:len(b)-1])
		}
		if len(page) < limit {
			break
		}
		if before = page[len(page)-1]; pages > len(all)/limit {
			t.Fatalf("still paging on after %d pages", pages)
		}
	}
	if !slices.Equal(got, all) {
		i := 0
		for i < min(len(got), len(all)) && got[i] == all[i] {
			i++
		}
		t.Fatalf("paged down: %d conversations, %d wanted, apart from the %dth: %v", len(got), len(all), i, got[i:min(len(got), i+3)])
	}
	if b := "[" + strings.Join(parts, ",") + "]"; b != whole {
		t.Fatalf("the pages are not the whole answer's bytes: %d against %d", len(b), len(whole))
	}
}

// The pages of sms.threads are cut from the folder's conversations worked
// out once until the next change: each page went through every message of
// the folder (up to 10000, a phone that blocked each spam number as it came
// holding about as many blocked conversations) and sorted them. Each page,
// by Before and by Offset, is the whole answer's slice, and after each
// change the whole answer is the one the store opened afresh gives.
func TestThreadsPagesSumOnce(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.close() }()
	now := time.Unix(1700000000, 0)
	s.now = func() time.Time { return now }
	var msgs []*ui.SMS
	for i := range 9000 {
		msgs = append(msgs, &ui.SMS{ID: fmt.Sprint("x", i), Peer: fmt.Sprintf("1069%07d", i%6000), Folder: ui.SMSFolderBlocked,
			Dir: "in", Text: fmt.Sprint("Loan offer ", i), At: 1700000000 + int64(i/3), Read: true})
	}
	for i := range 990 {
		m := &ui.SMS{ID: fmt.Sprint("p", i), Peer: fmt.Sprintf("1380000%04d", i%600), Dir: "in", Text: fmt.Sprint("hello ", i),
			At: 1700000000 + int64(i/2), Read: i%3 == 0}
		if i%2 == 1 {
			m.Dir, m.State, m.Read = "out", ui.SMSDelivered, true
		}
		if i%97 == 0 {
			m.Peer, m.Members, m.Kind = "13900000001", []string{"13900000001", fmt.Sprintf("1390000%04d", i)}, ui.SMSKindMMS
		}
		msgs = append(msgs, m)
	}
	if err := s.commit(change{Op: "add", Msgs: msgs}); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{s.setDraft("13700000007", "call me"), s.setDraft("13800000005", "see you"), s.block("13800000009", true)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	const limit = 64
	threads := func(a ui.SMSListArgs) (string, []ui.SMSThread) {
		t.Helper()
		raw, _ := json.Marshal(a)
		out, err := newService(s, func(svc.SMSEvent) {}).handle(svc.SMSThreads, raw)
		page, _ := out.([]ui.SMSThread)
		b, _ := json.Marshal(page)
		if err != nil || page == nil {
			t.Fatalf("%+v: %v", a, err)
		}
		return string(b), page
	}
	marshal := func(v []ui.SMSThread) string {
		b, _ := json.Marshal(v)
		return string(b)
	}
	check := func(what string) {
		t.Helper()
		wholes := map[string]string{}
		for _, folder := range []string{"", ui.SMSFolderBlocked} {
			summed := s.summed
			whole, all := threads(ui.SMSListArgs{Folder: folder})
			wholes[folder] = whole
			var parts []string
			for before, pages := "", 0; ; pages++ {
				b, page := threads(ui.SMSListArgs{Folder: folder, Limit: limit, Before: before})
				if len(page) > 0 {
					parts = append(parts, b[1:len(b)-1])
				}
				if len(page) < limit || pages > len(all)/limit {
					break
				}
				before = page[len(page)-1].Thread
			}
			if n := s.summed - summed; n > len(all) {
				t.Fatalf("%s: folder %q: %d conversations worked out for the whole and %d pages of %d", what, folder, n, len(parts), len(all))
			}
			if b := "[" + strings.Join(parts, ",") + "]"; b != whole {
				t.Fatalf("%s: folder %q: the pages are not the whole answer's bytes: %d against %d", what, folder, len(b), len(whole))
			}
			for _, a := range []ui.SMSListArgs{{Offset: 1}, {Offset: 137}, {Offset: len(all) - 5}, {Offset: len(all)}, {Offset: len(all) + 3},
				{Offset: 5, Before: all[10].Thread}, {Offset: 1 << 62, Limit: 1 << 62}} {
				a.Folder, a.Limit = folder, cmp.Or(a.Limit, limit)
				from := 0
				if a.Before != "" {
					from = slices.IndexFunc(all, func(t ui.SMSThread) bool { return t.Thread == a.Before }) + 1
				}
				from = min(from+a.Offset, len(all))
				want := slices.Clone(all[from : from+min(a.Limit, len(all)-from)])
				for i := range want {
					want[i].Newer = from + i
				}
				if b, _ := threads(a); b != marshal(want) {
					t.Fatalf("%s: folder %q, %+v: %.300s, want %.300s", what, folder, a, b, marshal(want))
				}
			}
			if n := s.summed - summed; n > len(all) {
				t.Fatalf("%s: folder %q: %d conversations worked out for its pages, %d in it", what, folder, n, len(all))
			}
		}
		s = reopen(t, s)
		s.now = func() time.Time { return now }
		for folder, whole := range wholes {
			if b, _ := threads(ui.SMSListArgs{Folder: folder}); b != whole {
				t.Fatalf("%s: folder %q: %.300s, opened afresh %.300s", what, folder, whole, b)
			}
		}
	}
	check("at first")
	if _, err := s.receive(ui.SMS{ID: "again", Peer: "10690000017", Text: "Your loan is approved", At: 1800000000}); err != nil {
		t.Fatal(err)
	}
	check("a blocked number's message far down came")
	if _, err := s.markRead("13800000003"); err != nil {
		t.Fatal(err)
	}
	check("a conversation read")
	if _, err := s.remove(nil, "10690000400"); err != nil {
		t.Fatal(err)
	}
	check("a blocked conversation deleted")
	for _, b := range []struct {
		number string
		on     bool
	}{{"1069*", true}, {"13800000009", false}} {
		if err := s.block(b.number, b.on); err != nil {
			t.Fatal(err)
		}
		check("blocked " + b.number + " " + strconv.FormatBool(b.on))
	}
	now = now.Add(time.Hour)
	if err := s.setDraft("13800000011", "later"); err != nil {
		t.Fatal(err)
	}
	check("a draft")
	if err := s.setRegion("US"); err != nil {
		t.Fatal(err)
	}
	check("the region changed")
}

// sms.list read by Offset (Messages' search reading again after a change
// from where its part was, not from the newest) gives the list's slice in
// its pages' order, scheduled messages first, each message with how many
// come before it; with Before too, past the end, and at a size of no
// limit. After each kind of change the answers are those of the store
// opened afresh.
func TestListOffsetPages(t *testing.T) {
	s, err := openStore(filepath.Join(t.TempDir(), "smsd"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.close() }()
	now := time.Unix(1700000000, 0)
	s.now = func() time.Time { return now }
	var msgs []*ui.SMS
	for i := range 9990 {
		m := &ui.SMS{ID: fmt.Sprint("c", i), Peer: fmt.Sprintf("1069%07d", i%700), Dir: "in", Text: fmt.Sprintf("Your Code is %06d", i),
			At: 1700000000 + int64(i), Read: i%5 != 0}
		switch {
		case i%3 == 1:
			m.Text = fmt.Sprint("hello ", i)
		case i%250 == 7:
			m.Dir, m.Read, m.State, m.Due = "out", true, ui.SMSScheduled, 1800000000+int64(i)
		case i%50 == 11:
			m.Dir, m.Read, m.State = "out", true, ui.SMSFailed
		case i%40 == 13:
			m.Folder = ui.SMSFolderBlocked
		}
		msgs = append(msgs, m)
	}
	if err := s.commit(change{Op: "add", Msgs: msgs}); err != nil {
		t.Fatal(err)
	}
	const limit = 200
	list := func(a ui.SMSListArgs) (string, []ui.SMS) {
		t.Helper()
		raw, _ := json.Marshal(a)
		out, err := newService(s, func(svc.SMSEvent) {}).handle(svc.SMSList, raw)
		page, _ := out.([]ui.SMS)
		if err != nil || page == nil {
			t.Fatalf("%+v: %v", a, err)
		}
		b, _ := json.Marshal(page)
		return string(b), page
	}
	// oldest is a page newest first as sms.list writes it, oldest first.
	oldest := func(v []ui.SMS) string {
		v = slices.Clone(v)
		slices.Reverse(v)
		b, _ := json.Marshal(v)
		return string(b)
	}
	lists := []ui.SMSListArgs{{Query: "code"}, {Query: "1069000001"}, {Folder: ui.SMSFolderBlocked}, {Peer: "10690000005"}}
	check := func(what string) {
		t.Helper()
		type answer struct {
			a ui.SMSListArgs
			b string
		}
		var answers []answer
		for _, base := range lists {
			whole, all := list(base)
			answers = append(answers, answer{base, whole})
			var seq []ui.SMS // newest first, as the pages go
			for _, sched := range []bool{true, false} {
				for i := len(all) - 1; i >= 0; i-- {
					if (all[i].State == ui.SMSScheduled) == sched {
						seq = append(seq, all[i])
					}
				}
			}
			if len(seq) < 10 {
				t.Fatalf("%s: %+v: %d messages", what, base, len(seq))
			}
			var parts []string
			for before, pages := "", 0; ; pages++ {
				a := base
				a.Limit, a.Before = limit, before
				b, page := list(a)
				if len(page) > 0 {
					parts = append([]string{b[1 : len(b)-1]}, parts...)
				}
				if len(page) < limit || pages > len(seq)/limit {
					break
				}
				before = page[0].ID
			}
			if b := "[" + strings.Join(parts, ",") + "]"; b != oldest(seq) {
				t.Fatalf("%s: %+v: the pages by Before are not the list in its pages' order: %d bytes against %d", what, base, len(b), len(oldest(seq)))
			}
			cases := []ui.SMSListArgs{{Offset: 1}, {Offset: 137}, {Offset: len(seq) - 5}, {Offset: len(seq)}, {Offset: len(seq) + 3},
				{Offset: 5, Before: seq[6].ID}, {Offset: 2, Before: seq[len(seq)-4].ID}, {Offset: 3, Limit: 1 << 62}, {Offset: 1 << 62, Limit: 1 << 62}}
			if n := slices.IndexFunc(seq, func(m ui.SMS) bool { return m.State != ui.SMSScheduled }); n >= 3 {
				// From the last scheduled message on to the others.
				cases = append(cases, ui.SMSListArgs{Offset: 1, Before: seq[n-3].ID})
			}
			for _, c := range cases {
				a := base
				a.Offset, a.Before, a.Limit = c.Offset, c.Before, cmp.Or(c.Limit, limit)
				from := 0
				if a.Before != "" {
					from = slices.IndexFunc(seq, func(m ui.SMS) bool { return m.ID == a.Before }) + 1
				}
				from = min(from+a.Offset, len(seq))
				want := slices.Clone(seq[from : from+min(a.Limit, len(seq)-from)])
				for i := range want {
					want[i].Newer = from + i
				}
				b, _ := list(a)
				if b != oldest(want) {
					t.Fatalf("%s: %+v: %.300s, want %.300s", what, a, b, oldest(want))
				}
				answers = append(answers, answer{a, b})
			}
		}
		s = reopen(t, s)
		s.now = func() time.Time { return now }
		for _, x := range answers {
			if b, _ := list(x.a); b != x.b {
				t.Fatalf("%s: %+v: %.300s, opened afresh %.300s", what, x.a, x.b, b)
			}
		}
	}
	check("at first")
	if _, err := s.receive(ui.SMS{ID: "new", Peer: "10690000012", Text: "Your code is 424242", At: 1800000000}); err != nil {
		t.Fatal(err)
	}
	check("a message came")
	if _, err := s.markRead("10690000005"); err != nil {
		t.Fatal(err)
	}
	check("a conversation read")
	if _, err := s.remove([]string{"c5000"}, ""); err != nil {
		t.Fatal(err)
	}
	check("a message deleted")
	for _, id := range []string{"c11", "c257"} {
		now = now.Add(time.Minute)
		if m, err := s.setState(id, ui.SMSSending, true, ""); err != nil || m == nil {
			t.Fatalf("%s sent again: %v %v", id, m, err)
		}
		check(id + " sent again, at the top")
	}
	if err := s.block("10690000003", true); err != nil {
		t.Fatal(err)
	}
	check("a number blocked")
	if err := s.setRegion("US"); err != nil {
		t.Fatal(err)
	}
	check("the region changed")
}

// BenchmarkListOffset reads a page of 200 at the oldest of a search that
// finds 5000 of 10000 messages by Offset (Messages' search after a change)
// and by Before (as it reads on), and all the pages from the newest to
// there (what each change read before Offset).
func BenchmarkListOffset(b *testing.B) {
	s, err := openStore(filepath.Join(b.TempDir(), "smsd"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.close()
	// Chinese texts: lowering them allocates, as ASCII ones do not.
	var msgs []*ui.SMS
	for i := range maxMessages {
		text := fmt.Sprintf("\u60a8\u7684\u9a8c\u8bc1\u7801\u662f %06d\uff0c\u8bf7\u52ff\u544a\u8bc9\u4ed6\u4eba", i)
		if i%2 == 1 {
			text = fmt.Sprintf("\u4eca\u665a\u4e03\u70b9\u89c1\uff0c\u5e26\u4e0a\u7b2c %d \u4efd\u6587\u4ef6", i)
		}
		msgs = append(msgs, &ui.SMS{ID: fmt.Sprint("b", i), Peer: fmt.Sprintf("1069%07d", i%900), Dir: "in", Text: text, At: 1700000000 + int64(i), Read: true})
	}
	if err := s.commit(change{Op: "add", Msgs: msgs}); err != nil {
		b.Fatal(err)
	}
	const q, page = "\u9a8c\u8bc1\u7801", 200
	all := s.list(ui.SMSListArgs{Query: q})
	b.Run("offset", func(b *testing.B) {
		for range b.N {
			if len(s.list(ui.SMSListArgs{Query: q, Limit: page, Offset: len(all) - page})) != page {
				b.Fatal("not a page")
			}
		}
	})
	b.Run("before", func(b *testing.B) {
		for range b.N {
			if len(s.list(ui.SMSListArgs{Query: q, Limit: page, Before: all[page].ID})) != page {
				b.Fatal("not a page")
			}
		}
	})
	b.Run("from-newest", func(b *testing.B) {
		for range b.N {
			for before := ""; ; {
				p := s.list(ui.SMSListArgs{Query: q, Limit: page, Before: before})
				if len(p) < page {
					break
				}
				before = p[0].ID
			}
		}
	})
}
