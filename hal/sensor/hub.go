package sensor

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/wire"
)

// A sensor program outside Kario (a vendor's sensor HAL in front of a
// sensor hub, docs/24 §8.6.1) serves its sensors on a Unix socket in
// wire's framing: Kario asks with requests ({"id", "method", "params"},
// answered by id), and after wire.Subscribe the program sends each
// reading as a line of its own, a HubEvent without an id. The board says
// which phones have one (`sensors = "hub"`, tools/sku.py).
//
// Methods: HubList answers HubSensors, the program's sensors with their
// types and ranges; HubStart {name, rate_hz} starts one, which then sends
// at most rate_hz readings a second (a sensor that reports on change, as
// light and proximity sensors do, sends fewer); HubStop {name} stops it.
// A reading's TimeNS is CLOCK_BOOTTIME, as the kernel's and Android's
// sensor events are timed.
const (
	HubSock   = "/run/phone-sensors/sensors.sock"
	HubList   = "list"
	HubStart  = "start"
	HubStop   = "stop"
	HubSample = "sample"
)

// The sensor types a program may list. Light: Values[0] in lux.
// Proximity: Values[0] the distance in cm, near when below the sensor's
// Max (a sensor that only tells near from far reports 0 or Max), as
// Android's proximity sensors report it.
const (
	TypeLight     = "light"
	TypeProximity = "proximity"
)

// The backends a board chooses (sku.json's "sensors"): the kernel's IIO
// devices (the default), or a sensor program on HubSock.
const (
	BackendIIO = "iio"
	BackendHub = "hub"
)

// Open is the board's light sensor called name (any, when empty): through
// the sensor program on a board whose backend is BackendHub, which the
// Shell may open before the program runs; else the IIO device OpenLight
// finds, or nil.
func Open(backend, name string) Light {
	if backend == BackendHub {
		return OpenHubLight(HubSock, name)
	}
	if s := OpenLight(name); s != nil {
		return s
	}
	return nil
}

// HubSensor is one sensor in HubList's answer.
type HubSensor struct {
	Name       string  `json:"name"`
	Type       string  `json:"type"`
	Unit       string  `json:"unit,omitempty"`
	Min        float64 `json:"min"`
	Max        float64 `json:"max"`
	Resolution float64 `json:"resolution,omitempty"`
	// RateMax: the most readings a second it can send; 0: unknown.
	RateMax float64 `json:"rate_max_hz,omitempty"`
}

type HubSensors struct {
	Sensors []HubSensor `json:"sensors"`
}

type HubStartArgs struct {
	Name   string  `json:"name"`
	RateHz float64 `json:"rate_hz,omitempty"`
}

// HubEvent is a reading (Event HubSample).
type HubEvent struct {
	Event  string    `json:"event"`
	Name   string    `json:"name"`
	Values []float64 `json:"values"`
	TimeNS int64     `json:"time_ns"`
}

// The light sensor through a sensor program: started at hubLightRate,
// stopped once nobody has asked for hubIdle (the Shell reads it at the
// housekeeping while the screen is on), started again by the next Lux.
var (
	hubLightRate = 2.0
	hubIdle      = 30 * time.Second
	hubRetry     = time.Second
)

// hubMsg is what comes on the socket: an answer (ID) or a reading.
type hubMsg struct {
	wire.RPC
	HubEvent
}

const (
	hubIDSubscribe = 1 + iota
	hubIDList
	hubIDStart
	hubIDStop
)

// HubLight is the ambient light sensor of a sensor program. It connects in
// the background and again whenever the program goes away, so the Shell
// may open it before the program runs; Lux never waits for the program.
type HubLight struct {
	path, want  string
	rate        float64
	idle, retry time.Duration
	poke        chan struct{}
	closed      chan struct{}
	once        sync.Once

	mu      sync.Mutex
	name    string // the sensor taken from the list
	lux     float64
	have    bool
	err     error
	asked   time.Time
	started bool
}

// OpenHubLight is the light sensor called name (any, when empty) of the
// sensor program serving path.
func OpenHubLight(path, name string) *HubLight {
	h := &HubLight{path: path, want: name, rate: hubLightRate, idle: hubIdle, retry: hubRetry,
		poke: make(chan struct{}, 1), closed: make(chan struct{}),
		asked: time.Now(), err: errors.New("no reading from the sensor program yet")}
	go h.run()
	return h
}

func (h *HubLight) Name() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.name != "" {
		return "hub:" + h.name
	}
	if h.want != "" {
		return "hub:" + h.want
	}
	return "hub"
}

// Lux is the last reading; while the sensor was stopped for being idle,
// the one before it stopped, until the program sends a new one.
func (h *HubLight) Lux() (float64, error) {
	h.mu.Lock()
	h.asked = time.Now()
	lux, have, err, started := h.lux, h.have, h.err, h.started
	h.mu.Unlock()
	if !started {
		select {
		case h.poke <- struct{}{}:
		default:
		}
	}
	if !have {
		return 0, err
	}
	return lux, nil
}

// Close ends the connection; Lux fails from then on.
func (h *HubLight) Close() {
	h.once.Do(func() { close(h.closed) })
}

