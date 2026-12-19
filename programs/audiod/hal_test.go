package audiod

import (
	"net"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/ucm"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A vendor's board: media through its profile, calls through the audio HAL.
func halArgs(sock string) []string {
	return []string{"--ucm-card", "hw:0", "--ucm-verb", "HiFi", "--ucm-device", "Speaker", "--hal-call", sock}
}

type noTool struct{}

func (noTool) Run([]string) error { return nil }

func TestHALCallFlags(t *testing.T) {
	r, err := parseUCM(t, halArgs("/run/phone/hal-audio.sock")...)
	if err != nil || r.HAL != ucm.CallHAL(ucm.HALBridge{Sock: "/run/phone/hal-audio.sock"}) || r.Earpiece.Verb != "" {
		t.Fatalf("router %+v, %v", r, err)
	}
	if _, err := parseUCM(t, append(slices.Clone(fajitaArgs), "--hal-call", "/run/phone/hal-audio.sock")...); err == nil {
		t.Fatal("a call verb beside --hal-call accepted")
	}
	// No card (the emulator's board, phone-sku's drop-in): the HAL alone.
	r, err = parseUCM(t, "--hal-call", "/run/phone/hal-audio.sock")
	if err != nil || r == nil || r.Tool != nil || r.HAL != ucm.CallHAL(ucm.HALBridge{Sock: "/run/phone/hal-audio.sock"}) ||
		r.State != "" {
		t.Fatalf("no card: router %+v, %v", r, err)
	}
	if _, err := parseUCM(t, "--hal-call", "/run/phone/hal-audio.sock", "--ucm-call-verb", "Voice Call"); err == nil {
		t.Fatal("no card: a call verb beside --hal-call accepted")
	}
}

// halBridgeAt stands for phone-hal-audio on sock, its connections served
// at once (audiod holds one open, HALBridge.Watch): each request goes to
// got. gone stops it, its connections with it.
func halBridgeAt(t *testing.T, sock string, got chan<- string) (gone func()) {
	ln, err := net.Listen("unix", sock)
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
			go func() {
				conn := wire.New(nc)
				for {
					var req wire.RPC
					if conn.Recv(&req) != nil {
						return
					}
					got <- req.Method + " " + string(req.Params)
					_ = conn.Send(wire.RPC{ID: req.ID, OK: true, Result: []byte(`{}`)})
				}
			}()
		}
	}()
	gone = func() {
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, nc := range conns {
			nc.Close()
		}
	}
	t.Cleanup(gone)
	return gone
}

