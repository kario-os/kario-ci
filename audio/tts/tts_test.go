package tts

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// voice is an engine that takes d for any line and notes what it is told.
type voice struct {
	mu    sync.Mutex
	d     time.Duration
	calls []string
}

func (v *voice) Name() string { return "test" }
func (v *voice) Say(text, lang string) (time.Duration, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls = append(v.calls, lang+":"+text)
	return v.d, nil
}
func (v *voice) Stop() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls = append(v.calls, "stop")
}
func (v *voice) got() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return strings.Join(v.calls, " | ")
}

func texts(st State) string {
	var out []string
	for _, u := range st.Said {
		out = append(out, u.Text)
	}
	return strings.Join(out, " | ")
}

// A line that waits is said once the one before is done; one that
// interrupts cuts it and drops what waits.
func TestQueueAndInterrupt(t *testing.T) {
	v := &voice{d: 300 * time.Millisecond}
	s := New(v)
	_ = s.Say("Settings", "en", true)
	_ = s.Say("toast", "en", false)
	if got := v.got(); got != "en:Settings" {
		t.Fatalf("the second line did not wait: %s", got)
	}
	if !s.State().Speaking {
		t.Fatal("not speaking")
	}
	deadline := time.Now().Add(2 * time.Second)
	for v.got() != "en:Settings | en:toast" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := v.got(); got != "en:Settings | en:toast" {
		t.Fatalf("the waiting line was not said: %s", got)
	}
	_ = s.Say("Bluetooth", "en", true)
	_ = s.Say("later", "en", false)
	_ = s.Say("Wi-Fi", "en", true)
	if got := v.got(); got != "en:Settings | en:toast | stop | en:Bluetooth | stop | en:Wi-Fi" {
		t.Fatalf("interrupts: %s", got)
	}
	for s.State().Speaking && time.Now().Before(deadline.Add(time.Second)) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got := texts(s.State()); got != "Settings | toast | Bluetooth | Wi-Fi" {
		t.Fatalf("said (the line an interrupt dropped is not): %s", got)
	}
	if s.State().Speaking {
		t.Fatal("still speaking")
	}
}

func TestStopEmptyAndLong(t *testing.T) {
	v := &voice{d: time.Hour}
	s := New(v)
	_ = s.Say("  ", "en", true)
	if v.got() != "" {
		t.Fatalf("an empty line was said: %s", v.got())
	}
	_ = s.Say(strings.Repeat("a", MaxRunes+10), "en", true)
	_ = s.Say("next", "en", false)
	s.Stop()
	st := s.State()
	if st.Speaking || len(st.Said) != 1 || len([]rune(st.Said[0].Text)) != MaxRunes || !strings.HasSuffix(st.Said[0].Text, "…") {
		t.Fatalf("%+v", st)
	}
	if !strings.HasSuffix(v.got(), "| stop") {
		t.Fatalf("stop: %s", v.got())
	}
	for i := range kept + 5 {
		_ = s.Say(fmt.Sprint("line ", i), "en", true)
	}
	if st := s.State(); len(st.Said) != kept || st.Said[kept-1].Text != fmt.Sprint("line ", kept+4) {
		t.Fatalf("kept %d, last %q", len(st.Said), st.Said[len(st.Said)-1].Text)
	}
}

// State, a line that interrupts, then Stop each answer at once, and once
// Stop returns no timer of the stopped line is left to fire.
func TestStopDisarms(t *testing.T) {
	s := New(Simulated{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.State()
		_ = s.Say("Call", "en", true)
		s.Stop()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("state, say and stop did not return")
	}
	s.mu.Lock()
	armed := s.timer != nil && s.timer.Stop()
	s.mu.Unlock()
	if armed {
		t.Fatal("Stop left the stopped line's timer armed")
	}
}

// held is a voice whose Say returns only once release is closed: a
// synthesiser that stopped reading its pipe.
type held struct {
	voice
	release chan struct{}
}

func (h *held) Say(text, lang string) (time.Duration, error) {
	d, err := h.voice.Say(text, lang)
	<-h.release
	return d, err
}

// failing is a voice that fails the lines in fail.
type failing struct {
	voice
	fail map[string]bool
}

func (f *failing) Say(text, lang string) (time.Duration, error) {
	d, err := f.voice.Say(text, lang)
	if f.fail[text] {
		return 0, errors.New("no voice for this line")
	}
	return d, err
}

// within fails the test if f has not returned after d.
func within(t *testing.T, what string, d time.Duration, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s: no answer within %s", what, d)
	}
}

// waitFor fails the test if ok is still false after d.
func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(d); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s: not within %s", what, d)
		}
	}
}

