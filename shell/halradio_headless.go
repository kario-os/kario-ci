package shell

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// The radio relay (halhost/, docs/24-sku-framework.md §8.9.1) as the
// selftest drives it: phone-hal-fakeradio, a vendor's radio HAL standing
// in for one on the HAL host's binder, told on its socket; telephonyd's
// android-radio backend reaches it through the relay, phone-hal-radio.
// That telephonyd is the system's, told on its own socket: the selftest's
// Shell has a telephonyd of its own, on the simulated baseband
// (programs/shellcmd's privateModem), so the screen shows that one's.
const halRadioModem = "android-radio"

// halRadioOperator is the fake radio HAL's network (its long name) and
// halRadioBars its signal's bars (an RSRP of -95 dBm on LTE).
const halRadioOperator, halRadioBars = "Kario Mobile", 4

// halRadioCallStates: a call's states as telephonyd tells them.
var halRadioCallStates = []string{"dialing", "alerting", "active", "held", "incoming"}

// halRadioPath, halRadioTelephonyd: tests point them elsewhere.
var (
	halRadioPath       = "/run/phone/hal-fakeradio.sock"
	halRadioTelephonyd = "/run/phone/" + svc.TelephonydSock
)

type halRadioCall struct {
	Index    int    `json:"index"`
	State    string `json:"state"`
	Incoming bool   `json:"incoming"`
	Number   string `json:"number"`
}

// halRadioState is the fake radio HAL's: Callbacks is "ok" when each of
// its six services took callbacks that say they are version 1 (with
// version 1's hash), else the first that do not.
type halRadioState struct {
	Radio     string         `json:"radio"`
	Attached  int            `json:"attached"`
	Callbacks string         `json:"callbacks"`
	Calls     []halRadioCall `json:"calls"`
	Dialled   []string       `json:"dialled"`
	Answered  int            `json:"answered"`
	HungUp    int            `json:"hung_up"`
	Rejected  int            `json:"rejected"`
}

// halRadioTel is telephonyd's status, what the steps look at.
type halRadioTel struct {
	Backend    string `json:"backend"`
	Registered bool   `json:"registered"`
	Operator   string `json:"operator"`
	Rat        string `json:"rat"`
	Signal     int    `json:"signal"`
}

type halRadioTelCall struct {
	ID     string `json:"id"`
	Number string `json:"number"`
	Dir    string `json:"dir"`
	State  string `json:"state"`
}

// halRadioOff says why there is no radio relay to test, "" when there is
// one: the fake radio HAL, and telephonyd on the android-radio backend.
func (r *Runner) halRadioOff() string {
	if _, err := os.Stat(halRadioPath); err != nil {
		return "no phone-hal-fakeradio: " + err.Error()
	}
	if m := r.C.cfg.SKU.Modem; m != halRadioModem {
		return fmt.Sprintf("the SKU's modem is %q, not %s (yocto/kas/radio-qemu.yml)", m, halRadioModem)
	}
	return ""
}

// halRadioStep is the step hal-radio:
//
//	hal-radio wait on [ms]                the fake radio HAL is on, and each of its services took callbacks that say
//	                                      they are version 1
//	hal-radio wait dialled <number> [ms]  it was dialled number
//	hal-radio wait registered [ms]        telephonyd, on the android-radio backend, is registered on its network with
//	                                      its signal
//	hal-radio wait call <state> [ms]      telephonyd has a call in state (dialing, alerting, active, held, incoming)
//	hal-radio wait idle [ms]              neither of them has a call
//	hal-radio ring <number>               a call comes in from number
//	hal-radio dial <number>               telephonyd dials number
//	hal-radio answer                      telephonyd answers the call coming in
//	hal-radio hangup                      telephonyd hangs up its calls
func (r *Runner) halRadioStep(arg string) error {
	usage := errors.New("usage: hal-radio wait on|registered|idle [ms] | hal-radio wait dialled <number> [ms] | " +
		"hal-radio wait call <state> [ms] | hal-radio ring|dial <number> | hal-radio answer|hangup")
	f := strings.Fields(arg)
	switch {
	case len(f) == 2 && f[0] == "ring":
		return r.halRadioRing(f[1])
	case len(f) == 2 && f[0] == "dial":
		return r.halRadioDial(f[1])
	case len(f) == 1 && (f[0] == "answer" || f[0] == "hangup"):
		return r.halRadioAct(f[0])
	case len(f) >= 2 && f[0] == "wait":
		what, rest, which := f[1], f[2:], ""
		switch {
		case what == "dialled" && len(rest) > 0, what == "call" && len(rest) > 0 && slices.Contains(halRadioCallStates, rest[0]):
			which, rest = rest[0], rest[1:]
		case what != "on" && what != "registered" && what != "idle":
			return usage
		}
		ms := 15000
		if len(rest) > 1 {
			return usage
		}
		if len(rest) == 1 {
			n, err := strconv.Atoi(rest[0])
			if err != nil {
				return usage
			}
			ms = n
		}
		return r.halRadioWait(what, which, ms)
	}
	return usage
}

