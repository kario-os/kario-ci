package shell

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// speechAudiod is phone-audiod's speech service on the simulated engine,
// answering as audiod does; fault makes the engine stuck or failing.
// calls has what it was asked, in order: "say <lang> <text>", "stop".
type speechAudiod struct {
	mu    sync.Mutex
	tts   *tts.Service
	fault *tts.Fault
	calls []string
}

func (f *speechAudiod) handle(method string, params json.RawMessage) (any, error) {
	var err error
	switch method {
	case svc.SpeechSay:
		var a struct {
			Text, Lang string
			Interrupt  bool
		}
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		f.asked("say " + a.Lang + " " + a.Text)
		err = f.tts.Say(a.Text, a.Lang, a.Interrupt)
	case svc.SpeechStop:
		f.asked("stop")
		err = f.tts.Stop()
	case svc.SpeechState:
	default:
		return nil, errors.New("not in this test")
	}
	if err != nil {
		return nil, err
	}
	return f.tts.State(), nil
}

func (f *speechAudiod) asked(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// aloudTest is pictureCore (com.test.a in front, on its page thread over
// main; com.test.b behind) with a speech service; got keeps what each app
// was sent and the test has not looked at yet.
type aloudTest struct {
	t    *testing.T
	c    *Core
	a, b *App
	f    *speechAudiod
	got  map[*App][]ui.Msg
}

func newAloudTest(t *testing.T) *aloudTest {
	c, a, b := pictureCore(t)
	for _, x := range []*App{a, b} {
		x.out = make(chan outbound, 256)
	}
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: "thread", Title: "Li Si"}})
	f := &speechAudiod{fault: &tts.Fault{}}
	f.tts = tts.New(tts.Simulated{Fault: f.fault})
	t.Cleanup(func() { _ = f.fault.Set("") })
	sock := filepath.Join(c.cfg.RunDir, svc.AudiodSock)
	go wire.Serve(sock, f.handle)
	waitSock(t, sock)
	return &aloudTest{t: t, c: c, a: a, b: b, f: f, got: map[*App][]ui.Msg{}}
}

func (at *aloudTest) drain(a *App) {
	for {
		select {
		case o := <-a.out:
			at.got[a] = append(at.got[a], o.m)
		default:
			return
		}
	}
}

