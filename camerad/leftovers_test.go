package camerad_test

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/camerad/cameradtest"
)

// Every test that runs stand-ins, as helpers or as phone-camerad.socket's
// instances, ends them by its end, whether it passed or stopped early
// (t.Fatal, t.SkipNow: its cleanups run, the rest of it does not): none
// runs on into the tests after it, with its goroutines, and nothing of the
// test's is left open for a later test's garbage collection to close.
func TestTestsLeaveNothingRunning(t *testing.T) {
	// The runtime's own descriptors (the poller's) are open after a first List.
	if _, err := camerad.List(cameradtest.Config(t, cameradtest.Options{}), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		test func(*testing.T)
	}{
		{"list", TestList}, {"start", TestStart}, {"refused", TestStartRefused}, {"no hello", TestStartNoHello},
		{"socket list", TestSocketList}, {"socket list fails", TestSocketListFails},
		{"socket list kept", TestSocketListKeepsConnection}, {"refuse kept", TestRefuseKeepsConnection},
		{"socket start", TestSocketStart}, {"socket request", TestSocketRequestAlone},
		{"socket refused", TestSocketRefused}, {"socket no hello", TestSocketNoHello},
	} {
		// No collection between the two counts but the test's own: a file
		// it left to the garbage collector stays open for noneLeft to see.
		gc := debug.SetGCPercent(-1)
		files := openFiles(t)
		t.Run(c.name, c.test)
		noneLeft(t, c.name, files)
		debug.SetGCPercent(gc)
	}

	var h *camerad.Helper
	t.Run("stopped", func(t *testing.T) {
		var err error
		if h, err = camerad.Start(cameradtest.Config(t, cameradtest.Options{}), "back", 60, 80, 15, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		t.SkipNow()
	})
	noneLeft(t, "stopped", nil)
	if h != nil {
		h.Close()
	}
	var hs *camerad.Helper
	t.Run("stopped through the socket", func(t *testing.T) {
		c, _ := cameradtest.Socket(t, cameradtest.Options{})
		var err error
		if hs, err = camerad.Start(c, "back", 60, 80, 15, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		t.SkipNow()
	})
	noneLeft(t, "stopped through the socket", nil)
	if hs != nil {
		hs.Close()
	}
}

// noneLeft fails t when what test ran is still there a moment after it: a
// stand-in, an instance (Serve), a helper's reader, or (files not nil)
// more files open than before it.
func noneLeft(t *testing.T, test string, files []string) {
	t.Helper()
	var left []string
	buf := make([]byte, 1<<20)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		left = nil
		if pids := cameradtest.Running(); len(pids) > 0 {
			left = append(left, fmt.Sprintf("stand-ins %v", pids))
		}
		stacks := string(buf[:runtime.Stack(buf, true)])
		for _, fn := range []string{"camerad.Serve(", "camerad.(*Helper).read("} {
			if n := strings.Count(stacks, fn); n > 0 {
				left = append(left, fmt.Sprintf("%d goroutines in %s)", n, fn))
			}
		}
		if now := openFiles(t); files != nil && len(now) > len(files) {
			left = append(left, fmt.Sprintf("%d files open, %d before: %q", len(now), len(files), now))
		}
		if len(left) == 0 || time.Now().After(deadline) {
			break
		}
	}
	if len(left) > 0 {
		t.Errorf("%s left %s", test, strings.Join(left, "; "))
	}
}
