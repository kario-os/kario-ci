package shell

import (
	"bufio"
	"os"
	"strings"
	"testing"
	"time"
)

// app-log finds a Go app's line by what it logged: the time its log puts
// after the app's prefix is left out. Other lines stay as they are.
func TestAppLogLineWithoutTime(t *testing.T) {
	for _, tc := range []struct{ id, line, want string }{
		{"com.example.chat", "com.example.chat: 2026/12/01 04:35:07 voice message: 1500 ms, peak -8 dBFS", "com.example.chat: voice message: 1500 ms, peak -8 dBFS"},
		{"com.example.keepalive", "com.example.keepalive: keepalive beat 2", "com.example.keepalive: keepalive beat 2"},
		{"com.example.chat", "com.example.chat: 2026/12/01 voice", "com.example.chat: 2026/12/01 voice"},
		{"com.example.chat", "com.other: 2026/12/01 04:35:07 voice", "com.other: 2026/12/01 04:35:07 voice"},
		{"com.example.imgproc", "imgproc bench", "imgproc bench"},
	} {
		if got := untimedLogLine(tc.id, tc.line); got != tc.want {
			t.Errorf("untimedLogLine(%q, %q) = %q, want %q", tc.id, tc.line, got, tc.want)
		}
	}
}

// A wait whose text ends in a number takes the number for its timeout:
// one too small to wait for anything is the text's own (an emergency
// number, a sum), and the wait looks for the words before it for a moment
// only, passing on any of them ("=" is on the calculator's keys) and failing
// on a machine that answers later. The quickest wait meant is 400 ms.
func TestScriptWaitTimeouts(t *testing.T) {
	const least = 300
	scripts := map[string]string{"selftest.script": SelftestScript, "cts.script": CTSScript}
	for _, name := range []string{soakScript, "fdstore.script"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		scripts[name] = string(raw)
	}
	for name, script := range scripts {
		sc := bufio.NewScanner(strings.NewReader(script))
		for n := 1; sc.Scan(); n++ {
			line := strings.TrimSpace(sc.Text())
			cmd, arg, _ := strings.Cut(line, " ")
			if cmd != "wait" && cmd != "wait-re" {
				continue
			}
			if text, ms := lastNum(arg, least); ms < least {
				t.Errorf("%s:%d: %q waits %d ms for %q: give the timeout after the text", name, n, line, ms, text)
			}
		}
	}
}

// A step whose only argument is its timeout waits that long, not its
// default: r113's web selftest gave `painted 30000` 8 s (32 s under QEMU's
// scale) and failed on a page WebKit painted later.
func TestStepTimeoutAlone(t *testing.T) {
	r := &Runner{C: snapCore(t), Out: &strings.Builder{}}
	for _, cmd := range []string{"painted", "vibrated"} {
		t0 := time.Now()
		if err := r.step(cmd, "200"); err == nil {
			t.Fatalf("%s 200 passed with nothing to wait for", cmd)
		}
		if d := time.Since(t0); d > 3*time.Second {
			t.Errorf("%s 200 gave up after %v: it waited its default instead", cmd, d.Round(time.Millisecond))
		}
	}
}