// until runs the loop until cond holds.
func (at *aloudTest) until(what string, cond func() bool) {
	at.t.Helper()
	end := time.After(raceScale * 10 * time.Second)
	for !cond() {
		select {
		case f := <-at.c.ev:
			f()
		case <-time.After(5 * time.Millisecond):
		case <-end:
			at.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// call is a's request of capName with args, run to its answer.
func (at *aloudTest) call(a *App, capName string, args any) ui.Msg {
	at.t.Helper()
	m := req(capName, args)
	m.Req = 9
	at.c.broker.handle(a, m)
	var res ui.Msg
	at.until(capName+"'s answer", func() bool {
		at.drain(a)
		for i, m := range at.got[a] {
			if m.T == ui.MsgRes {
				res = m
				at.got[a] = slices.Delete(at.got[a], i, i+1)
				return true
			}
		}
		return false
	})
	return res
}

// say is a's speech.say of text from from.
func (at *aloudTest) say(a *App, from, text string) ui.Msg {
	at.t.Helper()
	return at.call(a, ui.CapSpeechSay, ui.SpeechArgs{From: from, Text: text})
}

// events takes the "speech" events a was sent.
func (at *aloudTest) events(a *App) []string {
	at.drain(a)
	var out []string
	var rest []ui.Msg
	for _, m := range at.got[a] {
		if m.T == ui.MsgEvent && m.Event == ui.EventSpeech {
			out = append(out, m.Value)
		} else {
			rest = append(rest, m)
		}
	}
	at.got[a] = rest
	return out
}

// audiod waits until the speech service, from its call from on, was asked
// want.
func (at *aloudTest) audiod(from int, want ...string) {
	at.t.Helper()
	var got []string
	at.until("the speech service to get "+joinSpoken(want...), func() bool {
		at.f.mu.Lock()
		got = slices.Clone(at.f.calls[min(from, len(at.f.calls)):])
		at.f.mu.Unlock()
		return slices.Equal(got, want)
	})
}

// settle runs the loop for d: answers on their way come in.
func (at *aloudTest) settle(d time.Duration) {
	at.t.Helper()
	end := time.Now().Add(d)
	at.until("the loop to settle", func() bool { return time.Now().After(end) })
}

func (at *aloudTest) asked() int {
	at.f.mu.Lock()
	defer at.f.mu.Unlock()
	return len(at.f.calls)
}

// engine has the simulated engine go wrong as kind; without a fault it
// returns once the service no longer counts the engine stuck: the line the
// engine held comes back on the service's own goroutine, and a line given
// before that is refused as ErrStuck.
func (at *aloudTest) engine(kind string) {
	at.t.Helper()
	if err := at.f.fault.Set(kind); err != nil {
		at.t.Fatal(err)
	}
	if kind != tts.FaultStuck {
		at.until("the speech service to find the engine answering", func() bool { return !at.f.tts.State().Stuck })
	}
}

// read has a read text from from aloud and waits until the speech service
// has the line; it returns how many calls the service had then.
func (at *aloudTest) read(a *App, from, text string) int {
	at.t.Helper()
	n := at.asked()
	if r := at.say(a, from, text); !r.OK {
		at.t.Fatalf("speech.say: %+v", r)
	}
	at.audiod(n, "say "+at.c.Language()+" "+tr.T("%s: %s", from, text))
	return n + 1
}

// The app in front has a message read aloud by the system's speech
// service, its sender first, in the system language: the screen reader's
// way, the app never near the audio device; an app behind is refused.
// Back on the page stops it and does nothing else; the next Back leaves
// the page. The page leaving, a call starting and speech.stop stop it; a
// reading left alone ends, and the app hears how each ended.
func TestReadAloud(t *testing.T) {
	at := newAloudTest(t)
	c, a, b := at.c, at.a, at.b
	line := tr.T("%s: %s", "Li Si", "home at seven")
	lang := c.Language()

	if r := at.say(b, "Li Si", "home at seven"); r.Err != ui.ErrSpeechFront {
		t.Fatalf("an app behind: %+v", r)
	}
	if r := at.say(a, "Li Si", " "); r.Err != ui.ErrSpeechEmpty {
		t.Fatalf("nothing to read: %+v", r)
	}
	if got := said(c, 0); len(got) != 0 {
		t.Fatalf("refused, it said %q", got)
	}
	r := at.say(a, "Li Si", "home at seven")
	var res ui.SpeechRes
	if err := json.Unmarshal(r.Data, &res); err != nil || !r.OK || res.MS < 1000 {
		t.Fatalf("speech.say: %+v %v", r, err)
	}
	if got := said(c, 0); !slices.Equal(got, []string{line}) {
		t.Fatalf("said %q, want %q", got, line)
	}
	at.audiod(0, "say "+lang+" "+line)

	n := at.asked()
	c.Key(Named(KeyEsc))
	if c.ScreenID() != "com.test.a/thread" {
		t.Fatalf("Back while it reads went to %s", c.ScreenID())
	}
	if ev := at.events(a); !slices.Equal(ev, []string{ui.SpeechStopped}) {
		t.Fatalf("stopped by Back, the app got %q", ev)
	}
	at.audiod(n, "stop")
	c.Key(Named(KeyEsc))
	if c.ScreenID() != "com.test.a/main" {
		t.Fatalf("Back once read went to %s", c.ScreenID())
	}

	// The page leaving.
	n = at.read(a, "Li Si", "home at seven")
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: "detail"}})
	c.Render()
	if ev := at.events(a); !slices.Equal(ev, []string{ui.SpeechStopped}) {
		t.Fatalf("its page left, the app got %q", ev)
	}
	at.audiod(n, "stop")

	// speech.stop: the app's own stop, without an event.
	n = at.read(a, "Li Si", "home at seven")
	r = at.call(a, ui.CapSpeechStop, nil)
	if string(r.Data) != `{"stopped":true}` {
		t.Fatalf("speech.stop: %+v", r)
	}
	at.audiod(n, "stop")
	if r = at.call(a, ui.CapSpeechStop, nil); string(r.Data) != `{"stopped":false}` {
		t.Fatalf("speech.stop with nothing read: %+v", r)
	}
	if ev := at.events(a); len(ev) != 0 {
		t.Fatalf("stopped by the app, it got %q", ev)
	}

	// A call starting.
	n = at.read(a, "Li Si", "home at seven")
	c.cells = map[string]ui.TelCall{"1": {ID: "1", Dir: "in", State: "incoming"}}
	c.Render()
	if ev := at.events(a); !slices.Equal(ev, []string{ui.SpeechStopped}) {
		t.Fatalf("a call came, the app got %q", ev)
	}
	at.audiod(n, "stop")
	c.cells = nil

	// Left alone, to its end.
	_, last := c.spokenSince(0)
	at.read(a, "Li Si", "ok")
	if got := said(c, last); !slices.Equal(got, []string{tr.T("%s: %s", "Li Si", "ok")}) {
		t.Fatalf("said %q", got)
	}
	var ev []string
	at.until("the reading's end", func() bool {
		ev = append(ev, at.events(a)...)
		return len(ev) > 0
	})
	if !slices.Equal(ev, []string{ui.SpeechDone}) {
		t.Fatalf("read to its end, the app got %q", ev)
	}
}

