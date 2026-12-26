package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kario-os/kario/wire"
)

// fakeRadioHAL plays phone-hal-fakeradio's socket: the state it gives
// moves on with each question, as telephonyd's calls through the relay
// would move it.
type fakeRadioHAL struct {
	mu     sync.Mutex
	st     halRadioState
	asked  int
	on     int // the question from which the radio is on
	rings  []string
	refuse string
}

func (f *fakeRadioHAL) serve(method string, params json.RawMessage) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "state":
		f.asked++
		if f.asked >= f.on {
			f.st.Radio = "on"
		}
		return f.st, nil
	case "ring":
		if f.refuse != "" {
			return nil, errors.New(f.refuse)
		}
		var p struct{ Number string }
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		f.rings = append(f.rings, p.Number)
		return map[string]int{"index": len(f.rings)}, nil
	}
	return nil, fmt.Errorf("unknown method %s", method)
}

// fakeRadioTel plays the system's telephonyd on the android-radio backend:
// its calls move as the fake radio HAL's would through the relay, a call
// dialled active at the next question, the HAL's ring a call coming in.
type fakeRadioTel struct {
	mu       sync.Mutex
	hal      *fakeRadioHAL
	st       halRadioTel
	calls    []halRadioTelCall
	rang     int
	asked    []string
	dialling string
}

func (f *fakeRadioTel) serve(method string, params json.RawMessage) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p struct {
		Number string `json:"number"`
		CallID string `json:"call_id"`
	}
	_ = json.Unmarshal(params, &p)
	f.asked = append(f.asked, strings.TrimSpace(method+" "+p.Number+p.CallID))
	switch method {
	case "status":
		return f.st, nil
	case "calls":
		if f.hal != nil {
			f.hal.mu.Lock()
			rings := f.hal.rings
			f.hal.mu.Unlock()
			for ; f.rang < len(rings); f.rang++ {
				f.calls = append(f.calls, halRadioTelCall{ID: fmt.Sprint(len(f.asked)), Number: rings[f.rang], Dir: "in", State: "incoming"})
			}
		}
		calls := slices.Clone(f.calls)
		for i := range f.calls {
			if f.calls[i].State == "dialing" {
				f.calls[i].State = "active"
			}
		}
		return calls, nil
	case "dial":
		if slices.ContainsFunc(f.calls, func(c halRadioTelCall) bool { return c.State == "dialing" || c.State == "alerting" }) {
			return nil, errors.New("another call is being set up")
		}
		id := fmt.Sprint(len(f.asked))
		f.calls = append(f.calls, halRadioTelCall{ID: id, Number: p.Number, Dir: "out", State: "dialing"})
		return map[string]string{"call_id": id}, nil
	case "answer", "hangup":
		i := slices.IndexFunc(f.calls, func(c halRadioTelCall) bool { return c.ID == p.CallID })
		switch {
		case i < 0:
			return nil, errors.New("no such call")
		case method == "hangup":
			f.calls = slices.Delete(f.calls, i, i+1)
		case f.calls[i].State != "incoming":
			return nil, errors.New("not ringing")
		default:
			f.calls[i].State = "active"
		}
		return nil, nil
	}
	return nil, fmt.Errorf("unknown method %s", method)
}

// serveFake serves handler on a socket name until the test ends.
func serveFake(t *testing.T, name string, handler wire.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "radio-")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go wire.ServeConn(wire.New(nc), handler)
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		os.RemoveAll(dir)
	})
	return path
}

// startFakeRadioHAL points the steps at f until the test ends.
func startFakeRadioHAL(t *testing.T, f *fakeRadioHAL) {
	t.Helper()
	old := halRadioPath
	t.Cleanup(func() { halRadioPath = old })
	halRadioPath = serveFake(t, "hal-fakeradio.sock", f.serve)
}

// startFakeRadioTel points the steps' telephonyd at f until the test ends.
func startFakeRadioTel(t *testing.T, f *fakeRadioTel) {
	t.Helper()
	old := halRadioTelephonyd
	t.Cleanup(func() { halRadioTelephonyd = old })
	halRadioTelephonyd = serveFake(t, "telephonyd.sock", f.serve)
}

func radioRunner(t *testing.T, modem string) (*Runner, *strings.Builder) {
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.C.cfg.SKU.Modem = modem
	return r, &out
}

