package jsrt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// The cases of kario.cache run on both engines (node_test.go has Node's):
// argv is the program and what goes before the module.

// startCache starts testdata/cache in data with testdata/slowfs preloaded,
// as startDB does.
func (f slowFS) startCache(t *testing.T, argv []string, data, gate string, env ...string) *shell {
	t.Helper()
	args := []string{"LD_PRELOAD=" + f.lib, "SLOWFS_LOG=" + f.log, "SLOWFS_GATE=" + gate}
	args = append(append(append(args, env...), argv...), filepath.Join(appCopy(t, "cache"), "main.js"))
	s := launchIn(t, nil, data, "en", nil, nil, "/usr/bin/env", args...)
	s.hello("", nil)
	s.screenText("cache")
	if got := s.do("setup", ""); got != "ready" {
		t.Fatalf("setup: %q; log:\n%s", got, s.log())
	}
	return s
}

// cacheFiles is what the cache's directory holds besides its index.
func cacheFiles(t *testing.T, data string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(data, CacheDir))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), CacheIndex) {
			out = append(out, e.Name())
		}
	}
	return out
}

// What a put takes (bytes, a buffer, a view, a Blob, a stream in parts, a
// Response) comes back from get as a KarioFile of the same bytes; a file
// got before its entry is replaced or deleted keeps what it read; list
// goes from the entry used last, size is the entries' bytes; and what is
// refused, with nothing left behind.
func TestCache(t *testing.T) { testCache(t, jsrtArgv(t)) }

func testCache(t *testing.T, argv []string) {
	data := t.TempDir()
	s := newSlowFS(t).startCache(t, argv, data, "", CacheLimitEnv+"=2048")
	for _, c := range []struct{ action, want string }{
		{"roundtrip", "bytes ok; buffer ok; view ok; empty ok; blob ok; stream ok; response ok; nobody ok; missing true; " +
			"replaced true; deleted true false true; kept true; list p/1:1,p/2:2; size true 10"},
		{"errors", strings.Join([]string{
			"key: TypeError cache: a key is a string of 1 to 1024 characters, without NUL",
			"empty: TypeError cache: a key is a string of 1 to 1024 characters, without NUL",
			"long: TypeError cache: a key is a string of 1 to 1024 characters, without NUL",
			"nul: TypeError cache: a key is a string of 1 to 1024 characters, without NUL",
			"data: TypeError cache: put takes bytes (a Uint8Array, an ArrayBuffer or a view), a Blob, a ReadableStream of bytes or a Response",
			"prefix: TypeError cache: list takes a prefix of keys (a string, without NUL)",
			"over: RangeError cache: an entry over the app's 2 MB (cache.limit)",
			"chunk: TypeError cache: put: a stream's chunks are bytes (Uint8Array)",
			"failed: TypeError the network went",
			"used: TypeError cache: put: the response's body is read already",
			"left true",
		}, "; ")},
		{"files", "files 64; Error too many files open from replies (at most 64): close() the ones done with; after true"},
	} {
		if got := s.do(c.action, ""); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.action, got, c.want)
		}
	}
	if s.logHas("unhandled") {
		t.Errorf("log:\n%s", s.log())
	}
	if files := cacheFiles(t, data); len(files) != 11 || slices.ContainsFunc(files, func(f string) bool { return strings.HasSuffix(f, ".part") }) {
		t.Errorf("the cache's files %q, want 11 entries' and no part", files)
	}
}

// At the limit (KARIO_JSRT_CACHE_LIMIT_KB here, 256 MB by default) a put
// drops the entries used longest ago, a get counting as a use, until the
// entries fit; the order outlasts the process; an entry larger than the
// limit is refused and drops nothing.
func TestCacheEvicts(t *testing.T) { testCacheEvicts(t, jsrtArgv(t)) }

