package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/sensor"
	"github.com/kario-os/kario/wire"
)

// fakeSensors plays phone-hal-sensors with the fake sensors HAL behind it:
// the protocol, the HAL's journal, and systemd restarting the HAL.
type fakeSensors struct {
	t     *testing.T
	mu    sync.Mutex
	pid   int
	list  []sensor.HubSensor
	light []float64 // what the light sensor sends, round and round
	prox  []float64 // what proximity sends once started
	// What the fake does wrong: no "off" in its log, no line that the
	// bridge handled the phone-waking readings or one that it did not,
	// systemd's next process never initialized.
	noOff, noAck, unacked, noInit bool
	clock                         func() time.Duration
	journal                       [][]byte
	asked                         []string
	conns                         map[net.Conn]bool // the connections open
}

const (
	fakeLightSensor = "Kario Fake Light"
	fakeProxSensor  = "Kario Fake Proximity"
)

func newFakeSensors(t *testing.T) *fakeSensors {
	return &fakeSensors{t: t, pid: 200, light: []float64{300, 310}, prox: []float64{5}, conns: map[net.Conn]bool{},
		list: []sensor.HubSensor{
			{Name: fakeLightSensor, Type: "light", Unit: "lux", Max: 43000, RateMax: 5},
			{Name: fakeProxSensor, Type: "proximity", Unit: "cm", Max: 5, RateMax: 5},
		}}
}

func (f *fakeSensors) log(pid int, msg string) {
	raw, _ := json.Marshal(map[string]string{
		"__MONOTONIC_TIMESTAMP": strconv.FormatInt(int64(f.clock()/time.Microsecond), 10),
		"_PID":                  strconv.Itoa(pid),
		"MESSAGE":               "phone-hal-fake-sensors: " + msg,
	})
	f.mu.Lock()
	f.journal = append(f.journal, raw)
	f.mu.Unlock()
}

func (f *fakeSensors) serve(nc net.Conn) {
	conn := wire.New(nc)
	stops := map[string]chan struct{}{}
	defer func() {
		for _, c := range stops {
			close(c)
		}
		f.mu.Lock()
		delete(f.conns, nc)
		f.mu.Unlock()
		nc.Close()
	}()
	for {
		var m wire.RPC
		if conn.Recv(&m) != nil {
			return
		}
		var p sensor.HubStartArgs
		json.Unmarshal(m.Params, &p)
		f.mu.Lock()
		f.asked = append(f.asked, strings.TrimSpace(m.Method+" "+p.Name))
		pid := f.pid
		f.mu.Unlock()
		ok := wire.RPC{ID: m.ID, OK: true}
		switch m.Method {
		case wire.Subscribe:
			conn.Send(ok)
		case sensor.HubList:
			ok.Result, _ = json.Marshal(sensor.HubSensors{Sensors: f.list})
			conn.Send(ok)
		case sensor.HubStart:
			conn.Send(ok)
			f.log(pid, p.Name+" on")
			stop := make(chan struct{})
			stops[p.Name] = stop
			go f.emit(conn, pid, p.Name, stop)
		case sensor.HubStop:
			if c := stops[p.Name]; c != nil {
				close(c)
				delete(stops, p.Name)
			}
			conn.Send(ok)
			if !f.noOff {
				f.log(pid, p.Name+" off")
			}
		default:
			conn.Send(wire.RPC{ID: m.ID, Err: "unknown method " + m.Method})
		}
	}
}

// emit sends the sensor's readings: the light's round and round until
// stopped, proximity's once, then the fake's word on the wake lock.
func (f *fakeSensors) emit(conn *wire.Conn, pid int, name string, stop chan struct{}) {
	send := func(v float64) {
		conn.Send(sensor.HubEvent{Event: sensor.HubSample, Name: name, Values: []float64{v}, TimeNS: 1})
	}
	if name == fakeProxSensor {
		for _, v := range f.prox {
			send(v)
		}
		switch {
		case f.unacked:
			f.log(pid, "1 phone-waking readings not handled within a second")
			f.log(pid, "the bridge handled 1 phone-waking readings")
		case !f.noAck:
			f.log(pid, "the bridge handled 1 phone-waking readings")
		}
		return
	}
	for i := 0; ; i++ {
		select {
		case <-stop:
			return
		case <-time.After(10 * time.Millisecond):
			send(f.light[i%len(f.light)])
		}
	}
}

func (f *fakeSensors) kill(pid int, sig syscall.Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pid != f.pid || sig != syscall.SIGKILL {
		return fmt.Errorf("killed %d with %v, the HAL is %d", pid, sig, f.pid)
	}
	f.pid++
	for nc := range f.conns {
		delete(f.conns, nc)
		nc.Close()
	}
	if !f.noInit {
		next := f.pid
		go func() {
			time.Sleep(50 * time.Millisecond)
			f.log(next, "initialized")
		}()
	}
	return nil
}

