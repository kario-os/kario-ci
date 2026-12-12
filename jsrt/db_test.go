package jsrt

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// The cases of kario.db run on both engines (node_test.go has Node's):
// argv is the program and what goes before the module.

// startDB starts testdata/db in data with testdata/slowfs preloaded: each
// fsync waits while the file gate exists (hold, letGo). env is more of the
// app's environment (KEY=value).
func (f slowFS) startDB(t *testing.T, argv []string, data, gate string, env ...string) *shell {
	t.Helper()
	args := []string{"LD_PRELOAD=" + f.lib, "SLOWFS_LOG=" + f.log, "SLOWFS_GATE=" + gate}
	args = append(append(append(args, env...), argv...), filepath.Join(appCopy(t, "db"), "main.js"))
	s := launchIn(t, nil, data, "en", nil, nil, "/usr/bin/env", args...)
	s.hello("", nil)
	s.screenText("db")
	return s
}

func hold(t *testing.T, gate string) {
	t.Helper()
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func letGo(t *testing.T, gate string) {
	t.Helper()
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
}

// do sends the action and returns the app's next toast.
func (s *shell) do(action, value string) string {
	s.t.Helper()
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: action, Value: value})
	return s.toast()
}

// toast is the app's next toast. An action may commit several times, each
// an fsync, which a busy disk makes slow: it waits longer than expect.
func (s *shell) toast() string {
	s.t.Helper()
	timeout := time.After(15 * time.Second)
	for {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				s.t.Fatalf("app exited waiting for a toast; log:\n%s", s.log())
			}
			if m.T == ui.MsgToast {
				return m.Text
			}
		case <-timeout:
			s.t.Fatalf("no toast; log:\n%s", s.log())
		}
	}
}

// none fails the test when a message of type typ comes within d.
func (s *shell) none(typ string, d time.Duration, why string) {
	s.t.Helper()
	end := time.After(d)
	for {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				s.t.Fatalf("the app exited %s; log:\n%s", why, s.log())
			}
			if m.T == typ {
				s.t.Fatalf("%s %s: %+v", typ, why, m)
			}
		case <-end:
			return
		}
	}
}

func (s *shell) setUp() {
	s.t.Helper()
	if got := s.do("setup", ""); got != "ready" {
		s.t.Fatalf("setup: %q; log:\n%s", got, s.log())
	}
}

// What an app does with its database: statements, prepared or not,
// transactions that commit or roll back, a call outside a transaction
// waiting for it to end, SQLite's values both ways, and the errors: SQL
// that is wrong or is two statements, values SQLite does not take, a
// finalized statement, and what no app may do (another file, or the
// limit or the journal changed).
func TestDB(t *testing.T) { testDB(t, jsrtArgv(t)) }

func testDB(t *testing.T, argv []string) {
	s := newSlowFS(t).startDB(t, argv, t.TempDir(), "")
	s.setUp()
	for _, c := range []struct{ action, value, want string }{
		{"insert", "a", "inserted 1 1"},
		{"insert", "b", "inserted 2 1"},
		{"tx", "ok", "tx committed 5, count 5"},
		{"tx", "fail", "tx rolled back (given up), count 5"},
		{"held", "", "held tx,outside 2; db: the transaction is over"},
		{"bodies", "", "bodies a,b,ok1,ok2,ok3,h1,h2"},
		{"types", "", `types null:null 42:integer 0:integer 1.5:real 9007199254740994:real 9007199254740993n:integer -9007199254740993n:integer "héllo":text 1:integer bytes[1 2 255]:blob bytes[]:blob; proto null; deleted 1`},
		{"errors", "", strings.Join([]string{
			`errors syntax: Error db: near "SELEC": syntax error errcode 1`,
			"unique: Error db: UNIQUE constraint failed: u.x errcode 2067",
			"param: TypeError db: parameter 1 is undefined; SQLite takes null, a number, a bigint, a string, a boolean or bytes",
			"object: TypeError db: parameter 1 is an object; SQLite takes null, a number, a bigint, a string, a boolean or bytes",
			"bigint: RangeError db: parameter 1 is beyond SQLite's 64-bit integers",
			"two: Error db: one statement at a time (exec runs several)",
			"tail: ok",
			"empty: Error db: the SQL holds no statement",
			"many: Error db: column index out of range errcode 25",
			"attach: Error db: not authorized: an app's database keeps its file, journal and limit (no ATTACH, no PRAGMA that changes them) errcode 23",
			"limit: Error db: not authorized: an app's database keeps its file, journal and limit (no ATTACH, no PRAGMA that changes them) errcode 23",
			"journal: Error db: not authorized: an app's database keeps its file, journal and limit (no ATTACH, no PRAGMA that changes them) errcode 23",
			"sync: Error db: not authorized: an app's database keeps its file, journal and limit (no ATTACH, no PRAGMA that changes them) errcode 23",
			"quoted: ok",
			"read: ok",
			"target: TypeError db: run takes SQL text or a statement from prepare",
			"finalized: TypeError db: get: the statement is finalized",
		}, "; ")},
		{"size", "", "size some limit 268435456"},
	} {
		if got := s.do(c.action, c.value); got != c.want {
			t.Errorf("%s %s:\n got %q\nwant %q", c.action, c.value, got, c.want)
		}
	}
	if s.logHas("unhandled") {
		t.Errorf("log:\n%s", s.log())
	}
}

