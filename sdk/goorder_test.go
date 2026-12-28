package sdk

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// orderRig is an app over a socket with a test Shell on the other end:
// heard gets what ran on the dispatch goroutine, one entry per handler.
type orderRig struct {
	t     *testing.T
	a     *App
	end   *net.UnixConn
	shell *wire.Conn
	heard chan string
	ran   chan error
}

func newOrderRig(t *testing.T) *orderRig {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fds[1]), "shell")
	nc, err := net.FileConn(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	r := &orderRig{t: t, end: nc.(*net.UnixConn), heard: make(chan string, 64), ran: make(chan error, 1)}
	r.shell = wire.New(r.end)
	t.Cleanup(func() { r.shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	if r.a, err = New(); err != nil {
		t.Fatal(err)
	}
	r.a.OnLifecycle = func(state string) { r.heard <- "lifecycle " + state }
	r.a.OnEvent = func(name, value string) { r.heard <- "event " + name }
	r.a.OnAction = func(ev ActionEvent) { r.heard <- "action " + ev.Action }
	go func() { r.ran <- r.a.Run() }()
	if m := r.recv(); m.T != ui.MsgHello {
		t.Fatalf("hello: %+v", m)
	}
	if err := r.shell.Send(ui.Msg{T: ui.MsgStart}); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *orderRig) recv() ui.Msg {
	r.t.Helper()
	var m ui.Msg
	_ = r.end.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := r.shell.Recv(&m); err != nil {
		r.t.Fatalf("nothing from the app in 5s: %v", err)
	}
	return m
}

// call makes a Go call on the dispatch goroutine, its callback saying name
// and the result, and returns the request as the Shell got it.
func (r *orderRig) call(name string) ui.Msg {
	r.t.Helper()
	r.a.Post(func() {
		var out struct{ N int }
		r.a.Go("test.get", nil, &out, func(err error) { r.heard <- fmt.Sprintf("%s %d %v", name, out.N, err) })
	})
	m := r.recv()
	if m.T != ui.MsgReq {
		r.t.Fatalf("want the request, got %+v", m)
	}
	return m
}

// write sends msgs in one write, as the Shell's writer does when they
// queued up behind each other.
func (r *orderRig) write(msgs ...ui.Msg) {
	r.t.Helper()
	if _, err := r.end.Write(r.lines(msgs...)); err != nil {
		r.t.Fatal(err)
	}
}

// lines is msgs as the Shell writes them.
func (r *orderRig) lines(msgs ...ui.Msg) []byte {
	r.t.Helper()
	var b []byte
	for _, m := range msgs {
		raw, err := json.Marshal(m)
		if err != nil {
			r.t.Fatal(err)
		}
		b = append(append(b, raw...), '\n')
	}
	return b
}

func (r *orderRig) next() string {
	r.t.Helper()
	select {
	case s := <-r.heard:
		return s
	case <-time.After(5 * time.Second):
		r.t.Fatal("no handler ran in 5s")
		return ""
	}
}

func reply(req ui.Msg, n int) ui.Msg {
	return ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: json.RawMessage(`{"N":` + strconv.Itoa(n) + `}`)}
}

// laterMsgs are what the Shell may send right behind an answer, all
// dispatched the same way: a lifecycle change, an event, an action.
var laterMsgs = []struct {
	m     ui.Msg
	heard string
}{
	{ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground}, "lifecycle " + ui.StateForeground},
	{ui.Msg{T: ui.MsgEvent, Event: ui.EventJob}, "event " + ui.EventJob},
	{ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "refresh"}, "action refresh"},
}

// A Go call's callback runs in its turn: before what the Shell sent after
// the answer (it answers on its loop and queues the answer with everything
// else it sends the app), as a refusal for being in the background must
// come before the foreground that follows it. The two arrive in one read,
// the way the reorder showed.
func TestGoCallbackBeforeLaterMessages(t *testing.T) {
	r := newOrderRig(t)
	const rounds = 300
	late := 0
	for i := range rounds {
		later := laterMsgs[i%len(laterMsgs)]
		r.write(reply(r.call("answer"), i), later.m)
		first, second := r.next(), r.next()
		if want := fmt.Sprintf("answer %d <nil>", i); first != want || second != later.heard {
			late++
			t.Errorf("round %d: ran %q, then %q; want %q first", i, first, second, want)
		}
	}
	if late > 0 {
		t.Fatalf("the callback ran after the message behind its answer in %d of %d rounds", late, rounds)
	}
}

// And not before what the Shell sent ahead of the answer.
func TestGoCallbackAfterEarlierMessages(t *testing.T) {
	r := newOrderRig(t)
	for i := range 100 {
		earlier := laterMsgs[i%len(laterMsgs)]
		r.write(earlier.m, reply(r.call("answer"), i))
		if first, second := r.next(), r.next(); first != earlier.heard || second != fmt.Sprintf("answer %d <nil>", i) {
			t.Fatalf("round %d: ran %q, then %q; want %q first", i, first, second, earlier.heard)
		}
	}
}

