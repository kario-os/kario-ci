package sensor

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal"
	"github.com/kario-os/kario/wire"
)

// next is the sensor's next reading.
func next(t *testing.T, p Proximity) ProximityReading {
	t.Helper()
	select {
	case r, ok := <-p.Changes():
		if !ok {
			t.Fatalf("%s: Changes closed", p.Name())
		}
		return r
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: no reading", p.Name())
	}
	return ProximityReading{}
}

func wantNear(t *testing.T, p Proximity, near bool) {
	t.Helper()
	if r := next(t, p); r.Err != nil || r.Near != near {
		t.Fatalf("%s: %+v, want near %v", p.Name(), r, near)
	}
}

// wantFailed: the next reading is a failure saying says, not that the
// phone has no such sensor.
func wantFailed(t *testing.T, p Proximity, says string) {
	t.Helper()
	if r := next(t, p); r.Err == nil || !strings.Contains(r.Err.Error(), says) || errors.Is(r.Err, ErrNoSensor) {
		t.Fatalf("%s: %+v, want an error saying %q, not ErrNoSensor", p.Name(), r, says)
	}
}

// wantNone: the next reading says the sensor program has no proximity
// sensor (ErrNoSensor), and says.
func wantNone(t *testing.T, p Proximity, says string) {
	t.Helper()
	if r := next(t, p); !errors.Is(r.Err, ErrNoSensor) || !strings.Contains(r.Err.Error(), says) {
		t.Fatalf("%s: %+v, want ErrNoSensor saying %q", p.Name(), r, says)
	}
}

func noReading(t *testing.T, p Proximity, d time.Duration) {
	t.Helper()
	select {
	case r := <-p.Changes():
		t.Fatalf("%s: %+v", p.Name(), r)
	case <-time.After(d):
	}
}

func closes(t *testing.T, p Proximity) {
	t.Helper()
	p.Close()
	end := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-p.Changes():
			if !ok {
				return
			}
		case <-end:
			t.Fatalf("%s: Changes still open after Close", p.Name())
		}
	}
}

// connected counts the program's connections.
func (p *fakeProgram) connected() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.conns)
}