// The database's work runs on a thread of its own: while a commit's fsync
// waits (slow flash), the action that made it returns at once, the ping's
// pong comes and a timer fires on time; the commit resolves once the
// fsync is done, and no fsync is made on the app's thread.
func TestDBSlowDisk(t *testing.T) { testDBSlowDisk(t, jsrtArgv(t)) }

func testDBSlowDisk(t *testing.T, argv []string) {
	fs := newSlowFS(t)
	gate := filepath.Join(t.TempDir(), "gate")
	s := fs.startDB(t, argv, t.TempDir(), gate)
	s.setUp()
	hold(t, gate)
	t0 := time.Now()
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "queue", Value: "x"})
	s.send(ui.Msg{T: ui.MsgPing, Value: "1"})
	var got []string
	for len(got) < 2 {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				t.Fatalf("the app exited; log:\n%s", s.log())
			}
			switch m.T {
			case ui.MsgToast:
				got = append(got, m.Text)
			case ui.MsgPong:
				got = append(got, "pong "+m.Value)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("got %v; log:\n%s", got, s.log())
		}
	}
	if took := time.Since(t0); strings.Join(got, ",") != "queued x,pong 1" || took > 1500*time.Millisecond {
		t.Fatalf("got %v after %v (the commit's fsync is held)", got, took)
	}
	late := s.do("timer", "y")
	if n, err := strconv.Atoi(strings.TrimPrefix(late, "late ")); err != nil || n > 500 {
		t.Fatalf("toast %q: the timer came that many ms late (the commit's fsync is held)", late)
	}
	s.none(ui.MsgToast, time.Second, "while the commit's fsync is held")
	letGo(t, gate)
	m := s.toast()
	after, err := strconv.Atoi(strings.TrimPrefix(m, "committed x after "))
	if err != nil || after < 1000 {
		t.Fatalf("toast %q, want the commit after the fsync held over a second", m)
	}
	if got := s.do("bodies", ""); got != "bodies x,y" {
		t.Fatalf("%q", got)
	}
	calls := fs.calls()
	if len(calls) == 0 {
		t.Fatal("no fsync")
	}
	for _, c := range calls {
		if !strings.HasPrefix(c, "worker ") {
			t.Fatalf("an fsync on the app's thread: %q", calls)
		}
	}
}

// What was committed is on disk before the process acknowledges leaving:
// the state it hands over on "background" (the Shell may end it right
// after; here SIGKILL), its exit when the Shell closes the connection, and
// SIGTERM wait for the commit under way, whose fsync is held meanwhile.
// On "stopping", with the end of the connection right after (as the
// low-memory killer sends them), the state waits for the commit and the
// handler's insert, still goes out after the end, then the process exits.
func TestDBDurable(t *testing.T) { testDBDurable(t, jsrtArgv(t)) }

func testDBDurable(t *testing.T, argv []string) {
	fs := newSlowFS(t)
	for _, c := range []struct {
		name  string
		leave func(s *shell)
	}{
		{"background", func(s *shell) { s.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateBackground}) }},
		{"stopping", func(s *shell) {
			s.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventStopping})
			if err := s.conn.CloseWrite(); err != nil {
				s.t.Fatal(err)
			}
		}},
		{"stop", func(s *shell) { s.conn.Close() }},
		{"SIGTERM", func(s *shell) {
			if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
				s.t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			data, gate := t.TempDir(), filepath.Join(t.TempDir(), "gate")
			s := fs.startDB(t, argv, data, gate)
			s.setUp()
			hold(t, gate)
			if got := s.do("queue", "v1"); got != "queued v1" {
				t.Fatalf("%q", got)
			}
			c.leave(s)
			want := "bodies v1"
			switch c.name {
			case "background":
				s.none(ui.MsgState, 500*time.Millisecond, "before the commit")
				letGo(t, gate)
				if st := s.expect(ui.MsgState); string(st.Data) != `{"last":"v1"}` {
					t.Fatalf("state %s", st.Data)
				}
				_ = s.cmd.Process.Kill()
				s.ended()
			case "stopping":
				want = "bodies v1,stopped"
				s.none(ui.MsgState, 500*time.Millisecond, "before the commit")
				letGo(t, gate)
				if st := s.expect(ui.MsgState); string(st.Data) != `{"last":"stopped"}` {
					t.Fatalf("state %s", st.Data)
				}
				if ws := s.ended(); ws != 0 {
					t.Fatalf("ended %v; log:\n%s", ws, s.log())
				}
			default:
				select {
				case <-s.gone:
					t.Fatalf("ended before the commit; log:\n%s", s.log())
				case <-time.After(500 * time.Millisecond):
				}
				letGo(t, gate)
				if ws := s.ended(); ws != 0 {
					t.Fatalf("ended %v; log:\n%s", ws, s.log())
				}
			}
			again := fs.startDB(t, argv, data, "")
			if got := again.do("bodies", ""); got != want {
				t.Fatalf("after the restart: %q", got)
			}
		})
	}
}

