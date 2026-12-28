package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/kario-os/kario/storedev"
	"github.com/kario-os/kario/ui"
)

type registration struct {
	store, key, cert, name, kind, number string
	// accept accepts the store's developer agreement in force.
	accept bool
}

// register is phone-pkg register (package storedev): the developer's name
// and key with their identity number, and once the store verified them
// their certificate, written to o.cert. With o.accept it prints the
// store's developer agreement in force and accepts that version in the
// same request, as kario accept does later; without, it says how to
// accept one the store requires and the developer has not accepted.
func register(o registration, stdout io.Writer) error {
	if o.store == "" {
		return errors.New("-store: the store backend's URL (or $" + ui.EnvStoreServer + ")")
	}
	key, err := storedev.ReadKey(o.key)
	if err != nil {
		return err
	}
	c := &storedev.Client{Store: o.store, Dev: storedev.Developer{Name: o.name, Key: key}}
	var accept *storedev.Agreement
	if o.accept {
		a, err := c.Agreement()
		if errors.Is(err, storedev.ErrNoAgreement) {
			return errors.New("-accept-agreement: the store asks for no developer agreement: register without it")
		}
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, a.About())
		accept = &a
	}
	r, err := c.Register(o.kind, o.number, accept)
	if err != nil {
		return err
	}
	if r.Cert == nil {
		fmt.Fprintf(stdout, "registered %s: %s %s (run register again once the store has verified you)\n", o.name, r.Status, r.Reason)
	} else {
		raw, _ := json.MarshalIndent(r.Cert, "", "  ")
		if err := os.WriteFile(o.cert, raw, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "verified; certificate from store %s in %s\n", r.Cert.Store, o.cert)
	}
	if accept != nil {
		fmt.Fprintln(stdout, accept.Accepted(o.name, accept.AcceptedAt(r.Agreements)))
		return nil
	}
	if a, err := c.Agreement(); err == nil && a.AcceptedAt(r.Agreements) == "" {
		fmt.Fprintf(stdout, "the store requires developer agreement %s version %s (%s) of developers who submit or change products from %s: read it, then accept it: kario accept -store %s -key %s -name %q %s (or phone-pkg register -accept-agreement)\n",
			a.ID, a.Version, a.URL, a.Due, o.store, o.key, o.name, a.Version)
	}
	return nil
}