// An engine whose Say does not return holds back only its own line:
// speech.state answers meanwhile, the line's request gets ErrStuck after
// the service's wait, every line and stop after it gets ErrStuck at once
// without reaching the engine, and once the engine returns it is stopped
// once and speaks again.
func TestEngineStuck(t *testing.T) {
	h := &held{voice: voice{d: time.Hour}, release: make(chan struct{})}
	s := New(h)
	s.wait = time.Second
	var once sync.Once
	release := func() { once.Do(func() { close(h.release) }) }
	defer release()

	said := make(chan error, 1)
	go func() { said <- s.Say("one", "en", true) }()
	waitFor(t, "the engine gets the line", 2*time.Second, func() bool { return h.got() == "en:one" })
	within(t, "speech.state while the engine holds a line", s.wait/2, func() { _ = s.State() })
	select {
	case err := <-said:
		if !errors.Is(err, ErrStuck) {
			t.Fatalf("the line the engine holds: %v, want %v", err, ErrStuck)
		}
	case <-time.After(s.wait + 2*time.Second):
		t.Fatal("the line the engine holds: no answer")
	}
	if st := s.State(); !st.Stuck || st.Speaking || len(st.Said) != 0 {
		t.Fatalf("state while stuck: %+v", st)
	}

	// As wire answers them: each request in a goroutine of its own.
	errs := make(chan error, 60)
	within(t, "lines and stops while the engine holds a line", s.wait/2, func() {
		var wg sync.WaitGroup
		for i := range 20 {
			wg.Add(3)
			go func() { defer wg.Done(); errs <- s.Say(fmt.Sprint("line ", i), "en", i%2 == 0) }()
			go func() { defer wg.Done(); errs <- s.Stop() }()
			go func() { defer wg.Done(); _ = s.State() }()
		}
		wg.Wait()
	})
	close(errs)
	for err := range errs {
		if !errors.Is(err, ErrStuck) {
			t.Fatalf("a request while stuck: %v, want %v", err, ErrStuck)
		}
	}
	if got := h.got(); got != "en:one" {
		t.Fatalf("calls reached the stuck engine: %s", got)
	}

	release()
	waitFor(t, "the engine stopped once it returns", 2*time.Second, func() bool {
		return h.got() == "en:one | stop" && !s.State().Stuck
	})
	if err := s.Say("again", "en", true); err != nil {
		t.Fatal(err)
	}
	if got, st := h.got(), s.State(); got != "en:one | stop | en:again" || texts(st) != "one | again" || !st.Speaking {
		t.Fatalf("after the engine returned: %s; %+v", got, st)
	}
}

// Queue and Quiet are Say and Stop in two steps: each has its place when
// it returns, while the engine still holds the line before, and what is
// asked after it comes after it; their waits answer as Say and Stop do.
func TestQueueAndQuiet(t *testing.T) {
	h := &held{voice: voice{d: time.Hour}, release: make(chan struct{})}
	s := New(h)
	var once sync.Once
	release := func() { once.Do(func() { close(h.release) }) }
	defer release()

	one := s.Queue("one", "en", true)
	waitFor(t, "the engine gets the line", 2*time.Second, func() bool { return h.got() == "en:one" })
	var stopped, two func() error
	within(t, "Quiet and Queue while the engine holds a line", s.wait/2, func() {
		stopped = s.Quiet()
		two = s.Queue("two", "en", true)
	})
	if got := h.got(); got != "en:one" {
		t.Fatalf("calls reached the engine holding a line: %s", got)
	}
	release()
	for _, w := range []struct {
		what string
		wait func() error
	}{{"one", one}, {"the stop", stopped}, {"two", two}, {"an empty line", s.Queue(" ", "en", true)}} {
		if err := w.wait(); err != nil {
			t.Fatalf("%s: %v", w.what, err)
		}
	}
	if got, st := h.got(), s.State(); got != "en:one | stop | en:two" || texts(st) != "one | two" || !st.Speaking {
		t.Fatalf("%s; %+v", got, st)
	}
}

// A line the engine fails gives way to the next at once: of three lines
// the third is said though the second failed and no request followed,
// and speech.state lists the failed one with the engine's error.
func TestFailedLineSkipped(t *testing.T) {
	f := &failing{voice: voice{d: 100 * time.Millisecond}, fail: map[string]bool{"two": true, "four": true}}
	s := New(f)
	for i, text := range []string{"one", "two", "three"} {
		if err := s.Say(text, "en", i == 0); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "the line after the failed one", 2*time.Second, func() bool { return texts(s.State()) == "one | three" })
	if got, st := f.got(), s.State(); got != "en:one | en:two | en:three" || len(st.Failed) != 1 || st.Failed[0].Text != "two" || st.Failed[0].Error != "no voice for this line" {
		t.Fatalf("%s; %+v", got, st)
	}
	// A line started at once has the engine's error as its answer.
	if err := s.Say("four", "en", true); err == nil || err.Error() != "no voice for this line" {
		t.Fatalf("a line the engine fails: %v", err)
	}
}

