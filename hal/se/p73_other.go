//go:build !linux

package se

import (
	"errors"
	"io"
)

func OpenP73(path string) (io.ReadWriteCloser, error) {
	return nil, errors.New("NXP's eSE driver is Linux's")
}
