package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kario-os/kario/hal/sensor"
	"github.com/kario-os/kario/wire"
)

// The sensors HAL's bridge (halhost/src/sensorbridge.c,
// docs/24-sku-framework.md §8.10.4) as hal/sensor reaches it on the
// emulator: phone-hal-sensors on hal/sensor's socket, in front of the fake
// sensors HAL phone-hal-fake-sensors registers on the HAL host's binder.
const halSensorsUnit = "phone-hal-fake-sensors.service"

// halSensorsPath and halSensorsKill: tests point them elsewhere.
var (
	halSensorsPath = sensor.HubSock
	halSensorsKill = syscall.Kill
)

// What the fake sensors HAL logs (halhost/src/fakesensors.c), and the rate
// the step starts a sensor at (the fake's light reads at most 5 a second).
const (
	fakeSensorsInitialized = "phone-hal-fake-sensors: initialized"
	fakeSensorsHandled     = "phone-hal-fake-sensors: the bridge handled "
	fakeSensorsUnhandled   = "phone-waking readings not handled within a second"
	halSensorsRate         = 5.0
	// halSensorsKept: the readings kept of each sensor since its start.
	halSensorsKept = 64
)

// halSensorsOff says why there is no fake sensors HAL behind the bridge to
// test, "" when there is one.
func halSensorsOff() string {
	if _, err := os.Stat(halSensorsPath); err != nil {
		return "no phone-hal-sensors: " + err.Error()
	}
	if _, err := unitPID(halSensorsUnit); err != nil {
		return err.Error()
	}
	return ""
}

// halSensorsMsg is what comes from the bridge: an answer or a reading.
type halSensorsMsg struct {
	wire.RPC
	sensor.HubEvent
}

// sensorHal is the step's connection to the bridge, made as hal/sensor
// makes one (subscribed, then the list), from the case's first read until
// its end or the fake HAL's restart, after which the bridge has dropped it.
type sensorHal struct {
	conn    *wire.Conn
	answers chan wire.RPC
	ended   chan struct{}
	err     error // why it ended, once ended is closed

	mu  sync.Mutex
	got map[string][]float64 // each sensor's readings since its start, the latest

	id      int
	pending map[int]wire.RPC
	sensors []sensor.HubSensor
	// readAt: when the last read began (monotonic), whose readings the
	// fake HAL's log is to count after it.
	readAt time.Duration
}

func dialSensorHal(path string) (*sensorHal, error) {
	nc, err := net.Dial("unix", path)
	if err != nil {
		return nil, err
	}
	h := &sensorHal{conn: wire.New(nc), answers: make(chan wire.RPC, 8), ended: make(chan struct{}),
		got: map[string][]float64{}, pending: map[int]wire.RPC{}}
	h.conn.RefuseFiles()
	go h.recv()
	return h, nil
}

// recv takes the bridge's lines until the connection ends: the readings
// kept, never waiting for the step, which a reader that stops would have
// the bridge drop it for.
func (h *sensorHal) recv() {
	defer close(h.ended)
	for {
		var m halSensorsMsg
		if err := h.conn.Recv(&m); err != nil {
			var syntax *json.SyntaxError
			var typ *json.UnmarshalTypeError
			if errors.As(err, &syntax) || errors.As(err, &typ) {
				continue
			}
			h.err = err
			return
		}
		if m.ID != 0 {
			h.answers <- m.RPC
			continue
		}
		if m.Event != sensor.HubSample || len(m.Values) == 0 {
			continue
		}
		h.mu.Lock()
		vs := append(h.got[m.Name], m.Values[0])
		h.got[m.Name] = vs[max(0, len(vs)-halSensorsKept):]
		h.mu.Unlock()
	}
}

func (h *sensorHal) close() { h.conn.Close() }

func (h *sensorHal) gone() error {
	select {
	case <-h.ended:
		return fmt.Errorf("the bridge ended the connection: %v", h.err)
	default:
		return nil
	}
}

