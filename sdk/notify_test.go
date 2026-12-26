package sdk

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A conversation read elsewhere: the app's notification carries its
// thread, and CancelNotifs asks notify.cancel@2 for that thread and hands
// back what the system answered, an older system's refusal as the error.
func TestCancelNotifs(t *testing.T) {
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
	got := make(chan string, 2)
	a.OnStart = func(string) {
		a.Notify(ui.Notification{ID: "msg:z", Title: "Z", Body: "hi", Thread: "z"})
		a.CancelNotifs(ui.NotifyCancel2Args{Thread: "z"}, func(r ui.NotifyCancelled, err error) {
			got <- strconv.Itoa(r.Cancelled) + " " + strconv.Itoa(r.Withdrawn) + Reason(err)
		})
		a.CancelNotifs(ui.NotifyCancel2Args{ID: "msg:y", Thread: "y"}, func(r ui.NotifyCancelled, err error) {
			got <- strconv.Itoa(r.Withdrawn) + " " + Reason(err)
		})
	}
	go func() { _ = a.Run() }()
	var m ui.Msg
	for m.T != ui.MsgHello {
		if err := shell.Recv(&m); err != nil {
			t.Fatal(err)
		}
	}
	_ = shell.Send(ui.Msg{T: ui.MsgStart})
	m = ui.Msg{}
	if err := shell.Recv(&m); err != nil || m.T != ui.MsgNotify || m.Notif == nil || m.Notif.Thread != "z" {
		t.Fatalf("the notification went as %+v %v", m, err)
	}
	for _, want := range []struct {
		args string
		res  ui.Msg
	}{
		{`{"thread":"z"}`, ui.Msg{OK: true, Data: mustJSON(ui.NotifyCancelled{Withdrawn: 2})}},
		{`{"id":"msg:y","thread":"y"}`, ui.Msg{Err: `unknown capability "notify.cancel@2" (served: notify.cancel@1)`}},
	} {
		m = ui.Msg{}
		if err := shell.Recv(&m); err != nil || m.T != ui.MsgReq || m.Cap != ui.CapNotifyCancel2 || string(m.Args) != want.args {
			t.Fatalf("asked %+v %s %v, want %s %s", m, m.Args, err, ui.CapNotifyCancel2, want.args)
		}
		res := want.res
		res.T, res.Req = ui.MsgRes, m.Req
		_ = shell.Send(res)
	}
	for _, want := range []string{"0 2", `0 unknown capability "notify.cancel@2" (served: notify.cancel@1)`} {
		select {
		case g := <-got:
			if g != want {
				t.Errorf("got %q, want %q", g, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no answer")
		}
	}
}
