package rpcfuzz

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeT struct {
	mu     sync.Mutex
	failed []string
}

func (*fakeT) Helper() {}

func (f *fakeT) Errorf(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, fmt.Sprintf(format, args...))
}

func (f *fakeT) Fatalf(format string, args ...any) {
	f.Errorf(format, args...)
	runtime.Goexit()
}

var sink []byte

// Run passes a service that answers everything at once, or once Cancel
// ends what it waits on, and fails one that does not, answers an error
// without a message or a result it cannot send, allocates far more than
// the requests ask, or leaves a goroutine running.
func TestRun(t *testing.T) {
	answerWait = 300 * time.Millisecond
	defer func() { answerWait = Answer }()
	methods := []string{"ok", "wait", "stuck", "empty", "nan", "big", "leak"}
	for _, c := range []struct{ input, fail string }{
		{"\x00\n\x01\n{\"id\":1,\"method\":\"ok\"}\n{not a request\n\n\x00[1,2\n", ""},
		{"\x02\n", "unanswered"},
		{"\x03\n", "without a message"},
		{"\x04\n", "cannot be sent"},
		{"\x05\n", "allocated"},
		{"\x06\n", "goroutines left behind"},
	} {
		var cancel sync.Once
		waiting, stuck, leak := make(chan struct{}), make(chan struct{}), make(chan struct{})
		h := func(method string, _ json.RawMessage) (any, error) {
			switch method {
			case "ok":
				return map[string]bool{"ok": true}, nil
			case "wait":
				<-waiting
				return nil, errors.New("cancelled")
			case "stuck":
				<-stuck
				return 1, nil
			case "empty":
				return nil, errors.New("")
			case "nan":
				return math.NaN(), nil
			case "big":
				sink = make([]byte, 64<<20)
				return len(sink), nil
			case "leak":
				go func() { <-leak }()
				return 1, nil
			}
			return nil, fmt.Errorf("unknown method %q", method)
		}
		f := &fakeT{}
		done := make(chan struct{})
		go func() {
			defer close(done)
			Run(f, Service{Methods: methods, Handler: h, Cancel: func() { cancel.Do(func() { close(waiting) }) }}, []byte(c.input))
		}()
		<-done
		close(stuck)
		close(leak)
		sink = nil
		got := strings.Join(f.failed, "; ")
		if (c.fail == "") != (got == "") || !strings.Contains(got, c.fail) {
			t.Errorf("%q: failures %q, want %q", c.input, got, c.fail)
		}
	}
}

// A goroutine that ends while Run waits for it is not left behind, even
// when the process is held up past the 2 seconds in one nap.
func TestRunHeldUpInANap(t *testing.T) {
	ending := make(chan struct{})
	held := false
	sleep = func(d time.Duration) {
		if !held {
			held = true
			close(ending)
			time.Sleep(2*time.Second + 200*time.Millisecond)
		}
		time.Sleep(d)
	}
	defer func() { sleep = time.Sleep }()
	ok := func(string, json.RawMessage) (any, error) { return 1, nil }
	f := &fakeT{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(f, Service{Methods: []string{"ok"}, Handler: ok, Close: func() { go func() { <-ending }() }}, []byte("\x00\n"))
	}()
	<-done
	if !held {
		t.Fatal("Run did not wait for the goroutine Close left")
	}
	if got := strings.Join(f.failed, "; "); got != "" {
		t.Errorf("failures %.300q, want none", got)
	}
}

// A goroutine that was there before Run and ends while it works does not
// hide one the service leaves behind (TestRunHeldUpInANap failed so under
// the build host's race filler on 2026-12-19 and 12-21).
func TestRunAnOlderGoroutineEnds(t *testing.T) {
	ending := make(chan struct{})
	napped := false
	sleep = func(d time.Duration) {
		if !napped {
			napped = true
			close(ending)
		}
		time.Sleep(d)
	}
	defer func() { sleep = time.Sleep }()
	idle := runtime.NumGoroutine()
	older := make(chan struct{})
	go func() { <-older }()
	ok := func(string, json.RawMessage) (any, error) { return 1, nil }
	closed := func() {
		close(older)
		// Only Run's own goroutine left beside the idle ones: the older
		// one is gone, so a count is back where it was when Run started.
		for end := time.Now().Add(5 * time.Second); runtime.NumGoroutine() > idle+1 && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		go func() { <-ending }()
	}
	f := &fakeT{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(f, Service{Methods: []string{"ok"}, Handler: ok, Close: closed}, []byte("\x00\n"))
	}()
	<-done
	if !napped {
		t.Fatal("Run did not wait for the goroutine Close left while an older one ended")
	}
	if got := strings.Join(f.failed, "; "); got != "" {
		t.Errorf("failures %.300q, want none", got)
	}
}

