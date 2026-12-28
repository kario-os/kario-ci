package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/sdk/sdktest"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// diskFull makes the app's writes fail for want of space, as on a full
// disk. writeKeep is wrapped once, before any test starts an app.
var diskFull atomic.Bool

func init() {
	write := writeKeep
	writeKeep = func(p string, data []byte, perm fs.FileMode) error {
		if diskFull.Load() {
			return &fs.PathError{Op: "write", Path: p, Err: syscall.ENOSPC}
		}
		return write(p, data, perm)
	}
}

// A trip or a top-up the full disk did not let the app write has the
// system say so (storage.full): a trip the first time since a write went
// through, a top-up each time; nothing more once its dialog said it, the
// app's own sentence where the system cannot say. The balance and the
// trips stay, and go with the next write. Before, the error went to the
// log only.
func TestTransitNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	own := tr.T("The phone's storage is full, so the transit card's balance and trips were not saved. They stay here while the app is open; free some space in Settings › My device › Storage.")
	t.Setenv("PHONE_DATA_DIR", t.TempDir())
	saved := transit
	t.Cleanup(func() { transit = saved })
	transit = &transitCard{Balance: 300}
	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	a, conn := sdktest.New(t)
	shell := wire.New(conn)
	t.Cleanup(func() { shell.Close() })
	w := &wallet{app: a, balance: 102400}
	go a.Run()
	msgs := make(chan ui.Msg, 64)
	go func() {
		defer close(msgs)
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				return
			}
			msgs <- m
		}
	}()
	trip := func() {
		raw, _ := json.Marshal(ui.NFCAPDU{Session: "s1", Card: "transit", APDU: hex.EncodeToString(nfc.Debit(100, 7))})
		w.onAPDU(string(raw))
	}
	topUp := func() { w.nfcAction(sdk.ActionEvent{Screen: "transit", Action: "topup"}) }
	// run does do on the app's loop, answering the storage.full it asks
	// for with answer (nil: it must not ask), and returns the toasts.
	run := func(what string, do func(), answer func(ui.Msg)) (toasts []string) {
		t.Helper()
		done := make(chan struct{})
		a.Post(func() {
			do()
			a.Toast("mark")
			close(done)
		})
		for {
			select {
			case m := <-msgs:
				switch {
				case m.T == ui.MsgReq && m.Cap == ui.CapStorageFull && answer != nil:
					answer(m)
				case m.T == ui.MsgReq && m.Cap == ui.CapStorageFull:
					t.Fatalf("%s: storage.full asked", what)
				case m.T == ui.MsgToast && m.Text == "mark":
					<-done
					return toasts
				case m.T == ui.MsgToast:
					toasts = append(toasts, m.Text)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("%s: not done (toasts %q)", what, toasts)
			}
		}
	}
	tell := func(res ui.StorageFullRes) func(ui.Msg) {
		return func(m ui.Msg) {
			data, _ := json.Marshal(res)
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data})
		}
	}
	refuse := func(m ui.Msg) {
		_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, Err: `unknown capability "storage.full"`})
	}
	for _, step := range []struct {
		what   string
		do     func()
		answer func(ui.Msg)
		want   []string
	}{
		{"a trip", trip, tell(ui.StorageFullRes{Text: said}), []string{said}},
		{"a second trip", trip, nil, nil},
		{"a top-up over the dialog", topUp, tell(ui.StorageFullRes{Shown: true, Text: said}), nil},
		{"a top-up on an older system", topUp, refuse, []string{own}},
	} {
		if got := run(step.what, step.do, step.answer); !slices.Equal(got, step.want) {
			t.Errorf("%s: toasts %q, want %q", step.what, got, step.want)
		}
	}
	diskFull.Store(false)
	run("a trip with room", trip, nil)
	if got := loadTransit(); got.Balance != 4000 || len(got.Trips) != 3 {
		t.Fatalf("written: %d, %d trips; want 4000 and 3", got.Balance, len(got.Trips))
	}
	diskFull.Store(true)
	if got := run("a trip full again", trip, tell(ui.StorageFullRes{Text: said})); !slices.Equal(got, []string{said}) {
		t.Errorf("full again after a write went through: toasts %q", got)
	}
}