func testCacheEvicts(t *testing.T, argv []string) {
	fs, data := newSlowFS(t), t.TempDir()
	env := CacheLimitEnv + "=64"
	s := fs.startCache(t, argv, data, "", env)
	for _, c := range []struct{ action, value, want string }{
		{"fill", "20 a b c", "filled; c:20480,b:20480,a:20480"},
		{"touch", "a", "touched a true"},
		{"fill", "20 d", "filled; d:20480,a:20480,c:20480"},
		{"overflow", "", "overflow RangeError cache: an entry over the app's 64 KB (cache.limit); true"},
		{"list", "", "list d:20480,a:20480,c:20480; size 61440"},
	} {
		if got := s.do(c.action, c.value); got != c.want {
			t.Fatalf("%s %s:\n got %q\nwant %q", c.action, c.value, got, c.want)
		}
	}
	s.conn.Close()
	s.ended()
	again := fs.startCache(t, argv, data, "", env)
	for _, c := range []struct{ action, value, want string }{
		{"list", "", "list d:20480,a:20480,c:20480; size 61440"},
		{"touch", "c", "touched c true"},
		{"fill", "20 e", "filled; e:20480,c:20480,d:20480"},
		{"fill", "60 f", "filled; f:61440"},
		{"check", "", "check ok"},
	} {
		if got := again.do(c.action, c.value); got != c.want {
			t.Fatalf("after the restart, %s %s:\n got %q\nwant %q", c.action, c.value, got, c.want)
		}
	}
	if files := cacheFiles(t, data); len(files) != 1 {
		t.Fatalf("the cache's files %q, want f's alone", files)
	}
}

// The cache's work runs on kario.db's thread: while a put's fsync waits
// (slow flash), the action that made it returns at once, the ping's pong
// comes and a timer fires on time; the put resolves once the fsync is done,
// and no fsync is made on the app's thread. The state handed over on
// "background" waits for the put under way; after SIGKILL then, the entry
// is there.
func TestCacheSlowDisk(t *testing.T) { testCacheSlowDisk(t, jsrtArgv(t)) }

func testCacheSlowDisk(t *testing.T, argv []string) {
	fs, data := newSlowFS(t), t.TempDir()
	gate := filepath.Join(t.TempDir(), "gate")
	s := fs.startCache(t, argv, data, gate)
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
		t.Fatalf("got %v after %v (the put's fsync is held)", got, took)
	}
	late := s.do("timer", "y")
	if n, err := strconv.Atoi(strings.TrimPrefix(late, "late ")); err != nil || n > 500 {
		t.Fatalf("toast %q: the timer came that many ms late (the put's fsync is held)", late)
	}
	s.send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateBackground})
	s.none(ui.MsgState, time.Second, "while the put's fsync is held")
	// Both puts end while the app's thread is busy, so it settles them
	// together and may send the state they held before the put's toast.
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "busy", Value: "300"})
	time.Sleep(50 * time.Millisecond)
	letGo(t, gate)
	m, st := "", ""
	deadline := time.After(15 * time.Second)
	for m == "" || st == "" {
		select {
		case msg, ok := <-s.msgs:
			if !ok {
				t.Fatalf("the app exited; log:\n%s", s.log())
			}
			switch msg.T {
			case ui.MsgToast:
				m = msg.Text
			case ui.MsgState:
				st = string(msg.Data)
			}
		case <-deadline:
			t.Fatalf("toast %q, state %q after the fsync was let go; log:\n%s", m, st, s.log())
		}
	}
	after, err := strconv.Atoi(strings.TrimPrefix(m, "put x after "))
	if err != nil || after < 1000 {
		t.Fatalf("toast %q, want the put after the fsync held over a second", m)
	}
	if st != `{"last":"saved"}` {
		t.Fatalf("state %s", st)
	}
	_ = s.cmd.Process.Kill()
	s.ended()
	calls := fs.calls()
	if len(calls) == 0 {
		t.Fatal("no fsync")
	}
	for _, c := range calls {
		if !strings.HasPrefix(c, "worker ") {
			t.Fatalf("an fsync or rename on the app's thread: %q", calls)
		}
	}
	again := fs.startCache(t, argv, data, "")
	if got := again.do("list", ""); got != "list y:1024,x:65536; size 66560" {
		t.Fatalf("after the kill: %q", got)
	}
}