func TestHalRadioSteps(t *testing.T) {
	f := &fakeRadioHAL{st: halRadioState{Radio: "off", Attached: 6, Callbacks: "ok", Dialled: []string{"10010"}, Answered: 1, HungUp: 2}, on: 3}
	startFakeRadioHAL(t, f)
	tel := &fakeRadioTel{hal: f, st: halRadioTel{Backend: "android-radio", Registered: true, Operator: "Kario Mobile", Rat: "4G", Signal: 4}}
	startFakeRadioTel(t, tel)
	r, out := radioRunner(t, "android-radio")
	r.Run("== radio\nrequire-hal-radio\nhal-radio wait on 5000\nhal-radio wait registered\nhal-radio dial 10010\n" +
		"hal-radio wait dialled 10010\nhal-radio wait call active 3000\nhal-radio hangup\nhal-radio wait idle 3000\n" +
		"hal-radio ring 13900001234\nhal-radio wait call incoming\nhal-radio answer\nhal-radio wait call active\n" +
		"hal-radio hangup\nhal-radio wait idle\n")
	if got := caseLine(r.Cases); got != "radio PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	for _, want := range []string{
		`PHONE-HAL-RADIO on (radio on, 6 services with callbacks: ok; dialled ["10010"], answered 1, hung up 2, rejected 0)`,
		"PHONE-HAL-RADIO registered (telephonyd on android-radio: Kario Mobile, 4G, 4 bars)",
		"PHONE-HAL-RADIO dial 10010 (telephonyd's call ",
		"PHONE-HAL-RADIO dialled 10010 (",
		"Number:10010 Dir:out State:active}])",
		"PHONE-HAL-RADIO hangup (telephonyd's call ",
		"PHONE-HAL-RADIO idle (",
		"PHONE-HAL-RADIO ring 13900001234 (call 1)",
		"Number:13900001234 Dir:in State:incoming}])",
		"PHONE-HAL-RADIO answer (telephonyd's call ",
		"Number:13900001234 Dir:in State:active}])",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	f.mu.Lock()
	if f.asked < 3 || strings.Join(f.rings, "|") != "13900001234" {
		t.Errorf("asked %d times, rang %q", f.asked, f.rings)
	}
	f.mu.Unlock()
	tel.mu.Lock()
	defer tel.mu.Unlock()
	var acts []string
	for _, a := range tel.asked {
		if a != "status" && a != "calls" {
			acts = append(acts, a)
		}
	}
	if !regexp.MustCompile(`^dial 10010\|hangup \d+\|answer \d+\|hangup \d+$`).MatchString(strings.Join(acts, "|")) || len(tel.calls) != 0 {
		t.Errorf("telephonyd was asked %q, has calls %+v", tel.asked, tel.calls)
	}
}

// Callbacks that do not say they are version 1 are not the relay's
// promise kept: a vendor's service may refuse them.
func TestHalRadioWaitFails(t *testing.T) {
	f := &fakeRadioHAL{st: halRadioState{Radio: "on", Attached: 6, Callbacks: "voice Indication: version 0, hash not told",
		Calls: []halRadioCall{{Index: 1, State: "active", Number: "10010"}}}}
	startFakeRadioHAL(t, f)
	for _, c := range []struct{ step, want string }{
		{"hal-radio wait on 300", "hal-radio wait on: the fake radio HAL's radio is on, 6 of its services took callbacks (voice Indication: version 0, hash not told)"},
		{"hal-radio wait dialled 10010 300", `hal-radio wait dialled 10010: the fake radio HAL's radio is on, 6 of its services took callbacks (voice Indication: version 0, hash not told), calls [{Index:1 State:active Incoming:false Number:10010}], dialled []`},
		{"hal-radio wait idle 300", "calls [{Index:1 State:active Incoming:false Number:10010}]"},
	} {
		r, out := radioRunner(t, "android-radio")
		r.Run("== radio\n" + c.step + "\n")
		if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "radio FAIL" || !strings.Contains(m, c.want) {
			t.Errorf("%s: got %s: %q, want %q\n%s", c.step, got, m, c.want, out.String())
		}
	}
	f.mu.Lock()
	f.refuse = "ring: the radio is off"
	f.mu.Unlock()
	r, out := radioRunner(t, "android-radio")
	r.Run("== radio\nhal-radio ring 10086\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "radio FAIL" || !strings.Contains(m, "hal-radio ring: ring: the radio is off") {
		t.Errorf("got %s: %q\n%s", got, m, out.String())
	}
}

