package shell

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// capWalkWait bounds the wait for every answer of TestEveryCapabilityAnswers:
// a call to a service that is not there fails after the dial's retries
// (broker.client, 2 s).
const capWalkWait = 20 * time.Second

// capWalkArgs shorten the capabilities whose answer waits by design for the
// outside world (a message with a code, a location fix). Every other one
// gets {}, which keeps those that reach out (switch.start's listener,
// net.keepalive's connection, account.add's discovery) at their checks of
// the arguments.
var capWalkArgs = map[string]string{
	ui.CapSMSOTP:      `{"seconds":1}`,
	ui.CapLocationGet: `{"timeout_s":1}`,
}

// capWalkCaps are the capabilities an app may call: capPerms' and
// ui.CapLevels', which TestPlatformLevel holds equal.
func capWalkCaps() []string {
	var caps []string
	for cp := range capPerms {
		caps = append(caps, cp)
	}
	for cp := range ui.CapLevels {
		if _, ok := capPerms[cp]; !ok {
			caps = append(caps, cp)
		}
	}
	slices.Sort(caps)
	return caps
}

// capWalkApp holds every permission a capability needs, the runtime ones
// granted.
func capWalkApp() *App {
	perms := map[string]bool{}
	for _, need := range capPerms {
		for _, p := range need {
			perms[p] = true
		}
	}
	var declared, granted []string
	for p := range perms {
		declared = append(declared, p)
		if _, runtime := ui.RuntimePerms[p]; runtime {
			granted = append(granted, p)
		}
	}
	slices.Sort(declared)
	slices.Sort(granted)
	return &App{M: &Manifest{ID: "com.test.caps", Name: "Caps", Permissions: declared, Granted: granted}, running: true, ready: true,
		out: make(chan outbound, appOutQueue)}
}

// Every capability an app may call reaches a dispatch case that answers:
// with a result or any refusal (here mostly that its service is not there
// or its arguments are empty, or the user's no to its dialog), never with
// ErrCapNotServed and never with silence. A capability left without a case
// got no answer at all: the app waited until its own deadline and the log
// said nothing.
func TestEveryCapabilityAnswers(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("as root the Shell drives the host's network, clock and radios")
	}
	hostApart(t)
	c := loopCore(t, t.TempDir())
	a := capWalkApp()
	caps := capWalkCaps()
	var mu sync.Mutex
	got := map[string]error{}
	_ = c.onLoop(func() error {
		c.apps, c.fg = append(c.apps, a), a
		for _, cp := range caps {
			args := json.RawMessage(`{}`)
			if s, ok := capWalkArgs[cp]; ok {
				args = json.RawMessage(s)
			}
			c.broker.dispatch(a, ui.Msg{T: ui.MsgReq, Cap: cp, Args: args}, func(v any, err error) {
				if wf, ok := v.(withFiles); ok {
					closeFiles(wf.files)
				}
				mu.Lock()
				defer mu.Unlock()
				if _, ok := got[cp]; !ok {
					got[cp] = err
				}
			})
		}
		return nil
	})
	missing := func() []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, cp := range caps {
			if _, ok := got[cp]; !ok {
				out = append(out, cp)
			}
		}
		return out
	}
	wait := raceScale * capWalkWait
	for end := time.Now().Add(wait); len(missing()) > 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		// The user says no to every dialog a capability opens.
		_ = c.onLoop(func() error {
			if len(c.overlays) > 0 {
				c.Key(Named(KeyEsc))
			}
			for len(a.out) > 0 {
				<-a.out
			}
			return nil
		})
	}
	for _, cp := range missing() {
		t.Errorf("%s: no answer in %v", cp, wait)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, cp := range caps {
		if err := got[cp]; err != nil && strings.HasSuffix(err.Error(), ui.ErrCapNotServed) {
			t.Errorf("%s: %v", cp, err)
		}
	}
}

// A capability the broker lets through that no dispatch case serves is
// refused at once, as one the system lacks, and the log names it and the
// app that asked.
func TestCapabilityNotServed(t *testing.T) {
	c := loopCore(t, t.TempDir())
	a := capWalkApp()
	const cp = "test.not_served"
	var err error
	answered := false
	_ = c.onLoop(func() error {
		c.apps = append(c.apps, a)
		c.broker.dispatch(a, ui.Msg{T: ui.MsgReq, Cap: cp, Args: json.RawMessage(`{}`)}, func(_ any, e error) { err, answered = e, true })
		return nil
	})
	if !answered {
		t.Fatalf("%s: no answer at once", cp)
	}
	if want := `unknown capability "` + cp + `": ` + ui.ErrCapNotServed; err == nil || err.Error() != want {
		t.Errorf("%s: answered %v, want %q", cp, err, want)
	}
	if log := c.cfg.Log.(*tailLog).String(); !strings.Contains(log, a.M.ID+": "+cp+" refused: no dispatch case serves it") {
		t.Errorf("%s is not in the log:\n%s", cp, log)
	}
}

// An area's dispatcher answers a capability its own switch misses as the
// chain's last default does: a capability added to the outer case but not
// to the area's switch got no answer, or ran the area's other action.
func TestSubDispatchersNotServed(t *testing.T) {
	c := loopCore(t, t.TempDir())
	b := c.broker
	a := capWalkApp()
	cal := &App{M: &Manifest{ID: appCalendar, Name: "Calendar"}, running: true, ready: true, out: make(chan outbound, appOutQueue)}
	for _, d := range []struct {
		area string
		app  *App
		run  func(*App, ui.Msg, func(any, error))
	}{
		{"accounts", a, c.dispatchAccount},
		{"airplane", a, b.dispatchAirplane},
		{"apn", a, b.dispatchAPN},
		{"blocklist", a, b.dispatchBlock},
		{"callwaiting", a, b.dispatchCallWaiting},
		{"calsync", cal, c.dispatchCalendar},
		{"contacts", a, b.dispatchContacts},
		{"hotspot", a, b.dispatchHotspot},
		{"messaging", a, b.dispatchSMS},
		{"nfc", a, b.dispatchNFC},
		{"schedule", a, b.dispatchSchedule},
		{"se", a, b.dispatchSE},
		{"vpn", a, c.dispatchVPN},
	} {
		cp := "test.not_served_by_" + d.area
		var err error
		answered := false
		_ = c.onLoop(func() error {
			c.vpn.backend, c.vpn.kind = &fakeVPN{}, "fake"
			d.run(d.app, ui.Msg{T: ui.MsgReq, Cap: cp, Args: json.RawMessage(`{}`)}, func(_ any, e error) { err, answered = e, true })
			return nil
		})
		if !answered {
			t.Errorf("%s: no answer at once", cp)
			continue
		}
		if want := `unknown capability "` + cp + `": ` + ui.ErrCapNotServed; err == nil || err.Error() != want {
			t.Errorf("%s: answered %v, want %q", cp, err, want)
		}
		if log := c.cfg.Log.(*tailLog).String(); !strings.Contains(log, d.app.M.ID+": "+cp+" refused: no dispatch case serves it") {
			t.Errorf("%s is not in the log", cp)
		}
	}
}