// The wallet's side of the simplified flows, against the simulated
// readers' commands (hal/nfc).
func TestTransitCard(t *testing.T) {
	transit = &transitCard{Balance: 300}
	aid, _ := hex.DecodeString(transitAID)
	if r := transitAPDU(nfc.Select(aid)); nfc.SW(r) != 0x9000 {
		t.Fatalf("select: %X", r)
	}
	if r := transitAPDU(nfc.Select([]byte{0xF0, 1, 2, 3, 4})); nfc.SW(r) != 0x6A82 {
		t.Fatalf("another AID: %X", r)
	}
	if r := transitAPDU(nfc.GetBalance); nfc.SW(r) != 0x9000 || cents(r[:4]) != 300 {
		t.Fatalf("balance: %X", r)
	}
	if r := transitAPDU(nfc.Debit(200, 7)); nfc.SW(r) != 0x9000 || cents(r[:4]) != 100 || len(transit.Trips) != 1 {
		t.Fatalf("debit: %X, %+v", r, transit)
	}
	if r := transitAPDU(nfc.Debit(200, 7)); nfc.SW(r) != 0x9401 || transit.Balance != 100 {
		t.Fatalf("debit past the balance: %X, %+v", r, transit)
	}
}

func TestPaymentDirectory(t *testing.T) {
	aid, _ := hex.DecodeString(payAID)
	got := nfc.TLVFind(payFCI(), 0x4F)
	if len(got) != 1 || !bytes.Equal(got[0], aid) {
		t.Fatalf("the PPSE lists %X", got)
	}
	ppse, _ := hex.DecodeString(ui.PPSE)
	if sel, ok := selected(nfc.Select(ppse), ui.PPSE); !sel || !ok {
		t.Fatal("the PPSE select")
	}
}

// The card's record cut short (the power going while the gate debited it)
// is read from its copy; with neither whole the balance is nothing, not a
// new card's.
func TestTransitCardFromItsCopy(t *testing.T) {
	t.Setenv("PHONE_DATA_DIR", t.TempDir())
	saved := transit
	t.Cleanup(func() { transit = saved })
	transit = &transitCard{Balance: 300}
	if r := transitAPDU(nfc.Debit(120, 7)); nfc.SW(r) != 0x9000 {
		t.Fatalf("debit: %X", r)
	}
	transit.save()
	if err := os.Truncate(transitPath(), 12); err != nil {
		t.Fatal(err)
	}
	if got := loadTransit(); got.Balance != 180 || len(got.Trips) != 1 {
		t.Fatalf("cut short: %+v, want 180 and the trip from the copy", got)
	}
	for _, p := range []string{transitPath(), transitPath() + ".bak"} {
		if err := os.WriteFile(p, []byte(`{"balance":18`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := loadTransit(); got.Balance != 0 {
		t.Fatalf("neither whole: %+v, want nothing", got)
	}
	for _, p := range []string{transitPath(), transitPath() + ".bak"} {
		_ = os.Remove(p)
	}
	if got := loadTransit(); got.Balance != 2000 {
		t.Fatalf("a new card: %+v", got)
	}
}

// A record in a directory whose key is not in the kernel reads as locked
// (statefile.ErrLocked): the balance is nothing, not a new card's, and a
// trip writes nothing over the record. Before, it read as a new card, and
// the trip was written over it.
func TestTransitCardLocked(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PHONE_DATA_DIR", dir)
	statefiletest.Encrypt(t, map[string]statefile.Crypt{dir: statefile.Locked})
	saved := transit
	t.Cleanup(func() { transit = saved })
	if transit = loadTransit(); transit.Balance != 0 {
		t.Fatalf("locked: %+v, want nothing", transit)
	}
	transit.Balance = 300
	if r := transitAPDU(nfc.Debit(120, 7)); nfc.SW(r) != 0x9000 {
		t.Fatalf("debit: %X", r)
	}
	transit.save()
	for _, p := range []string{transitPath(), transitPath() + statefile.Bak} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s written: %v", p, err)
		}
	}
}
