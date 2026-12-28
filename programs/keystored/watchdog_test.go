package keystored

import (
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/sdwatch/sdwatchtest"
	"github.com/kario-os/kario/svc"
)

// stuckTEE is a TEE whose PIN checks and attestations, once stuck, wait
// until held is closed: a call into the TEE that does not return.
type stuckTEE struct {
	keystore.Backend
	stuck atomic.Bool
	in    chan struct{}
	held  chan struct{}
}

func (b *stuckTEE) wait() {
	if b.stuck.Load() {
		b.in <- struct{}{}
		<-b.held
	}
}

func (b *stuckTEE) CheckPIN(k keystore.Derived, pin string, rec keystore.PINRecord, challenge uint64) (keystore.PINResult, error) {
	b.wait()
	return b.Backend.CheckPIN(k, pin, rec, challenge)
}

func (b *stuckTEE) Attest(alg string, st keystore.Statement) (keystore.AttestSigs, error) {
	b.wait()
	return b.Backend.Attest(alg, st)
}

// A request held up in the TEE holds the store's lock it came through (the
// lock screen's PIN's, the parental PIN's, the device key's), and the pets
// stop: systemd ends phone-keystored a minute later.
func TestARequestHeldUpInTheTEEStopsThePets(t *testing.T) {
	for _, c := range []struct{ method, params string }{
		{keystore.MethodLockVerify, `{"pin":"2468"}`},
		{keystore.MethodParentVerify, `{"pin":"2468"}`},
		{svc.KeyAttest, `{"app":"com.example.bank","nonce":"n"}`},
	} {
		t.Run(c.method, func(t *testing.T) {
			dir := t.TempDir()
			be := &stuckTEE{Backend: keystore.NewSoftware(dir), in: make(chan struct{}), held: make(chan struct{})}
			ks, err := keystore.OpenWith(dir, be)
			if err != nil {
				t.Fatal(err)
			}
			if r, err := ks.SetLockPIN("", "2468"); err != nil || !r.OK {
				t.Fatal(r, err)
			}
			if r, err := ks.SetParentPIN("", "2468"); err != nil || !r.OK {
				t.Fatal(r, err)
			}
			h := handler(ks, nil)
			done := make(chan error, 1)
			sdwatchtest.HeldUp(t, func() { probe(ks) }, func() {
				be.stuck.Store(true)
				go func() {
					_, err := h(c.method, json.RawMessage(c.params))
					done <- err
				}()
				<-be.in
			}, func() { close(be.held) })
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMainPetsSystemdsWatchdog(t *testing.T) {
	sdwatchtest.MainPets(t, "--run-dir", t.TempDir(), "--state-dir", t.TempDir(), "--cmdline", "", "--fingerprint", "none",
		"--tee", filepath.Join(t.TempDir(), "tee0"))
}