// A message read aloud says its emoji by name in place, and the reading
// follows that line, the one the speech service is given and lists, to its
// end.
func TestReadAloudSaysEmojiNames(t *testing.T) {
	keepLocale(t)
	at := newAloudTest(t)
	c, a := at.c, at.a
	i18n.SetLang(i18n.English)
	line := tr.T("%s: %s", "Li Si", "see you face with tears of joy")
	if r := at.say(a, "Li Si", "see you\U0001F602"); !r.OK {
		t.Fatalf("speech.say: %+v", r)
	}
	if got := said(c, 0); !slices.Equal(got, []string{line}) {
		t.Fatalf("said %q, want %q", got, line)
	}
	if c.a11y.aloud.line != line {
		t.Fatalf("the reading follows %q, not the line said", c.a11y.aloud.line)
	}
	at.audiod(0, "say "+c.speechLang()+" "+line)
	var ev []string
	at.until("the reading's end", func() bool {
		ev = append(ev, at.events(a)...)
		return len(ev) > 0
	})
	if !slices.Equal(ev, []string{ui.SpeechDone}) {
		t.Fatalf("read to its end, the app got %q", ev)
	}
}

// A reading whose line the speech engine fails, or cannot take as it is
// stuck, ends stopped, the speech service told to stop it, with a toast
// and a vibration saying speech is not available; never done. Before, the
// app heard "done" at the line's estimated end and showed Read aloud again
// with nothing heard. With the engine speaking again a reading ends done
// without a toast; the notification centre's label comes back with the
// toast.
func TestReadAloudSpeechUnavailable(t *testing.T) {
	at := newAloudTest(t)
	c, a, b := at.c, at.a, at.b
	unavailable := tr.T("Speech is not available right now")
	ended := func(what string) []string {
		t.Helper()
		var ev []string
		at.until(what, func() bool {
			ev = append(ev, at.events(a)...)
			return len(ev) > 0
		})
		return ev
	}
	line := tr.T("%s: %s", "Li Si", "home at seven")
	for _, fault := range []string{tts.FaultFail, tts.FaultStuck} {
		at.engine(fault)
		c.toast = nil
		buzzed, n := c.Vibrations(), at.asked()
		if r := at.say(a, "Li Si", "home at seven"); !r.OK {
			t.Fatalf("the engine %s: speech.say %+v", fault, r)
		}
		if ev := ended("the reading's end, the engine " + fault); !slices.Equal(ev, []string{ui.SpeechStopped}) {
			t.Fatalf("the engine %s: the app got %q", fault, ev)
		}
		if c.toast == nil || c.toast.body != unavailable || c.Vibrations() != buzzed+1 || c.a11y.aloud.app != nil {
			t.Fatalf("the engine %s: toast %+v, %d vibrations, reading %v", fault, c.toast, c.Vibrations()-buzzed, c.a11y.aloud.app != nil)
		}
		at.audiod(n, "say "+c.Language()+" "+line, "stop")
	}

	at.engine("")
	c.toast = nil
	at.read(a, "Li Si", "ok")
	if ev := ended("the reading's end, the engine speaking again"); !slices.Equal(ev, []string{ui.SpeechDone}) || c.toast != nil {
		t.Fatalf("the engine speaking again: the app got %q, toast %+v", ev, c.toast)
	}

	c.smsNotify(b, "m1", ui.Notification{ID: "sms:+8613800000002", Title: "Li Si", Body: "home at seven"})
	c.openSystem("sys.notifs")
	aloud := func() (*ui.Node, ui.Action) {
		t.Helper()
		v := c.sys.top()
		for i := range v.S.Body {
			if n := &v.S.Body[i]; n.Subtitle == "home at seven" && len(n.Actions) > 1 {
				return n, n.Actions[1]
			}
		}
		t.Fatalf("no message in the centre: %+v", v.S.Body)
		return nil, ui.Action{}
	}
	at.engine(tts.FaultFail)
	node, act := aloud()
	c.systemAction(c.sys.top(), node, act)
	if _, act = aloud(); act.Label != tr.T("Stop reading") {
		t.Fatalf("the centre reading: %+v", act)
	}
	at.until("the centre's reading to stop", func() bool { _, act = aloud(); return act.Label == tr.T("Read aloud") })
	if c.toast == nil || c.toast.body != unavailable || c.a11y.aloud.app != nil {
		t.Fatalf("the centre: toast %+v, reading %v", c.toast, c.a11y.aloud.app != nil)
	}
}