func (h *HubLight) run() {
	for {
		nc, err := net.Dial("unix", h.path)
		if err == nil {
			err = h.serve(wire.New(nc))
			nc.Close()
		}
		h.mu.Lock()
		h.name, h.have, h.started = "", false, false
		h.err = fmt.Errorf("sensor program: %w", err)
		h.mu.Unlock()
		select {
		case <-h.closed:
			return
		case <-time.After(h.retry):
		}
	}
}

// hubRecv reads conn's messages in a goroutine of its own until done is
// called: each on in, and the error that ends the connection on ended.
func hubRecv(conn *wire.Conn) (in <-chan hubMsg, ended <-chan error, done func()) {
	msgs, end, gone := make(chan hubMsg), make(chan error, 1), make(chan struct{})
	go func() {
		for {
			var m hubMsg
			if err := conn.Recv(&m); err != nil {
				// A whole line that is no message: the next may be.
				var syntax *json.SyntaxError
				var typ *json.UnmarshalTypeError
				if errors.As(err, &syntax) || errors.As(err, &typ) {
					continue
				}
				end <- err
				return
			}
			select {
			case msgs <- m:
			case <-gone:
				return
			}
		}
	}()
	return msgs, end, func() { close(gone) }
}

// serve runs one connection to the program until it ends or Close.
func (h *HubLight) serve(conn *wire.Conn) error {
	conn.RefuseFiles()
	in, ended, done := hubRecv(conn)
	defer done()
	if err := conn.Send(wire.RPC{ID: hubIDSubscribe, Method: wire.Subscribe}); err != nil {
		return err
	}
	if err := conn.Send(wire.RPC{ID: hubIDList, Method: HubList}); err != nil {
		return err
	}
	tick := time.NewTicker(h.idle / 3)
	defer tick.Stop()
	for {
		var err error
		select {
		case <-h.closed:
			return net.ErrClosed
		case err = <-ended:
			return err
		case m := <-in:
			err = h.take(conn, m)
		case <-h.poke:
			err = h.start(conn)
		case <-tick.C:
			h.mu.Lock()
			idle := h.started && time.Since(h.asked) >= h.idle
			if idle {
				h.started = false
			}
			name := h.name
			h.mu.Unlock()
			if idle {
				err = conn.Send(wire.RPC{ID: hubIDStop, Method: HubStop, Params: params(HubStartArgs{Name: name})})
			}
		}
		if err != nil {
			return err
		}
	}
}

// take handles one message from the program.
func (h *HubLight) take(conn *wire.Conn, m hubMsg) error {
	switch {
	case m.ID == hubIDList:
		var l HubSensors
		err := decode(m.RPC, &l)
		var s HubSensor
		if err == nil {
			s, err = hubPick(l.Sensors, TypeLight, h.want)
		}
		h.mu.Lock()
		h.name = s.Name
		if err != nil {
			h.err = err
		}
		h.mu.Unlock()
		if err != nil {
			return nil
		}
		return h.start(conn)
	case m.ID == hubIDStart && m.Err != "":
		h.mu.Lock()
		h.started, h.err = false, fmt.Errorf("sensor program: start %s: %s", h.name, m.Err)
		h.mu.Unlock()
	case m.ID == 0 && m.Event == HubSample:
		h.mu.Lock()
		defer h.mu.Unlock()
		if m.Name != h.name || h.name == "" || len(m.Values) == 0 || math.IsNaN(m.Values[0]) || math.IsInf(m.Values[0], 0) {
			return nil
		}
		h.lux, h.have = math.Max(m.Values[0], 0), true
	}
	return nil
}

// ErrNoSensor is a sensor program's list without the sensor asked for
// (errors.Is): the phone has none such, and asking again gives none.
var ErrNoSensor = errors.New("sensor program: no such sensor")

// noSensor is ErrNoSensor saying which sensor and what the list has.
type noSensor string

func (e noSensor) Error() string        { return string(e) }
func (e noSensor) Is(target error) bool { return target == ErrNoSensor }

// hubPick is the sensor of type typ the board names (want), or the first
// one of that type listed.
func hubPick(sensors []HubSensor, typ, want string) (HubSensor, error) {
	var all []string
	for _, s := range sensors {
		if s.Type == typ && (want == "" || s.Name == want) {
			return s, nil
		}
		all = append(all, s.Name+" ("+s.Type+")")
	}
	what := "no " + typ + " sensor"
	if want != "" {
		what += " " + want
	}
	return HubSensor{}, noSensor(fmt.Sprintf("sensor program: %s among [%s]", what, strings.Join(all, ", ")))
}

// start starts the sensor taken, unless it runs or none was taken yet.
func (h *HubLight) start(conn *wire.Conn) error {
	h.mu.Lock()
	name, begin := h.name, !h.started && h.name != "" && time.Since(h.asked) < h.idle
	if begin {
		h.started = true
	}
	h.mu.Unlock()
	if !begin {
		return nil
	}
	return conn.Send(wire.RPC{ID: hubIDStart, Method: HubStart, Params: params(HubStartArgs{Name: name, RateHz: h.rate})})
}

func params(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// decode is an answer's result, or its refusal.
func decode(r wire.RPC, out any) error {
	if !r.OK {
		return fmt.Errorf("sensor program: %s", r.Err)
	}
	return json.Unmarshal(r.Result, out)
}
