package shell

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/wire"
)

// The HAL host (halhost/, docs/24-sku-framework.md §8.10.4) as Kario's Go
// programs reach it: phone-hal-bridge's socket, in front of the fake HAL
// service phone-hal-fake registers on the HAL host's own binder.
const halFakeUnit = "phone-hal-fake.service"

// halBridgePath and halKill: tests point them elsewhere.
var (
	halBridgePath = "/run/phone/hal-bridge.sock"
	halKill       = syscall.Kill
)

// halState is the bridge's view of the fake HAL service: whether it is
// registered now, how often the client library saw it come and go.
type halState struct {
	Name     string `json:"name"`
	Up       bool   `json:"up"`
	Arrivals int    `json:"arrivals"`
	Deaths   int    `json:"deaths"`
}

type halEcho struct {
	Text string `json:"text"`
	PID  int    `json:"pid"`
}

// halHostOff says why there is no HAL host to test, "" when there is one.
func halHostOff() string {
	if _, err := os.Stat(halBridgePath); err != nil {
		return "no phone-hal-bridge: " + err.Error()
	}
	return ""
}

// halHostStep is the step hal-host:
//
//	hal-host call <text> [ms]  the fake HAL service echoes text
//	hal-host restart [ms]      its process is killed; systemd's next one
//	                           registers again and the client sees both
func (r *Runner) halHostStep(arg string) error {
	rest, ms := lastNum(strings.TrimSpace(arg), 15000)
	verb, text, _ := strings.Cut(rest, " ")
	switch {
	case verb == "call" && text != "":
		return r.halCall(text, ms)
	case verb == "restart" && text == "":
		return r.halRestart(ms)
	}
	return errors.New("usage: hal-host call <text> [ms] | hal-host restart [ms]")
}

// halTry is one round trip to the bridge: a fresh connection, as a
// service starting after the bridge would make.
func (r *Runner) halTry(method string, params, out any) error {
	c, err := wire.Dial(halBridgePath)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.CallTimeout(method, params, out, time.Duration(2000*max(1, r.Scale))*time.Millisecond)
}

// halEchoUntil calls echo until it answers (the service may still be
// starting) and ok takes the answer, within ms; the error is the last one.
func (r *Runner) halEchoUntil(text string, ms int, ok func(halEcho) bool) (halEcho, error) {
	var got halEcho
	var last error = errors.New("no answer")
	var tried time.Time
	_, done := r.waitFor(func(string) bool {
		if time.Since(tried) < 250*time.Millisecond {
			return false
		}
		tried = time.Now()
		got = halEcho{}
		if last = r.halTry("echo", map[string]string{"text": text}, &got); last != nil {
			return false
		}
		if got.Text != text {
			last = fmt.Errorf("the fake HAL answered %q to %q", got.Text, text)
			return false
		}
		if !ok(got) {
			last = fmt.Errorf("the fake HAL in process %d answered", got.PID)
			return false
		}
		return true
	}, ms)
	if !done {
		return got, last
	}
	return got, nil
}

func (r *Runner) halCall(text string, ms int) error {
	got, err := r.halEchoUntil(text, ms, func(halEcho) bool { return true })
	if err != nil {
		return fmt.Errorf("hal-host call: %w", err)
	}
	fmt.Fprintf(r.Out, "PHONE-HAL-HOST call %q (process %d)\n", text, got.PID)
	return nil
}

// halRestart ends the fake HAL service abruptly, as a crash or the
// kernel's OOM killer would, and waits until systemd's next process
// serves it and the client library saw it go and come back.
func (r *Runner) halRestart(ms int) error {
	var before halState
	if err := r.halTry("state", nil, &before); err != nil {
		return fmt.Errorf("hal-host restart: %w", err)
	}
	if !before.Up {
		return fmt.Errorf("hal-host restart: %s is not up", before.Name)
	}
	old, err := unitPID(halFakeUnit)
	if err != nil {
		return fmt.Errorf("hal-host restart: %w", err)
	}
	if err := halKill(old, syscall.SIGKILL); err != nil {
		return fmt.Errorf("hal-host restart: %s (process %d): %w", halFakeUnit, old, err)
	}
	var now halState
	_, seen := r.waitFor(func(string) bool {
		now = halState{}
		return r.halTry("state", nil, &now) == nil && now.Deaths > before.Deaths && now.Arrivals > before.Arrivals && now.Up
	}, ms)
	if !seen {
		return fmt.Errorf("hal-host restart: the client did not see %s (process %d) go and come back: died %d → %d, came %d → %d, up %v",
			before.Name, old, before.Deaths, now.Deaths, before.Arrivals, now.Arrivals, now.Up)
	}
	got, err := r.halEchoUntil("after restart", ms, func(e halEcho) bool { return e.PID != old })
	if err != nil {
		return fmt.Errorf("hal-host restart: %w", err)
	}
	if pid, err := unitPID(halFakeUnit); err != nil || pid != got.PID {
		return fmt.Errorf("hal-host restart: process %d answered, systemd's is %d (%v)", got.PID, pid, err)
	}
	fmt.Fprintf(r.Out, "PHONE-HAL-HOST restart (process %d → %d; the client saw it go %d → %d, come %d → %d)\n",
		old, got.PID, before.Deaths, now.Deaths, before.Arrivals, now.Arrivals)
	return nil
}