// phone-hal-audio restarted mid-call (its process killed, a new version):
// the next one gets the call as it is from audiod, with no change to it.
func TestHALBridgeRestart(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "hal-audio.sock")
	got := make(chan string, 16)
	gone := halBridgeAt(t, sock, got)
	next := func(step, want string) {
		t.Helper()
		select {
		case s := <-got:
			if s != want {
				t.Fatalf("%s: phone-hal-audio got %s, want %s", step, s, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: phone-hal-audio got nothing", step)
		}
	}
	r, err := parseUCM(t, halArgs(sock)...)
	if err != nil {
		t.Fatal(err)
	}
	r.Tool, r.State = noTool{}, filepath.Join(dir, "audiod-ucm.json")
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	backs, stop := make(chan struct{}, 4), make(chan struct{})
	defer close(stop)
	go ucm.HALBridge{Sock: sock}.Watch(func() {
		halBack(r, sock)
		backs <- struct{}{}
	}, 20*time.Millisecond, stop)
	back := func(step string) {
		t.Helper()
		select {
		case <-backs:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: audiod did not connect", step)
		}
	}
	back("start")

	a, b := net.Pipe()
	followed := make(chan struct{})
	go func() {
		followSession(a, r)
		close(followed)
	}()
	// The last event's routing may still be saving r.State into dir: done
	// before t.TempDir's removal, or that removal finds the directory not empty.
	defer func() {
		b.Close()
		<-followed
	}()
	tel := wire.New(b)
	var req wire.RPC
	if tel.Recv(&req) != nil || tel.Recv(&req) != nil || req.Method != svc.TelCalls {
		t.Fatalf("audiod asked %+v", req)
	}
	send := func(v any) {
		t.Helper()
		if err := tel.Send(v); err != nil {
			t.Fatal(err)
		}
	}
	send(map[string]any{"id": callsReq, "ok": true, "result": []ui.TelCall{{ID: "1", Dir: "in", State: "active", Muted: true}}})
	next("in a call", `call {"in_call":true,"output":"earpiece","muted":true}`)
	if err := r.SetRoute(ui.RouteSpeaker); err != nil {
		t.Fatal(err)
	}
	next("speaker", `call {"in_call":true,"output":"speaker","muted":true}`)

	gone()
	halBridgeAt(t, sock, got)
	back("the next bridge")
	next("the next bridge", `call {"in_call":true,"output":"speaker","muted":true}`)
	send(map[string]any{"event": svc.TelEventCall, "call": ui.TelCall{ID: "1", Dir: "in", State: "ended"}})
	next("ended", `call {"in_call":false,"muted":false}`)
	select {
	case s := <-got:
		t.Fatalf("then %s", s)
	case <-time.After(100 * time.Millisecond):
	}
}

// telephonyd's calls reach phone-hal-audio as audiod follows them.
func TestHALCallFromTelephonyd(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "hal-audio.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 8)
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			conn := wire.New(nc)
			var req wire.RPC
			if conn.Recv(&req) == nil {
				got <- req.Method + " " + string(req.Params)
				_ = conn.Send(wire.RPC{ID: req.ID, OK: true, Result: []byte(`{}`)})
			}
			conn.Close()
		}
	}()
	next := func(step, want string) {
		t.Helper()
		select {
		case s := <-got:
			if s != want {
				t.Fatalf("%s: phone-hal-audio got %s, want %s", step, s, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: phone-hal-audio got nothing", step)
		}
	}

	r, err := parseUCM(t, halArgs(sock)...)
	if err != nil {
		t.Fatal(err)
	}
	r.Tool, r.State = noTool{}, filepath.Join(dir, "audiod-ucm.json")
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	followed := make(chan struct{})
	go func() {
		followSession(a, r)
		close(followed)
	}()
	// The last event's routing may still be saving r.State into dir: done
	// before t.TempDir's removal, or that removal finds the directory not empty.
	defer func() {
		b.Close()
		<-followed
	}()
	tel := wire.New(b)
	var req wire.RPC
	if tel.Recv(&req) != nil || tel.Recv(&req) != nil || req.Method != svc.TelCalls {
		t.Fatalf("audiod asked %+v", req)
	}
	send := func(v any) {
		t.Helper()
		if err := tel.Send(v); err != nil {
			t.Fatal(err)
		}
	}
	send(map[string]any{"id": callsReq, "ok": true, "result": []ui.TelCall{}})
	next("no call", `call {"in_call":false,"muted":false}`)
	send(map[string]any{"event": svc.TelEventCall, "call": ui.TelCall{ID: "1", Dir: "in", State: "active"}})
	next("answered", `call {"in_call":true,"output":"earpiece","muted":false}`)
	if err := r.SetRoute(ui.RouteSpeaker); err != nil {
		t.Fatal(err)
	}
	next("speaker", `call {"in_call":true,"output":"speaker","muted":false}`)
	if err := r.SetCallVolume("speaker", 0.3); err != nil {
		t.Fatal(err)
	}
	next("volume", `call {"in_call":true,"output":"speaker","muted":false,"volume":0.3}`)
	send(map[string]any{"event": svc.TelEventCall, "call": ui.TelCall{ID: "1", Dir: "in", State: "ended"}})
	next("ended", `call {"in_call":false,"muted":false}`)
}