// telephonyd on another backend, or not registered on the fake's network
// with its signal, is not the relay's path; nor is a call that does not
// reach the state waited for.
func TestHalRadioTelFails(t *testing.T) {
	startFakeRadioHAL(t, &fakeRadioHAL{st: halRadioState{Radio: "on", Attached: 6, Callbacks: "ok"}})
	old := halRadioTelephonyd
	t.Cleanup(func() { halRadioTelephonyd = old })
	halRadioTelephonyd = filepath.Join(t.TempDir(), "none.sock")
	r, out := radioRunner(t, "android-radio")
	r.Run("== radio\nhal-radio wait registered 300\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "radio FAIL" || !strings.Contains(m, "hal-radio wait registered: telephonyd: dial unix ") {
		t.Errorf("got %s: %q\n%s", got, m, out.String())
	}
	startFakeRadioTel(t, &fakeRadioTel{st: halRadioTel{Backend: "sim", Registered: true, Operator: "\u4e2d\u56fd\u79fb\u52a8", Rat: "4G", Signal: 3},
		calls: []halRadioTelCall{{ID: "7", Number: "152", Dir: "out", State: "alerting"}}})
	for _, c := range []struct{ step, want string }{
		{"hal-radio wait registered 300", "hal-radio wait registered: telephonyd's backend is \"sim\", registered true on \"\u4e2d\u56fd\u79fb\u52a8\" (4G), 3 bars"},
		{"hal-radio wait call active 300", "hal-radio wait call active: telephonyd's calls [{ID:7 Number:152 Dir:out State:alerting}]"},
		{"hal-radio wait idle 300", "hal-radio wait idle: telephonyd's calls [{ID:7 Number:152 Dir:out State:alerting}]"},
		{"hal-radio answer", "hal-radio answer: no call to answer among telephonyd's [{ID:7 Number:152 Dir:out State:alerting}]"},
		{"hal-radio dial 10086", "hal-radio dial: telephonyd: another call is being set up"},
	} {
		r, out := radioRunner(t, "android-radio")
		r.Run("== radio\n" + c.step + "\n")
		if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "radio FAIL" || !strings.Contains(m, c.want) {
			t.Errorf("%s: got %s: %q, want %q\n%s", c.step, got, m, c.want, out.String())
		}
	}
}

func TestHalRadioUsage(t *testing.T) {
	startFakeRadioHAL(t, &fakeRadioHAL{})
	for _, step := range []string{"hal-radio", "hal-radio ring", "hal-radio ring 1 2", "hal-radio wait", "hal-radio wait dialled",
		"hal-radio wait on soon", "hal-radio wait idle 300 400", "hal-radio wait off", "hal-radio dance", "hal-radio wait call",
		"hal-radio wait call ringing", "hal-radio wait registered 1 2", "hal-radio dial", "hal-radio dial 1 2", "hal-radio answer 1",
		"hal-radio hangup now"} {
		r, out := radioRunner(t, "android-radio")
		r.Run("== radio\n" + step + "\n")
		if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "radio FAIL" || !strings.Contains(m, "usage: hal-radio") {
			t.Errorf("%s: got %s: %q\n%s", step, got, m, out.String())
		}
	}
}

// The plain emulator's image has the fake radio HAL, but telephonyd on the
// simulated baseband: the case is for yocto/kas/radio-qemu.yml's.
func TestHalRadioSkips(t *testing.T) {
	old := halRadioPath
	t.Cleanup(func() { halRadioPath = old })
	halRadioPath = filepath.Join(t.TempDir(), "none.sock")
	r, out := radioRunner(t, "android-radio")
	r.Run("== radio\nrequire-hal-radio\nhal-radio wait on\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "radio SKIP" || !strings.Contains(m, "needs hal-radio: no phone-hal-fakeradio") {
		t.Fatalf("got %s: %s\n%s", got, m, out.String())
	}
	startFakeRadioHAL(t, &fakeRadioHAL{})
	r, out = radioRunner(t, "sim")
	r.Run("== radio\nrequire-hal-radio\nhal-radio wait on\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "radio SKIP" ||
		!strings.Contains(m, `needs hal-radio: the SKU's modem is "sim", not android-radio (yocto/kas/radio-qemu.yml)`) {
		t.Fatalf("got %s: %s\n%s", got, m, out.String())
	}
}
