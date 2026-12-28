package shell

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// The low-memory killer tells its victim it is about to be stopped
// (ui.EventStopping) before it ends it: the tombstone keeps the state the
// app hands over then, as it is now, not the one from when it left the
// screen, and the next process starts with it. The storage app under
// kario-jsrt changes its state in the background (as a push would) after
// it handed it over on leaving the screen.
func TestLowMemoryStopHandsOverTheStateAsItIsNow(t *testing.T) {
	r := systemStoreRig(t)
	a := r.open(storeID)
	r.save(a, "a")
	r.c.setForeground(nil)
	if !r.until(10*time.Second, func() bool { return string(a.saved) == `{"v":"a"}` }) {
		t.Fatalf("state %s on leaving the screen", a.saved)
	}
	a.send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "save", Value: "b"})
	if !r.until(10*time.Second, func() bool { return r.stored(storeID) == "b" }) {
		t.Fatalf("storage %q, want b", r.stored(storeID))
	}
	r.c.SimulateLowMemory(1)
	r.c.checkMemory()
	if r.c.LowMemoryKills() != 1 {
		t.Fatalf("%d low-memory kills", r.c.LowMemoryKills())
	}
	r.endedOnItsOwn(a, 10*time.Second)
	if a.tomb == nil || string(a.tomb.state) != `{"v":"b"}` {
		var st json.RawMessage
		if a.tomb != nil {
			st = a.tomb.state
		}
		t.Fatalf("tombstone state %s, want the state as the app was stopped; log:\n%s", st, r.shellLog())
	}
	r.c.Launch(a, "")
	if string(a.startData) != `{"v":"b"}` {
		t.Fatalf("the next process starts with %s", a.startData)
	}
	if !r.until(10*time.Second, func() bool { return a.ready }) {
		t.Fatal("the next process did not start")
	}
}

// The event goes behind what is queued for the app and the end behind it;
// an app with no room left in its queue (it does not read) is not told:
// the caller ends the connection at once.
func TestStoppingIsTheLastMessage(t *testing.T) {
	a := &App{M: &Manifest{ID: "test.full"}, running: true, out: make(chan outbound, 3)}
	a.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventPush})
	if !a.sendLast(ui.Msg{T: ui.MsgEvent, Event: ui.EventStopping}) {
		t.Fatal("no room for the event and the end")
	}
	var got []string
	for range 3 {
		o := <-a.out
		got = append(got, map[bool]string{true: "end", false: o.m.Event}[o.end])
	}
	if strings.Join(got, " ") != "push stopping end" {
		t.Fatalf("queued %q", got)
	}
	a.out = make(chan outbound, 1)
	if a.sendLast(ui.Msg{T: ui.MsgEvent, Event: ui.EventStopping}) {
		t.Fatal("the end was queued with no room for it")
	}
}

// lastWordID hands over its state on leaving the screen ({"n":1}) and as
// it is stopped ({"n":2}); the second time behind updates that fill the
// Shell's queue for it while the loop stands still, after a pause, just
// before it exits on the end of the connection.
const lastWordID = "test.lastword"

func lastWordApp() int {
	fd := os.NewFile(3, "ui")
	nc, err := net.FileConn(fd)
	fd.Close()
	if err != nil {
		return 2
	}
	f := &fakeConn{uc: nc.(*net.UnixConn), rd: bufio.NewReaderSize(nc, 1<<20)}
	defer runtime.KeepAlive(f)
	f.hello()
	_ = f.send(ui.Msg{T: ui.MsgReset, Screen: page("main", 1)})
	for {
		m, err := f.recv()
		if err != nil {
			return 0
		}
		switch {
		case m.T == ui.MsgPing:
			_ = f.send(ui.Msg{T: ui.MsgPong, Value: m.Value})
		case m.T == ui.MsgLifecycle && m.State == ui.StateBackground:
			_ = f.send(ui.Msg{T: ui.MsgState, Data: json.RawMessage(`{"n":1}`)})
		case m.T == ui.MsgEvent && m.Event == ui.EventStopping:
			// Two queue units each (appQueueUnit): the reader stops at the
			// last, read whole, before the state is written.
			elsewhere := &ui.Screen{ID: "elsewhere", Title: strings.Repeat("x", appQueueUnit+1)}
			for range appQueueUnits/2 + 1 {
				_ = f.send(ui.Msg{T: ui.MsgUpdate, Screen: elsewhere})
			}
			time.Sleep(300 * time.Millisecond)
			_ = f.send(ui.Msg{T: ui.MsgState, Data: json.RawMessage(`{"n":2}`)})
		}
	}
}

// What an app sends just before it exits reaches the loop even when the
// Shell's reader was held up meanwhile (its queue for the app full, the
// loop busy): the reader still reads what the process wrote before it
// went. Closing the connection as the process exited lost it, and the
// tombstone kept the state from when the app left the screen.
func TestStateSentAsTheAppExitsIsKept(t *testing.T) {
	r := newHostileRig(t, map[string]string{lastWordID: ""})
	a := r.launch(lastWordID)
	r.c.setForeground(nil)
	if !r.until(10*time.Second, func() bool { return string(a.saved) == `{"n":1}` }) {
		t.Fatalf("state %s on leaving the screen", a.saved)
	}
	pid := a.proc.Pid
	if err := r.c.EndInBackground(lastWordID); err != nil {
		t.Fatal(err)
	}
	// The rig turns the loop only in pump: it stands still while the app
	// fills its queue, sends the state and exits.
	for end := time.Now().Add(10 * time.Second); processAlive(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the app did not exit")
		}
	}
	time.Sleep(300 * time.Millisecond)
	if !r.ended(a, 10*time.Second) {
		t.Fatal("still running")
	}
	if a.tomb == nil || string(a.tomb.state) != `{"n":2}` {
		var st json.RawMessage
		if a.tomb != nil {
			st = a.tomb.state
		}
		t.Fatalf("tombstone state %s, want the one sent as the app was stopped; log:\n%s", st, r.shellLog())
	}
}