// With the speech engine stuck or failing, the screen reader says so once
// with a toast and a vibration, not at each move of the focus, and nothing
// when the engine speaks again; a failure after that is told again.
// Before, it kept quiet.
func TestScreenReaderSpeechUnavailable(t *testing.T) {
	at := newAloudTest(t)
	c, a := at.c, at.a
	unavailable := tr.T("Speech is not available right now")
	open := []ui.Action{{ID: "open", Label: "Open"}}
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: "list", Title: "List", Body: []ui.Node{
		{Kind: ui.KindItem, ID: "one", Title: "One", Actions: open},
		{Kind: ui.KindItem, ID: "two", Title: "Two", Actions: open},
		{Kind: ui.KindItem, ID: "three", Title: "Three", Actions: open},
	}}})
	v := a.top()
	c.Render()
	told := func(what string) {
		t.Helper()
		buzzed := c.Vibrations()
		at.until(what+": the toast", func() bool { return c.toast != nil && c.toast.body == unavailable })
		if c.Vibrations() != buzzed+1 {
			t.Fatalf("%s: %d vibrations", what, c.Vibrations()-buzzed)
		}
		c.toast = nil
	}
	// quiet moves the focus by each step, each line answered, and finds
	// nothing shown and no vibration.
	quiet := func(what string, by ...int) {
		t.Helper()
		buzzed := c.Vibrations()
		for _, d := range by {
			n := at.asked()
			c.moveFocus(v, d)
			c.Render()
			at.until(what+": the line to the speech service", func() bool { return at.asked() > n })
			at.settle(raceScale * 300 * time.Millisecond)
		}
		if c.toast != nil || c.Vibrations() != buzzed {
			t.Fatalf("%s: toast %+v, %d vibrations", what, c.toast, c.Vibrations()-buzzed)
		}
	}

	at.engine(tts.FaultStuck)
	c.setReader(true)
	c.Render()
	told("turned on with the engine stuck")
	quiet("the engine stuck", 1, 1)
	at.engine("")
	quiet("the engine speaking again", -1)
	if st := at.f.tts.State(); st.Stuck || len(st.Said) == 0 || st.Said[len(st.Said)-1].Text != joinSpoken("Two", tr.T("item %d of %d", 2, 3)) {
		t.Fatalf("the engine speaking again: %+v", st)
	}
	at.engine(tts.FaultFail)
	c.moveFocus(v, 1)
	c.Render()
	told("the engine failing")
	quiet("the engine failing", -1, 1)
	at.engine("")
	quiet("the engine speaking once more", -1)
}

