package sensor

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/wire"
)

// fakeProgram is a vendor's sensor program as docs/24 §8.6.1 describes it.
type fakeProgram struct {
	ln      net.Listener
	sensors []HubSensor
	refuse  string // the answer to every start, if not empty
	calls   chan string

	mu    sync.Mutex
	conns map[*wire.Conn]bool // true: subscribed
}

var phoneSensors = []HubSensor{
	{Name: "bmi160", Type: "accelerometer", Unit: "m/s2", Min: -39.2, Max: 39.2},
	{Name: "stk3310", Type: TypeLight, Unit: "lux", Max: 43000, Resolution: 1, RateMax: 10},
	{Name: "tsl2772", Type: TypeLight, Unit: "lux", Max: 60000},
	{Name: "stk3310-prox", Type: TypeProximity, Unit: "cm", Max: 5},
}

func startProgram(t *testing.T, path string, sensors []HubSensor, refuse string) *fakeProgram {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProgram{ln: ln, sensors: sensors, refuse: refuse, calls: make(chan string, 64), conns: map[*wire.Conn]bool{}}
	t.Cleanup(p.close)
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			c := wire.New(nc)
			p.mu.Lock()
			p.conns[c] = false
			p.mu.Unlock()
			go p.serve(c)
		}
	}()
	return p
}

func (p *fakeProgram) serve(c *wire.Conn) {
	defer func() {
		p.mu.Lock()
		delete(p.conns, c)
		p.mu.Unlock()
		c.Close()
	}()
	for {
		var r wire.RPC
		if c.Recv(&r) != nil {
			return
		}
		var a HubStartArgs
		_ = json.Unmarshal(r.Params, &a)
		resp := wire.RPC{ID: r.ID, OK: true}
		switch r.Method {
		case wire.Subscribe:
			p.mu.Lock()
			p.conns[c] = true
			p.mu.Unlock()
		case HubList:
			resp.Result, _ = json.Marshal(HubSensors{Sensors: p.sensors})
		case HubStart:
			p.calls <- fmt.Sprintf("start %s %g", a.Name, a.RateHz)
			if p.refuse != "" {
				resp = wire.RPC{ID: r.ID, Err: p.refuse}
			}
		case HubStop:
			p.calls <- "stop " + a.Name
		default:
			resp = wire.RPC{ID: r.ID, Err: "unknown method " + r.Method}
		}
		if c.Send(resp) != nil {
			return
		}
	}
}

// send is a reading for every subscriber.
func (p *fakeProgram) send(name string, values ...float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for c, sub := range p.conns {
		if sub {
			_ = c.Send(HubEvent{Event: HubSample, Name: name, Values: values, TimeNS: time.Now().UnixNano()})
		}
	}
}

// sendRaw is a line as a broken program might send it.
func (p *fakeProgram) sendRaw(v any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for c, sub := range p.conns {
		if sub {
			_ = c.Send(v)
		}
	}
}

func (p *fakeProgram) close() {
	p.ln.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.conns {
		c.Close()
	}
}

func (p *fakeProgram) expect(t *testing.T, call string) {
	t.Helper()
	select {
	case got := <-p.calls:
		if got != call {
			t.Fatalf("the program got %q, want %q", got, call)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the program never got %q", call)
	}
}

// expectReading is expect while l is read as the Shell's housekeeping
// reads it: a start the sensor skipped because nobody had asked for its
// idle time (a test held up that long in between) is asked for again.
func (p *fakeProgram) expectReading(t *testing.T, l Light, call string) {
	t.Helper()
	end := time.After(5 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case got := <-p.calls:
			if got != call {
				t.Fatalf("the program got %q, want %q", got, call)
			}
			return
		case <-tick.C:
			_, _ = l.Lux()
		case <-end:
			t.Fatalf("the program never got %q", call)
		}
	}
}

func (p *fakeProgram) quiet(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case got := <-p.calls:
		t.Fatalf("the program got %q", got)
	case <-time.After(d):
	}
}