// lengthening is a voice that knows only a guess of a line's length when
// Say returns and tells the real one later, as Pico does with a long
// line; early tells it before Say returns.
type lengthening struct {
	voice
	early time.Duration
	tell  chan func(time.Duration)
}

func (l *lengthening) SayLength(text, lang string, length func(time.Duration)) (time.Duration, error) {
	d, err := l.voice.Say(text, lang)
	if l.early > 0 {
		done := make(chan struct{})
		go func() { defer close(done); length(l.early) }()
		<-done
	}
	l.tell <- length
	return d, err
}

// The line after one whose engine tells its length waits for that length,
// not the guess Say returned, whether told after Say returned or before;
// the length of a line cut times nothing.
func TestLengthTold(t *testing.T) {
	l := &lengthening{voice: voice{d: 100 * time.Millisecond}, tell: make(chan func(time.Duration), 8)}
	s := New(l)
	if err := s.Say("one", "en", true); err != nil {
		t.Fatal(err)
	}
	_ = s.Say("two", "en", false)
	(<-l.tell)(600 * time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	if got, st := l.got(), s.State(); got != "en:one" || !st.Speaking {
		t.Fatalf("the line after did not wait for the length told: %s; %+v", got, st)
	}
	waitFor(t, "the line after", 2*time.Second, func() bool { return l.got() == "en:one | en:two" })
	if st := s.State(); st.Said[1].At.Sub(st.Said[0].At) < 600*time.Millisecond {
		t.Fatalf("the line after started %s after the first", st.Said[1].At.Sub(st.Said[0].At))
	}

	stale := <-l.tell
	l.early = 600 * time.Millisecond
	if err := s.Say("three", "en", true); err != nil {
		t.Fatal(err)
	}
	_ = s.Say("four", "en", false)
	stale(time.Hour)
	time.Sleep(300 * time.Millisecond)
	if got := l.got(); got != "en:one | en:two | stop | en:three" {
		t.Fatalf("the line after one told its length before Say returned did not wait: %s", got)
	}
	waitFor(t, "the line after", 2*time.Second, func() bool { return strings.HasSuffix(l.got(), "en:three | en:four") })
	waitFor(t, "the end of the last line, not an hour on", 2*time.Second, func() bool { return !s.State().Speaking })
}

// The simulated engine's fault: stuck holds the line (the service answers
// ErrStuck and reports stuck) until the fault is taken away, then it is
// said; fail fails each line with ErrSimulated; and it stays the
// simulated engine.
func TestSimulatedFault(t *testing.T) {
	f := &Fault{}
	var mu sync.Mutex
	var logged []string
	s := New(Simulated{Fault: f, Log: func(format string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(format, a...))
	}})
	s.wait = 200 * time.Millisecond
	defer f.Set("")
	if err := f.Set("hoarse"); err == nil {
		t.Fatal("an unknown fault was taken")
	}
	if err := f.Set(FaultStuck); err != nil {
		t.Fatal(err)
	}
	if err := s.Say("one", "en", true); !errors.Is(err, ErrStuck) {
		t.Fatalf("stuck: %v", err)
	}
	if st := s.State(); !st.Stuck || !st.Simulated || len(st.Said) != 0 {
		t.Fatalf("stuck: %+v", st)
	}
	if err := f.Set(""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the held line", 2*time.Second, func() bool { return !s.State().Stuck && texts(s.State()) == "one" })
	if err := s.Say("two", "en", true); err != nil {
		t.Fatalf("no fault: %v", err)
	}
	if err := f.Set(FaultFail); err != nil {
		t.Fatal(err)
	}
	if err := s.Say("three", "en", true); !errors.Is(err, ErrSimulated) {
		t.Fatalf("failing: %v", err)
	}
	st := s.State()
	mu.Lock()
	defer mu.Unlock()
	if texts(st) != "one | two" || len(st.Failed) != 1 || st.Failed[0].Text != "three" || st.Failed[0].Error != ErrSimulated.Error() || len(logged) != 2 {
		t.Fatalf("failing: %+v, logged %q", st, logged)
	}
}

func TestSimulated(t *testing.T) {
	var logged []string
	s := New(Simulated{Log: func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }})
	_ = s.Say("\u84dd\u7259\uff0c\u5f00\u5173", "zh-Hans", true)
	st := s.State()
	if !st.Simulated || st.Engine != "simulated" || st.Voices != nil || !st.Speaking || len(logged) != 1 || !strings.Contains(logged[0], "zh-Hans: \u84dd\u7259") {
		t.Fatalf("%+v %q", st, logged)
	}
	for _, c := range []struct {
		text string
		want time.Duration
	}{
		{"\u84dd\u7259\uff0c\u5f00\u5173", 1200 * time.Millisecond},
		{"Bluetooth, switch, on", 1600 * time.Millisecond},
		{"", 200 * time.Millisecond},
		{"don't", 400 * time.Millisecond},
	} {
		if got := Duration(c.text); got != c.want {
			t.Errorf("Duration(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}
