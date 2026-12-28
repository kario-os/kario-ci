package sdk

import (
	"encoding/json"
	"os"
	"strconv"
	"syscall"
	"testing"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// WithdrawCall names the call notification Notify raised: the Shell reads
// withdraw_call with its ID in value, and nothing else on the line.
func TestWithdrawCall(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := wire.New(os.NewFile(uintptr(fds[1]), "shell"))
	t.Cleanup(func() { shell.Close() })
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	a.Notify(ui.Notification{ID: "ring:7", Kind: "call", Title: "Zhang San"})
	a.WithdrawCall("ring:7")
	var lines []map[string]any
	for len(lines) < 2 {
		var raw json.RawMessage
		if err := shell.Recv(&raw); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if m["t"] != ui.MsgHello {
			lines = append(lines, m)
		}
	}
	if lines[0]["t"] != ui.MsgNotify {
		t.Fatalf("first %v, want the call's notify", lines[0])
	}
	if w := lines[1]; len(w) != 2 || w["t"] != ui.MsgWithdrawCall || w["value"] != "ring:7" {
		t.Fatalf("sent %v, want {t: %s, value: ring:7}", w, ui.MsgWithdrawCall)
	}
}
