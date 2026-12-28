//go:build !linux

package nfc

import "errors"

func OpenKernelRelay(sock, name string) (*Kernel, error) {
	return nil, errors.New("the kernel's NFC subsystem is Linux's")
}
