// Package tts is the speech service phone-audiod runs for the screen
// reader (shell/reader.go): a line is said at once, cutting what is being
// said, or after it. The voice is an Engine: Pico, SVOX Pico's voices of
// English and Spanish, where the image has them; else Simulated, which has
// no voice: it logs what it would say and takes as long as a voice would.
// No engine the zero-GPLv3 images may carry speaks Chinese and is small
// (20-audio.md §11), so Chinese has no voice yet.
package tts

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Engine speaks. The Service calls it from a goroutine of its own, one
// call at a time in the order of the requests, never with its lock held:
// an engine that blocks holds back only its own calls.
type Engine interface {
	// Name is asked once, by New.
	Name() string
	// Say starts saying text in the language lang (a tag: zh-Hans, en,
	// es) and returns how long that takes. It returns once the voice has
	// started, not when it ends: the request waits for it EngineWait at
	// most. A line it fails is skipped, the next one started at once.
	Say(text, lang string) (time.Duration, error)
	// Stop cuts what is being said.
	Stop()
}

// Voiced is an Engine that has a voice of some languages only: Voices are
// their tags (en-US), asked once, by New.
type Voiced interface {
	Voices() []string
}

// Lengthener is an Engine that makes the voice as it says it: when Say
// returns it may know only about how long a long line takes. SayLength is
// its Say, which also calls length once, from a goroutine of its own, with
// how long the line takes from the call, when it knows; the Service then
// times the line by that.
type Lengthener interface {
	SayLength(text, lang string, length func(time.Duration)) (time.Duration, error)
}

// Utterance is a line the engine was given.
type Utterance struct {
	Text      string    `json:"text"`
	Lang      string    `json:"lang"`
	At        time.Time `json:"at"`
	Interrupt bool      `json:"interrupt,omitempty"`
	// Error is the engine's, for a line it failed (State.Failed).
	Error string `json:"error,omitempty"`
}

// State is speech.state's answer: the engine, whether it only pretends,
// the languages it has a voice of (a Voiced engine's; none for one that
// is not, the simulated one), whether it is saying something, whether it
// is stuck (a call to it has not returned within EngineWait: lines and
// stops get ErrStuck until it does), the lines said last and the lines it
// failed, oldest first.
type State struct {
	Engine    string      `json:"engine"`
	Simulated bool        `json:"simulated"`
	Voices    []string    `json:"voices,omitempty"`
	Speaking  bool        `json:"speaking"`
	Stuck     bool        `json:"stuck,omitempty"`
	Said      []Utterance `json:"said"`
	Failed    []Utterance `json:"failed,omitempty"`
}

const (
	// MaxRunes cuts a line: a screen reader reads a page item by item.
	MaxRunes = 2000
	// EngineWait is how long a request waits for the engine call it needs.
	EngineWait = 2 * time.Second
	// kept is how many lines State lists, said and failed each.
	kept = 64
)

// ErrStuck answers a request whose engine call has not returned within
// EngineWait, and every line and stop while that call has not returned.
var ErrStuck = errors.New("the speech engine is not answering")

// Service queues lines for one engine. Safe for concurrent use.
type Service struct {
	mu     sync.Mutex
	engine Engine
	name   string
	voices []string
	wait   time.Duration
	queue  []Utterance
	until  time.Time
	timer  *time.Timer
	said   []Utterance
	failed []Utterance
	gen    int
	// calls wait for the engine, made in order by run while running;
	// calling is the one being made, since callAt, and late says a request
	// gave up waiting while it was.
	calls   []*call
	calling *call
	callAt  time.Time
	late    bool
	running bool
}

// call is an engine call: Stop, or Say of u, the line started as gen.
// done is closed, err set, once it is made or dropped. A Lengthener's
// line is timed by length once known, after made if timed.
type call struct {
	stop   bool
	u      Utterance
	gen    int
	err    error
	done   chan struct{}
	length time.Duration
	timed  bool
}

func New(e Engine) *Service {
	s := &Service{engine: e, name: e.Name(), wait: EngineWait}
	if v, ok := e.(Voiced); ok {
		s.voices = slices.Clone(v.Voices())
	}
	return s
}

// Say says text: interrupt cuts what is being said and drops what waits,
// else it waits its turn. Empty text says nothing. While the engine is
// stuck nothing is said or kept waiting: ErrStuck.
func (s *Service) Say(text, lang string, interrupt bool) error {
	return s.Queue(text, lang, interrupt)()
}