// send sends a request, its id for answer.
func (h *sensorHal) send(method string, params any) (int, error) {
	h.id++
	var raw json.RawMessage
	if params != nil {
		raw, _ = json.Marshal(params)
	}
	return h.id, h.conn.Send(wire.RPC{ID: h.id, Method: method, Params: raw})
}

// answer is the answer to request id, if it came.
func (h *sensorHal) answer(id int) (wire.RPC, bool) {
	for {
		select {
		case a := <-h.answers:
			h.pending[a.ID] = a
			continue
		default:
		}
		a, ok := h.pending[id]
		delete(h.pending, id)
		return a, ok
	}
}

func (h *sensorHal) readings(name string) []float64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]float64(nil), h.got[name]...)
}

func (h *sensorHal) forget(name string) {
	h.mu.Lock()
	delete(h.got, name)
	h.mu.Unlock()
}

// sensorOf is the first listed sensor of that type, as hal/sensor takes it.
func (h *sensorHal) sensorOf(typ string) (sensor.HubSensor, error) {
	var all []string
	for _, s := range h.sensors {
		if s.Type == typ {
			return s, nil
		}
		all = append(all, s.Name+" ("+s.Type+")")
	}
	return sensor.HubSensor{}, fmt.Errorf("the bridge lists no %s sensor: [%s]", typ, strings.Join(all, ", "))
}

const sensorHalUsage = "usage: sensor-hal list <name> | <name>... [ms] | read <type> <value>[/<value>...] [ms] | " +
	"stop <type> [ms] | acked [ms] | restart [ms] | shell [ms]"

// sensorHalStep is the step sensor-hal:
//
//	sensor-hal list <name> | <name>... [ms]   the bridge lists those sensors, in that order
//	sensor-hal read <type> <v>[/<v>...] [ms]  the type's first sensor started on the step's connection reads each value
//	sensor-hal stop <type> [ms]               stopped: answered, and the fake HAL logs it off
//	sensor-hal acked [ms]                     the fake HAL logs that the bridge handled the phone-waking readings
//	                                          since the last read, and none went unhandled
//	sensor-hal restart [ms]                   the fake HAL killed; systemd's next process initialized anew, listed again
//	sensor-hal shell [ms]                     the Shell's own light sensor is the bridge's and reads what the fake sends
func (r *Runner) sensorHalStep(arg string) error {
	verb, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	rest = strings.TrimSpace(rest)
	if verb == "read" {
		// Not lastNum: a lone value ("read proximity 5") is no wait.
		return r.sensorHalReadArgs(strings.Fields(rest))
	}
	rest, ms := lastNum(rest, 15000)
	if n, err := strconv.Atoi(rest); err == nil {
		rest, ms = "", n
	}
	switch {
	case verb == "list" && rest != "":
		var want []string
		for _, n := range strings.Split(rest, "|") {
			if n = strings.TrimSpace(n); n == "" {
				return errors.New(sensorHalUsage)
			}
			want = append(want, n)
		}
		return r.sensorHalList(want, ms)
	case verb == "stop" && len(strings.Fields(rest)) == 1:
		return r.sensorHalStop(rest, ms)
	case verb == "acked" && rest == "":
		return r.sensorHalAcked(ms)
	case verb == "restart" && rest == "":
		return r.sensorHalRestart(ms)
	case verb == "shell" && rest == "":
		return r.sensorHalShell(ms)
	}
	return errors.New(sensorHalUsage)
}

// sensorHalReadArgs takes read's words: <type> <values> [ms].
func (r *Runner) sensorHalReadArgs(f []string) error {
	if len(f) < 2 || len(f) > 3 {
		return errors.New(sensorHalUsage)
	}
	ms := 15000
	if len(f) == 3 {
		n, err := strconv.Atoi(f[2])
		if err != nil || n <= 0 {
			return errors.New(sensorHalUsage)
		}
		ms = n
	}
	var want []float64
	for _, v := range strings.Split(f[1], "/") {
		x, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) {
			return errors.New(sensorHalUsage)
		}
		want = append(want, x)
	}
	return r.sensorHalRead(f[0], want, ms)
}

