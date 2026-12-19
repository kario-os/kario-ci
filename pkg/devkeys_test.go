package pkg

import (
	"crypto/ed25519"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

// A development store's or developer's key in a locked directory
// (statefile.ErrLocked: no name there is found by its plain text) is not
// missing: no new key is made and written, which once the directory's key
// is in the kernel would sign as another store or developer. Before, a key
// that did not read was made anew.
func TestDevKeysInALockedDirectory(t *testing.T) {
	state := t.TempDir()
	store, trust := filepath.Join(state, "devstore"), filepath.Join(state, "trust")
	statefiletest.Encrypt(t, map[string]statefile.Crypt{store: statefile.Locked})
	if s, err := DevStore(store, trust); !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("DevStore: %v, %v; want ErrLocked", s, err)
	}
	_, k, _ := ed25519.GenerateKey(nil)
	if d, err := DevDeveloper(filepath.Join(store, "developers"), "example", &Store{Name: "dev", Key: k}); !errors.Is(err, statefile.ErrLocked) {
		t.Errorf("DevDeveloper: %v, %v; want ErrLocked", d.Cert, err)
	}
	for _, p := range []string{filepath.Join(store, "store.key"), filepath.Join(store, "developers", "example.key"), filepath.Join(trust, "dev.pub")} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s written: %v", p, err)
		}
	}
}
