package pushgw

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"log"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
)

// sendTo pushes to dev and returns the message's ID once answered.
func sendTo(t *testing.T, g *Gateway, dev, title string) string {
	t.Helper()
	var sent struct{ ID string }
	s := push.Send{Token: push.TokenAt(g.key, dev, "com.example.chat", 0), Title: title}
	if rec := do(t, g.push, s); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &sent) != nil {
		t.Fatalf("push %q to %s: %d %s", title, dev, rec.Code, rec.Body)
	}
	return sent.ID
}

// queuedIDs is every message ID queued in st, by device.
func queuedIDs(st map[string]*device) map[string][]string {
	out := map[string][]string{}
	for dev, d := range st {
		for _, m := range d.Queue {
			out[dev] = append(out[dev], m.ID)
		}
	}
	return out
}

// logEnds is where each record of the log beside path ends, from the
// file's start.
func logEnds(t *testing.T, path string) (raw []byte, ends []int) {
	t.Helper()
	raw, err := os.ReadFile(path + logSuffix)
	if err != nil {
		t.Fatal(err)
	}
	for at := bytes.IndexByte(raw, '\n') + 1; at < len(raw); {
		at += recHead + int(binary.BigEndian.Uint32(raw[at:]))
		ends = append(ends, at)
	}
	return raw, ends
}

// writeLog writes beside the snapshot at path a log of these records,
// framed as docs/21 §5 says, apart from the gateway's code.
func writeLog(t *testing.T, path, first string, records ...string) {
	t.Helper()
	snap, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if first == "" {
		first = fmt.Sprintf("pushgw-log 1 sha256:%x", sha256.Sum256(snap))
	}
	buf := []byte(first + "\n")
	for _, r := range records {
		buf = binary.BigEndian.AppendUint32(buf, uint32(len(r)))
		buf = binary.BigEndian.AppendUint32(buf, crc32.Checksum([]byte(r), crc32.MakeTable(crc32.Castagnoli)))
		buf = append(buf, r...)
	}
	if err := os.WriteFile(path+logSuffix, buf, 0o600); err != nil {
		t.Fatal(err)
	}
}