// sensorHalList calls list on a fresh connection until it answers (the
// bridge takes none before the HAL is up) within ms.
func (r *Runner) sensorHalList(want []string, ms int) error {
	var got sensor.HubSensors
	var last error = errors.New("no answer")
	var tried time.Time
	_, ok := r.waitFor(func(string) bool {
		if time.Since(tried) < 250*time.Millisecond {
			return false
		}
		tried = time.Now()
		got = sensor.HubSensors{}
		c, err := wire.Dial(halSensorsPath)
		if err != nil {
			last = err
			return false
		}
		defer c.Close()
		if last = c.CallTimeout(sensor.HubList, nil, &got, time.Duration(2000*max(1, r.Scale))*time.Millisecond); last != nil {
			return false
		}
		return true
	}, ms)
	if !ok {
		return fmt.Errorf("sensor-hal list: %w", last)
	}
	var names, shown []string
	for _, s := range got.Sensors {
		names = append(names, s.Name)
		shown = append(shown, fmt.Sprintf("%q (%s, %s, %g–%g)", s.Name, s.Type, s.Unit, s.Min, s.Max))
	}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		return fmt.Errorf("sensor-hal list: the bridge lists %s, not %q", strings.Join(shown, ", "), want)
	}
	fmt.Fprintf(r.Out, "PHONE-SENSOR-HAL list: %s\n", strings.Join(shown, ", "))
	return nil
}

// sensorHalConn is the step's connection, made (subscribed and listed)
// when there is none or the bridge ended it.
func (r *Runner) sensorHalConn(ms int) (*sensorHal, error) {
	if h := r.sensorHal; h != nil {
		if h.gone() == nil {
			return h, nil
		}
		h.close()
		r.sensorHal = nil
	}
	var h *sensorHal
	var last error = errors.New("no answer")
	var list int
	_, ok := r.waitFor(func(string) bool {
		if h == nil {
			var err error
			if h, err = dialSensorHal(halSensorsPath); err != nil {
				last = err
				return false
			}
			if _, last = h.send(wire.Subscribe, nil); last == nil {
				list, last = h.send(sensor.HubList, nil)
			}
			if last != nil {
				h.close()
				h = nil
				return false
			}
		}
		a, done := h.answer(list)
		if !done {
			if err := h.gone(); err != nil {
				last = err
				h.close()
				h = nil
			}
			return false
		}
		var l sensor.HubSensors
		if !a.OK {
			last = errors.New(a.Err)
		} else if last = json.Unmarshal(a.Result, &l); last == nil {
			h.sensors = l.Sensors
		}
		return last == nil
	}, ms)
	if !ok {
		if h != nil {
			h.close()
		}
		return nil, last
	}
	r.sensorHal = h
	return h, nil
}

// sensorHalAsk sends a request on h and waits for its answer within ms.
func (r *Runner) sensorHalAsk(h *sensorHal, method string, params any, ms int) error {
	id, err := h.send(method, params)
	if err != nil {
		return err
	}
	var a wire.RPC
	var done bool
	if _, ok := r.waitFor(func(string) bool {
		a, done = h.answer(id)
		return done || h.gone() != nil
	}, ms); !ok {
		return fmt.Errorf("%s: no answer", method)
	}
	if !done {
		return fmt.Errorf("%s: %w", method, h.gone())
	}
	if !a.OK {
		return fmt.Errorf("%s: %s", method, a.Err)
	}
	return nil
}

func sameReading(a, b float64) bool { return math.Abs(a-b) < 1e-3 }