func (p *fakeProgram) waitConnected(t *testing.T, n int) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for p.connected() != n {
		if time.Now().After(end) {
			t.Fatalf("the program has %d connections, want %d", p.connected(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The IIO device that measures proximity, near at its driver's near level;
// read only while started, each change once, the first reading after
// every start; a device that stops reading fails, and reads again.
func TestIIOProximity(t *testing.T) {
	defer func(d time.Duration) { iioProxPoll = d }(iioProxPoll)
	iioProxPoll = 10 * time.Millisecond
	root := t.TempDir()
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	fakeIIO(t, root, "iio:device0", map[string]string{"name": "stk3310", "in_illuminance_raw": "250"})
	fakeIIO(t, root, "iio:device1", map[string]string{"name": "vcnl4000", "in_illuminance_raw": "40", "in_proximity_raw": "5", "in_proximity_nearlevel": "1500"})
	raw := filepath.Join(root, "bus", "iio", "devices", "iio:device1", "in_proximity_raw")
	// A sysfs attribute reads whole: never the empty file a write in
	// place leaves for a moment.
	set := func(v string) {
		if err := os.WriteFile(raw+".new", []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(raw+".new", raw); err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenIIOProximity(800)
	if err != nil || s == nil || s.Name() != "vcnl4000" || s.near != 1500 {
		t.Fatalf("OpenIIOProximity(800) = %+v, %v", s, err)
	}
	defer s.Close()
	noReading(t, s, 100*time.Millisecond)
	s.Start()
	wantNear(t, s, false)
	set("2000")
	wantNear(t, s, true)
	set("1500")
	noReading(t, s, 100*time.Millisecond)
	set("1499")
	wantNear(t, s, false)
	s.Stop()
	time.Sleep(50 * time.Millisecond)
	for len(s.Changes()) > 0 {
		<-s.Changes()
	}
	set("3000")
	noReading(t, s, 100*time.Millisecond)
	s.Start()
	wantNear(t, s, true)
	s.Stop()
	time.Sleep(50 * time.Millisecond)
	s.Start()
	wantNear(t, s, true)
	s.Stop()
	s.Start()
	wantNear(t, s, true)
	os.Remove(raw)
	wantFailed(t, s, "vcnl4000: ")
	noReading(t, s, 100*time.Millisecond)
	set("not a number")
	noReading(t, s, 100*time.Millisecond)
	set("12")
	wantNear(t, s, false)
	set("nan")
	wantFailed(t, s, `in_proximity_raw reads "nan"`)
	set("1600")
	wantNear(t, s, true)
	closes(t, s)
}

// Where the driver gives no near level (vcnl4000's is 0 when the device
// tree has none), the board's; neither is an error; a driver's first
// channel; no proximity sensor at all is none.
func TestIIOProximityNearLevel(t *testing.T) {
	defer func(d time.Duration) { iioProxPoll = d }(iioProxPoll)
	iioProxPoll = 10 * time.Millisecond
	root := t.TempDir()
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = "/sys" })
	if s, err := OpenIIOProximity(800); s != nil || err != nil {
		t.Fatalf("no IIO devices: %+v, %v", s, err)
	}
	fakeIIO(t, root, "iio:device0", map[string]string{"name": "bmi160", "in_accel_x_raw": "12"})
	if p, err := OpenProximity(BackendIIO, 800); p != nil || err != nil {
		t.Fatalf("no proximity sensor: OpenProximity(iio) = %#v, %v", p, err)
	}
	fakeIIO(t, root, "iio:device1", map[string]string{"name": "vcnl4000", "in_proximity_raw": "900", "in_proximity_nearlevel": "0"})
	p, err := OpenProximity("", 800)
	if err != nil || p == nil || p.(*IIOProximity).near != 800 {
		t.Fatalf("near level 0, the board's 800: %#v, %v", p, err)
	}
	p.Start()
	wantNear(t, p, true)
	closes(t, p)
	if p, err := OpenProximity(BackendIIO, 0); p != nil || err == nil || !strings.Contains(err.Error(), "proximity sensor vcnl4000: no near level") {
		t.Fatalf("no near level anywhere: %#v, %v", p, err)
	}
	os.RemoveAll(filepath.Join(root, "bus", "iio", "devices", "iio:device1"))
	fakeIIO(t, root, "iio:device2", map[string]string{"name": "tsl2772", "in_proximity0_raw": "100"})
	s, err := OpenIIOProximity(64)
	if err != nil || s == nil || s.Name() != "tsl2772" {
		t.Fatalf("in_proximity0_raw: %+v, %v", s, err)
	}
	s.Start()
	wantNear(t, s, true)
	closes(t, s)
}

// Started, the sensor program's first proximity sensor, near below its
// max, its readings only, each change once; stopped, stopped and hung
// up; not connected at all while stopped.
func TestHubProximity(t *testing.T) {
	path := sock(t)
	p := startProgram(t, path, phoneSensors, "")
	s := OpenHubProximity(path)
	defer s.Close()
	p.quiet(t, 100*time.Millisecond)
	if n := p.connected(); n != 0 {
		t.Fatalf("not started: %d connections", n)
	}
	s.Start()
	p.expect(t, "start stk3310-prox 5")
	if s.Name() != "hub:stk3310-prox" {
		t.Errorf("Name() = %q", s.Name())
	}
	p.send("stk3310-prox", 0)
	wantNear(t, s, true)
	p.send("stk3310", 3)
	p.send("stk3310-prox", math.NaN())
	p.send("stk3310-prox", 1)
	noReading(t, s, 100*time.Millisecond)
	p.send("stk3310-prox", 5)
	wantNear(t, s, false)
	p.send("stk3310-prox", 4.5)
	wantNear(t, s, true)
	s.Stop()
	p.expect(t, "stop stk3310-prox")
	p.waitConnected(t, 0)
	s.Start()
	p.expect(t, "start stk3310-prox 5")
	p.send("stk3310-prox", 5)
	wantNear(t, s, false)
	// A stop and a start back to back: the reading again, whether the
	// sensor took them up as one or went through a stop.
	s.Stop()
	s.Start()
	select {
	case r := <-s.Changes():
		if r.Err != nil || r.Near {
			t.Fatalf("stopped and started again: %+v", r)
		}
	case call := <-p.calls:
		if call != "stop stk3310-prox" {
			t.Fatalf("the program got %q", call)
		}
		p.expect(t, "start stk3310-prox 5")
		p.send("stk3310-prox", 5)
		wantNear(t, s, false)
	case <-time.After(5 * time.Second):
		t.Fatal("stopped and started again: no reading")
	}
	closes(t, s)
	p.waitConnected(t, 0)
}

// A program not there, gone, refusing, or without a proximity sensor is a
// failed reading saying so, only the last ErrNoSensor (the phone has
// none); started, the sensor connects again when the program is back.
func TestHubProximityFails(t *testing.T) {
	defer func(d time.Duration) { hubRetry = d }(hubRetry)
	hubRetry = 20 * time.Millisecond
	path := sock(t)
	s := OpenHubProximity(path)
	defer s.Close()
	s.Start()
	wantFailed(t, s, "sensor program: dial unix")
	noReading(t, s, 100*time.Millisecond)
	p := startProgram(t, path, phoneSensors, "")
	p.expect(t, "start stk3310-prox 5")
	p.send("stk3310-prox", 0)
	wantNear(t, s, true)
	p.close()
	wantFailed(t, s, "sensor program: ")
	p = startProgram(t, path, phoneSensors, "")
	p.expect(t, "start stk3310-prox 5")
	p.send("stk3310-prox", 0)
	wantNear(t, s, true)
	s.Stop()
	p.expect(t, "stop stk3310-prox")

	path2 := sock(t)
	refusing := startProgram(t, path2, phoneSensors, "the hub is resetting")
	r := OpenHubProximity(path2)
	defer r.Close()
	r.Start()
	refusing.expect(t, "start stk3310-prox 5")
	wantFailed(t, r, "sensor program: start stk3310-prox: the hub is resetting")

	path3 := sock(t)
	none := startProgram(t, path3, phoneSensors[:3], "")
	n := OpenHubProximity(path3)
	defer n.Close()
	n.Start()
	wantNone(t, n, "sensor program: no proximity sensor among [bmi160 (accelerometer), stk3310 (light), tsl2772 (light)]")
	none.quiet(t, 100*time.Millisecond)
	noReading(t, n, 100*time.Millisecond)
	if c := none.connected(); c != 1 {
		t.Errorf("without a proximity sensor: %d connections, want the one", c)
	}
	n.Stop()
	none.waitConnected(t, 0)
}

// startLateProgram is a sensor program that, as fakeProgram, answers each
// request before it takes the next and gives up a connection it cannot
// answer on. Late, it answers a start only once the sensor sent all it
// will (the stop came); else it gets the start once it answered it.
// Quiet, it never answers a stop nor hangs up. Giving a connection up, it
// gets "gave up: " and why.
func startLateProgram(t *testing.T, path string, late, quiet bool) *fakeProgram {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProgram{ln: ln, calls: make(chan string, 64), conns: map[*wire.Conn]bool{}}
	quit := make(chan struct{})
	t.Cleanup(func() {
		p.close()
		close(quit)
	})
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serveLate(wire.New(nc), late, quiet, quit)
		}
	}()
	return p
}

func (p *fakeProgram) serveLate(c *wire.Conn, late, quiet bool, quit <-chan struct{}) {
	defer c.Close()
	reqs, sent := make(chan wire.RPC, 16), make(chan struct{})
	go func() {
		defer close(reqs)
		for {
			var r wire.RPC
			if c.Recv(&r) != nil {
				close(sent)
				return
			}
			reqs <- r
		}
	}()
	for r := range reqs {
		var a HubStartArgs
		_ = json.Unmarshal(r.Params, &a)
		resp := wire.RPC{ID: r.ID, OK: true}
		answered := ""
		switch r.Method {
		case HubList:
			resp.Result, _ = json.Marshal(HubSensors{Sensors: phoneSensors})
		case HubStart:
			answered = fmt.Sprintf("start %s %g", a.Name, a.RateHz)
			if late {
				p.calls <- answered
				answered = ""
				<-sent
			}
		case HubStop:
			p.calls <- "stop " + a.Name
			if quiet {
				<-quit
				return
			}
		}
		if err := c.Send(resp); err != nil {
			p.calls <- "gave up: " + err.Error()
			return
		}
		if answered != "" {
			p.calls <- answered
		}
	}
}

// The sensor hangs up only once the program answered its stop: a program
// still answering the start when the stop comes, which then cannot write
// its answer and gives the connection up, would never read the stop, and
// its sensor would stay on.
func TestHubProximityStopAnswered(t *testing.T) {
	path := sock(t)
	p := startLateProgram(t, path, true, false)
	s := OpenHubProximity(path)
	defer s.Close()
	s.Start()
	p.expect(t, "start stk3310-prox 5")
	s.Stop()
	p.expect(t, "stop stk3310-prox")
	s.Start()
	p.expect(t, "start stk3310-prox 5")
}

// A program that never answers the stop nor hangs up: the sensor hangs up
// all the same after stopWait, and starts again. The program has answered
// all it was asked before the stop, so the stop is read however soon the
// sensor hangs up.
func TestHubProximityStopUnanswered(t *testing.T) {
	path := sock(t)
	p := startLateProgram(t, path, false, true)
	s := OpenHubProximity(path)
	defer s.Close()
	// Before the first Start: the sensor's goroutine reads it only after
	// it took a Start.
	s.stopWait = 50 * time.Millisecond
	s.Start()
	p.expect(t, "start stk3310-prox 5")
	s.Stop()
	p.expect(t, "stop stk3310-prox")
	s.Start()
	p.expect(t, "start stk3310-prox 5")
}