// Nothing is read aloud during a call or while the phone rings: refused,
// nothing goes to the speech service.
func TestReadAloudNotInCall(t *testing.T) {
	at := newAloudTest(t)
	c, a := at.c, at.a
	for _, call := range []map[string]ui.TelCall{
		{"1": {ID: "1", Dir: "out", State: "active"}},
		{"2": {ID: "2", Dir: "in", State: "incoming"}},
	} {
		c.cells = call
		if r := at.say(a, "Li Si", "home at seven"); r.Err != ui.ErrSpeechInCall {
			t.Fatalf("in a call %+v: %+v", call, r)
		}
	}
	if got := said(c, 0); len(got) != 0 {
		t.Fatalf("in a call, it said %q", got)
	}
	time.Sleep(50 * time.Millisecond)
	if n := at.asked(); n != 0 {
		t.Fatalf("in a call, the speech service was asked %d times", n)
	}
}

// With the screen reader on, the centre's Read aloud is not cut at once by
// the reader saying the centre again as the menu goes.
func TestReadAloudWithScreenReader(t *testing.T) {
	at := newAloudTest(t)
	c, b := at.c, at.b
	c.smsNotify(b, "m1", ui.Notification{ID: "sms:+8613800000002", Title: "Li Si", Body: "home at seven"})
	c.openSystem("sys.notifs")
	c.setReader(true)
	for _, k := range []string{KeyTab, KeyDown} {
		c.Render()
		c.Key(Named(k))
	}
	c.Render()
	_, last := c.spokenSince(0)
	c.Key(Named(KeyEnter))
	c.Render()
	line := tr.T("%s: %s", "Li Si", "home at seven")
	if got := said(c, last); !slices.Equal(got, []string{line}) || c.a11y.aloud.app != c.sys {
		t.Fatalf("read aloud with the screen reader on: said %q, still reading %v", got, c.a11y.aloud.app == c.sys)
	}
}

// The notification centre reads an SMS notification aloud from its
// options, right after Open, the sender first; the notification stays.
// Back stops it there and the centre stays; pressed again it stops too.
// Another app's notification has no such option; in a call it is refused
// with a toast.
func TestReadAloudNotification(t *testing.T) {
	at := newAloudTest(t)
	c, b := at.c, at.b
	c.addNotif(b, ui.Notification{ID: "x", Title: "Weather", Body: "rain"})
	c.smsNotify(b, "m1", ui.Notification{ID: "sms:+8613800000002", Title: "Li Si", Body: "home at seven"})
	c.openSystem("sys.notifs")
	v := c.sys.top()
	row := func(body string) *ui.Node {
		t.Helper()
		for i := range v.S.Body {
			if v.S.Body[i].Subtitle == body {
				return &v.S.Body[i]
			}
		}
		t.Fatalf("no row %q in %+v", body, v.S.Body)
		return nil
	}
	option := func() ui.Action {
		t.Helper()
		acts := row("home at seven").Actions
		if len(acts) < 2 || acts[0].ID != ui.ActionOpen || acts[1].ID != "aloud" {
			t.Fatalf("the message's options: %+v", acts)
		}
		return acts[1]
	}
	if opt := option(); opt.Label != tr.T("Read aloud") || opt.Key != "" {
		t.Fatalf("the option: %+v", opt)
	}
	for _, act := range row("rain").Actions {
		if act.ID == "aloud" {
			t.Fatalf("another notification: %+v", row("rain").Actions)
		}
	}

	c.systemAction(v, row("home at seven"), option())
	line := tr.T("%s: %s", "Li Si", "home at seven")
	if got := said(c, 0); !slices.Equal(got, []string{line}) {
		t.Fatalf("said %q, want %q", got, line)
	}
	at.audiod(0, "say "+c.Language()+" "+line)
	if opt := option(); opt.Label != tr.T("Stop reading") || len(c.notifs) != 2 {
		t.Fatalf("reading: %+v, %d notifications", opt, len(c.notifs))
	}
	n := at.asked()
	c.Key(Named(KeyEsc))
	if c.ScreenID() != "system/sys.notifs" {
		t.Fatalf("Back while it reads went to %s", c.ScreenID())
	}
	at.audiod(n, "stop")
	v = c.sys.top()
	if opt := option(); opt.Label != tr.T("Read aloud") {
		t.Fatalf("stopped: %+v", opt)
	}

	n = at.asked()
	c.systemAction(v, row("home at seven"), option())
	at.audiod(n, "say "+c.Language()+" "+line)
	c.systemAction(v, row("home at seven"), option())
	at.audiod(n+1, "stop")
	if opt := option(); opt.Label != tr.T("Read aloud") || len(said(c, 0)) != 2 {
		t.Fatalf("pressed again: %+v, said %q", opt, said(c, 0))
	}

	c.cells = map[string]ui.TelCall{"1": {ID: "1", Dir: "out", State: "active"}}
	c.systemAction(v, row("home at seven"), option())
	if c.toast == nil || c.toast.body != tr.T("Nothing is read aloud during a call") || len(said(c, 0)) != 2 {
		t.Fatalf("in a call: toast %+v, said %q", c.toast, said(c, 0))
	}
}

