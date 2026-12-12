package shell

import (
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/jsrt"
)

// crashesWritten waits for the crash records and the reports as
// reportsWritten does.
func crashesWritten(t *testing.T, c *Core) {
	t.Helper()
	w := &c.crashWrites
	w.flush(raceScale * time.Minute)
	w.mu.Lock()
	writing := w.writing
	w.mu.Unlock()
	if writing {
		t.Fatal("the crash records not written in a minute")
	}
	reportsWritten(t, c)
}

func TestCrashLoop(t *testing.T) {
	dir := t.TempDir()
	c := &Core{cfg: Config{StateDir: dir, RunDir: dir}, log: log.New(io.Discard, "", 0)}
	a := &App{M: &Manifest{ID: "com.example.a", Name: "A"}}
	b := &App{M: &Manifest{ID: "com.example.b", Name: "B"}}
	for i := 0; i < crashLoopCount-1; i++ {
		c.recordCrash(a, "exit status 2")
	}
	c.recordCrash(b, "signal: segmentation fault")
	if c.crashLooping(a) {
		t.Fatal("looping before the third crash")
	}
	c.recordCrash(a, "exit status 2")
	if !c.crashLooping(a) || c.crashLooping(b) {
		t.Fatal("crash loop not told apart")
	}
	c.clockSkew = crashLoopWindow + time.Minute
	if c.crashLooping(a) {
		t.Fatal("old crashes still count")
	}
	// A restart: Shutdown waits for the records to be written.
	crashesWritten(t, c)
	again := &Core{cfg: c.cfg, log: c.log}
	if n := len(again.Crashes()); n != crashLoopCount+1 {
		t.Fatalf("%d records after a restart", n)
	}
	for i := 0; i < maxCrashRecords+5; i++ {
		again.recordCrash(b, "exit status 1")
	}
	if n := len(again.Crashes()); n != maxCrashRecords {
		t.Fatalf("%d records kept", n)
	}
	crashesWritten(t, again)
}

// A crash record does not wait for the disk on the loop: with each write
// of the file taking a second (fsyncs on a busy disk), three crashes in a
// row are listed at once, and the file ends with all three.
func TestCrashRecordsWrittenOffTheLoop(t *testing.T) {
	dir := t.TempDir()
	c := &Core{cfg: Config{StateDir: dir, RunDir: dir}, log: log.New(io.Discard, "", 0)}
	a := &App{M: &Manifest{ID: "com.example.a", Name: "A"}}
	var writes atomic.Int32
	old := writeCrashes
	writeCrashes = func(path string, data []byte, perm fs.FileMode) error {
		writes.Add(1)
		time.Sleep(time.Second)
		return old(path, data, perm)
	}
	t.Cleanup(func() { writeCrashes = old })
	t0 := time.Now()
	for range 3 {
		c.recordCrash(a, "exit status 2")
	}
	if took := time.Since(t0); took > time.Second || len(c.Crashes()) != 3 {
		t.Fatalf("three crashes took the loop %v, %d records listed", took, len(c.Crashes()))
	}
	crashesWritten(t, c)
	again := &Core{cfg: c.cfg, log: c.log}
	if n, w := len(again.Crashes()), writes.Load(); n != 3 || w > 2 {
		t.Fatalf("%d records on the disk after %d writes, want 3 after at most 2", n, w)
	}
}

// A crash of native code keeps kario-jsrt's backtrace whole in the record:
// the one that ends the log and names the signal the app died of (or, as
// the first process of a pid namespace, exited with 128 + its number for),
// not one an earlier run left.
func TestCrashBacktrace(t *testing.T) {
	dir := t.TempDir()
	c := &Core{cfg: Config{StateDir: dir, RunDir: dir}, log: log.New(io.Discard, "", 0)}
	t.Cleanup(func() { crashesWritten(t, c) })
	a := &App{M: &Manifest{ID: "com.example.native", Name: "N"}}
	block := func(sig string, frames int) []string {
		out := []string{"kario-jsrt: crashed in native:probe.crash: " + sig + " at 0x0"}
		for i := 0; i < frames; i++ {
			out = append(out, fmt.Sprintf("kario-jsrt: #%d native:probe +0x%x build-id 5e1d", i, 0x1100+i))
		}
		return append(out, jsrt.BacktraceEnd)
	}
	write := func(lines ...[]string) {
		var all []string
		for _, l := range lines {
			all = append(all, l...)
		}
		if err := os.WriteFile(filepath.Join(dir, a.M.ID+".log"), []byte(strings.Join(all, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	older, newer := block("SIGSEGV", 2), block("SIGSEGV", 30)
	for _, c2 := range []struct {
		name, reason string
		log          [][]string
		want         []string
	}{
		{"the last", "signal: segmentation fault", [][]string{{"run 1"}, older, {"run 2"}, newer}, newer},
		{"core dumped", "signal: segmentation fault (core dumped)", [][]string{newer}, newer},
		{"an earlier run's", "signal: segmentation fault", [][]string{older, {"run 2", "panic: x"}}, nil},
		{"another signal", "signal: aborted", [][]string{newer}, nil},
		{"not a signal", "exit status 1", [][]string{newer}, nil},
		{"aborted", "signal: aborted", [][]string{block("SIGABRT", 3)}, block("SIGABRT", 3)},
		{"aborted as the first process", "exit status 134", [][]string{block("SIGABRT", 3)}, block("SIGABRT", 3)},
		{"another exit status", "exit status 134", [][]string{newer}, nil},
	} {
		write(c2.log...)
		c.recordCrash(a, c2.reason)
		r := c.Crashes()[len(c.Crashes())-1]
		if !slices.Equal(r.Backtrace, c2.want) {
			t.Errorf("%s: %d lines, want %d", c2.name, len(r.Backtrace), len(c2.want))
		}
	}
	if len(newer) <= crashLogLines {
		t.Fatal("the backtrace fits the log's tail: the case tells nothing")
	}
}
