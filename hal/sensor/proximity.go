package sensor

import (
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/wire"
)

// Proximity is the proximity sensor by the earpiece, which tells the ear
// from a hand in a call. It reads only while started, for power: from
// Start until Stop its readings come on Changes, the first as soon as it
// has one and then each change between near and far; a reading with Err
// says it failed or went away, and the next good one that it reads again.
// Start and Stop never wait for the sensor, and Changes keeps only the
// latest reading not yet taken, so the sensor never waits for its reader.
type Proximity interface {
	Start()
	Stop()
	Changes() <-chan ProximityReading
	Name() string
	// Close stops it for good; Changes is closed after.
	Close()
}

// ProximityReading: something is near the sensor (the face) or not; Err
// the sensor failed instead, ErrNoSensor where a sensor program lists no
// proximity sensor.
type ProximityReading struct {
	Near bool
	Err  error
}

// OpenProximity is the board's proximity sensor: the sensor program's on a
// board whose backend is BackendHub; else the first IIO device that
// measures proximity, near at the board's nearLevel (a raw count) where
// its driver has no near level; nil when there is none. An IIO sensor
// with no near level at all is an error: nothing tells its near from far.
func OpenProximity(backend string, nearLevel float64) (Proximity, error) {
	if backend == BackendHub {
		return OpenHubProximity(HubSock), nil
	}
	s, err := OpenIIOProximity(nearLevel)
	if s == nil {
		return nil, err
	}
	return s, nil
}

// How often an IIO proximity sensor is read while started; the rate a
// sensor program's is started at (it reports on change, so less often).
var (
	iioProxPoll = 200 * time.Millisecond
	hubProxRate = 5.0
)

// How long a sensor program's proximity sensor waits for the answer to its
// stop before it hangs up all the same.
const hubStopWait = 2 * time.Second

// proxCore is what both kinds of proximity sensor share: Start and Stop
// as a wish the sensor's goroutine takes up, and the readings' channel.
type proxCore struct {
	poke   chan struct{}
	closed chan struct{}
	once   sync.Once
	out    chan ProximityReading

	mu   sync.Mutex
	want bool
	// starts counts the starts: a stop and a start the goroutine takes up
	// as one still give a first reading.
	starts int
	// last: the last reading sent since the sensor started, if sent.
	last ProximityReading
	sent bool
}

func (p *proxCore) init() {
	p.poke, p.closed, p.out = make(chan struct{}, 1), make(chan struct{}), make(chan ProximityReading, 1)
}

func (p *proxCore) Start()                           { p.set(true) }
func (p *proxCore) Stop()                            { p.set(false) }
func (p *proxCore) Changes() <-chan ProximityReading { return p.out }
func (p *proxCore) Close()                           { p.once.Do(func() { close(p.closed) }) }

func (p *proxCore) set(on bool) {
	p.mu.Lock()
	if on && !p.want {
		p.starts++
	}
	p.want = on
	p.mu.Unlock()
	select {
	case p.poke <- struct{}{}:
	default:
	}
}

// wish: the sensor is wanted, since its start n.
func (p *proxCore) wish() (on bool, n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.want, p.starts
}

func (p *proxCore) isClosed() bool {
	select {
	case <-p.closed:
		return true
	default:
		return false
	}
}

// begin: the sensor starts; its first reading is sent, whatever it says.
func (p *proxCore) begin() {
	p.mu.Lock()
	p.sent = false
	p.mu.Unlock()
}

// report sends r unless it says what the last one sent did (a failure:
// any failure), in place of one not yet taken. Only the sensor's own
// goroutine reports.
func (p *proxCore) report(r ProximityReading) {
	p.mu.Lock()
	same := p.sent && (r.Err != nil) == (p.last.Err != nil) && (r.Err != nil || r.Near == p.last.Near)
	p.last, p.sent = r, true
	p.mu.Unlock()
	if same {
		return
	}
	for {
		select {
		case p.out <- r:
			return
		default:
		}
		select {
		case <-p.out:
		default:
		}
	}
}