var putN = regexp.MustCompile(`^put (\d+)$`)

// A process killed (SIGKILL) while it puts leaves no part of an entry:
// one put after another, killed at some moment or while a put's fsync is
// held, and a streamed put killed with its first part written. Every put
// it said was done is there, whole, and the next process deletes the
// parts left.
func TestCacheKilled(t *testing.T) { testCacheKilled(t, jsrtArgv(t)) }

func testCacheKilled(t *testing.T, argv []string) {
	fs, data := newSlowFS(t), t.TempDir()
	gate := filepath.Join(t.TempDir(), "gate")
	start := 1
	for round := 0; round < 4; round++ {
		held := round%2 == 1
		s := fs.startCache(t, argv, data, gate)
		s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "series", Value: strconv.Itoa(start)})
		acked := 0
		for acked < start+2 {
			m := putN.FindStringSubmatch(s.toast())
			if m == nil {
				t.Fatalf("log:\n%s", s.log())
			}
			acked, _ = strconv.Atoi(m[1])
		}
		if held {
			hold(t, gate)
			time.Sleep(200 * time.Millisecond)
		} else {
			time.Sleep(time.Duration(rand.Intn(30)) * time.Millisecond)
		}
		for _, m := range s.toasts() {
			if p := putN.FindStringSubmatch(m); p != nil {
				acked, _ = strconv.Atoi(p[1])
			}
		}
		_ = s.cmd.Process.Kill()
		s.ended()
		if held {
			letGo(t, gate)
		}
		again := fs.startCache(t, argv, data, "")
		if got := again.do("check", ""); got != "check ok" {
			t.Fatalf("round %d (held %v): %q", round, held, got)
		}
		list := again.do("list", "")
		max := 0
		for n := 1; strings.Contains(list, fmt.Sprintf("s%d:8192", n)); n++ {
			max = n
		}
		if max < acked || strings.Count(list, ":") != max {
			t.Fatalf("round %d (held %v): %q, last said put %d", round, held, list, acked)
		}
		t.Logf("round %d (held %v): said put %d, found %d", round, held, acked, max)
		if files := cacheFiles(t, data); len(files) != max {
			t.Fatalf("round %d: the cache's files %q, want %d entries'", round, files, max)
		}
		again.conn.Close()
		again.ended()
		start = max + 1
	}
	s := fs.startCache(t, argv, data, "")
	s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "stall", Value: "big"})
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		part := slices.IndexFunc(cacheFiles(t, data), func(f string) bool {
			st, err := os.Stat(filepath.Join(data, CacheDir, f))
			return strings.HasSuffix(f, ".part") && err == nil && st.Size() == 300<<10
		})
		if part >= 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no part of 300 KB: %q; log:\n%s", cacheFiles(t, data), s.log())
		}
	}
	_ = s.cmd.Process.Kill()
	s.ended()
	again := fs.startCache(t, argv, data, "")
	if got := again.do("touch", "big"); got != "touched big false" {
		t.Fatalf("after the kill: %q", got)
	}
	if files := cacheFiles(t, data); len(files) != start-1 {
		t.Fatalf("the cache's files %q, want %d entries' and no part", files, start-1)
	}
}

// A cached file goes with a call (call's { files }: image.put's picture) as
// a descriptor of the system's own, attached to the request, which counts
// it ("fds"): the entry's bytes, read-only, the app's KarioFile reading on
// where it was and staying open. A file sent counts as one of the 64 open
// while the app holds it, and no more. What a call's options are refused
// for is thrown before anything goes; no files send none; and the app's
// descriptors come back, but for the one the runtime keeps of each picture
// put for a new Shell (imageresync_test.go).
func TestCacheSend(t *testing.T) { testCacheSend(t, jsrtArgv(t)) }

