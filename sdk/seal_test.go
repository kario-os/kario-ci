package sdk

import (
	"encoding/base64"
	"errors"
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Seal and Unseal ask keystore.seal and keystore.unseal, as the app or as
// its mini-program, with the data in base64; SealGone tells a cleared key
// from a value that is not the app's.
func TestSealUnseal(t *testing.T) {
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
		sealed string
		data   []byte
		err    error
	}
	got := make(chan answer, 4)
	a.OnStart = func(string) {
		go func() {
			sealed, err := a.SealAs("Cafe", "token", []byte("t\x00ken"))
			got <- answer{sealed: sealed, err: err}
			data, err := a.Unseal("token", "k1.abc")
			got <- answer{data: data, err: err}
			_, err = a.Unseal("token", "k1.old")
			got <- answer{err: err}
			_, err = a.Unseal("token", "k1.other")
			got <- answer{err: err}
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
	type request struct {
		capability, origin string
		args               any
		answer             ui.Msg
	}
	for i, r := range []request{
		{ui.CapKeySeal, "Cafe", ui.SealArgs{Purpose: "token", Data: base64.StdEncoding.EncodeToString([]byte("t\x00ken"))},
			ui.Msg{OK: true, Data: mustJSON(ui.SealRes{Sealed: "k1.abc"})}},
		{ui.CapKeyUnseal, "", ui.UnsealArgs{Purpose: "token", Sealed: "k1.abc"},
			ui.Msg{OK: true, Data: mustJSON(ui.UnsealRes{Data: base64.StdEncoding.EncodeToString([]byte("t\x00ken"))})}},
		{ui.CapKeyUnseal, "", ui.UnsealArgs{Purpose: "token", Sealed: "k1.old"}, ui.Msg{Err: ui.ErrSealGone}},
		{ui.CapKeyUnseal, "", ui.UnsealArgs{Purpose: "token", Sealed: "k1.other"}, ui.Msg{Err: ui.ErrSealInvalid}},
	} {
		m = ui.Msg{}
		if err := shell.Recv(&m); err != nil || m.T != ui.MsgReq || m.Cap != r.capability || m.Origin != r.origin {
			t.Fatalf("request %d: %+v %v", i, m, err)
		}
		if want := mustJSON(r.args); string(m.Args) != string(want) {
			t.Fatalf("request %d: %s, want %s", i, m.Args, want)
		}
		res := r.answer
		res.T, res.Req = ui.MsgRes, m.Req
		_ = shell.Send(res)
	}
	var ans [4]answer
	for i := range ans {
		select {
		case ans[i] = <-got:
		case <-time.After(10 * time.Second):
			t.Fatal("no answer")
		}
	}
	if ans[0].err != nil || ans[0].sealed != "k1.abc" {
		t.Errorf("seal: %+v", ans[0])
	}
	if ans[1].err != nil || string(ans[1].data) != "t\x00ken" {
		t.Errorf("unseal: %+v", ans[1])
	}
	if !SealGone(ans[2].err) {
		t.Errorf("a cleared key: %v", ans[2].err)
	}
	if ans[3].err == nil || SealGone(ans[3].err) || Reason(ans[3].err) != ui.ErrSealInvalid {
		t.Errorf("not the app's: %v", ans[3].err)
	}
	if SealGone(nil) || SealGone(errors.New("keystore unavailable")) {
		t.Error("SealGone of another error")
	}
}
