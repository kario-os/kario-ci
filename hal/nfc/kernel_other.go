//go:build !linux

package nfc

import "errors"

func OpenKernel(name string) (*Kernel, error) {
	return nil, errors.New("the kernel's NFC subsystem is Linux's")
}
