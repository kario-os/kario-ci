package shell

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The speech service of the system's own phone-audiod (docs/20 §11): the
// one phone-audiod.service starts in its sandbox once a client connects to
// the socket systemd holds, which is how the Shell's screen reader reaches
// it on a phone. A selftest's boot keeps the unit off by its condition
// (the selftest's Shell runs an audiod of its own): the step speech-unit
// lifts that condition alone, with a drop-in in /run, and the case's end
// stops the unit and takes the drop-in away. A unit that already runs (a
// phone's boot) is used as it is and left running.
const audiodUnit = "phone-audiod.service"

// audiodUnitSock and audiodDropIn: tests point them elsewhere, and
// shorten speechUnitWait, how long (ms, scaled) the step waits for the
// unit to answer and for a line's voice to end.
var (
	audiodUnitSock = filepath.Join("/run/phone", svc.AudiodSock)
	audiodDropIn   = "/run/systemd/system/" + audiodUnit + ".d/50-kario-selftest.conf"
	speechUnitWait = 30000
)

// audiodLift is the drop-in: a condition set empty drops every condition
// set before it, of any kind (systemd.unit(5)).
const audiodLift = "[Unit]\nConditionKernelCommandLine=\n"

// unitSpeech is the system's audiod as speech-unit reached it, until the
// case's end.
type unitSpeech struct {
	// ran: the unit ran before the step; lifted: the drop-in is in place.
	ran, lifted bool
	pid         int
	calls       *wire.Client
	events      net.Conn
	// subscribed is closed once audiod took the subscription; streams are
	// the stream states it reported since.
	subscribed chan struct{}
	mu         sync.Mutex
	streams    []audio.Stream
	lines      int
}

// speechUnitStep is the step speech-unit <lang> <text>.
func (r *Runner) speechUnitStep(arg string) error {
	lang, text, _ := strings.Cut(strings.TrimSpace(arg), " ")
	if text = strings.TrimSpace(text); text == "" {
		return errors.New("usage: speech-unit <lang> <text>")
	}
	if r.speechUnit == nil {
		r.speechUnit = &unitSpeech{subscribed: make(chan struct{})}
		if err := r.speechUnit.up(r); err != nil {
			return err
		}
	}
	return r.speechUnit.say(r, lang, text)
}

// speechUnitEnd puts back what speech-unit changed.
func (r *Runner) speechUnitEnd() {
	if u := r.speechUnit; u != nil {
		r.speechUnit = nil
		fmt.Fprintf(r.Out, "  speech-unit: %s put back at the end of the case: %v\n", audiodUnit, u.end())
	}
}

