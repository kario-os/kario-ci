package sdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A message whose line, its newline included, would be longer than the
// Shell reads (wire.MaxLine) is not sent: the Shell's read would fail and
// the app be ended (docs/22 §8.1). A page or toast is logged instead (a
// page is not mirrored either), a call fails with "the message is over 4
// MB", and the connection goes on. A line of wire.MaxLine bytes still goes.
func TestMessageOverMaxLineNotSent(t *testing.T) {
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
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	got, failed := make(chan ui.Msg, 16), make(chan error, 1)
	go func() {
		for {
			var m ui.Msg
			if err := shell.Recv(&m); err != nil {
				failed <- err
				// A write still under way fails instead of blocking.
				shell.Close()
				return
			}
			got <- m
		}
	}()
	next := func(what string) ui.Msg {
		t.Helper()
		select {
		case m := <-got:
			return m
		case err := <-failed:
			t.Fatalf("%s: the Shell's read failed: %v", what, err)
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: nothing reached the Shell", what)
		}
		return ui.Msg{}
	}
	toast := func(text string) {
		t.Helper()
		a.Toast(text)
		if m := next(text); m.T != ui.MsgToast || m.Text != text {
			t.Fatalf("sent %s %q, want the toast %q", m.T, m.Text, text)
		}
	}

	a.Reset(ui.Screen{ID: "root"})
	if m := next("reset"); m.T != ui.MsgReset {
		t.Fatalf("sent %s, want reset", m.T)
	}
	base, _ := json.Marshal(ui.Msg{T: ui.MsgToast, Text: "x"})
	fits := strings.Repeat("f", wire.MaxLine-len(base))
	a.Toast(fits)
	if m := next("a toast of wire.MaxLine bytes"); m.T != ui.MsgToast || len(m.Text) != len(fits) {
		t.Fatalf("sent %s of %d bytes, want the toast of %d", m.T, len(m.Text), len(fits))
	}

	a.Toast(fits + "f")
	toast("after a toast one byte too long")

	var rows []ui.Node
	for i := 0; i < 40000; i++ {
		rows = append(rows, Text("row "+strconv.Itoa(i)+" "+strings.Repeat("r", 100)))
	}
	a.Push(ui.Screen{ID: "list", Title: "A very long list", Body: rows})
	if a.Top() != "root" {
		t.Errorf("top %q after a page that was not sent, want root", a.Top())
	}
	toast("after a page too long")

	called := make(chan error, 1)
	go func() {
		called <- a.Call(ui.CapClipboardSet, map[string]string{"text": strings.Repeat("c", wire.MaxLine)}, nil)
	}()
	select {
	case err := <-called:
		var ce *CallError
		if !errors.As(err, &ce) || ce.Cap != ui.CapClipboardSet || ce.Reason != "the message is over 4 MB" {
			t.Errorf("call with arguments too long: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a call with arguments too long still waits")
	}
	a.mu.Lock()
	waiting := len(a.pending)
	a.mu.Unlock()
	if waiting != 0 {
		t.Errorf("%d calls wait for an answer after the refused one", waiting)
	}
	toast("after a call too long")

	for _, want := range []string{"send toast: the message is over 4 MB (", "send push: the message is over 4 MB (", "send req: the message is over 4 MB ("} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logged.String())
		}
	}
}
