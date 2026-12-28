package sdk

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"testing"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A refused call's error keeps its whole text for logs and for the checks
// apps make on it; Reason is the system's words without the capability.
func TestReason(t *testing.T) {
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
	go a.Run()
	const locked = "the SIM card is locked: enter its PIN first"
	go func() {
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				return
			}
			if m.T != ui.MsgReq {
				continue
			}
			why := locked
			if m.Cap == ui.CapScanQR {
				why = ui.ErrCancelled
			}
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: why})
		}
	}()

	err = a.Call(ui.CapTelDial, ui.DialArgs{Number: "10086"}, nil)
	if err == nil || err.Error() != ui.CapTelDial+": "+locked {
		t.Fatalf("refused call's error %v, want %q", err, ui.CapTelDial+": "+locked)
	}
	if got := Reason(err); got != locked {
		t.Errorf("Reason = %q, want %q", got, locked)
	}
	if got := Reason(fmt.Errorf("dialling: %w", err)); got != locked {
		t.Errorf("Reason of a wrapped refusal = %q, want %q", got, locked)
	}

	done := make(chan error, 1)
	a.Go(ui.CapScanQR, nil, nil, func(err error) { done <- err })
	err = <-done
	if !ui.Cancelled(err) || Reason(err) != ui.ErrCancelled {
		t.Errorf("cancelled scan: error %v, Reason %q", err, Reason(err))
	}

	other := errors.New("audio stream without its ring")
	if got := Reason(other); got != other.Error() {
		t.Errorf("Reason of another error = %q, want its text", got)
	}
	if got := Reason(nil); got != "" {
		t.Errorf("Reason(nil) = %q", got)
	}
}
