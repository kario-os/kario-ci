package se

import (
	"errors"
	"io/fs"
	"math/bits"
	"os"
	"path/filepath"
	"testing"
)

// The requests are ese_ese_spi.h's, _IOW(0xEA, nr, long), as an arm64
// kernel numbers them.
func TestP73Ioctls(t *testing.T) {
	if bits.UintSize != 64 {
		t.Skip("the numbers below are a 64-bit long's")
	}
	if p61IOW(p61SetSPMPwr) != 0x4008EA04 || p61IOW(eseColdReset) != 0x4008EA0C {
		t.Fatalf("P61_SET_SPM_PWR %#x, ESE_PERFORM_COLD_RESET %#x", p61IOW(p61SetSPMPwr), p61IOW(eseColdReset))
	}
}

// What is not the driver's node does not open as one.
func TestOpenP73Refuses(t *testing.T) {
	dir := t.TempDir()
	if _, err := OpenP73(filepath.Join(dir, "p73")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a missing node: %v", err)
	}
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err := OpenP73(plain); err == nil {
		d.Close()
		t.Fatal("a plain file opened as the eSE's device")
	}
}