// Queue is Say in two steps: the line has its place among the service's
// lines and stops when Queue returns, without waiting for the engine;
// wait waits for it and answers as Say does.
func (s *Service) Queue(text, lang string, interrupt bool) (wait func() error) {
	if text = Line(text); text == "" {
		return answered(nil)
	}
	u := Utterance{Text: text, Lang: lang, At: time.Now(), Interrupt: interrupt}
	s.mu.Lock()
	defer s.mu.Unlock()
	if interrupt {
		s.cut()
	}
	switch {
	case s.stuck():
		s.drop(ErrStuck)
		return answered(ErrStuck)
	case !interrupt && s.busy():
		s.queue = append(s.queue, u)
		return answered(nil)
	}
	c := s.start(u)
	return func() error { return s.await(c) }
}

func answered(err error) func() error { return func() error { return err } }

// Line is text as the Service says and lists it: trimmed, cut at MaxRunes.
func Line(text string) string {
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > MaxRunes {
		text = string(r[:MaxRunes-1]) + "…"
	}
	return text
}

// Stop cuts what is being said and drops what waits. While the engine is
// stuck it answers ErrStuck; the engine is stopped once it returns.
func (s *Service) Stop() error { return s.Quiet()() }

// Quiet is Stop in two steps, as Queue is Say: what waits is dropped and
// the stop has its place when Quiet returns; wait waits for the engine
// and answers as Stop does.
func (s *Service) Quiet() (wait func() error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cut()
	switch {
	case s.stuck():
		return answered(ErrStuck)
	case c == nil:
		return answered(nil)
	}
	return func() error { return s.await(c) }
}

// State is the service as speech.state reports it.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, sim := s.engine.(Simulated)
	return State{Engine: s.name, Simulated: sim, Voices: slices.Clone(s.voices), Speaking: time.Now().Before(s.until), Stuck: s.stuck(),
		Said: append([]Utterance{}, s.said...), Failed: slices.Clone(s.failed)}
}

// stuck: the call being made has taken longer than a request waits, or a
// request gave up on it; mu is held, as in every method below but run
// and await.
func (s *Service) stuck() bool {
	return s.calling != nil && (s.late || time.Since(s.callAt) > s.wait)
}

// busy: a line is being said or given to the engine.
func (s *Service) busy() bool {
	return time.Now().Before(s.until) || s.calling != nil && !s.calling.stop ||
		slices.ContainsFunc(s.calls, func(c *call) bool { return !c.stop })
}

// cut drops what waits and returns the call that stops what the engine
// says or is being given, nil if it says nothing.
func (s *Service) cut() *call {
	s.drop(nil)
	saying := time.Now().Before(s.until) || s.calling != nil && !s.calling.stop
	s.until = time.Time{}
	s.gen++
	if s.timer != nil {
		s.timer.Stop()
	}
	// What drop leaves are stops.
	if n := len(s.calls); n > 0 {
		return s.calls[n-1]
	}
	if !saying {
		return nil
	}
	return s.push(&call{stop: true})
}

// drop forgets the lines that wait and the calls that would give the
// engine one; their requests get err.
func (s *Service) drop(err error) {
	s.queue = nil
	s.calls = slices.DeleteFunc(s.calls, func(c *call) bool {
		if !c.stop {
			c.finish(err)
		}
		return !c.stop
	})
}

// start has the engine say u, the line after the last one started.
func (s *Service) start(u Utterance) *call {
	s.gen++
	if s.timer != nil {
		s.timer.Stop()
	}
	return s.push(&call{u: u, gen: s.gen})
}

// next says the line that waited, if the one started as gen is the last.
func (s *Service) next(gen int) {
	if gen != s.gen || len(s.queue) == 0 {
		return
	}
	u := s.queue[0]
	s.queue = s.queue[1:]
	s.start(u)
}

// push queues c for run, starting it if it is not running.
func (s *Service) push(c *call) *call {
	c.done = make(chan struct{})
	s.calls = append(s.calls, c)
	if !s.running {
		s.running = true
		go s.run()
	}
	return c
}

// run makes the calls, one at a time, until none is left.
func (s *Service) run() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.calls) > 0 {
		c := s.calls[0]
		s.calls = s.calls[1:]
		s.calling, s.callAt = c, time.Now()
		c.u.At = s.callAt
		s.mu.Unlock()
		var d time.Duration
		var err error
		switch l, ok := s.engine.(Lengthener); {
		case c.stop:
			s.engine.Stop()
		case ok:
			d, err = l.SayLength(c.u.Text, c.u.Lang, func(d time.Duration) { s.lengthen(c, d) })
		default:
			d, err = s.engine.Say(c.u.Text, c.u.Lang)
		}
		s.mu.Lock()
		s.calling, s.late = nil, false
		s.made(c, d, err)
	}
	s.running = false
}

