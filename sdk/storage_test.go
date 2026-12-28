package sdk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"syscall"
	"testing"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// StorageFull is a write the disk or a quota refused, wrapped or not, the
// app's own or a capability's the system refused with its text, and no
// other error; TellStorageFull asks storage.full and has the system's
// answer.
func TestStorageFull(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&fs.PathError{Op: "write", Path: "notes.json", Err: syscall.ENOSPC}, true},
		{fmt.Errorf("saving: %w", &os.LinkError{Op: "rename", Old: "a", New: "b", Err: syscall.EDQUOT}), true},
		{&fs.PathError{Op: "open", Path: "notes.json", Err: syscall.EACCES}, false},
		{errors.New("no space left on device"), false},
		{&CallError{Cap: ui.CapContactsSave, Reason: "write /data/phone/contacts.json.tmp: no space left on device"}, true},
		{fmt.Errorf("draft: %w", &CallError{Cap: ui.CapSMSDraft, Reason: "phone-smsd: write sms.log: Disk quota exceeded"}), true},
		{&CallError{Cap: ui.CapContactsSave, Reason: "A contact needs a name or a number"}, false},
		{nil, false},
	} {
		if got := StorageFull(tc.err); got != tc.want {
			t.Errorf("StorageFull(%v) = %v", tc.err, got)
		}
	}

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
	type answer struct {
		res ui.StorageFullRes
		err error
	}
	got := make(chan answer, 1)
	a.OnStart = func(string) {
		go func() {
			res, err := a.TellStorageFull()
			got <- answer{res, err}
		}()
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
	if err := shell.Recv(&m); err != nil || m.T != ui.MsgReq || m.Cap != ui.CapStorageFull || string(m.Args) != "{}" {
		t.Fatalf("request: %+v %v", m, err)
	}
	want := ui.StorageFullRes{Shown: true, Text: "Storage full: only 30.0 MB free of 16.00 GB."}
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: mustJSON(want)})
	if r := <-got; r.err != nil || r.res != want {
		t.Fatalf("answered %+v, %v", r.res, r.err)
	}
}