func (f *fakeSensors) systemctl(args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if args[len(args)-1] != halSensorsUnit {
		return nil, []byte("no such unit"), errors.New("exit status 5")
	}
	return fmt.Appendf(nil, "LoadState=loaded\nActiveState=active\nMainPID=%d\n", f.pid), nil, nil
}

func (f *fakeSensors) requests() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.asked, "|")
}

// startFakeSensors points the steps at f until the test ends.
func startFakeSensors(t *testing.T, f *fakeSensors) {
	t.Helper()
	dir, err := os.MkdirTemp("", "sensors-")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sensors.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	// Set before the fake serves: the wire's sendmsg and recvmsg order
	// nothing for the race detector between the steps and the fake.
	t0 := time.Now()
	f.clock = func() time.Duration { return time.Hour + time.Since(t0) }
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns[nc] = true
			f.mu.Unlock()
			go f.serve(nc)
		}
	}()
	oldPath, oldKill, oldCtl, oldMono, oldJournal, oldPoll := halSensorsPath, halSensorsKill, systemctl, monoNow, unitJournal, unitPoll
	t.Cleanup(func() {
		halSensorsPath, halSensorsKill, systemctl, monoNow, unitJournal, unitPoll = oldPath, oldKill, oldCtl, oldMono, oldJournal, oldPoll
		ln.Close()
		os.RemoveAll(dir)
	})
	halSensorsPath, halSensorsKill, systemctl, monoNow, unitPoll = path, f.kill, f.systemctl, f.clock, 40*time.Millisecond
	unitJournal = func(unit string) ([]byte, error) {
		if unit != halSensorsUnit {
			return nil, fmt.Errorf("journal of %s", unit)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		var b []byte
		for _, l := range f.journal {
			b = append(append(b, l...), '\n')
		}
		return b, nil
	}
}

// shellLight stands in for the Shell's light sensor.
type shellLight struct {
	name string
	lux  float64
}

func (l shellLight) Lux() (float64, error) { return l.lux, nil }
func (l shellLight) Name() string          { return l.name }

const sensorHalCase = "== sensors\nrequire-hal-sensors\n" +
	"sensor-hal list Kario Fake Light | Kario Fake Proximity 3000\n" +
	"sensor-hal shell 3000\n" +
	"sensor-hal read light 300/310 3000\n" +
	"sensor-hal read proximity 5 3000\n" +
	"sensor-hal acked 3000\n" +
	"sensor-hal stop proximity 3000\n" +
	"sensor-hal restart 3000\n" +
	"sensor-hal read light 300/310 3000\n"

func TestSensorHalCase(t *testing.T) {
	f := newFakeSensors(t)
	startFakeSensors(t, f)
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.C.screen.als, r.C.screen.alsSim = shellLight{"hub:" + fakeLightSensor, 310}, false
	r.Run(sensorHalCase)
	if got := caseLine(r.Cases); got != "sensors PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	for _, want := range []string{
		`PHONE-SENSOR-HAL list: "Kario Fake Light" (light, lux, 0–43000), "Kario Fake Proximity" (proximity, cm, 0–5)`,
		"PHONE-SENSOR-HAL shell: the Shell's light sensor hub:Kario Fake Light reads 310 lux",
		`PHONE-SENSOR-HAL read light "Kario Fake Light": 300 310 lux among `,
		`PHONE-SENSOR-HAL read proximity "Kario Fake Proximity": 5 cm among 1 readings`,
		"PHONE-SENSOR-HAL acked: the fake HAL (process 200), ",
		"phone-hal-fake-sensors: the bridge handled 1 phone-waking readings",
		"PHONE-SENSOR-HAL stop proximity: the fake HAL (process 200), ",
		"phone-hal-fake-sensors: Kario Fake Proximity off",
		"PHONE-SENSOR-HAL restart: process 200 → 201, initialized ",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	got := f.requests()
	if want := "list|subscribe|list|start Kario Fake Light|start Kario Fake Proximity|stop Kario Fake Proximity|" +
		"subscribe|list|start Kario Fake Light"; got != want {
		t.Errorf("the bridge was asked\n%s, want\n%s", got, want)
	}
	// The case's end closed the step's connection: the bridge stops the light.
	deadline := time.Now().Add(2 * time.Second)
	for {
		f.mu.Lock()
		open := len(f.conns)
		f.mu.Unlock()
		if open == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d connections to the bridge open after the case", open)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r.sensorHal != nil {
		t.Error("the step's connection outlived the case")
	}
}