var checked = regexp.MustCompile(`^check ok batches (\d+) max (\d+) partial \[\]$`)

// A process killed (SIGKILL) while it writes leaves the database whole at
// its last commit: every transaction it said was committed is there, none
// in part. The app commits one transaction of 100 rows after another;
// the kill comes at some moment, or while a commit's fsync is held (the
// commit may then be there, being written already, but whole).
func TestDBKilled(t *testing.T) { testDBKilled(t, jsrtArgv(t)) }

func testDBKilled(t *testing.T, argv []string) {
	fs := newSlowFS(t)
	data, gate := t.TempDir(), filepath.Join(t.TempDir(), "gate")
	start := 1
	for round := 0; round < 6; round++ {
		held := round%2 == 1
		s := fs.startDB(t, argv, data, gate)
		s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "batches", Value: strconv.Itoa(start)})
		acked := 0
		for acked < start+2 {
			m := s.toast()
			if _, err := fmt.Sscanf(m, "committed %d", &acked); err != nil {
				t.Fatalf("toast %q; log:\n%s", m, s.log())
			}
		}
		if held {
			hold(t, gate)
			time.Sleep(200 * time.Millisecond)
		} else {
			time.Sleep(time.Duration(rand.Intn(30)) * time.Millisecond)
		}
		for _, m := range s.toasts() {
			if _, err := fmt.Sscanf(m, "committed %d", &acked); err != nil {
				t.Fatalf("toast %q", m)
			}
		}
		_ = s.cmd.Process.Kill()
		s.ended()
		if held {
			letGo(t, gate)
		}
		again := fs.startDB(t, argv, data, "")
		got := again.do("check", "")
		m := checked.FindStringSubmatch(got)
		if m == nil {
			t.Fatalf("round %d (held %v): %q, last said committed %d", round, held, got, acked)
		}
		n, _ := strconv.Atoi(m[1])
		max, _ := strconv.Atoi(m[2])
		if n != max || max < acked {
			t.Fatalf("round %d (held %v): %q, last said committed %d", round, held, got, acked)
		}
		t.Logf("round %d (held %v): said committed %d, found %d", round, held, acked, max)
		again.conn.Close()
		again.ended()
		start = max + 1
	}
}

// toasts is the toasts received so far, without waiting for more.
func (s *shell) toasts() []string {
	var out []string
	for {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				return out
			}
			if m.T == ui.MsgToast {
				out = append(out, m.Text)
			}
		default:
			return out
		}
	}
}

var filled = regexp.MustCompile(`^fill (\d+) rows; RangeError db: over the app's 256 KB \(db\.limit\) errcode 13; size within 262144; after a delete inserted$`)

// The database holds at most the app's limit (KARIO_JSRT_DB_LIMIT_KB here,
// 256 MB by default): the insert past it fails with a RangeError saying
// so, the database stays within it, and room made by a delete is used
// again.
func TestDBLimit(t *testing.T) { testDBLimit(t, jsrtArgv(t)) }

func testDBLimit(t *testing.T, argv []string) {
	s := newSlowFS(t).startDB(t, argv, t.TempDir(), "", DBLimitEnv+"=256")
	got := s.do("fill", "")
	m := filled.FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("%q; log:\n%s", got, s.log())
	}
	if n, _ := strconv.Atoi(m[1]); n < 4 || n > 16 {
		t.Fatalf("%d rows of 16 KB in 256 KB", n)
	}
	if got := s.do("size", ""); got != "size some limit 262144" {
		t.Fatalf("%q", got)
	}
}

// Without a data directory there is no database: each call says so.
func TestDBNoDataDir(t *testing.T) { testDBNoDataDir(t, jsrtArgv(t)) }

func testDBNoDataDir(t *testing.T, argv []string) {
	s := newSlowFS(t).startDB(t, argv, "", "")
	if got := s.do("nodata", ""); got != "nodata Error db: the app has no data directory" {
		t.Fatalf("%q", got)
	}
}