// copyState copies the state at path, its copy and its log (the first n
// bytes, all with n < 0) into a new directory and returns the path there.
func copyState(t *testing.T, path string, n int) string {
	t.Helper()
	to := filepath.Join(t.TempDir(), filepath.Base(path))
	for _, sfx := range []string{"", statefile.Bak, logSuffix} {
		raw, err := os.ReadFile(path + sfx)
		if err != nil {
			t.Fatal(err)
		}
		if sfx == logSuffix && n >= 0 {
			raw = raw[:n]
		}
		if err := os.WriteFile(to+sfx, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return to
}

// copyFiles copies the files of the state at path that sfxs name (""
// the file, statefile.Bak its copy, logSuffix its log) to the state at to.
func copyFiles(t *testing.T, path, to string, sfxs ...string) {
	t.Helper()
	for _, sfx := range sfxs {
		raw, err := os.ReadFile(path + sfx)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to+sfx, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// logged runs f with what the log package prints kept.
func logged(f func()) string {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	f()
	return buf.String()
}

// killPoint is what the gateway had done when TestKilledInAWrite killed
// it, by the sync it was about to make.
type killPoint struct {
	name string
	// at says whether to die at the sync of p, with the syncs seen so far
	// (this one too).
	at func(path, p string, seen map[string]int) bool
	// replayed: the log the kill left is replayed.
	replayed bool
}

var killPoints = []killPoint{
	// A record appended and not yet synced (the 2nd record: the log's
	// first sync is its first line).
	{"before a record's sync", func(path, p string, seen map[string]int) bool {
		return p == path+logSuffix && seen[p] == 3
	}, true},
	// The 2nd snapshot (the first write is the 1st) written to its
	// temporary file, not renamed.
	{"before the snapshot's rename", func(path, p string, seen map[string]int) bool {
		return p == path && seen[p] == 2
	}, true},
	// The snapshot renamed over the file, its copy not yet.
	{"after the snapshot's rename", func(path, p string, seen map[string]int) bool {
		return p == path+statefile.Bak && seen[p] == 2
	}, false},
	// Both renamed, the log not yet restarted.
	{"before the log restarts", func(path, p string, seen map[string]int) bool {
		return p == path+logSuffix && seen[path] == 2 && seen["after the 2nd snapshot"] == 0
	}, false},
	// The new log renamed in place, the directory not yet synced.
	{"after the log restarts", func(path, p string, seen map[string]int) bool {
		return p == filepath.Dir(path) && seen["after the 2nd snapshot"] == 1
	}, false},
}

// A gateway killed (SIGKILL) at any step of a write starts again with every
// push it answered, once each: before a record's sync, before and after
// the rename of a snapshot that a long log made due, and before and after
// the log restarts after it. A log that follows the snapshot before is
// replayed; the one a kill left beside a newer snapshot is not (that one
// holds what it did).
func TestKilledInAWrite(t *testing.T) {
	if path := os.Getenv("PUSHGW_KILL_CHILD"); path != "" {
		killedChild(t, path, os.Getenv("PUSHGW_KILL_AT"))
		return
	}
	for _, k := range killPoints {
		t.Run(k.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			stateWith(t, path, 3, 0)
			cmd := exec.Command(os.Args[0], "-test.run=^TestKilledInAWrite$")
			cmd.Env = append(os.Environ(), "PUSHGW_KILL_CHILD="+path, "PUSHGW_KILL_AT="+k.name)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			answered := map[string][]string{}
			sc := bufio.NewScanner(out)
			for sc.Scan() {
				if dev, id, ok := strings.Cut(sc.Text(), " "); ok && strings.HasPrefix(dev, "dev-") {
					answered[dev] = append(answered[dev], id)
				}
			}
			var exit *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatalf("the child ended with %v, not killed at %s:\n%s", err, k.name, stderr.Bytes())
			}
			var st savedState
			var records int
			said := logged(func() { st, _, records, err = readState(path) })
			if err != nil {
				t.Fatal(err)
			}
			if replayed := records > 0; replayed != k.replayed {
				t.Errorf("%d records of the log replayed, want replayed %v; the load said:\n%s", records, k.replayed, said)
			}
			got := queuedIDs(st.Devices)
			for dev, ids := range answered {
				for _, id := range ids {
					n := 0
					for _, q := range got[dev] {
						if q == id {
							n++
						}
					}
					if n != 1 {
						t.Errorf("%s: answered %s queued %d times after the kill", dev, id, n)
					}
				}
			}
			if len(answered) == 0 {
				t.Error("the child answered no push")
			}
			g, err := New(path, "", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			id := sendTo(t, g, "dev-0", "after the kill")
			if again, _, _, err := readState(path); err != nil || !slices.Contains(queuedIDs(again.Devices)["dev-0"], id) {
				t.Errorf("a push after the kill not in the state saved (%v)", err)
			}
		})
	}
}

// killedChild pushes to dev-0, dev-1, dev-2 in turn, one at a time, and
// says each message once answered, until it kills itself at the sync the
// kill point names.
func killedChild(t *testing.T, path, at string) {
	logMin, logMax = 0, 2<<10
	i := slices.IndexFunc(killPoints, func(k killPoint) bool { return k.name == at })
	if i < 0 {
		t.Fatalf("no kill point %q", at)
	}
	g, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	statefile.WatchSyncs(func(p string) {
		seen[p]++
		if killPoints[i].at(path, p, seen) {
			// Time for the push just answered to be said.
			time.Sleep(50 * time.Millisecond)
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
		if p == path+logSuffix && seen[path] == 2 {
			seen["after the 2nd snapshot"]++
		}
	})
	for n := range 200 {
		dev := fmt.Sprintf("dev-%d", n%3)
		fmt.Printf("%s %s\n", dev, sendTo(t, g, dev, fmt.Sprint("push ", n)))
	}
	os.Exit(3)
}

// A power cut in a record's write leaves it cut short: a load replays the
// records before it, wherever it is cut, and the gateway writes on (the
// first write after a start is a snapshot, so no record follows the torn
// one). A record damaged with more after it stops the replay too, said in
// the log: what follows may depend on it.
func TestTornLastRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	g := gatewayWith(t, path, 4, 0)
	var ids []string
	for i := range 4 {
		ids = append(ids, sendTo(t, g, fmt.Sprintf("dev-%d", i), fmt.Sprint("push ", i)))
	}
	raw, ends := logEnds(t, path)
	if len(ends) != 3 {
		t.Fatalf("%d records in the log, want 3 (the first push went with the snapshot)", len(ends))
	}
	has := func(st savedState) (n int) {
		for i, id := range ids {
			if slices.Contains(queuedIDs(st.Devices)[fmt.Sprintf("dev-%d", i)], id) {
				n = i + 1
			} else {
				break
			}
		}
		return n
	}
	for cut := ends[1] + 1; cut < ends[2]; cut++ {
		var st savedState
		var err error
		said := logged(func() { st, _, _, err = readState(copyState(t, path, cut)) })
		if err != nil || has(st) != 3 || len(queuedIDs(st.Devices)["dev-3"]) != 0 {
			t.Fatalf("the log cut at %d of %d: %v, the first %d pushes, dev-3 %q", cut, len(raw), err, has(st), queuedIDs(st.Devices)["dev-3"])
		}
		if !strings.Contains(said, "the last record of its log is") {
			t.Fatalf("the log cut at %d: the load said %q", cut, said)
		}
	}
	torn := copyState(t, path, ends[2]-1)
	again, err := New(torn, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	after := sendTo(t, again, "dev-3", "after the power cut")
	if st, _, _, err := readState(torn); err != nil || has(st) != 3 || !slices.Equal(queuedIDs(st.Devices)["dev-3"], []string{after}) {
		t.Errorf("after a write on the torn log (%v): the first %d pushes, dev-3 %q", err, has(st), queuedIDs(st.Devices)["dev-3"])
	}

	damaged := copyState(t, path, -1)
	raw[ends[0]+recHead+3] ^= 0xff
	if err := os.WriteFile(damaged+logSuffix, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var st savedState
	said := logged(func() { st, _, _, err = readState(damaged) })
	if err != nil || has(st) != 2 {
		t.Errorf("the 2nd record damaged: %v, the first %d pushes, want 2", err, has(st))
	}
	if want := fmt.Sprintf("record 2 of its log is damaged; it and the %d bytes after it not replayed", len(raw)-ends[1]); !strings.Contains(said, want) {
		t.Errorf("the load said %q, want %q", said, want)
	}
}

// A snapshot is due once the log passes 4 times the last one, at least
// 1 MB and at most 64 MB: then the write after that record's answers writes
// one, and the log restarts after it, naming it. Until then no write but
// the first after the start is a snapshot.
func TestSnapshotDue(t *testing.T) {
	for _, c := range []struct{ snapshot, limit int64 }{
		{0, 1 << 20}, {100 << 10, 1 << 20}, {1 << 20, 4 << 20}, {16 << 20, 64 << 20}, {100 << 20, 64 << 20},
	} {
		if got := logLimit(int(c.snapshot)); got != c.limit {
			t.Errorf("a snapshot of %d bytes: a log of %d is due one, want %d", c.snapshot, got, c.limit)
		}
	}
	defer func(was int64) { logMin = was }(logMin)
	logMin = 0
	path := filepath.Join(t.TempDir(), "state.json")
	g := gatewayWith(t, path, 10, 0)
	var snapshots atomic.Int64
	var logAtSnapshot atomic.Int64
	statefile.WatchSyncs(func(p string) {
		if p == path {
			snapshots.Add(1)
			if st, err := os.Stat(path + logSuffix); err == nil {
				logAtSnapshot.Store(st.Size())
			}
		}
	})
	t.Cleanup(func() { statefile.WatchSyncs(nil) })
	idle := func() { g.wmu.Lock(); g.wmu.Unlock() }
	sendTo(t, g, "dev-0", "first")
	idle()
	snap, err := os.Stat(path)
	if err != nil || snapshots.Load() != 1 {
		t.Fatalf("the first write: %d snapshots, %v", snapshots.Load(), err)
	}
	limit := 4 * snap.Size()
	var prev int64
	for i := 1; snapshots.Load() == 1; i++ {
		if i > 1000 {
			t.Fatalf("no snapshot after %d pushes, the log %d bytes, its limit %d", i, prev, limit)
		}
		sendTo(t, g, fmt.Sprintf("dev-%d", i%10), fmt.Sprint("push ", i))
		idle()
		if snapshots.Load() == 1 {
			st, err := os.Stat(path + logSuffix)
			if err != nil || st.Size() > limit {
				t.Fatalf("the log at %d bytes (%v), past its limit %d, and no snapshot", st.Size(), err, limit)
			}
			prev = st.Size()
		}
	}
	if at := logAtSnapshot.Load(); prev > limit || at <= limit {
		t.Errorf("a snapshot with the log at %d bytes, %d before the last record; want it once past %d", at, prev, limit)
	}
	raw, ends := logEnds(t, path)
	snapRaw, _ := os.ReadFile(path)
	if want := fmt.Sprintf("pushgw-log 1 sha256:%x\n", sha256.Sum256(snapRaw)); string(raw) != want || len(ends) != 0 {
		t.Errorf("the log after the snapshot: %q, want only %q", raw, want)
	}
	if want := saved(g); !bytes.Equal(snapRaw, want) {
		t.Errorf("the snapshot is not the state:\n%s\nwant\n%s", snapRaw, want)
	}
}

// A record holds its devices whole: a replay leaves a device as the last
// record that has it says, the tombstones that record dropped gone too,
// and drops, like a load of the snapshot, the tombstones and messages
// whose time is up, those of a record written a day ago. The snapshot
// written next has none of them.
func TestReplayDropsExpiredTombstones(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	live, dead := time.Now().Add(time.Hour).UnixMilli(), time.Now().Add(-25*time.Hour).UnixMilli()
	stateWith(t, path, 1, 0, func(st *savedState) {
		st.Devices["dev-0"].Acked = map[string]int64{"m1-a": live, "m1-b": live}
	})
	dev := func(acked map[string]int64, queue ...push.Message) string {
		raw, _ := json.Marshal(&device{Secret: "0123456789abcdef", Acked: acked, Queue: queue})
		return string(raw)
	}
	kept := push.Message{ID: "m2-kept", App: "com.example.chat", Title: "kept", Expires: live}
	writeLog(t, path, "",
		`{"seq":2,"devices":{"dev-0":`+dev(map[string]int64{"m1-a": live, "m1-b": live, "m1-c": dead},
			push.Message{ID: "m1-old", App: "com.example.chat", Title: "old", Expires: dead}, kept)+`}}`,
		`{"seq":3,"devices":{"dev-0":`+dev(map[string]int64{"m1-a": live, "m1-c": dead}, kept)+`}}`)
	g, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	g.Join([]byte(testKey), &http.Client{Timeout: time.Second}, nil)
	check := func(when string, d *device) {
		t.Helper()
		var queued []string
		for _, m := range d.Queue {
			queued = append(queued, m.ID)
		}
		if len(d.Acked) != 1 || d.Acked["m1-a"] != live || !slices.Equal(queued, []string{"m2-kept"}) {
			t.Errorf("%s: tombstones %v, queued %q; want m1-a and m2-kept", when, d.Acked, queued)
		}
	}
	g.mu.Lock()
	check("replayed", g.devices["dev-0"])
	seq := g.seq
	g.mu.Unlock()
	if seq != 3 {
		t.Errorf("sequence %d after the replay, want 3", seq)
	}
	if err := g.Fold(); err != nil {
		t.Fatal(err)
	}
	var st savedState
	if _, err := statefile.ReadJSON(path, &st); err != nil {
		t.Fatal(err)
	}
	check("the snapshot written next", st.Devices["dev-0"])
}

// A gateway that reads no log (every one before 2026-12-23) reads the
// state file alone. Fold, which phone-pushgw calls as it stops, leaves the
// whole state there and no log. Killed, a gateway leaves its latest
// changes in the log only: one that reads no log starts without them, and
// once it wrote the file over, a gateway that reads it does not replay
// that log over what it wrote (an acknowledged message would come back).
func TestFoldForAnOldGateway(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	g := gatewayWith(t, path, 1, 0)
	var ids []string
	for i := range 3 {
		ids = append(ids, sendTo(t, g, "dev-0", fmt.Sprint("push ", i)))
	}
	old := func() []string {
		t.Helper()
		var st savedState
		if _, err := statefile.ReadJSON(path, &st); err != nil {
			t.Fatal(err)
		}
		return queuedIDs(st.Devices)["dev-0"]
	}
	if got := old(); !slices.Equal(got, ids[:1]) {
		t.Fatalf("the file alone before Fold: %q, want the first push only (the others are in the log)", got)
	}
	if err := g.Fold(); err != nil {
		t.Fatal(err)
	}
	if got := old(); !slices.Equal(got, ids) {
		t.Errorf("the file alone after Fold: %q, want %q", got, ids)
	}
	if _, err := os.Lstat(path + logSuffix); err == nil {
		t.Error("a log left after Fold")
	}

	killed, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ids = append(ids, sendTo(t, killed, "dev-0", "with the snapshot"))
	lost := sendTo(t, killed, "dev-0", "in the log only")
	var st savedState
	if _, err := statefile.ReadJSON(path, &st); err != nil {
		t.Fatal(err)
	}
	d := st.Devices["dev-0"]
	d.Queue = slices.DeleteFunc(d.Queue, func(m push.Message) bool { return m.ID == ids[0] })
	st.Write, st.Prev = 0, 0
	raw, _ := json.Marshal(st)
	if err := statefile.WriteKeep(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	stale, err := os.ReadFile(path + logSuffix)
	if err != nil {
		t.Fatal(err)
	}
	var again *Gateway
	said := logged(func() { again, err = New(path, "", time.Minute) })
	if err != nil {
		t.Fatal(err)
	}
	if got := queuedIDs(again.devices)["dev-0"]; !slices.Equal(got, ids[1:]) {
		t.Errorf("after an old gateway acknowledged %s and wrote the file: %q, want %q (%s lost with the log)", ids[0], got, ids[1:], lost)
	}
	if !strings.Contains(said, "its log follows another snapshot") {
		t.Errorf("the load said %q", said)
	}
	// Its first write, a snapshot, is numbered past the log it did not
	// replay: killed before the log restarts, it leaves that log beside it.
	want := append(slices.Clone(ids[1:]), sendTo(t, again, "dev-0", "after the old gateway"))
	if err := os.WriteFile(path+logSuffix, stale, 0o600); err != nil {
		t.Fatal(err)
	}
	if st, _, records, err := readState(path); err != nil || records != 0 || !slices.Equal(queuedIDs(st.Devices)["dev-0"], want) {
		t.Errorf("the log beside the next gateway's snapshot (%v): %d records replayed, %q, want %q", err, records, queuedIDs(st.Devices)["dev-0"], want)
	}
}

// A state that does not read starts with a new key and no devices, and
// the log beside it goes: its records are not the new key's, and the
// writes numbered from 1 again must not find them beside their snapshot.
func TestNewKeyRemovesTheLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	stateWith(t, path, 1, 0)
	writeLog(t, path, "", `{"seq":2,"write":9,"devices":{"dev-0":{"secret":"fedcba9876543210"}}}`)
	for _, p := range []string{path, path + statefile.Bak} {
		if err := os.WriteFile(p, []byte(`{"key":`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.devices) != 0 {
		t.Errorf("%d devices with the new key", len(g.devices))
	}
	if _, err := os.Lstat(path + logSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the log of the state it replaced is still there (%v)", err)
	}
}

// A copy of the state made while the gateway runs (a backup: a tar of its
// directory, a copy to another site) reads the file, its copy and its log
// one after another, in any order, and a snapshot may come between any
// two. Restored, it is the newest state the copied files hold: the later
// snapshot, and the records of the log numbered past it, also those of a
// log whose snapshot is not in the copy; never an older record over a
// later snapshot (an acknowledged message would come back). A record cut
// short still ends the replay, and a gateway started on the copy numbers
// its writes past the log's.
func TestCopiedWhileRunning(t *testing.T) {
	files := []string{"", statefile.Bak, logSuffix}
	for mask := range 1 << len(files) {
		var before, after []string
		for i, sfx := range files {
			if mask&(1<<i) != 0 {
				before = append(before, sfx)
			} else {
				after = append(after, sfx)
			}
		}
		t.Run(fmt.Sprintf("%q copied before the snapshot", before), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			g := gatewayWith(t, path, 3, 0)
			p0 := sendTo(t, g, "dev-0", "in the first snapshot")
			p1 := sendTo(t, g, "dev-1", "in a record, acknowledged later")
			to := filepath.Join(t.TempDir(), "state.json")
			copyFiles(t, path, to, before...)
			g.wmu.Lock()
			g.out.limit = 0
			g.wmu.Unlock()
			if rec := do(t, g.ack, map[string]string{"device": "dev-1", "secret": "0123456789abcdef", "id": p1}); rec.Code != http.StatusOK {
				t.Fatalf("ack: %d %s", rec.Code, rec.Body)
			}
			g.wmu.Lock()
			g.wmu.Unlock()
			if raw, _ := os.ReadFile(path + logSuffix); bytes.IndexByte(raw, '\n') != len(raw)-1 {
				t.Fatalf("no snapshot after the ack: the log is %q", raw)
			}
			p2 := sendTo(t, g, "dev-2", "in the later log")
			p3 := sendTo(t, g, "dev-0", "the last")
			copyFiles(t, path, to, after...)

			want := map[string][]string{"dev-0": {p0, p3}, "dev-2": {p2}}
			switch {
			case len(after) == 0:
				want = map[string][]string{"dev-0": {p0}, "dev-1": {p1}}
			case slices.Contains(before, logSuffix):
				want = map[string][]string{"dev-0": {p0}}
			}
			st, _, _, err := readState(to)
			if got := queuedIDs(st.Devices); err != nil || !maps.EqualFunc(got, want, slices.Equal) {
				t.Errorf("restored (%v): %q, want %q", err, got, want)
			}

			if slices.Contains(after, logSuffix) {
				_, ends := logEnds(t, to)
				torn := copyState(t, to, ends[len(ends)-1]-1)
				var st savedState
				said := logged(func() { st, _, _, err = readState(torn) })
				want := map[string][]string{"dev-0": {p0}, "dev-2": {p2}}
				if got := queuedIDs(st.Devices); err != nil || !maps.EqualFunc(got, want, slices.Equal) || !strings.Contains(said, "the last record of its log is cut short") {
					t.Errorf("restored with its last record cut short (%v): %q, want %q; the load said %q", err, got, want, said)
				}
			}

			stale, err := os.ReadFile(to + logSuffix)
			if err != nil {
				t.Fatal(err)
			}
			again, err := New(to, "", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			want["dev-2"] = append(want["dev-2"], sendTo(t, again, "dev-2", "after the restore"))
			if err := os.WriteFile(to+logSuffix, stale, 0o600); err != nil {
				t.Fatal(err)
			}
			st, _, records, err := readState(to)
			if got := queuedIDs(st.Devices); err != nil || records != 0 || !maps.EqualFunc(got, want, slices.Equal) {
				t.Errorf("the copied log beside the snapshot of a gateway started on the copy (%v): %d records replayed, %q, want %q", err, records, got, want)
			}
		})
	}
}

// A state put back by hand from a backup, the file alone or with its
// copy, is what the gateway reads: neither the copy nor the log left from
// now go over it, as a later snapshot's do beside a copy of the files made
// while the gateway ran (TestCopiedWhileRunning). Only the snapshot right
// before the one left beside it, which such a copy may hold, cannot be
// told from one: the later state is read.
func TestPutBackByHand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	g := gatewayWith(t, path, 3, 0)
	snapshotted := func(dev, title string) string {
		t.Helper()
		g.wmu.Lock()
		g.out.limit = 0
		g.wmu.Unlock()
		id := sendTo(t, g, dev, title)
		g.wmu.Lock()
		g.wmu.Unlock()
		return id
	}
	p0 := sendTo(t, g, "dev-0", "in the first snapshot")
	p1 := sendTo(t, g, "dev-1", "in its log")
	backup := copyState(t, path, -1)
	p2 := snapshotted("dev-2", "after the backup")
	before := copyState(t, path, -1)
	p3 := snapshotted("dev-0", "in the live snapshot")
	p4 := sendTo(t, g, "dev-2", "in the live log")
	live := map[string][]string{"dev-0": {p0, p3}, "dev-1": {p1}, "dev-2": {p2, p4}}

	for _, c := range []struct {
		what, from string
		sfxs       []string
		want       map[string][]string
		said       string
	}{
		{"the file", backup, []string{""}, map[string][]string{"dev-0": {p0}}, "put back by hand"},
		{"the file and its copy", backup, []string{"", statefile.Bak}, map[string][]string{"dev-0": {p0}}, "put back by hand"},
		{"the file, its copy and its log", backup, []string{"", statefile.Bak, logSuffix}, map[string][]string{"dev-0": {p0}, "dev-1": {p1}}, ""},
		{"the snapshot right before the live one", before, []string{""}, live, ""},
	} {
		to := copyState(t, path, -1)
		copyFiles(t, c.from, to, c.sfxs...)
		var st savedState
		var err error
		said := logged(func() { st, _, _, err = readState(to) })
		if got := queuedIDs(st.Devices); err != nil || !maps.EqualFunc(got, c.want, slices.Equal) || !strings.Contains(said, c.said) {
			t.Errorf("%s put back (%v): %q, want %q; the load said %q", c.what, err, got, c.want, said)
		}
	}
}

// A gateway numbers its first write past every number on the disk, its
// state's copy's too. Put back by hand, the file may be numbered before
// the copy left beside it; a gateway killed between writing its next
// snapshot and that snapshot's copy must not leave the old copy numbered
// as the snapshot right after the file, read in its place.
func TestNextWritePastTheCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	g := gatewayWith(t, path, 1, 0)
	p0 := sendTo(t, g, "dev-0", "in the file put back")
	backup, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Fold(); err != nil {
		t.Fatal(err)
	}
	sendTo(t, g, "dev-0", "undone by putting the file back")
	kept, err := os.ReadFile(path + statefile.Bak)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, backup, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := New(path, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{p0, sendTo(t, again, "dev-0", "after the file was put back")}
	if err := os.WriteFile(path+statefile.Bak, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	if st, _, _, err := readState(path); err != nil || !slices.Equal(queuedIDs(st.Devices)["dev-0"], want) {
		t.Errorf("the gateway's snapshot beside the copy left from before (%v): %q, want %q", err, queuedIDs(st.Devices)["dev-0"], want)
	}
}

// A log of a format this gateway does not read (a later gateway's, before
// a rollback) is refused: New fails and leaves it and the file as they
// are, rather than start without the changes it holds.
func TestUnknownLogRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	stateWith(t, path, 1, 0)
	writeLog(t, path, "pushgw-log 2 sha256:00", `{"devices":{}}`)
	before, _ := os.ReadFile(path + logSuffix)
	if _, err := New(path, "", time.Minute); !errors.Is(err, errLog) || !strings.Contains(err.Error(), `"pushgw-log 2"`) {
		t.Fatalf("New: %v, want the log refused", err)
	}
	if after, err := os.ReadFile(path + logSuffix); err != nil || !bytes.Equal(after, before) {
		t.Errorf("the log after New: %v", err)
	}
}
