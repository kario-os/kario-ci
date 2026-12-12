package sdk

import (
	"encoding/json"
	"net"
	"os"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A Shell that took the connection over before the app had its start (the
// one before went after it read hello) has never heard hello: resync gets
// hello again, the same, ahead of what waits for start, and start then
// starts the app. OnResync is not called before OnStart; a resync after it
// is answered as always, without hello.
func TestResyncBeforeStart(t *testing.T) {
	forms, _ := json.Marshal([]ui.ProtoForm{testV1})
	for _, tc := range []struct{ name, env string }{{"one major", ""}, {"two majors", string(forms)}} {
		t.Run(tc.name, func(t *testing.T) {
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
			end := nc.(*net.UnixConn)
			shell := wire.New(end)
			defer shell.Close()
			t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
			t.Setenv("PHONE_APP_ID", "com.test.app")
			t.Setenv(ui.EnvTestForms, tc.env)
			a, err := New()
			if err != nil {
				t.Fatal(err)
			}
			var resynced atomic.Int32
			a.OnStart = func(string) { a.Reset(ui.Screen{ID: "main", Title: "started"}) }
			a.OnResync = func() { resynced.Add(1) }
			if tc.env != "" {
				a.Toast("early")
			}
			go func() { _ = a.Run() }()
			line := func() string {
				t.Helper()
				var raw json.RawMessage
				_ = end.SetReadDeadline(time.Now().Add(5 * time.Second))
				if err := shell.Recv(&raw); err != nil {
					t.Fatalf("nothing from the app in 5s: %v", err)
				}
				return string(raw)
			}
			hello := line()
			_ = shell.Send(ui.Msg{T: ui.MsgResync})
			if got := line(); got != hello {
				t.Fatalf("resync before start: %s, want hello again (%s)", got, hello)
			}
			_ = shell.Send(ui.Msg{T: ui.MsgStart, Proto: ui.Proto})
			if tc.env != "" {
				if got := line(); got != `{"t":"toast","text":"early"}` {
					t.Fatalf("the toast held for start: %s", got)
				}
			}
			if got := line(); got != `{"t":"reset","screen":{"id":"main","title":"started","body":null}}` {
				t.Fatalf("after start: %s", got)
			}
			if n := resynced.Load(); n != 0 {
				t.Fatalf("OnResync ran %d times before start", n)
			}
			_ = shell.Send(ui.Msg{T: ui.MsgResync})
			if got := line(); got != `{"t":"reset","screen":{"id":"main","title":"started","body":null}}` {
				t.Fatalf("resync after start: %s, want the page again", got)
			}
			a.Post(func() {
				if n := resynced.Load(); n != 1 {
					t.Errorf("OnResync ran %d times after start", n)
				}
				a.Toast("done")
			})
			if got := line(); got != `{"t":"toast","text":"done"}` {
				t.Fatalf("after the resync: %s", got)
			}
		})
	}
}