// up has the unit's audiod running (its condition lifted where it keeps
// the unit off), its streams' states coming, and checks that it is
// confined as its unit says and speaks with SVOX Pico.
func (u *unitSpeech) up(r *Runner) error {
	st, err := showUnit(audiodUnit)
	if err != nil {
		return err
	}
	u.ran = st.running()
	if !u.ran {
		if err := os.MkdirAll(filepath.Dir(audiodDropIn), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(audiodDropIn, []byte(audiodLift), 0o644); err != nil {
			return err
		}
		u.lifted = true
		if _, said, err := systemctl("daemon-reload"); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %v %s", err, strings.TrimSpace(string(said)))
		}
	}
	nc, err := net.Dial("unix", audiodUnitSock)
	if err != nil {
		return fmt.Errorf("%s: %w", audiodUnit, err)
	}
	u.events = nc
	go u.watch(eventConn(nc))
	if _, ok := r.waitFor(func(string) bool { return isClosed(u.subscribed) }, speechUnitWait); !ok {
		st, _ := showUnit(audiodUnit)
		return fmt.Errorf("%s did not answer on %s within %s (%s, ConditionResult=%s); its journal: %s", audiodUnit, audiodUnitSock,
			r.scaled(time.Duration(speechUnitWait)*time.Millisecond), st.state(), st["ConditionResult"], u.journal())
	}
	if u.calls, err = wire.Dial(audiodUnitSock); err != nil {
		return fmt.Errorf("%s: %w", audiodUnit, err)
	}
	var sp tts.State
	if err := u.calls.CallTimeout(svc.SpeechState, nil, &sp, r.scaled(10*time.Second)); err != nil {
		return fmt.Errorf("%s: %s: %w", audiodUnit, svc.SpeechState, err)
	}
	if st, err = showUnit(audiodUnit); err != nil {
		return err
	}
	if !st.running() {
		return fmt.Errorf("%s answered on %s but is %s", audiodUnit, audiodUnitSock, st.state())
	}
	u.pid = st.pid()
	how, err := unitConfined(u.pid)
	if err != nil {
		return fmt.Errorf("%s (process %d): %w", audiodUnit, u.pid, err)
	}
	started := "running already"
	if u.lifted {
		started = "started through its socket, its condition lifted by " + audiodDropIn
	}
	fmt.Fprintf(r.Out, "PHONE-SPEECH-UNIT %s: process %d, %s; %s; its speech engine %s\n", audiodUnit, u.pid, how, started, sp.Engine)
	if sp.Engine != "pico" || sp.Simulated {
		return fmt.Errorf("%s speaks with %s, not SVOX Pico; its log: %s", audiodUnit, sp.Engine, u.speechLog())
	}
	return nil
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// watch subscribes conn to audiod's events and keeps the streams' states.
func (u *unitSpeech) watch(conn *wire.Conn) {
	_ = conn.Send(wire.RPC{ID: 1, Method: wire.Subscribe})
	for {
		var ev audioEvent
		if conn.Recv(&ev) != nil {
			return
		}
		switch {
		case ev.ID == 1 && ev.OK:
			close(u.subscribed)
		case ev.Event == svc.AudioEventStream && ev.Stream != nil:
			u.mu.Lock()
			u.streams = append(u.streams, *ev.Stream)
			u.mu.Unlock()
		}
	}
}

// say has the unit's audiod say text in lang as the screen reader has a
// line said (speech.say, cutting what is said), and waits for the line's
// voice to end in its mixer having played sound. PHONE-SPEECH-UNIT: how
// long speech.say took to answer, which audiod does once the helper's
// first PCM is in its mixer; the voice's length and its sound; the CPU
// time over the line of the helper (a child audiod waits for, ended once
// its voice is) and of audiod itself; audiod's sink.
func (u *unitSpeech) say(r *Runner, lang, text string) error {
	helper0, own0, err := u.cpu()
	if err != nil {
		return err
	}
	u.mu.Lock()
	from := len(u.streams)
	u.mu.Unlock()
	var st tts.State
	t0 := time.Now()
	err = u.calls.CallTimeout(svc.SpeechSay, map[string]any{"text": text, "lang": lang, "interrupt": true}, &st, r.scaled(15*time.Second))
	answered := time.Since(t0)
	if err != nil {
		return fmt.Errorf("%s did not take %q in %s: %v; its journal: %s", audiodUnit, text, lang, err, u.journal())
	}
	var voice audio.Stream
	ended := false
	r.waitFor(func(string) bool { voice, ended = u.voiceEnded(from); return ended }, speechUnitWait)
	if !ended {
		u.mu.Lock()
		seen := u.streams[from:]
		u.mu.Unlock()
		return fmt.Errorf("%s took %q in %s, but no voice of it ended having played sound (streams reported: %+v); its journal: %s",
			audiodUnit, text, lang, seen, u.journal())
	}
	helper1, own1, err := u.cpu()
	if err != nil {
		return err
	}
	u.lines++
	fmt.Fprintf(r.Out, "PHONE-SPEECH-UNIT %s %q (line %d of this audiod): %s; speech.say answered in %d ms; the voice %d ms long, %d ms of it sound (stream %s); CPU over the line: phone-tts-pico %d ms, phone-audiod %d ms; sink %s\n",
		lang, text, u.lines, st.Engine, answered.Milliseconds(), voice.LenMS, voice.HeardMS, voice.ID,
		(helper1 - helper0).Milliseconds(), (own1 - own0).Milliseconds(), u.sink(r))
	if u.lines == 1 {
		fmt.Fprintf(r.Out, "  its log: %s\n", u.speechLog())
	}
	return nil
}

// voiceEnded is the first speech stream reported since from that ended
// having played sound.
func (u *unitSpeech) voiceEnded(from int) (audio.Stream, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, s := range u.streams[from:] {
		if s.App == "system" && s.Name == "speech" && s.State == ui.PlayEnded && s.HeardMS > 0 {
			return s, true
		}
	}
	return audio.Stream{}, false
}

// cpu is the CPU time audiod's waited-for children have used, and its own.
func (u *unitSpeech) cpu() (children, own time.Duration, err error) {
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(u.pid), "stat"))
	if err != nil {
		return 0, 0, err
	}
	children, ok1 := procChildCPU(string(raw))
	own, ok2 := procCPU(string(raw))
	if !ok1 || !ok2 {
		return 0, 0, fmt.Errorf("%s (process %d): no CPU times in its stat: %q", audiodUnit, u.pid, raw)
	}
	return children, own, nil
}

