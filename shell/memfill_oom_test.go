package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// An OOM that looks at the limit only after mem-fill took it off lets go:
// mem-fill puts the limit back on and fills again, memFillTries times at
// most.
func TestMemFillFillsAgainWhenTheOOMLetsGo(t *testing.T) {
	shorten(t, &memKillIn, 300*time.Millisecond)
	for _, tc := range []struct {
		name      string
		lateLooks int
		atLook    []string
		want      []string // in the output, or the error's with err
		err       bool
	}{
		{"once", 1, []string{"max", "34603008"}, []string{"com.test.frozen after 1 MB (memory.events max +0 oom +2 oom_kill +1)", "OOMs that let go first: 1"}, false},
		{"every time", memFillTries, []string{"max", "max", "max"}, []string{"the kernel's OOM killer let go 3 times", "com.test.frozen still runs"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, base := memFillCore(t)
			k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen")}, look: 200 * time.Millisecond, lateLooks: tc.lateLooks}
			k.start()
			var out strings.Builder
			err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen 64")
			got := out.String()
			if tc.err {
				if err == nil {
					t.Fatalf("no error\n%s", got)
				}
				got = err.Error()
			} else if err != nil {
				t.Fatalf("%v\n%s", err, got)
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("no %q in %s", want, got)
				}
			}
			if !slices.Equal(k.atLook, tc.atLook) {
				t.Errorf("memory.max when the OOM killer looked %q, want %q", k.atLook, tc.atLook)
			}
			if got := cgRead(filepath.Join(base, "memory.max")); got != "max" {
				t.Errorf("memory.max afterwards %q, want max", got)
			}
		})
	}
}

// mem-fill reads memory.events after every page and every millisecond
// while the group is at its limit, where an allocation would wait for the
// memory with everything else.
func TestMemFillReadsTheEventsWithoutAllocating(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.events")
	if err := os.WriteFile(path, []byte("low 0\nhigh 0\nmax 12\noom 3\noom_kill 2\noom_group_kill 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	m, buf := &memFillRun{eventsFd: fd}, make([]byte, 1024)
	for _, tc := range []struct {
		ooms, kills     int64
		started, killed bool
	}{{3, 2, false, false}, {2, 2, true, false}, {3, 1, true, true}} {
		var started, killed bool
		if n := testing.AllocsPerRun(20, func() { started, killed = m.oomSince(buf, tc.ooms, tc.kills) }); n != 0 {
			t.Errorf("%v allocations a read", n)
		}
		if started != tc.started || killed != tc.killed {
			t.Errorf("past oom %d and oom_kill %d: started %v, killed %v; want %v, %v", tc.ooms, tc.kills, started, killed, tc.started, tc.killed)
		}
	}
	if got := cgCount([]byte("oom_kill 2\n"), "oom"); got != -1 {
		t.Errorf("oom in a file without it: %d", got)
	}
}