// OK in a conversation's Options reads aloud, the page's first action,
// with a code on the clipboard and text in the reply box in focus: the
// system's Paste, Copy and Select all came first, and r132's elder case on
// the emulator pasted there the code another part's case had copied and
// heard nothing. Paste follows the page's actions and keeps v from one on
// the same key.
func TestReadAloudFirstInOptions(t *testing.T) {
	at := newAloudTest(t)
	c, a := at.c, at.a
	c.appMsg(a, ui.Msg{T: ui.MsgPush, Screen: &ui.Screen{ID: "reply", Title: "Li Si", Focus: "text", Actions: []ui.Action{
		{ID: "aloud", Label: "Read aloud"}, {ID: "video", Label: "Video call", Key: "v"},
	}, Body: []ui.Node{
		{Kind: ui.KindItem, ID: "m1", Title: "home at seven"},
		{Kind: ui.KindInput, ID: "text", Submit: "send", Value: "ok"},
	}}})
	c.Render()
	if err := c.clipSet(at.b, "482913"); err != nil {
		t.Fatal(err)
	}
	v := a.top()
	options := func() []string {
		t.Helper()
		c.Key(Named(KeyTab))
		m, ok := c.overlays[len(c.overlays)-1].(*menuOverlay)
		if !ok {
			t.Fatalf("Options opened %T", c.overlays[len(c.overlays)-1])
		}
		var out []string
		for _, e := range m.visible() {
			out = append(out, strings.TrimSpace(e.label+" "+e.key))
		}
		return out
	}
	acted := func(id string) bool {
		at.drain(a)
		return slices.ContainsFunc(at.got[a], func(m ui.Msg) bool { return m.Action == id })
	}
	if es := options(); len(es) < 3 || es[0] != "Read aloud" || es[1] != "Video call" || !slices.Contains(es, tr.T("Paste “%s”", "482913")+" v") {
		t.Fatalf("Options of the reply box: %q", es)
	}
	c.Key(Named(KeyEnter))
	if !acted("aloud") {
		t.Fatalf("OK in Options: the app got %+v, the reply box has %q", at.got[a], v.inputs["text"])
	}
	n := at.read(a, "Li Si", "home at seven")
	if got := v.inputs["text"]; got != "ok" {
		t.Errorf("read aloud, the reply box has %q", got)
	}
	c.Key(Named(KeyEsc))
	at.audiod(n, "stop")
	options()
	c.Key(Runes("v"))
	if got := v.inputs["text"]; !strings.Contains(got, "482913") || acted("video") {
		t.Errorf("v in Options: the reply box has %q, the app got %+v", got, at.got[a])
	}
}