// reads waits until the sensor reads lux.
func reads(t *testing.T, l Light, lux float64) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for {
		v, err := l.Lux()
		if err == nil && v == lux {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s reads %v, %v; want %v", l.Name(), v, err, lux)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// fails waits until the sensor fails with an error that says want.
func fails(t *testing.T, l Light, want string) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for {
		v, err := l.Lux()
		if err != nil && strings.Contains(err.Error(), want) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s reads %v, %v; want an error saying %q", l.Name(), v, err, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func sock(t *testing.T) string { return filepath.Join(t.TempDir(), "sensors.sock") }

// The first light sensor the program lists, started at the light's rate;
// its readings, not another sensor's, below zero as zero, and none that is
// not a number.
func TestHubLight(t *testing.T) {
	path := sock(t)
	p := startProgram(t, path, phoneSensors, "")
	l := OpenHubLight(path, "")
	defer l.Close()
	p.expect(t, "start stk3310 2")
	if _, err := l.Lux(); err == nil || !strings.Contains(err.Error(), "no reading") {
		t.Errorf("before the first reading: %v", err)
	}
	p.send("stk3310", 250)
	reads(t, l, 250)
	if l.Name() != "hub:stk3310" {
		t.Errorf("Name() = %q", l.Name())
	}
	p.send("tsl2772", 9)
	p.send("stk3310", -4)
	reads(t, l, 0)
	p.send("stk3310", math.NaN())
	p.sendRaw(map[string]any{"event": HubSample, "name": "stk3310", "values": []float64{}})
	p.sendRaw(map[string]any{"event": "other", "name": "stk3310", "values": []float64{77}})
	p.sendRaw("not a message")
	p.send("tsl2772", 31)
	time.Sleep(200 * time.Millisecond)
	if v, err := l.Lux(); v != 0 || err != nil {
		t.Errorf("after readings that are none of its own: %v, %v", v, err)
	}
	p.send("stk3310", 812.25)
	reads(t, l, 812.25)
	p.quiet(t, 100*time.Millisecond)
}

// The sensor the board names; none of that name, or no light sensor at
// all, fails saying what the program has.
func TestHubLightByName(t *testing.T) {
	path := sock(t)
	p := startProgram(t, path, phoneSensors, "")
	l := OpenHubLight(path, "tsl2772")
	defer l.Close()
	p.expect(t, "start tsl2772 2")
	p.send("stk3310", 5)
	p.send("tsl2772", 640)
	reads(t, l, 640)
	none := OpenHubLight(path, "ltr501")
	defer none.Close()
	fails(t, none, "no light sensor ltr501 among [bmi160 (accelerometer), stk3310 (light), tsl2772 (light), stk3310-prox (proximity)]")
	if none.Name() != "hub:ltr501" {
		t.Errorf("Name() = %q", none.Name())
	}
	path2 := sock(t)
	startProgram(t, path2, phoneSensors[:1], "")
	dark := OpenHubLight(path2, "")
	defer dark.Close()
	fails(t, dark, "no light sensor among [bmi160 (accelerometer)]")
	p.quiet(t, 100*time.Millisecond)
}

// Asked for nothing for hubIdle, the sensor stops; the next Lux starts it
// again and has the last reading until the program sends a new one.
func TestHubLightIdle(t *testing.T) {
	defer func(d time.Duration) { hubIdle = d }(hubIdle)
	hubIdle = 300 * time.Millisecond
	path := sock(t)
	p := startProgram(t, path, phoneSensors, "")
	l := OpenHubLight(path, "")
	defer l.Close()
	p.expectReading(t, l, "start stk3310 2")
	p.send("stk3310", 120)
	reads(t, l, 120)
	p.expect(t, "stop stk3310")
	if v, err := l.Lux(); v != 120 || err != nil {
		t.Errorf("stopped: %v, %v", v, err)
	}
	p.expectReading(t, l, "start stk3310 2")
	p.send("stk3310", 90)
	reads(t, l, 90)
}

// Opened before the program runs, the sensor connects once it does, and
// again after the program went away and came back.
func TestHubLightReconnect(t *testing.T) {
	defer func(d time.Duration) { hubRetry = d }(hubRetry)
	hubRetry = 20 * time.Millisecond
	path := sock(t)
	l := OpenHubLight(path, "")
	defer l.Close()
	fails(t, l, "sensor program: dial unix")
	p := startProgram(t, path, phoneSensors, "")
	p.expect(t, "start stk3310 2")
	p.send("stk3310", 30)
	reads(t, l, 30)
	p.close()
	fails(t, l, "sensor program: ")
	p = startProgram(t, path, phoneSensors, "")
	p.expect(t, "start stk3310 2")
	p.send("stk3310", 40)
	reads(t, l, 40)
	l.Close()
	fails(t, l, "use of closed network connection")
}

// A start the program refuses fails saying why.
func TestHubLightRefused(t *testing.T) {
	path := sock(t)
	p := startProgram(t, path, phoneSensors, "the hub is resetting")
	l := OpenHubLight(path, "")
	defer l.Close()
	p.expect(t, "start stk3310 2")
	fails(t, l, "sensor program: start stk3310: the hub is resetting")
}

// The board's backend: the sensor program, or an IIO device, or none.
func TestOpen(t *testing.T) {
	root := t.TempDir()
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	if l := Open(BackendIIO, ""); l != nil {
		t.Fatalf("Open(iio) with no IIO light sensor = %v", l)
	}
	if l := Open("", ""); l != nil {
		t.Fatalf("Open() with no IIO light sensor = %v", l)
	}
	fakeIIO(t, root, "iio:device0", map[string]string{"name": "tsl2772", "in_illuminance_input": "52"})
	if l, ok := Open("", "").(*IIO); !ok || l.Name() != "tsl2772" {
		t.Errorf("Open() = %v", l)
	}
	if l, ok := Open(BackendIIO, "tsl2772").(*IIO); !ok || l.Name() != "tsl2772" {
		t.Errorf("Open(iio, tsl2772) = %v", l)
	}
	l, ok := Open(BackendHub, "stk3310").(*HubLight)
	if !ok || l.path != HubSock || l.want != "stk3310" {
		t.Fatalf("Open(hub, stk3310) = %#v", l)
	}
	l.Close()
	if _, err := l.Lux(); err == nil {
		t.Error("a closed sensor reads")
	}
}
