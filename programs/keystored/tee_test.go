package keystored

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/keystore/ta"
)

// A phone whose device key is in the TEE does not start without it: no
// software key takes its place, and the log says why. Where Kario's TA is
// not installed (here, and on every image but tee-qemu.yml's)
// phone-keystored keeps software keys and offers no TEE statement.
func TestNoSoftwareKeyInTheTEEsPlace(t *testing.T) {
	state := t.TempDir()
	rec := keystore.DeviceTEEPath(state)
	if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rec, []byte(`{"ta":"`+ta.UUID+`","pub":"Kario"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "--run-dir", t.TempDir(), "--state-dir", state, "--cmdline", "", "--fingerprint", "none", "--tee", filepath.Join(t.TempDir(), "tee0"))
	cmd.Env = append(os.Environ(), "PHONE_KEYSTORED_AS_MAIN=1")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "no software key takes its place") {
		t.Fatalf("phone-keystored without the TEE its device key is in: %v\n%s", err, out)
	}
	for _, name := range []string{"device.key", "device-sm2.key", "device-p256.key", "seed.key"} {
		if _, err := os.Stat(filepath.Join(state, "keystore", name)); err == nil {
			t.Errorf("keystore/%s made", name)
		}
	}

	k := startKeystored(t, t.TempDir(), "")
	k.attest("n")
	for _, want := range []string{"device key: software", "keys kept in: the Ed25519 device key software, the SM2 one software, the P-256 one software, the rest software"} {
		if !strings.Contains(k.log.String(), want) {
			t.Errorf("the log does not say %q:\n%s", want, k.log.String())
		}
	}
	if ev, err := keystore.TEEEvidenceFor(k.sock, "n"); err != nil || ev != nil {
		t.Errorf("a software phone's TEE statement: %+v %v, want none", ev, err)
	}
}