// What Run reports left behind is only what started after it, each with
// its stack.
func TestRunNamesOnlyWhatItLeft(t *testing.T) {
	before := make(chan struct{})
	defer close(before)
	go wasThere(before)
	left := make(chan struct{})
	defer close(left)
	ok := func(string, json.RawMessage) (any, error) { return 1, nil }
	f := &fakeT{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(f, Service{Methods: []string{"ok"}, Handler: ok, Close: func() { go leftBehind(left) }}, []byte("\x00\n"))
	}()
	<-done
	got := strings.Join(f.failed, "; ")
	if !strings.Contains(got, "1 goroutines left behind") || !strings.Contains(got, "leftBehind") {
		t.Errorf("failures %.600q, want 1 goroutine left behind, leftBehind's stack", got)
	}
	if strings.Contains(got, "wasThere") {
		t.Errorf("failures %.600q name a goroutine that was there before Run", got)
	}
}

// A Named service's line names its method, the params after a space, and
// needs no Methods: a method the service gains changes no line.
func TestNamed(t *testing.T) {
	var mu sync.Mutex
	var got []string
	h := func(method string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, method+" "+string(params))
		return 1, nil
	}
	input := strings.Join([]string{
		Name("speech.say", map[string]string{"text": "Wi-Fi"}),
		Name("speech.state", nil),
		"speech.say not json",
		`{"id":7,"method":"play"}`,
		"\x00",
	}, "\n")
	f := &fakeT{}
	Run(f, Service{Named: true, Handler: h}, []byte(input))
	slices.Sort(got)
	want := []string{"\x00 ", "play ", `speech.say "not json"`, `speech.say {"text":"Wi-Fi"}`, "speech.state "}
	if !slices.Equal(got, want) || len(f.failed) > 0 {
		t.Errorf("requests %q, failures %q; want %q", got, f.failed, want)
	}
}

// Repeat fails when goroutines pile up over inputs although each input's
// Run saw none left: here a timer one input arms starts a goroutine that
// stays, between that input and the next.
func TestRepeat(t *testing.T) {
	ok := func(string, json.RawMessage) (any, error) { return 1, nil }
	for _, c := range []struct {
		leave bool
		fail  string
	}{{false, ""}, {true, "goroutines left after 2 inputs"}} {
		stuck := make(chan struct{})
		var later []func()
		inner, f := &fakeT{}, &fakeT{}
		run := func(_ string, data []byte) {
			for _, fire := range later {
				go fire()
			}
			later = nil
			done := make(chan struct{})
			go func() {
				defer close(done)
				Run(inner, Service{Methods: []string{"ok"}, Handler: ok, Close: func() {
					if c.leave {
						later = append(later, func() { leftBehind(stuck) })
					}
				}}, data)
			}()
			<-done
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			repeat(f, 2, []string{"\x00\n"}, run)
		}()
		<-done
		close(stuck)
		got := strings.Join(f.failed, "; ")
		if (c.fail == "") != (got == "") || !strings.Contains(got, c.fail) || c.leave && !strings.Contains(got, "leftBehind") {
			t.Errorf("leave %v: failures %.600q, want %q", c.leave, got, c.fail)
		}
		if len(inner.failed) > 0 {
			t.Errorf("leave %v: Run failed %q, want it to see nothing left", c.leave, inner.failed)
		}
	}
}

// The goroutines are read by id from runtime.Stack's text; the runtime's
// own (GOTRACEBACK=system lists them) are not counted.
func TestStacks(t *testing.T) {
	text := "goroutine 7 [running]:\n" +
		"github.com/kario-os/kario/wire/rpcfuzz.Run(...)\n" +
		"\t/src/wire/rpcfuzz/rpcfuzz.go:225 +0x1\n" +
		"\n" +
		"goroutine 2 [force gc (idle)]:\n" +
		"runtime.gopark(...)\n" +
		"\t/go/src/runtime/proc.go:435 +0x1\n" +
		"created by runtime.init.7 in goroutine 1\n" +
		"\t/go/src/runtime/proc.go:337 +0x1\n" +
		"\n" +
		"goroutine 41 [chan receive]:\n" +
		"github.com/kario-os/kario/wire/rpcfuzz.leftBehind(0x1)\n" +
		"\t/src/wire/rpcfuzz/rpcfuzz_test.go:200 +0x1\n" +
		"created by github.com/kario-os/kario/wire/rpcfuzz.TestRun.func1 in goroutine 7\n" +
		"\t/src/wire/rpcfuzz/rpcfuzz_test.go:180 +0x1\n"
	got := stacks([]byte(text))
	if len(got) != 2 || !strings.HasPrefix(got[7], "goroutine 7 [running]") || !strings.Contains(got[41], "leftBehind") {
		t.Errorf("stacks: %q, want goroutines 7 and 41", got)
	}
	if live := goroutines(); len(live) == 0 {
		t.Error("goroutines: none, want this test's at least")
	}
}

func wasThere(c chan struct{}) { <-c }

func leftBehind(c chan struct{}) { <-c }
