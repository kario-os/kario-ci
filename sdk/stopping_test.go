package sdk

import (
	"os"
	"slices"
	"strconv"
	"syscall"
	"testing"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// About to be stopped in the background (ui.EventStopping, the end of the
// connection right after, as the Shell sends them): the app hears the
// event, then hands over its state as it is now, before Run returns.
func TestStoppingHandsOverTheState(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	defer shell.Close()
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	var heard []string
	n := 1
	a.OnEvent = func(name, value string) {
		heard = append(heard, "event "+name)
		n = 2
	}
	a.OnSave = func() any {
		heard = append(heard, "save")
		return map[string]int{"n": n}
	}
	ran := make(chan error, 1)
	go func() { ran <- a.Run() }()
	var m ui.Msg
	if err := shell.Recv(&m); err != nil || m.T != ui.MsgHello {
		t.Fatalf("hello: %+v %v", m, err)
	}
	for _, m := range []ui.Msg{{T: ui.MsgStart}, {T: ui.MsgEvent, Event: ui.EventStopping}} {
		if err := shell.Send(m); err != nil {
			t.Fatal(err)
		}
	}
	if err := shell.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 4)
	go func() {
		defer close(got)
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				return
			}
			if m.T == ui.MsgState {
				got <- string(m.Data)
			}
		}
	}()
	<-ran
	a.conn.Close()
	var states []string
	for s := range got {
		states = append(states, s)
	}
	if !slices.Equal(states, []string{`{"n":2}`}) || !slices.Equal(heard, []string{"event stopping", "save"}) {
		t.Fatalf("states %q, heard %q", states, heard)
	}
}