// IIOProximity is a proximity sensor of the IIO subsystem: its raw count
// grows as something comes near, and at or above the near level it is
// near. Started, it is read every iioProxPoll (an interrupt when the count
// crosses the level needs threshold events, which not every driver has);
// stopped, it is not read, and the driver powers it down.
type IIOProximity struct {
	proxCore
	raw, name string
	near      float64
	poll      time.Duration
}

// OpenIIOProximity is the first IIO device that measures proximity
// (in_proximity_raw, or its first channel's in_proximity0_raw), near at
// its driver's near level (in_proximity_nearlevel, vcnl4000's from the
// device tree; 0 where the device tree gives none) or else at nearLevel;
// nil when there is none.
func OpenIIOProximity(nearLevel float64) (*IIOProximity, error) {
	ents, _ := os.ReadDir(iioRoot())
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "iio:device") {
			continue
		}
		dir := filepath.Join(iioRoot(), e.Name())
		for _, ch := range []string{"in_proximity", "in_proximity0"} {
			if !exists(filepath.Join(dir, ch+"_raw")) {
				continue
			}
			name := read(filepath.Join(dir, "name"))
			near, ok := number(filepath.Join(dir, ch+"_nearlevel"))
			if !ok || near <= 0 {
				near = nearLevel
			}
			if near <= 0 {
				return nil, fmt.Errorf("proximity sensor %s: no near level (neither its driver's %s_nearlevel nor the board's proximity_near)", name, ch)
			}
			s := &IIOProximity{raw: filepath.Join(dir, ch+"_raw"), name: name, near: near, poll: iioProxPoll}
			s.init()
			go s.run()
			return s, nil
		}
	}
	return nil, nil
}

func (s *IIOProximity) Name() string { return s.name }

func (s *IIOProximity) run() {
	defer close(s.out)
	var tick *time.Ticker
	var due <-chan time.Time
	defer func() {
		if tick != nil {
			tick.Stop()
		}
	}()
	started := 0
	for {
		select {
		case <-s.closed:
			return
		case <-s.poke:
			on, n := s.wish()
			switch {
			case on && n != started:
				started = n
				if tick == nil {
					tick = time.NewTicker(s.poll)
					due = tick.C
				}
				s.begin()
				s.read()
			case !on && tick != nil:
				tick.Stop()
				tick, due = nil, nil
			}
		case <-due:
			s.read()
		}
	}
}

func (s *IIOProximity) read() {
	raw, err := hal.ReadAttr(s.raw)
	if err != nil {
		s.report(ProximityReading{Err: fmt.Errorf("%s: %w", s.name, err)})
		return
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		s.report(ProximityReading{Err: fmt.Errorf("%s: %s reads %q", s.name, filepath.Base(s.raw), strings.TrimSpace(string(raw)))})
		return
	}
	s.report(ProximityReading{Near: v >= s.near})
}

// HubProximity is the proximity sensor of a sensor program (the first
// proximity sensor it lists), connected only while started: Start
// connects, subscribes, lists and starts it at hubProxRate; Stop stops it
// and hangs up once the program answered the stop. A program that is not
// there or goes away is a failed reading, and while started the sensor
// connects again every hubRetry.
type HubProximity struct {
	proxCore
	path     string
	rate     float64
	retry    time.Duration
	stopWait time.Duration

	nameMu sync.Mutex
	name   string // the sensor taken from the list
}

// OpenHubProximity is the proximity sensor of the sensor program serving
// path.
func OpenHubProximity(path string) *HubProximity {
	h := &HubProximity{path: path, rate: hubProxRate, retry: hubRetry, stopWait: hubStopWait}
	h.init()
	go h.run()
	return h
}

func (h *HubProximity) Name() string {
	h.nameMu.Lock()
	defer h.nameMu.Unlock()
	if h.name != "" {
		return "hub:" + h.name
	}
	return "hub"
}

func (h *HubProximity) run() {
	defer close(h.out)
	for {
		select {
		case <-h.closed:
			return
		case <-h.poke:
		}
		if on, n := h.wish(); on && !h.session(n) {
			return
		}
	}
}

