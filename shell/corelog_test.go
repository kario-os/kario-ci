package shell

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
)

// What a failed test shows of its Shell's log (testLog): the last
// coreLogLines lines, each cut at coreLogLine bytes (an app's message
// may be logged whole).
const (
	coreLogLines = 200
	coreLogLine  = 1 << 10
)

// testLog is a test's Shell's log (Config.Log): kept in memory and shown
// with t.Log when the test fails, never when it passes. Made before the
// Shell, its cleanup runs after the Shell's (runLoop's, Shutdown).
func testLog(t testing.TB) io.Writer {
	l := &tailLog{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(l.String())
		}
	})
	return l
}

// tailLog keeps the last coreLogLines lines written to it.
type tailLog struct {
	mu    sync.Mutex
	lines [coreLogLines]string
	n     int    // lines ended
	part  []byte // the line not ended yet, cut
	size  int    // its length
}

func (l *tailLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for rest := p; len(rest) > 0; {
		i := bytes.IndexByte(rest, '\n')
		end := i
		if i < 0 {
			end = len(rest)
		}
		l.part = append(l.part, rest[:min(end, coreLogLine-len(l.part))]...)
		l.size += end
		if i < 0 {
			break
		}
		line := string(l.part)
		if l.size > len(l.part) {
			line += fmt.Sprintf(" [%d bytes]", l.size)
		}
		l.lines[l.n%coreLogLines] = line
		l.n++
		l.part, l.size, rest = l.part[:0], 0, rest[i+1:]
	}
	return len(p), nil
}

func (l *tailLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := min(l.n, coreLogLines)
	var b strings.Builder
	fmt.Fprintf(&b, "the Shell's log, its last %d lines of %d:", kept, l.n)
	for i := l.n - kept; i < l.n; i++ {
		b.WriteString("\n" + l.lines[i%coreLogLines])
	}
	if len(l.part) > 0 {
		b.WriteString("\n" + string(l.part))
	}
	return b.String()
}

// A line written in pieces is kept as one; a long one is cut, with its
// length.
func TestTailLogLines(t *testing.T) {
	l := &tailLog{}
	for _, s := range []string{"one ", "line\nlong", strings.Repeat("x", coreLogLine), strings.Repeat("y", coreLogLine) + "\nlast"} {
		_, _ = io.WriteString(l, s)
	}
	long := "long" + strings.Repeat("x", coreLogLine-4) + fmt.Sprintf(" [%d bytes]", 2*coreLogLine+4)
	if got, want := l.String(), "the Shell's log, its last 2 lines of 2:\none line\n"+long+"\nlast"; got != want {
		t.Errorf("kept %q, want %q", got, want)
	}
}

// coreLogFailEnv has TestAFailedTestShowsItsShellsLog's child fail.
const coreLogFailEnv = "KARIO_TEST_CORE_LOG_FAIL"

// A test that fails shows the end of its Shell's log, the Shell's own
// lines with it; one that passes shows none of it. The child, run alone,
// logs twice coreLogLines lines on loopCore's Shell, then a line of the
// Shell's own, and fails or passes.
func TestAFailedTestShowsItsShellsLog(t *testing.T) {
	if os.Getenv(aloneEnv) == t.Name() {
		c := loopCore(t, t.TempDir())
		_ = c.onLoop(func() error {
			for i := range 2 * coreLogLines {
				c.log.Printf("line %d of the test", i)
			}
			c.setForeground(c.appByID("com.test.sys"))
			return nil
		})
		if os.Getenv(coreLogFailEnv) != "" {
			t.Error("failing on purpose")
		}
		return
	}
	t.Parallel()
	aloneSlots <- struct{}{}
	defer func() { <-aloneSlots }()
	last := fmt.Sprintf("line %d of the test", 2*coreLogLines-1)
	failed := runChild(t, nil, aloneEnv+"="+t.Name(), coreLogFailEnv+"=1")
	out := string(failed.out)
	if failed.err == nil || !strings.Contains(out, "failing on purpose") {
		t.Fatalf("the child did not fail (%v):\n%s", failed.err, out)
	}
	for _, want := range []string{fmt.Sprintf("its last %d lines of", coreLogLines), last, "foreground: com.test.sys"} {
		if !strings.Contains(out, want) {
			t.Errorf("a failed test's output lacks %q", want)
		}
	}
	// coreLogLines lines and more came after it.
	if gone := fmt.Sprintf("line %d of the test", coreLogLines-1); strings.Contains(out, gone) {
		t.Errorf("a failed test's output has %q: more than the last %d lines", gone, coreLogLines)
	}
	if t.Failed() {
		t.Logf("the failed child's output:\n%s", out)
	}

	passed := runChild(t, nil, aloneEnv+"="+t.Name())
	if passed.err != nil {
		t.Fatalf("the child failed: %v\n%s", passed.err, passed.out)
	}
	if out := string(passed.out); strings.Contains(out, last) || strings.Contains(out, "the Shell's log") {
		t.Errorf("a passed test's output shows its Shell's log:\n%s", out)
	}
}
