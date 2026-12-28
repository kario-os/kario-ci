package nfc

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/hal"
)

func TestWakeSource(t *testing.T) {
	root := t.TempDir()
	saved := hal.SysRoot
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = saved })
	// /dev/null stands in for the controller's node (character device 1:3).
	if err := WakeSource("/dev/null", true); !errors.Is(err, ErrNoWakeup) {
		t.Fatalf("a device without the attribute became a wake-up source: %v", err)
	}
	attr := filepath.Join(root, "dev", "char", "1:3", "device", "power", "wakeup")
	if err := os.MkdirAll(filepath.Dir(attr), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attr, []byte("disabled\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WakeSource("/dev/null", true); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(attr); string(raw) != "enabled" {
		t.Fatalf("power/wakeup is %q", raw)
	}
	if err := WakeSource(t.TempDir(), true); err == nil {
		t.Fatal("a directory became a wake-up source")
	}
}

// NFC off gives the wake-up back and NFC on takes it again, on the I2C
// client's attribute (the node's parent) and else on the node's own; a
// driver without one has nothing to give back.
func TestWakeSourceOff(t *testing.T) {
	root := t.TempDir()
	saved := hal.SysRoot
	hal.SysRoot = root
	t.Cleanup(func() { hal.SysRoot = saved })
	if err := WakeSource("/dev/null", false); err != nil {
		t.Fatalf("off without the attribute: %v", err)
	}
	node := filepath.Join(root, "dev", "char", "1:3")
	own := filepath.Join(node, "power", "wakeup")
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("enabled\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WakeSource("/dev/null", false); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(own); string(raw) != "disabled" {
		t.Fatalf("the node's own power/wakeup is %q after off", raw)
	}
	client := filepath.Join(node, "device", "power", "wakeup")
	if err := os.MkdirAll(filepath.Dir(client), 0o755); err != nil {
		t.Fatal(err)
	}
	// The I2C core arms a "wakeup-source" client at its probe.
	if err := os.WriteFile(client, []byte("enabled\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i, on := range []bool{false, true, false} {
		if err := WakeSource("/dev/null", on); err != nil {
			t.Fatalf("step %d (on %v): %v", i, on, err)
		}
		want := map[bool]string{true: "enabled", false: "disabled"}[on]
		if raw, _ := os.ReadFile(client); string(raw) != want {
			t.Fatalf("step %d: the client's power/wakeup is %q, want %q", i, raw, want)
		}
	}
	if raw, _ := os.ReadFile(own); string(raw) != "disabled" {
		t.Fatalf("the node's own power/wakeup became %q beside the client's", raw)
	}
}
