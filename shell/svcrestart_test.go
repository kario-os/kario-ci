package shell

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/wire"
)

// answeringService answers every call on path with {"pid": pid} until stop.
func answeringService(t *testing.T, path string, pid int) (stop func()) {
	t.Helper()
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, nc)
			mu.Unlock()
			go func(c *wire.Conn) {
				for {
					var req wire.RPC
					if c.Recv(&req) != nil {
						return
					}
					res, _ := json.Marshal(map[string]int{"pid": pid})
					_ = c.Send(wire.RPC{ID: req.ID, OK: true, Result: res})
				}
			}(wire.New(nc))
		}
	}()
	return func() {
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	}
}

// A service that restarted (telephonyd after a crash) answers the first
// call made after it: the connection to the old process is not used, so an
// emergency call placed right then goes out.
func TestServiceRestartFirstCall(t *testing.T) {
	c := loopCore(t, t.TempDir())
	path := filepath.Join(c.cfg.RunDir, "fakesvc.sock")
	stop := answeringService(t, path, 1)
	var got struct{ PID int }
	if err := c.broker.rpc("fakesvc", "status", nil, &got); err != nil || got.PID != 1 {
		t.Fatalf("first process: %v %+v", err, got)
	}
	stop()
	defer answeringService(t, path, 2)()
	// The old connection's reader sees the close.
	c.broker.mu.Lock()
	old := c.broker.clients["fakesvc"]
	c.broker.mu.Unlock()
	if old != nil {
		select {
		case <-old.Done():
		case <-time.After(30 * time.Second):
			t.Fatal("the connection to the first process is not lost after it closed")
		}
	}
	if err := c.broker.rpc("fakesvc", "status", nil, &got); err != nil || got.PID != 2 {
		t.Fatalf("first call to the restarted service: %v %+v", err, got)
	}
}