func testCacheSend(t *testing.T, argv []string) {
	s := newSlowFS(t).startCache(t, argv, t.TempDir(), "")
	// The cache's index (and under Node.js kario.db's worker) opens with
	// the first put.
	if got := s.do("fill", "1 w"); got != "filled; w:1024" {
		t.Fatalf("fill: %q", got)
	}
	base := s.openFDs()
	// request waits for the action's request, answers it with data and
	// returns the files that came with it.
	request := func(action, cap, data string) (ui.Msg, []*os.File) {
		t.Helper()
		s.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: action})
		req := s.expect(ui.MsgReq)
		files := s.filesOf(req.Req)
		if req.Cap != cap {
			t.Fatalf("%s: request %+v", action, req)
		}
		s.send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: json.RawMessage(data)})
		return req, files
	}

	req, files := request("send", "image.put", `{"id":"pic","w":2,"h":1,"mime":"image/png"}`)
	if string(req.Args) != `{"id":"pic"}` || req.FDs != 1 || len(files) != 1 {
		t.Fatalf("request %+v with %d files", req, len(files))
	}
	got, err := io.ReadAll(io.NewSectionReader(files[0], 0, 1<<20))
	want := make([]byte, 3000)
	for i := range want {
		want[i] = byte(i*31 + 5)
	}
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("the file sent holds %d bytes (%v), want the entry's 3000", len(got), err)
	}
	if flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, files[0].Fd(), syscall.F_GETFL, 0); errno != 0 || flags&syscall.O_ACCMODE != syscall.O_RDONLY {
		t.Errorf("the file sent has the flags %#o (%v), want read-only", flags, errno)
	}
	files[0].Close()
	if got := s.toast(); got != "sent pic 2x1; open true; read on true" {
		t.Errorf("send: %q; log:\n%s", got, s.log())
	}

	req, files = request("sendbad", "image.drop", `{"dropped":true}`)
	if req.FDs != 0 || len(files) != 0 {
		t.Errorf("no files sent %+v with %d files", req, len(files))
	}
	notFiles := "TypeError call: files are an array of KarioFile objects"
	if got, want := s.toast(), strings.Join([]string{
		"options: TypeError call: the options are an object ({ files })",
		"array: " + notFiles,
		"object: " + notFiles,
		"nine: TypeError call: at most 8 files go with a call",
		"keepalive: " + notFiles,
		"getter: TypeError call: a file to send is closed",
		"none true",
	}, "; "); got != want {
		t.Errorf("sendbad:\n got %q\nwant %q", got, want)
	}

	req, files = request("sendlimit", "image.put", `{"id":"f","w":1,"h":1,"mime":"image/png"}`)
	if req.FDs != 1 || len(files) != 1 {
		t.Fatalf("request %+v with %d files", req, len(files))
	}
	files[0].Close()
	if got := s.toast(); got != "limit 64; sent f; Error too many files open from replies (at most 64): close() the ones done with" {
		t.Errorf("sendlimit: %q", got)
	}
	s.fdsBack(base + 2)
	if l := s.log(); strings.Contains(l, "unhandled") {
		t.Errorf("log:\n%s", l)
	}
}

// Without a data directory there is no cache: each call says so.
func TestCacheNoDataDir(t *testing.T) { testCacheNoDataDir(t, jsrtArgv(t)) }

func testCacheNoDataDir(t *testing.T, argv []string) {
	s := newSlowFS(t).startCache(t, argv, "", "")
	if got := s.do("nodata", ""); got != "nodata Error cache: the app has no data directory; limit 268435456" {
		t.Fatalf("%q", got)
	}
}