func TestSensorHalFails(t *testing.T) {
	for _, c := range []struct {
		name  string
		bend  func(*fakeSensors)
		steps string
		want  string
	}{
		{"one value", func(f *fakeSensors) { f.light = []float64{300} }, "sensor-hal read light 300/310 300",
			`sensor-hal read light: "Kario Fake Light" sent [300 300`},
		{"the list", func(f *fakeSensors) { f.list[0], f.list[1] = f.list[1], f.list[0] }, "sensor-hal list Kario Fake Light | Kario Fake Proximity 300",
			`sensor-hal list: the bridge lists "Kario Fake Proximity" (proximity, cm, 0–5), "Kario Fake Light" (light, lux, 0–43000), not`},
		{"no reading", func(f *fakeSensors) { f.prox = nil }, "sensor-hal read proximity 5 300",
			`sensor-hal read proximity: "Kario Fake Proximity" sent [], not each of [5] in time`},
		{"no such sensor", nil, "sensor-hal read accelerometer 1 300",
			"sensor-hal read accelerometer: the bridge lists no accelerometer sensor: [Kario Fake Light (light), Kario Fake Proximity (proximity)]"},
		{"no off", func(f *fakeSensors) { f.noOff = true }, "sensor-hal read proximity 5 300\nsensor-hal stop proximity 300",
			`sensor-hal stop proximity: the fake HAL did not turn "Kario Fake Proximity" off: no line "Kario Fake Proximity off"`},
		{"no ack", func(f *fakeSensors) { f.noAck = true }, "sensor-hal read proximity 5 300\nsensor-hal acked 300",
			`sensor-hal acked: no line "phone-hal-fake-sensors: the bridge handled "`},
		{"late ack", func(f *fakeSensors) { f.unacked = true }, "sensor-hal read proximity 5 300\nsensor-hal acked 300",
			`sensor-hal acked: the fake HAL says "phone-hal-fake-sensors: 1 phone-waking readings not handled within a second"`},
		{"no initialize", func(f *fakeSensors) { f.noInit = true }, "sensor-hal restart 300",
			`sensor-hal restart: the bridge did not initialize process 201: no line "phone-hal-fake-sensors: initialized"`},
		{"stop first", nil, "sensor-hal stop proximity", "sensor-hal stop proximity: no sensor-hal read before it"},
		{"acked first", nil, "sensor-hal acked", "sensor-hal acked: no sensor-hal read before it"},
		{"no values", nil, "sensor-hal read light", "usage: sensor-hal"},
		{"a word for a value", nil, "sensor-hal read light bright", "usage: sensor-hal"},
		{"an empty name", nil, "sensor-hal list Kario Fake Light | ", "usage: sensor-hal"},
		{"no verb", nil, "sensor-hal", "usage: sensor-hal"},
		{"restart what", nil, "sensor-hal restart now", "usage: sensor-hal"},
	} {
		f := newFakeSensors(t)
		if c.bend != nil {
			c.bend(f)
		}
		startFakeSensors(t, f)
		var out strings.Builder
		r := &Runner{C: snapCore(t), Out: &out}
		r.Run("== sensors\n" + c.steps + "\n")
		if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "sensors FAIL" || !strings.Contains(m, c.want) {
			t.Errorf("%s: got %s: %q, want %q\n%s", c.name, got, m, c.want, out.String())
		}
	}
}

// The Shell's light sensor fails the step when it is not the bridge's (the
// board not wired to it) or reads what the fake does not send.
func TestSensorHalShellReadsTheFake(t *testing.T) {
	for _, c := range []struct {
		als  sensor.Light
		sim  bool
		want string
	}{
		{sensor.NewSim(), true, "sensor-hal shell: the Shell's light sensor is not the sensor program's (simulated true)"},
		{shellLight{"iio:als", 300}, false, "sensor-hal shell: the Shell's light sensor is not the sensor program's (simulated false)"},
		{shellLight{"hub:" + fakeLightSensor, 120}, false, "sensor-hal shell: hub:Kario Fake Light: it reads 120 lux"},
	} {
		var out strings.Builder
		r := &Runner{C: snapCore(t), Out: &out}
		r.C.screen.als, r.C.screen.alsSim = c.als, c.sim
		r.Run("== sensors\nsensor-hal shell 300\n")
		if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "sensors FAIL" || !strings.Contains(m, c.want) {
			t.Errorf("%s: got %s: %q, want %q\n%s", c.als.Name(), got, m, c.want, out.String())
		}
	}
}

func TestSensorHalSkipsWithoutBridge(t *testing.T) {
	old := halSensorsPath
	t.Cleanup(func() { halSensorsPath = old })
	halSensorsPath = filepath.Join(t.TempDir(), "none.sock")
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== sensors\nrequire-hal-sensors\nsensor-hal read light 300\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "sensors SKIP" || !strings.Contains(m, "needs hal-sensors: no phone-hal-sensors") {
		t.Fatalf("got %s: %s\n%s", got, m, out.String())
	}
}
