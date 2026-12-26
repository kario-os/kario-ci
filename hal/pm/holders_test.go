package pm

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// What holds the kernel up: the wake-up sources with time active now and
// the wake locks held, by name, each once; a wake lock's own source is the
// wake lock, and one without a source (a kernel before 5.4) is named too.
func TestHolders(t *testing.T) {
	root := tree(t, "mem\n")
	if got := Holders(); len(got) != 0 {
		t.Errorf("without class/wakeup: %v", got)
	}
	const haptics = "c440000.spmi:pmic@3:haptics@c000"
	src := func(n string, attrs ...string) {
		for i := 0; i+1 < len(attrs); i += 2 {
			put(t, root, "class/wakeup/wakeup"+n+"/"+attrs[i], attrs[i+1])
		}
	}
	src("1", "name", "alarmtimer.0.auto", "active_time_ms", "0", "active_count", "40")
	src("2", "name", haptics, "active_time_ms", "1532", "active_count", "12", "prevent_suspend_time_ms", "0")
	src("3", "name", "battery", "active_time_ms", "40")
	src("4", "name", "battery", "active_time_ms", "7", "active_count", "9")
	src("5", "name", "no-time")
	src("6", "name", "", "active_time_ms", "9")
	src("7", "name", "garbled", "active_time_ms", "x")
	src("8", "name", "vendor_hold", "active_time_ms", "900", "active_count", "2", "prevent_suspend_time_ms", "5000")
	put(t, root, "power/wake_lock", "vendor_hold phone-bringup")

	got := Holders()
	var names, labels, full []string
	for _, h := range got {
		names, labels, full = append(names, h.Name), append(labels, h.Label()), append(full, h.String())
	}
	if want := []string{"battery", haptics, "phone-bringup", "vendor_hold"}; !slices.Equal(names, want) {
		t.Fatalf("holders %q, want %q", names, want)
	}
	if want := []string{"battery", haptics, "wake lock phone-bringup", "wake lock vendor_hold (foreign)"}; !slices.Equal(labels, want) {
		t.Errorf("labels %q, want %q", labels, want)
	}
	want := []string{
		"battery (active 40ms)",
		haptics + " (active 1.532s, 12 activations)",
		"wake lock phone-bringup",
		"wake lock vendor_hold (foreign; active 900ms, 2 activations, kept autosleep off 5s)",
	}
	if !slices.Equal(full, want) {
		t.Errorf("with their counts %q,\nwant %q", full, want)
	}
	if h := got[3]; !h.WakeLock || !h.Foreign || h.Activations != 2 || h.Active != 900*time.Millisecond || h.Prevented != 5*time.Second {
		t.Errorf("the vendor's wake lock: %+v", h)
	}
}

// The bring-up image's wake lock is Kario's own, so it is not called out:
// the name must stay the one its watcher takes.
func TestOwnWakeLockIsTheBringUpOne(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "yocto", "meta-phone", "recipes-bsp", "phone-bringup", "files", "bringup-awake"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^lock=(\S+)$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("bringup-awake sets no lock=")
	}
	if lock := string(m[1]); Foreign(lock) || !slices.Equal(OwnWakeLocks, []string{lock}) {
		t.Errorf("bringup-awake takes %q, Kario's own wake locks are %q", lock, OwnWakeLocks)
	}
	if !Foreign("vendor_hold") {
		t.Error("a vendor's wake lock is not foreign")
	}
}

// Arm is the handshake's second half alone: the count written back, and
// nothing suspended; refused, it names what held the kernel up and By
// gives the cause, sources before holders.
func TestArm(t *testing.T) {
	root := tree(t, "mem\n")
	var s System
	count, err := s.Count()
	if err != nil {
		t.Fatal(err)
	}
	put(t, root, "power/wakeup_count", "0")
	if err := s.Arm(count); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, "power/wakeup_count"); got != "42" {
		t.Errorf("wakeup_count written back as %q", got)
	}
	if got := read(t, root, "power/state"); got != "mem\n" {
		t.Errorf("state %q: armed, it suspended", got)
	}

	put(t, root, "power/wake_lock", "phone-bringup")
	write = func(path, v string) error {
		return &os.PathError{Op: "write", Path: path, Err: syscall.EINVAL}
	}
	t.Cleanup(func() { write = writeFile })
	err = s.Arm(count)
	var ab *Aborted
	if !errors.As(err, &ab) {
		t.Fatalf("refused: %v, not an Aborted", err)
	}
	if err.Error() != "suspend aborted by a wake-up event; held by wake lock phone-bringup" || ab.By() != "wake lock phone-bringup" {
		t.Errorf("refused under the bring-up lock: %v (by %q)", err, ab.By())
	}
	write = func(path, v string) error {
		return &os.PathError{Op: "write", Path: path, Err: syscall.EBUSY}
	}
	put(t, root, "power/autosleep", "freeze")
	if err := s.Arm(count); !errors.Is(err, ErrAutosleep) || errors.As(err, &ab) || !strings.Contains(err.Error(), "autosleep is on (freeze)") {
		t.Errorf("refused under autosleep: %v", err)
	}
	for _, c := range []struct {
		ab   Aborted
		want string
	}{
		{Aborted{}, ""},
		{Aborted{Sources: []string{"alarmtimer.0.auto"}, Holders: []Holder{{Name: "x", WakeLock: true, Foreign: true}}}, "alarmtimer.0.auto"},
		{Aborted{Holders: []Holder{{Name: "x", WakeLock: true, Foreign: true, Active: time.Second}, {Name: "battery", Active: time.Second}}}, "wake lock x (foreign), battery"},
	} {
		if got := c.ab.By(); got != c.want {
			t.Errorf("%+v by %q, want %q", c.ab, got, c.want)
		}
	}
}
