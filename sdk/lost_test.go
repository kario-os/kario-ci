package sdk

import (
	"errors"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// When the connection ends, the calls waiting for an answer fail as
// "connection lost" instead of waiting for ever (the Shell that would answer
// them has gone), a Go callback in its turn before Run returns; a call made
// after fails at once.
func TestCallsFailWhenConnectionEnds(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	ran := make(chan error, 1)
	go func() { ran <- a.Run() }()
	called, went := make(chan error, 1), make(chan error, 1)
	go func() { called <- a.Call(ui.CapClipboardSet, map[string]string{"text": "x"}, nil) }()
	a.Post(func() { a.Go(ui.CapClipboardSet, map[string]string{"text": "y"}, nil, func(err error) { went <- err }) })
	for reqs := 0; reqs < 2; {
		var m ui.Msg
		if err := shell.Recv(&m); err != nil {
			t.Fatal(err)
		}
		if m.T == ui.MsgReq {
			reqs++
		}
	}
	shell.Close()
	lost := func(what string, err error) {
		t.Helper()
		var ce *CallError
		if !errors.As(err, &ce) || ce.Reason != "connection lost" {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, c := range []struct {
		what string
		ch   chan error
	}{{"Call", called}, {"Go", went}} {
		select {
		case err := <-c.ch:
			lost(c.what, err)
		case <-time.After(10 * time.Second):
			t.Fatalf("%s still waits after the connection ended", c.what)
		}
	}
	select {
	case <-ran:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
	lost("a Call after", a.Call(ui.CapClipboardSet, map[string]string{"text": "z"}, nil))
}
