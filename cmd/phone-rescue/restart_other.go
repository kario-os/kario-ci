//go:build !linux

package main

import "errors"

func restartWith(string) error {
	return errors.New("restarting with a command for the bootloader needs Linux")
}
