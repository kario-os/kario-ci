//go:build !linux

package ta

import "errors"

func openDevice(path string) (transport, error) {
	return nil, errors.New("the TEE driver is Linux's")
}
