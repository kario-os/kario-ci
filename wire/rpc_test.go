package wire

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A line that is not a request is answered with an error, and the requests
// before and after it are answered too: the service does not hang up on
// them (found by the services' RPC fuzzing, wire/rpcfuzz).
func TestMalformedRequestIsAnswered(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	ln := make(chan struct{})
	go func() {
		close(ln)
		_ = Serve(path, func(method string, _ json.RawMessage) (any, error) {
			if method == "slow" {
				time.Sleep(50 * time.Millisecond)
			}
			return map[string]string{"method": method}, nil
		})
	}()
	<-ln
	var nc net.Conn
	var err error
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if nc, err = net.Dial("unix", path); err == nil || time.Now().After(end) {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	c := New(nc)
	defer c.Close()
	if _, err := nc.Write([]byte(`{"id":1,"method":"slow"}` + "\n" + `{"id":2,"method":7}` + "\nnot json\n" + `{"id":3,"method":"fast"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	got := map[int]RPC{}
	nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	for len(got) < 4 {
		var r RPC
		if err := c.Recv(&r); err != nil {
			t.Fatalf("after %d answers: %v (%v)", len(got), err, got)
		}
		got[r.ID] = r
	}
	if !got[1].OK || !got[3].OK || got[2].OK || !strings.Contains(got[2].Err, "malformed") || got[0].OK || got[0].Err == "" {
		t.Fatalf("answers %+v", got)
	}
}

// Every kind of server answers GoRuntime itself, with its pid, its
// goroutines and its live heap, the service's handler never seeing it (the
// soak run samples every Go service this way); a gated one to the callers
// its gate lets through.
func TestServersAnswerGoRuntime(t *testing.T) {
	dir := t.TempDir()
	handler := func(method string, _ json.RawMessage) (any, error) {
		return nil, errors.New("unknown method " + method)
	}
	go func() { _ = Serve(filepath.Join(dir, "serve.sock"), handler) }()
	go func() {
		_ = ServeGated(filepath.Join(dir, "gated.sock"), func(*Peer, string, json.RawMessage) error { return nil }, handler)
	}()
	go func() {
		_ = ServeFiles(filepath.Join(dir, "files.sock"), func(method string, params json.RawMessage, _ []*os.File) (any, error) {
			return handler(method, params)
		})
	}()
	if _, err := ServeHub(filepath.Join(dir, "hub.sock"), handler); err != nil {
		t.Fatal(err)
	}
	runtime.GC() // the live heap is 0 until a collection ends
	for _, name := range []string{"serve.sock", "files.sock", "hub.sock", "gated.sock"} {
		var cl *Client
		var err error
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if cl, err = Dial(filepath.Join(dir, name)); err == nil || time.Now().After(end) {
				break
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		var got GoStats
		err = cl.CallTimeout(GoRuntime, nil, &got, 5*time.Second)
		cl.Close()
		if err != nil || got.PID != os.Getpid() || got.Goroutines < 2 || got.Goroutines > runtime.NumGoroutine()+8 || got.LiveHeap == 0 {
			t.Fatalf("%s: %+v, %v (this process %d, %d goroutines)", name, got, err, os.Getpid(), runtime.NumGoroutine())
		}
	}
}

// A subscriber leaves the hub when its connection ends, with no broadcast
// after it: a quiet service would otherwise keep every subscriber that
// ever left (a Shell reconnecting), each with its connection's buffer.
func TestHubForgetsAGoneSubscriber(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.sock")
	hub, err := ServeHub(path, func(string, json.RawMessage) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	subs := func() int {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.subs)
	}
	for i := range 3 {
		cl, err := Dial(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := cl.CallTimeout(Subscribe, nil, nil, 5*time.Second); err != nil {
			t.Fatal(err)
		}
		if n := subs(); n != 1 {
			t.Fatalf("subscriber %d: %d subscribers", i, n)
		}
		cl.Close()
		for end := time.Now().Add(5 * time.Second); subs() > 0 && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		if n := subs(); n != 0 {
			t.Fatalf("%d subscribers kept after subscriber %d left", n, i)
		}
	}
}

// A client that leaves right after its subscribe is not kept either: the
// subscribe runs in a goroutine of its own, which may come after the end of
// the connection was handled.
func TestHubForgetsASubscriberGoneBeforeItsSubscribe(t *testing.T) {
	// With one P that goroutine runs only once the connection's own has
	// handled the end and exited.
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	path := filepath.Join(t.TempDir(), "hub.sock")
	hub, err := ServeHub(path, func(string, json.RawMessage) (any, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	subs := func() int {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return len(hub.subs)
	}
	idle := runtime.NumGoroutine()
	for i := range 10 {
		nc, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := nc.Write([]byte(`{"id":1,"method":"subscribe"}` + "\n")); err != nil {
			t.Fatal(err)
		}
		nc.(*net.UnixConn).CloseWrite()
		nc.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err = io.Copy(io.Discard, nc)
		nc.Close()
		if err != nil {
			t.Fatalf("subscriber %d: the hub did not end the connection: %v", i, err)
		}
		for end := time.Now().Add(5 * time.Second); (subs() > 0 || runtime.NumGoroutine() > idle) && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		if n := subs(); n != 0 {
			t.Fatalf("%d subscribers kept after subscriber %d left before its subscribe was handled", n, i)
		}
	}
}

// A client's Done is closed once its service's process is gone, not before.
func TestClientDoneWhenTheServiceGoes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	conns := make(chan net.Conn, 1)
	go func() {
		nc, err := ln.Accept()
		if err == nil {
			conns <- nc
		}
	}()
	cl, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	nc := <-conns
	select {
	case <-cl.Done():
		t.Fatal("done while the service is up")
	case <-time.After(50 * time.Millisecond):
	}
	nc.Close()
	ln.Close()
	select {
	case <-cl.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not done once the service went")
	}
	if !cl.Lost() {
		t.Error("done but not lost")
	}
}

// A client that read a line it cannot take from its service closes the
// connection at once: the socket and the files that came with the line
// stayed open until the caller's next call to the service.
func TestClientClosesWhenLost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conns := make(chan net.Conn, 1)
	go func() {
		nc, err := ln.Accept()
		if err == nil {
			conns <- nc
		}
	}()
	before := openFDs(t)
	cl, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	nc := <-conns
	defer nc.Close()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = nc.(*net.UnixConn).WriteMsgUnix([]byte("not json\n"), syscall.UnixRights(int(f.Fd()), int(f.Fd())), nil)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-cl.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not done after a line it cannot take")
	}
	// The service's end of the connection is all that is left open.
	if after := openFDs(t); after > before+1 {
		t.Fatalf("%d descriptors left open by the lost client", after-before-1)
	}
}
