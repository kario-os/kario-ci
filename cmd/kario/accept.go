package main

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/kario-os/kario/storedev"
)

type acceptOptions struct {
	store string
	// key signs the acceptance as the developer the certificate (cert)
	// names, or name.
	key, cert, name string
}

// accept says which developer agreement the store has in force and, given
// the version the developer read, accepts it (POST
// /v1/developer/agreement, package storedev, as phone-pkg register
// -accept-agreement), signed with their key: what to print. A store takes
// no submissions or product changes from a developer who has not accepted
// the version in force, once its transition is over.
func accept(version string, o acceptOptions) (string, error) {
	if o.store == "" {
		return "", errors.New("-store: the store backend's URL (or $KARIO_STORE)")
	}
	c := &storedev.Client{Store: o.store}
	a, err := c.Agreement()
	if errors.Is(err, storedev.ErrNoAgreement) {
		return "the store asks for no developer agreement", nil
	}
	if err != nil {
		return "", err
	}
	if version == "" {
		return a.About() + "\nread it, then accept it: kario accept -store " + o.store + " " + a.Version, nil
	}
	if version != a.Version {
		return "", fmt.Errorf("version %s is not the one in force: %s", version, a.About())
	}
	if c.Dev, err = storedev.ReadDeveloper(o.key, o.cert, o.name); err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) && pe.Path == o.cert {
			err = fmt.Errorf("%w (before it has: -name, the developer name you registered)", err)
		}
		return "", fmt.Errorf("the acceptance is signed as the developer: %w", err)
	}
	at, err := c.Accept(a)
	if err != nil {
		return "", err
	}
	return a.Accepted(c.Dev.Name, at), nil
}
