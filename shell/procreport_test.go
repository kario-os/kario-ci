package shell

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A failed selftest's process report says what a running app did with its
// jobs: its jobs, and the last lines of its own log (r107: the store's
// background update did nothing, and nothing printed said why).
func TestProcReportHasJobsAndLog(t *testing.T) {
	dir := t.TempDir()
	c := &Core{cfg: Config{RunDir: dir}, log: log.New(io.Discard, "", 0)}
	a := &App{M: &Manifest{ID: "com.phone.store"}, running: true, ready: true, proc: &os.Process{Pid: os.Getpid()}, started: time.Now()}
	c.apps = []*App{a}
	c.jobs = []*job{
		{App: a.M.ID, ID: "updates", Runs: 2, Next: c.now().Add(time.Hour), held: "the network is metered"},
		{App: "com.example.other", ID: "sync"},
	}
	var lines []string
	for i := range 10 {
		lines = append(lines, fmt.Sprintf("store line %d", i))
	}
	if err := os.WriteFile(filepath.Join(dir, a.M.ID+".log"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(c.ProcReport(), "\n")
	for _, want := range []string{"com.phone.store pid=", `job updates: runs=2 next=1h0m0s retry=false held="the network is metered"`, "log: store line 4", "log: store line 9"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in the report:\n%s", want, got)
		}
	}
	if strings.Contains(got, "store line 3") || strings.Contains(got, "sync") {
		t.Errorf("more than the app's own jobs and last %d lines:\n%s", procReportLog, got)
	}
}
