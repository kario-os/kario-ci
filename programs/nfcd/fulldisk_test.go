package nfcd

import (
	"encoding/json"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// diskFull makes the state's writes fail as on a full disk until undo.
func diskFull() (undo func()) {
	stateWrite = func(string, []byte, fs.FileMode) error { return syscall.ENOSPC }
	return func() { stateWrite = statefile.Write }
}

// stateNow is the engine's state in memory and on the disk.
func stateNow(t *testing.T, e *engine) (mem, disk string) {
	t.Helper()
	e.mu.Lock()
	raw, _ := json.Marshal(e.st)
	e.mu.Unlock()
	file, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw), string(file)
}

func fullDiskErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), syscall.ENOSPC.Error())
}

// On a full disk every change the user asks of the card pack and the NFC
// settings is refused with the write's error, which the apps tell a full
// disk by (sdk.StorageFull reads it in a call's reason), and the state
// stays as it was, in memory and on the disk; with room the same change
// goes through, and a card read before a refused add can still be added.
// Before, phone-nfcd ignored the write's error: the change answered
// success and lived in memory until phone-nfcd restarted.
func TestChangesRefusedOnAFullDisk(t *testing.T) {
	dir := t.TempDir()
	w := newWorld(t, dir)
	w.policy(false, true, walletCards...)
	home := w.door("Home", "04A1B2C3")
	office := w.door("Office", "04D5E6F7")
	for _, c := range []struct {
		name string
		args ui.NFCSetArgs
	}{
		{"rename", ui.NFCSetArgs{Key: ui.NFCSetRename, Card: home.ID, Name: "Flat"}},
		{"foreground", ui.NFCSetArgs{Key: ui.NFCSetForeground, On: true}},
		{"default payment", ui.NFCSetArgs{Key: ui.NFCSetPayment, App: "com.example.pay"}},
		{"express", ui.NFCSetArgs{Key: ui.NFCSetExpress, Card: "com.example.pay/transit"}},
		{"locked", ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: home.ID, On: false}},
		{"move", ui.NFCSetArgs{Key: ui.NFCSetMove, Card: office.ID, By: -1}},
		{"NFC off", ui.NFCSetArgs{Key: ui.NFCSetEnabled, On: false}},
		{"NFC on", ui.NFCSetArgs{Key: ui.NFCSetEnabled, On: true}},
		{"delete", ui.NFCSetArgs{Key: ui.NFCSetDelete, Card: office.ID}},
	} {
		mem, disk := stateNow(t, w.e)
		undo := diskFull()
		_, err := w.call(svc.NFCSet, c.args)
		undo()
		if !fullDiskErr(err) {
			t.Errorf("%s on a full disk: %v, want the write's error", c.name, err)
		}
		if m, d := stateNow(t, w.e); m != mem || d != disk {
			t.Errorf("%s on a full disk: the state changed (memory %v, disk %v):\n%s\nwas\n%s", c.name, m != mem, d != disk, m, mem)
		}
		w.must(svc.NFCSet, c.args)
		if m, d := stateNow(t, w.e); m == mem || d == disk {
			t.Errorf("%s with room: memory changed %v, disk changed %v", c.name, m != mem, d != disk)
		}
	}

	if r := w.read("04112233", false, false); r.Result != ui.NFCReadOK {
		t.Fatalf("read: %+v", r)
	}
	mem, disk := stateNow(t, w.e)
	undo := diskFull()
	_, err := w.call(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetAddDoor, Name: "Gym"})
	undo()
	if !fullDiskErr(err) {
		t.Errorf("add on a full disk: %v, want the write's error", err)
	}
	if m, d := stateNow(t, w.e); m != mem || d != disk {
		t.Errorf("add on a full disk: the state changed (memory %v, disk %v)", m != mem, d != disk)
	}
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetAddDoor, Name: "Gym"})

	mem, _ = stateNow(t, w.e)
	again := newEngine(nfc.NewSim(), dir, func(svc.NFCEvent) {})
	if m, _ := stateNow(t, again); m != mem {
		t.Errorf("started again:\n%s\nwant\n%s", m, mem)
	}
	var names []string
	for _, d := range again.st.Doors {
		names = append(names, d.Name)
	}
	if strings.Join(names, " ") != "Flat Gym" || !again.st.Enabled || again.st.Express != "com.example.pay/transit" {
		t.Errorf("started again: doors %v, enabled %v, express %q", names, again.st.Enabled, again.st.Express)
	}
}