// made records how c went: a line said is timed and the next waits for
// it; a line failed gives way to the next at once.
func (s *Service) made(c *call, d time.Duration, err error) {
	defer c.finish(err)
	switch {
	case c.stop:
	case err != nil:
		u := c.u
		u.Error = err.Error()
		s.failed = last(append(s.failed, u))
		s.next(c.gen)
	default:
		s.said = last(append(s.said, c.u))
		c.timed = true
		if c.length > 0 {
			d = c.length
		}
		if c.gen == s.gen {
			s.time(c, d)
		}
	}
}

// time has the line c started end d after it was given to the engine:
// the next one waits until then.
func (s *Service) time(c *call, d time.Duration) {
	s.until = c.u.At.Add(d)
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(time.Until(s.until), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.next(c.gen)
	})
}

// lengthen times c by d, how long its Lengthener found it takes, if it is
// still the line being said; before made, made takes d.
func (s *Service) lengthen(c *call, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case !c.timed:
		c.length = d
	case c.err == nil && c.gen == s.gen && !s.until.IsZero():
		s.time(c, d)
	}
}

// await waits for c, at most s.wait; past it the engine counts as stuck
// and what has not reached it is dropped.
func (s *Service) await(c *call) error {
	t := time.NewTimer(s.wait)
	defer t.Stop()
	select {
	case <-c.done:
		return c.err
	case <-t.C:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-c.done:
		return c.err
	default:
	}
	s.late = s.calling != nil
	s.drop(ErrStuck)
	return ErrStuck
}

func (c *call) finish(err error) {
	c.err = err
	close(c.done)
}

// last is the last kept of us.
func last(us []Utterance) []Utterance {
	return us[max(0, len(us)-kept):]
}

// Simulated is the engine without a voice: Log gets each line, and it
// takes as long as Duration says a voice would. With a Fault it goes wrong
// as a test or a selftest sets it (audiod's speech.sim).
type Simulated struct {
	Log   func(format string, args ...any)
	Fault *Fault
}

// Fault is how a simulated engine goes wrong from its next line on:
// FaultStuck holds each line until the fault is another, FaultFail fails
// it, "" neither. The zero value is no fault.
type Fault struct {
	mu   sync.Mutex
	kind string
	free chan struct{}
}

// A simulated engine's faults.
const (
	FaultStuck = "stuck"
	FaultFail  = "fail"
)

// ErrSimulated is a failing simulated engine's answer to each line.
var ErrSimulated = errors.New("the simulated engine fails every line")

// Set makes the engine go wrong as kind; a line it holds goes on as the
// new kind says.
func (f *Fault) Set(kind string) error {
	if kind != "" && kind != FaultStuck && kind != FaultFail {
		return fmt.Errorf("no fault %q (%s, %s or none)", kind, FaultStuck, FaultFail)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case kind == FaultStuck && f.free == nil:
		f.free = make(chan struct{})
	case kind != FaultStuck && f.free != nil:
		close(f.free)
		f.free = nil
	}
	f.kind = kind
	return nil
}

// now is the fault and, while stuck, what frees a line held.
func (f *Fault) now() (string, chan struct{}) {
	if f == nil {
		return "", nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kind, f.free
}

func (Simulated) Name() string { return "simulated" }

func (e Simulated) Say(text, lang string) (time.Duration, error) {
	if kind, free := e.Fault.now(); kind == FaultStuck {
		<-free
	}
	if kind, _ := e.Fault.now(); kind == FaultFail {
		return 0, ErrSimulated
	}
	if e.Log != nil {
		e.Log("tts (simulated, no voice): %s: %s", lang, text)
	}
	return Duration(text), nil
}

func (Simulated) Stop() {}

// Duration is about how long a voice takes over text at a screen reader's
// usual rate: Chinese and Japanese characters at four a second, other
// words at two and a half, and a short pause after each sentence or
// clause.
func Duration(text string) time.Duration {
	var d time.Duration
	inWord := false
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.In(r, unicode.Hiragana, unicode.Katakana):
			d += 250 * time.Millisecond
			inWord = false
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if !inWord {
				d += 400 * time.Millisecond
			}
			inWord = true
		case r == '\'' || r == '-':
		case unicode.IsPunct(r):
			d += 200 * time.Millisecond
			inWord = false
		default:
			inWord = false
		}
	}
	return max(d, 200*time.Millisecond)
}
