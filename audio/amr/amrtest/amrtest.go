// Package amrtest is phone-amrenc in tests: the one make amrenc builds
// against the system's opencore-amr (libopencore-amrnb-dev), or the one
// PHONE_AMRENC names.
package amrtest

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/amr"
)

// RequireEnv set makes a test without phone-amrenc fail, not skip: CI,
// which builds it.
const RequireEnv = "PHONE_AMRENC_REQUIRE"

// Use points amr.Program at phone-amrenc for t and returns it: PHONE_AMRENC,
// or build/amrenc/phone-amrenc in this module (make amrenc). Without one t
// is skipped, or fails where RequireEnv is set.
func Use(t testing.TB) string {
	t.Helper()
	p := os.Getenv("PHONE_AMRENC")
	if p == "" {
		root, err := moduleRoot()
		if err != nil {
			t.Fatal(err)
		}
		p = filepath.Join(root, "build", "amrenc", "phone-amrenc")
	}
	if _, err := os.Stat(p); err != nil {
		if os.Getenv(RequireEnv) != "" {
			t.Fatalf("no phone-amrenc (make amrenc): %v", err)
		}
		t.Skipf("no phone-amrenc (make amrenc, with libopencore-amrnb-dev): %v", err)
	}
	old := amr.Program
	amr.Program = p
	t.Cleanup(func() { amr.Program = old })
	return p
}

// Tone is d of a hz sine at rate, mono, at a third of full scale.
func Tone(rate, hz int, d time.Duration) []int16 {
	pcm := make([]int16, int(d.Seconds()*float64(rate)))
	for i := range pcm {
		pcm[i] = int16(math.Round(32767.0 / 3 * math.Sin(2*math.Pi*float64(hz)*float64(i)/float64(rate))))
	}
	return pcm
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if raw, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil && bytes.HasPrefix(raw, []byte("module github.com/kario-os/kario\n")) {
			return dir, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", errors.New("amrtest: not in the kario module")
		}
		dir = up
	}
}
