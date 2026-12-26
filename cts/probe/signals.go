package main

import (
	"cmp"
	"errors"
	"strings"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// caller is what the risk signals check asks of the app (*sdk.App).
type caller interface {
	Call(capName string, args any, out any) error
}

// signalsCheck: the app's device attestation carries the risk signals,
// signed, on every chain (22-developer-api.md §4.1), at the system's
// platform level; the probe comes with the system, so it is no
// development build.
func signalsCheck(app caller, root *keystore.Roots, id string, level int) error {
	for _, alg := range []string{"", keystore.AlgSM2, keystore.AlgP256} {
		chain := cmp.Or(alg, "ed25519")
		nonce := "cts-signals-" + chain
		var a ui.Attestation
		if err := app.Call(ui.CapAttest, ui.AttestArgs{Nonce: nonce, Alg: alg}, &a); err != nil {
			return err
		}
		v := keystore.Judge(root, &a, id, nonce)
		switch {
		case v.Integrity == keystore.IntegrityNone:
			return errors.New(tr.T("%s: the attestation does not verify: %s", chain, strings.Join(v.Reasons, "; ")))
		case a.Signals == nil:
			return errors.New(tr.T("%s: the attestation carries no risk signals", chain))
		case a.Signals.Level != level:
			return errors.New(tr.T("%s: the risk signals say platform level %d, the system is %d", chain, a.Signals.Level, level))
		case a.Signals.DevInstall:
			return errors.New(tr.T("%s: the risk signals call an app that came with the system a development build", chain))
		}
	}
	return nil
}
