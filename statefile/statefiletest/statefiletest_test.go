package statefiletest

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

// go test logs every environment variable and file a cached test reads
// into its own file through a 4 KB buffer; reading many of them under
// the limit makes that buffer go to disk while it is in force. Shown by
// `go test ./statefile/...` (package-list mode: the log is on), not with
// -count=1.
func TestFailPastKeepsGoTestsLogOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	var err error
	FailPast(t, 16, func() {
		for i := range 2000 {
			os.Getenv("KARIO_FAILPAST_PROBE_" + strconv.Itoa(i))
		}
		err = os.WriteFile(path, make([]byte, 64), 0o600)
	})
	if !errors.Is(err, syscall.EFBIG) {
		t.Fatalf("a write past the limit: %v, want EFBIG", err)
	}
}