// sink is the sink audiod plays to, and why its writes fail if they do
// (the selftest's own audiod may hold the sound card meanwhile).
func (u *unitSpeech) sink(r *Runner) string {
	var st struct {
		Sink  string `json:"sink"`
		Error string `json:"sink_error"`
	}
	if err := u.calls.CallTimeout(svc.AudioState, nil, &st, r.scaled(10*time.Second)); err != nil {
		return "unknown: " + err.Error()
	}
	if st.Error != "" {
		return st.Sink + ", failing: " + st.Error
	}
	return st.Sink
}

// speechLog is audiod's line on its speech engine, in the unit's journal.
func (u *unitSpeech) speechLog() string {
	out, err := unitJournal(audiodUnit)
	if err != nil {
		return "no journal: " + err.Error()
	}
	es := journalLines(out)
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].pid == u.pid && strings.Contains(es[i].msg, "phone-audiod: speech: ") {
			return fmt.Sprintf("%q", es[i].msg)
		}
	}
	return "none in its journal"
}

// journal is the end of the unit's journal.
func (u *unitSpeech) journal() string {
	out, err := unitJournal(audiodUnit)
	if err != nil {
		return "none: " + err.Error()
	}
	es := journalLines(out)
	var lines []string
	for _, e := range es[max(0, len(es)-8):] {
		lines = append(lines, e.msg)
	}
	return strings.Join(lines, " | ")
}

// end stops the unit the step started and takes its drop-in away.
func (u *unitSpeech) end() error {
	if u.calls != nil {
		u.calls.Close()
	}
	if u.events != nil {
		u.events.Close()
	}
	if !u.lifted {
		return nil
	}
	errs := []error{stopUnit(audiodUnit)}
	if err := os.Remove(audiodDropIn); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	if _, said, err := systemctl("daemon-reload"); err != nil {
		errs = append(errs, fmt.Errorf("systemctl daemon-reload: %v %s", err, strings.TrimSpace(string(said))))
	}
	return errors.Join(errs...)
}

// unitConfined says how process pid runs (its user, NoNewPrivs and
// seccomp mode, as /proc/<pid>/status has them), and fails unless it is
// confined as phone-audiod.service has it: a user other than root,
// NoNewPrivileges, a seccomp filter.
func unitConfined(pid int) (string, error) {
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "status"))
	if err != nil {
		return "", err
	}
	f := map[string]string{}
	for _, l := range strings.Split(string(raw), "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok {
			f[k] = strings.TrimSpace(v)
		}
	}
	uid, _, _ := strings.Cut(f["Uid"], "\t")
	how := fmt.Sprintf("uid %s (%s), NoNewPrivs %s, Seccomp %s", uid, firstNonEmpty(passwdName(uid), "no name"), f["NoNewPrivs"], f["Seccomp"])
	if n := f["Seccomp_filters"]; n != "" {
		how += " (" + n + " filters)"
	}
	if uid == "" || uid == "0" || f["NoNewPrivs"] != "1" || f["Seccomp"] != "2" {
		return how, errors.New("not confined as its unit has it: " + how)
	}
	return how, nil
}

// passwdName is uid's name in /etc/passwd, "" for none.
func passwdName(uid string) string {
	raw, _ := os.ReadFile("/etc/passwd")
	for _, l := range strings.Split(string(raw), "\n") {
		if f := strings.Split(l, ":"); len(f) > 2 && f[2] == uid {
			return f[0]
		}
	}
	return ""
}
