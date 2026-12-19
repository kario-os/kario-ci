package nfcd

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

// An nfc/ or sim-card/ whose key is not in the kernel hides the elements'
// files (they read as locked, statefile.ErrLocked): the elements hold what
// they hold without them, and a change writes nothing over them, the eSE's
// purses or the SIM's. Before, the eSE started empty and its first change
// was written over its file.
func TestElementsInALockedDirectory(t *testing.T) {
	dir := t.TempDir()
	statefiletest.Encrypt(t, map[string]statefile.Crypt{
		filepath.Join(dir, "nfc"):      statefile.Locked,
		filepath.Join(dir, "sim-card"): statefile.Locked,
	})
	for _, el := range []*element{openElement(dir), openSWP(dir)} {
		el.update(func() { el.Install([]byte("\xF0KARIOTEST"), se.NewPurse(100)) })
		for _, p := range []string{el.path, el.path + statefile.Bak} {
			if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s written: %v", p, err)
			}
		}
	}
}