// A refused switch tells the controller nothing: it keeps listening with
// its wake-up taken, as the setting still on says; with room it stops.
func TestRefusedSwitchLeavesTheController(t *testing.T) {
	l := &wakeLog{Sim: nfc.NewSim()}
	e := newEngine(l, t.TempDir(), func(svc.NFCEvent) {})
	e.wake = l.wake
	e.st.Doors = []door{{ID: "door:1", Name: "Home", UID: "04A1B2C3"}}
	go e.run()
	l.took(t, "start", "wake on", "listen")
	raw, _ := json.Marshal(ui.NFCSetArgs{Key: ui.NFCSetEnabled, On: false})
	undo := diskFull()
	_, err := e.handle(svc.NFCSet, raw)
	undo()
	if !fullDiskErr(err) {
		t.Fatalf("NFC off on a full disk: %v, want the write's error", err)
	}
	l.took(t, "NFC off refused")
	e.mu.Lock()
	on := e.state().Enabled
	e.mu.Unlock()
	if !on {
		t.Fatal("NFC off refused, but the state says off")
	}
	setEnabled(t, e, false)
	l.took(t, "NFC off", "stop", "wake off")
	e.stop()
}

// An uninstalled app's choices go only once that is on the disk: refused,
// forget answers the write's error and keeps them, so the Shell's next ask
// (it asks again until phone-nfcd says yes) writes it. Before, the failed
// write was ignored, the next ask found nothing to drop and said yes, and
// after a restart the app installed again under the id took them over.
func TestForgetOnAFullDisk(t *testing.T) {
	dir := t.TempDir()
	w := newWorld(t, dir)
	w.policy(false, true, walletCards...)
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetPayment, App: "com.example.pay"})
	w.must(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetExpress, Card: "com.example.pay/transit"})
	forget := map[string]string{"app": "com.example.pay"}
	undo := diskFull()
	_, err := w.call(svc.NFCForget, forget)
	undo()
	if !fullDiskErr(err) {
		t.Errorf("forget on a full disk: %v, want the write's error", err)
	}
	w.must(svc.NFCForget, forget)
	st := newEngine(nfc.NewSim(), dir, func(svc.NFCEvent) {}).st
	if st.DefaultPayment != "" || st.Express != "" {
		t.Errorf("started again: default payment %q, express %q", st.DefaultPayment, st.Express)
	}
}

// clone gives each slice, map and pointer of the state a copy of its own:
// a field added to saved without one would let a refused change through.
func TestSavedCloneSharesNothing(t *testing.T) {
	var s saved
	v := reflect.ValueOf(&s).Elem()
	ref := func(k reflect.Kind) bool { return k == reflect.Slice || k == reflect.Map || k == reflect.Pointer }
	for i := range v.NumField() {
		f := v.Field(i)
		switch f.Kind() {
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
		case reflect.Map:
			f.Set(reflect.MakeMap(f.Type()))
			f.SetMapIndex(reflect.New(f.Type().Key()).Elem(), reflect.New(f.Type().Elem()).Elem())
		case reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
		}
	}
	c := reflect.ValueOf(s.clone())
	for i := range v.NumField() {
		if ref(v.Field(i).Kind()) && v.Field(i).Pointer() == c.Field(i).Pointer() {
			t.Errorf("clone shares %s", v.Type().Field(i).Name)
		}
	}
}