// halRadioTry is one round trip to the fake radio HAL's socket, with tel
// to telephonyd's.
func (r *Runner) halRadioTry(tel bool, method string, params, out any) error {
	path := halRadioPath
	if tel {
		path = halRadioTelephonyd
	}
	c, err := wire.Dial(path)
	if err == nil {
		defer c.Close()
		err = c.CallTimeout(method, params, out, time.Duration(2000*max(1, r.Scale))*time.Millisecond)
	}
	if err != nil && tel {
		return fmt.Errorf("telephonyd: %w", err)
	}
	return err
}

func (r *Runner) halRadioWait(what, arg string, ms int) error {
	var st halRadioState
	var tel halRadioTel
	var calls []halRadioTelCall
	var last error = errors.New("no answer")
	var tried time.Time
	_, done := r.waitFor(func(string) bool {
		if time.Since(tried) < 250*time.Millisecond {
			return false
		}
		tried = time.Now()
		st, tel, calls = halRadioState{}, halRadioTel{}, nil
		switch what {
		case "registered":
			last = r.halRadioTry(true, svc.TelStatus, nil, &tel)
			return last == nil && tel.Backend == halRadioModem && tel.Registered && tel.Operator == halRadioOperator &&
				tel.Signal == halRadioBars
		case "call":
			last = r.halRadioTry(true, svc.TelCalls, nil, &calls)
			return last == nil && slices.ContainsFunc(calls, func(c halRadioTelCall) bool { return c.State == arg })
		}
		if last = r.halRadioTry(false, "state", nil, &st); last != nil {
			return false
		}
		switch what {
		case "on":
			return st.Radio == "on" && st.Attached == 6 && st.Callbacks == "ok"
		case "dialled":
			return slices.Contains(st.Dialled, arg)
		}
		if len(st.Calls) > 0 {
			return false
		}
		last = r.halRadioTry(true, svc.TelCalls, nil, &calls)
		return last == nil && len(calls) == 0
	}, ms)
	name := strings.TrimSpace(what + " " + arg)
	fake := what == "on" || what == "dialled" || what == "idle" && len(st.Calls) > 0
	switch {
	case last != nil:
		return fmt.Errorf("hal-radio wait %s: %w", name, last)
	case !done && what == "registered":
		return fmt.Errorf("hal-radio wait %s: telephonyd's backend is %q, registered %v on %q (%s), %d bars",
			name, tel.Backend, tel.Registered, tel.Operator, tel.Rat, tel.Signal)
	case !done && !fake:
		return fmt.Errorf("hal-radio wait %s: telephonyd's calls %+v", name, calls)
	case !done:
		return fmt.Errorf("hal-radio wait %s: the fake radio HAL's radio is %s, %d of its services took callbacks (%s), "+
			"calls %+v, dialled %q", name, st.Radio, st.Attached, st.Callbacks, st.Calls, st.Dialled)
	case what == "registered":
		fmt.Fprintf(r.Out, "PHONE-HAL-RADIO registered (telephonyd on %s: %s, %s, %d bars)\n", tel.Backend, tel.Operator, tel.Rat, tel.Signal)
	case what == "call":
		fmt.Fprintf(r.Out, "PHONE-HAL-RADIO call %s (telephonyd's calls %+v)\n", arg, calls)
	default:
		fmt.Fprintf(r.Out, "PHONE-HAL-RADIO %s (radio %s, %d services with callbacks: %s; dialled %q, answered %d, hung up %d, rejected %d)\n",
			name, st.Radio, st.Attached, st.Callbacks, st.Dialled, st.Answered, st.HungUp, st.Rejected)
	}
	return nil
}

func (r *Runner) halRadioRing(number string) error {
	var res struct {
		Index int `json:"index"`
	}
	if err := r.halRadioTry(false, "ring", map[string]string{"number": number}, &res); err != nil {
		return fmt.Errorf("hal-radio ring: %w", err)
	}
	fmt.Fprintf(r.Out, "PHONE-HAL-RADIO ring %s (call %d)\n", number, res.Index)
	return nil
}

func (r *Runner) halRadioDial(number string) error {
	var res struct {
		CallID string `json:"call_id"`
	}
	if err := r.halRadioTry(true, svc.TelDial, map[string]string{"number": number}, &res); err != nil {
		return fmt.Errorf("hal-radio dial: %w", err)
	}
	fmt.Fprintf(r.Out, "PHONE-HAL-RADIO dial %s (telephonyd's call %s)\n", number, res.CallID)
	return nil
}

// halRadioAct answers the first call coming in, or hangs up each call.
func (r *Runner) halRadioAct(act string) error {
	var calls []halRadioTelCall
	if err := r.halRadioTry(true, svc.TelCalls, nil, &calls); err != nil {
		return fmt.Errorf("hal-radio %s: %w", act, err)
	}
	var ids []string
	for _, c := range calls {
		if act == "hangup" || c.State == "incoming" && len(ids) == 0 {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return fmt.Errorf("hal-radio %s: no call to %s among telephonyd's %+v", act, act, calls)
	}
	method := map[string]string{"answer": svc.TelAnswer, "hangup": svc.TelHangup}[act]
	for _, id := range ids {
		if err := r.halRadioTry(true, method, map[string]string{"call_id": id}, nil); err != nil {
			return fmt.Errorf("hal-radio %s %s: %w", act, id, err)
		}
	}
	fmt.Fprintf(r.Out, "PHONE-HAL-RADIO %s (telephonyd's call %s)\n", act, strings.Join(ids, ", "))
	return nil
}