// An answer that came before the Shell went away is delivered before Run
// returns, as the messages before it are.
func TestGoCallbackBeforeTheEnd(t *testing.T) {
	r := newOrderRig(t)
	req := r.call("answer")
	r.write(reply(req, 7))
	if err := r.shell.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.ran:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return in 5s")
	}
	select {
	case got := <-r.heard:
		if got != "answer 7 <nil>" {
			t.Fatalf("ran %q", got)
		}
	default:
		t.Fatal("the callback had not run when Run returned")
	}
}

// The calls a Shell that went away never answered fail when the new one
// takes over: after OnResync, in the order they were made.
func TestGoCallbacksOfAResync(t *testing.T) {
	r := newOrderRig(t)
	r.a.OnResync = func() { r.heard <- "resync" }
	const n = 20
	r.a.Post(func() {
		for i := range n {
			r.a.Go("test.get", nil, nil, func(err error) { r.heard <- fmt.Sprintf("call %d %s", i, Reason(err)) })
		}
	})
	for range n {
		if m := r.recv(); m.T != ui.MsgReq {
			t.Fatalf("want a request, got %+v", m)
		}
	}
	r.write(ui.Msg{T: ui.MsgResync})
	if got := r.next(); got != "resync" {
		t.Fatalf("first: %q, want OnResync", got)
	}
	for i := range n {
		if got, want := r.next(), fmt.Sprintf("call %d the shell restarted", i); got != want {
			t.Fatalf("%q, want %q", got, want)
		}
	}
}

// A handler blocked in a synchronous Call does not stop the answers to Go
// calls from coming in, however many come before its own: they wait for
// the handler without filling the queue the Shell's messages go through
// (its 1024 places), where the app would stop reading and never see the
// Call's answer.
func TestManyGoAnswersDuringACall(t *testing.T) {
	r := newOrderRig(t)
	const n = 2 * 1024
	called := make(chan error, 1)
	r.a.Post(func() {
		for i := range n {
			r.a.Go("test.get", nil, nil, func(err error) {
				if err != nil {
					t.Errorf("call %d: %v", i, err)
				}
			})
		}
		called <- r.a.Call("test.wait", nil, nil)
		r.heard <- "called"
	})
	reqs := make([]ui.Msg, 0, n+1)
	for range n + 1 {
		reqs = append(reqs, r.recv())
	}
	for _, req := range reqs[:n] {
		r.write(reply(req, 0))
	}
	r.write(laterMsgs[0].m, reply(reqs[n], 0))
	select {
	case err := <-called:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the Call never returned with %d answers to Go calls before its own", n)
	}
	if got := r.next(); got != "called" {
		t.Fatalf("after the Call: %q", got)
	}
	if got := r.next(); got != laterMsgs[0].heard {
		t.Fatalf("after the Call: %q, want %q", got, laterMsgs[0].heard)
	}
}

// Nor do the Shell's messages: events streaming in while a handler waits
// in Call (a picker the user takes long over), more than the 1024 places
// the queue had, where the app stopped reading and never saw the Call's
// answer. They wait for the handler and then run in the order they came,
// a Go call's answer among them in its turn.
func TestManyEventsDuringACall(t *testing.T) {
	r := newOrderRig(t)
	const n = 2 * 1024
	events := 0
	r.a.OnEvent = func(name, value string) {
		if value != strconv.Itoa(events) && !t.Failed() {
			t.Errorf("event %s ran as the %dth", value, events)
		}
		if events++; events == n {
			r.heard <- fmt.Sprintf("%d events", n)
		}
	}
	called := make(chan error, 1)
	r.a.Post(func() {
		r.a.Go("test.get", nil, nil, func(err error) { r.heard <- fmt.Sprintf("answer after %d events, %v", events, err) })
		called <- r.a.Call("test.wait", nil, nil)
		r.heard <- fmt.Sprintf("called after %d events", events)
	})
	goReq, callReq := r.recv(), r.recv()
	msgs := make([]ui.Msg, 0, n+3)
	for i := range n {
		if i == n/2 {
			msgs = append(msgs, reply(goReq, 0))
		}
		msgs = append(msgs, ui.Msg{T: ui.MsgEvent, Event: ui.EventLocation, Value: strconv.Itoa(i)})
	}
	msgs = append(msgs, reply(callReq, 0), laterMsgs[0].m)
	b := r.lines(msgs...)
	// An app that stops reading leaves the write waiting for room.
	wrote := make(chan error, 1)
	go func() {
		_, err := r.end.Write(b)
		wrote <- err
	}()
	select {
	case err := <-called:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("the Call never returned with %d events before its answer", n)
	}
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"called after 0 events",
		fmt.Sprintf("answer after %d events, <nil>", n/2),
		fmt.Sprintf("%d events", n),
		laterMsgs[0].heard,
	} {
		if got := r.next(); got != want {
			t.Fatalf("ran %q, want %q", got, want)
		}
	}
}