// sensorHalRead starts the type's first sensor and waits for a reading of
// each value; it stays started until stopped or the case's end.
func (r *Runner) sensorHalRead(typ string, want []float64, ms int) error {
	h, err := r.sensorHalConn(ms)
	if err != nil {
		return fmt.Errorf("sensor-hal read %s: %w", typ, err)
	}
	s, err := h.sensorOf(typ)
	if err != nil {
		return fmt.Errorf("sensor-hal read %s: %w", typ, err)
	}
	h.readAt = monoNow()
	h.forget(s.Name)
	began := time.Now()
	if err := r.sensorHalAsk(h, sensor.HubStart, sensor.HubStartArgs{Name: s.Name, RateHz: halSensorsRate}, ms); err != nil {
		return fmt.Errorf("sensor-hal read %s: %w", typ, err)
	}
	var got []float64
	seen := func() bool {
		for _, w := range want {
			if !hasNear(got, w) {
				return false
			}
		}
		return true
	}
	if _, ok := r.waitFor(func(string) bool {
		got = h.readings(s.Name)
		return seen() || h.gone() != nil
	}, ms); !ok || !seen() {
		why := "in time"
		if err := h.gone(); err != nil {
			why = "before " + err.Error()
		}
		return fmt.Errorf("sensor-hal read %s: %q sent %v, not each of %v %s", typ, s.Name, got, want, why)
	}
	fmt.Fprintf(r.Out, "PHONE-SENSOR-HAL read %s %q: %s %s among %d readings in %.1fs\n", typ, s.Name,
		strings.Trim(fmt.Sprint(want), "[]"), s.Unit, len(got), time.Since(began).Seconds())
	return nil
}

func hasNear(vs []float64, w float64) bool {
	for _, v := range vs {
		if sameReading(v, w) {
			return true
		}
	}
	return false
}

// fakeSensorsLine waits for a line of the fake HAL's journal holding text,
// logged at or after since (monotonic) by process pid (any: 0).
func (r *Runner) fakeSensorsLine(text string, since time.Duration, pid int, ms int) (journalEntry, error) {
	var found journalEntry
	var jerr error
	if _, ok := r.waitFor(pollEvery(unitPoll/4, func() bool {
		var out []byte
		if out, jerr = unitJournal(halSensorsUnit); jerr != nil {
			return false
		}
		for _, e := range journalLines(out) {
			if e.at >= since && (pid == 0 || e.pid == pid) && strings.Contains(e.msg, text) {
				found = e
				return true
			}
		}
		return false
	}), ms); !ok {
		if jerr != nil {
			return found, fmt.Errorf("%s: journalctl: %w", halSensorsUnit, jerr)
		}
		return found, fmt.Errorf("no line %q in %s's journal", text, halSensorsUnit)
	}
	return found, nil
}

// sensorHalStop stops the type's sensor on the step's connection; the
// fake HAL turns it off (activate off) when no other client of the
// bridge's has it on.
func (r *Runner) sensorHalStop(typ string, ms int) error {
	h := r.sensorHal
	if h == nil {
		return fmt.Errorf("sensor-hal stop %s: no sensor-hal read before it", typ)
	}
	s, err := h.sensorOf(typ)
	if err != nil {
		return fmt.Errorf("sensor-hal stop %s: %w", typ, err)
	}
	mark := monoNow()
	if err := r.sensorHalAsk(h, sensor.HubStop, sensor.HubStartArgs{Name: s.Name}, ms); err != nil {
		return fmt.Errorf("sensor-hal stop %s: %w", typ, err)
	}
	e, err := r.fakeSensorsLine(s.Name+" off", mark, 0, ms)
	if err != nil {
		return fmt.Errorf("sensor-hal stop %s: the fake HAL did not turn %q off: %w", typ, s.Name, err)
	}
	fmt.Fprintf(r.Out, "PHONE-SENSOR-HAL stop %s: the fake HAL (process %d), %.1fs after: %s\n", typ, e.pid,
		(e.at - mark).Seconds(), e.msg)
	return nil
}