// session reads the sensor from its start n until Stop (true) or Close
// (false), connecting again while the program is not there.
func (h *HubProximity) session(n int) bool {
	h.begin()
	for {
		nc, err := net.Dial("unix", h.path)
		if err == nil {
			err = h.serve(wire.New(nc), &n)
			nc.Close()
		}
		switch {
		case h.isClosed():
			return false
		case err == nil:
			return true
		}
		h.report(ProximityReading{Err: fmt.Errorf("sensor program: %w", err)})
		select {
		case <-h.closed:
			return false
		case <-h.poke:
			on, m := h.wish()
			if !on {
				return true
			}
			if m != n {
				n = m
				h.begin()
			}
		case <-time.After(h.retry):
		}
	}
}

// serve runs one connection to the program until Stop (nil), Close, or
// the connection ends; n is the start it reads for.
func (h *HubProximity) serve(conn *wire.Conn, n *int) error {
	conn.RefuseFiles()
	in, ended, done := hubRecv(conn)
	defer done()
	if err := conn.Send(wire.RPC{ID: hubIDSubscribe, Method: wire.Subscribe}); err != nil {
		return err
	}
	if err := conn.Send(wire.RPC{ID: hubIDList, Method: HubList}); err != nil {
		return err
	}
	var s HubSensor
	// now: the last reading the program sent, valid while read.
	var now ProximityReading
	read := false
	for {
		select {
		case <-h.closed:
			return net.ErrClosed
		case err := <-ended:
			return err
		case <-h.poke:
			on, m := h.wish()
			if !on {
				if s.Name != "" {
					h.stop(conn, s.Name, in, ended)
				}
				return nil
			}
			if m != *n {
				*n = m
				h.begin()
				if read {
					h.report(now)
				}
			}
		case m := <-in:
			switch {
			case m.ID == hubIDList:
				var l HubSensors
				err := decode(m.RPC, &l)
				if err == nil {
					s, err = hubPick(l.Sensors, TypeProximity, "")
				}
				if err != nil {
					// Asking again would not give it one: the
					// failure stands until the next start.
					h.report(ProximityReading{Err: err})
					continue
				}
				h.nameMu.Lock()
				h.name = s.Name
				h.nameMu.Unlock()
				if err := conn.Send(wire.RPC{ID: hubIDStart, Method: HubStart, Params: params(HubStartArgs{Name: s.Name, RateHz: h.rate})}); err != nil {
					return err
				}
			case m.ID == hubIDStart && m.Err != "":
				return fmt.Errorf("start %s: %s", s.Name, m.Err)
			case m.ID == 0 && m.Event == HubSample && s.Name != "" && m.Name == s.Name && len(m.Values) > 0 &&
				!math.IsNaN(m.Values[0]) && !math.IsInf(m.Values[0], 0):
				now, read = ProximityReading{Near: m.Values[0] < s.Max}, true
				h.report(now)
			}
		}
	}
}

// stop stops the sensor called name, ends what it sends the program (which
// reads the end after the stop, and can still answer), and returns once
// the program answered the stop, ended the connection, or did not answer
// for stopWait. Hanging up at once could fail the answer the program is
// still writing to a request before the stop (a start a sensor hub takes
// a while over), and a program that then gives the connection up never
// reads the stop: its sensor would stay on.
func (h *HubProximity) stop(conn *wire.Conn, name string, in <-chan hubMsg, ended <-chan error) {
	if conn.Send(wire.RPC{ID: hubIDStop, Method: HubStop, Params: params(HubStartArgs{Name: name})}) != nil {
		return
	}
	_ = conn.CloseWrite()
	wait := time.NewTimer(h.stopWait)
	defer wait.Stop()
	for {
		select {
		case <-h.closed:
			return
		case <-ended:
			return
		case <-wait.C:
			return
		case m := <-in:
			if m.ID == hubIDStop {
				return
			}
		}
	}
}
