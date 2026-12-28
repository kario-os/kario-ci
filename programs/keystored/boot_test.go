package keystored

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// bootTests run this test binary as phone-keystored, and so does
// TestMainPetsSystemdsWatchdog.
func TestMain(m *testing.M) {
	sdwatchtest.AsMain(Main)
	if os.Getenv("PHONE_KEYSTORED_AS_MAIN") == "1" {
		Main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// syncBuffer is the child's output: exec copies it in from a goroutine of
// its own while the test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// keystored is phone-keystored serving state with the command line
// cmdline, until the test ends.
type keystored struct {
	t          *testing.T
	sock       string
	log        syncBuffer
	cmd        *exec.Cmd
	state, run string
}

func startKeystored(t *testing.T, state, cmdline string) *keystored {
	t.Helper()
	k := &keystored{t: t, state: state, run: t.TempDir()}
	path := filepath.Join(t.TempDir(), "cmdline")
	if err := os.WriteFile(path, []byte(cmdline+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	k.sock = filepath.Join(k.run, svc.KeystoredSock)
	k.cmd = exec.Command(os.Args[0], "--run-dir", k.run, "--state-dir", state, "--cmdline", path, "--fingerprint", "none")
	k.cmd.Env = append(os.Environ(), "PHONE_KEYSTORED_AS_MAIN=1")
	k.cmd.Stdout, k.cmd.Stderr = &k.log, &k.log
	if err := k.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- k.cmd.Wait() }()
	t.Cleanup(func() { k.stop(done) })
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		select {
		case err := <-done:
			done <- err
			t.Fatalf("phone-keystored ended (%v) before it served:\n%s", err, k.log.String())
		default:
		}
		if _, err := os.Stat(k.sock); err == nil {
			return k
		}
		if time.Now().After(end) {
			t.Fatalf("phone-keystored did not serve in 20 s:\n%s", k.log.String())
		}
	}
}

func (k *keystored) stop(done chan error) {
	_ = k.cmd.Process.Kill()
	<-done
	done <- nil
}

func (k *keystored) call(method string, params, out any) error {
	k.t.Helper()
	cl, err := wire.Dial(k.sock)
	if err != nil {
		k.t.Fatal(err)
	}
	defer cl.Close()
	return cl.Call(method, params, out)
}

func (k *keystored) attest(nonce string) *ui.Attestation {
	k.t.Helper()
	var a ui.Attestation
	if err := k.call(svc.KeyAttest, map[string]any{"app": "com.example.bank", "nonce": nonce, "signals": ui.AttestSignals{}}, &a); err != nil {
		k.t.Fatal(err)
	}
	root, err := keystore.LoadRootPub(keystore.RootPubPath(k.state))
	if err != nil {
		k.t.Fatal(err)
	}
	if err := keystore.VerifyAttestation(root, &a, "com.example.bank", nonce); err != nil {
		k.t.Fatalf("attestation: %v", err)
	}
	return &a
}

// phone-keystored attests the boot state the bootloader put on the
// command line: U-Boot's green with vbmeta's digest; none on the
// developer machine.
func TestBootStateFromTheCommandLine(t *testing.T) {
	const digest = "5f8a9e0c1d2b3a4f5e6d7c8b9a0f1e2d3c4b5a69788796a5b4c3d2e1f0a1b2c3"
	k := startKeystored(t, t.TempDir(), "console=ttyAMA0 androidboot.slot_suffix=_a androidboot.verifiedbootstate=green androidboot.vbmeta.digest="+digest)
	if a := k.attest("n1"); a.Boot != keystore.BootGreen+keystore.BootVBMeta+digest || a.Signals.EverUnlocked {
		t.Fatalf("green: boot %q, signals %+v\n%s", a.Boot, a.Signals, k.log.String())
	}
	if !strings.Contains(k.log.String(), "boot state: "+keystore.BootGreen) {
		t.Errorf("the log does not say the boot state:\n%s", k.log.String())
	}
	if a := startKeystored(t, t.TempDir(), "BOOT_IMAGE=/vmlinuz root=/dev/sda1 ro quiet").attest("n2"); a.Boot != keystore.BootState {
		t.Fatalf("no bootloader: boot %q", a.Boot)
	}
}

// The bootloader's orange (the 6T's ABL) is Settings' unlock: the app
// keys made before are erased, the device attests unlocked and is
// recorded as ever unlocked, and cannot be locked from the system.
func TestTheBootloadersUnlock(t *testing.T) {
	state := t.TempDir()
	ks, err := keystore.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	before, err := ks.Sign("com.example.bank", "k", "", "x")
	if err != nil {
		t.Fatal(err)
	}
	k := startKeystored(t, state, "androidboot.verifiedbootstate=orange androidboot.keymaster=1 androidboot.serialno=0123456789abcdef")
	if a := k.attest("n1"); a.Boot != keystore.BootUnlocked || !a.Signals.EverUnlocked {
		t.Fatalf("orange: boot %q, signals %+v\n%s", a.Boot, a.Signals, k.log.String())
	}
	var after ui.KeyProof
	if err := k.call(svc.KeySign, map[string]string{"app": "com.example.bank", "key": "k", "payload": "x"}, &after); err != nil {
		t.Fatal(err)
	}
	if after.AppPub == before.AppPub {
		t.Fatal("an app key made before the bootloader's unlock survived it")
	}
	for _, p := range []string{keystore.UnlockedPath(state), keystore.EverUnlockedPath(state)} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("after orange: %v", err)
		}
	}
	err = k.call(svc.KeySetUnlocked, map[string]bool{"on": false}, nil)
	if err == nil || !strings.Contains(err.Error(), "bootloader") {
		t.Fatalf("locked again from Settings while the bootloader is unlocked: %v", err)
	}
	if _, err := os.Stat(keystore.UnlockedPath(state)); errors.Is(err, os.ErrNotExist) {
		t.Fatal("the unlock flag went")
	}
}