// sensorHalAcked: the fake HAL heard through the wake-lock queue that the
// bridge handled the phone-waking readings it sent since the last read,
// within the second it holds its wake lock for them.
func (r *Runner) sensorHalAcked(ms int) error {
	h := r.sensorHal
	if h == nil {
		return errors.New("sensor-hal acked: no sensor-hal read before it")
	}
	e, err := r.fakeSensorsLine(fakeSensorsHandled, h.readAt, 0, ms)
	if err != nil {
		return fmt.Errorf("sensor-hal acked: %w", err)
	}
	_, count, _ := strings.Cut(e.msg, fakeSensorsHandled)
	if n, _ := strconv.Atoi(strings.SplitN(count, " ", 2)[0]); n < 1 {
		return fmt.Errorf("sensor-hal acked: the fake HAL says %q", e.msg)
	}
	out, _ := unitJournal(halSensorsUnit)
	for _, l := range journalLines(out) {
		if l.at >= h.readAt && strings.Contains(l.msg, fakeSensorsUnhandled) {
			return fmt.Errorf("sensor-hal acked: the fake HAL says %q", l.msg)
		}
	}
	fmt.Fprintf(r.Out, "PHONE-SENSOR-HAL acked: the fake HAL (process %d), %.1fs after the read began: %s\n", e.pid,
		(e.at - h.readAt).Seconds(), e.msg)
	return nil
}

// sensorHalRestart ends the fake HAL abruptly, as a crash would; systemd's
// next process registers again, the bridge initializes it anew (new
// queues) and lists its sensors again. The step's connection goes with
// the old HAL: the bridge drops every client.
func (r *Runner) sensorHalRestart(ms int) error {
	old, err := unitPID(halSensorsUnit)
	if err != nil {
		return fmt.Errorf("sensor-hal restart: %w", err)
	}
	if h := r.sensorHal; h != nil {
		h.close()
		r.sensorHal = nil
	}
	mark := monoNow()
	if err := halSensorsKill(old, syscall.SIGKILL); err != nil {
		return fmt.Errorf("sensor-hal restart: %s (process %d): %w", halSensorsUnit, old, err)
	}
	pid := 0
	if _, ok := r.waitFor(pollEvery(unitPoll/4, func() bool {
		pid, _ = unitPID(halSensorsUnit)
		return pid != 0 && pid != old
	}), ms); !ok {
		return fmt.Errorf("sensor-hal restart: systemd did not start %s again after process %d", halSensorsUnit, old)
	}
	e, err := r.fakeSensorsLine(fakeSensorsInitialized, mark, pid, ms)
	if err != nil {
		return fmt.Errorf("sensor-hal restart: the bridge did not initialize process %d: %w", pid, err)
	}
	fmt.Fprintf(r.Out, "PHONE-SENSOR-HAL restart: process %d → %d, initialized %.1fs after the kill\n", old, pid,
		(e.at - mark).Seconds())
	return nil
}

// sensorHalShell: the Shell's own light sensor is the bridge's (the
// board's sensors = "hub") and reads one of the fake's values.
func (r *Runner) sensorHalShell(ms int) error {
	als := r.C.screen.als
	if r.C.screen.alsSim || als == nil || !strings.HasPrefix(als.Name(), "hub") {
		return fmt.Errorf("sensor-hal shell: the Shell's light sensor is not the sensor program's (simulated %v)", r.C.screen.alsSim)
	}
	var lux float64
	var last error
	if _, ok := r.waitFor(func(string) bool {
		lux, last = als.Lux()
		return last == nil && (sameReading(lux, 300) || sameReading(lux, 310))
	}, ms); !ok {
		if last == nil {
			last = fmt.Errorf("it reads %g lux", lux)
		}
		return fmt.Errorf("sensor-hal shell: %s: %w", als.Name(), last)
	}
	fmt.Fprintf(r.Out, "PHONE-SENSOR-HAL shell: the Shell's light sensor %s reads %g lux\n", als.Name(), lux)
	return nil
}

// sensorHalEnd closes the step's connection at the case's end: the bridge
// stops what it started.
func (r *Runner) sensorHalEnd() {
	if r.sensorHal != nil {
		r.sensorHal.close()
		r.sensorHal = nil
	}
}
