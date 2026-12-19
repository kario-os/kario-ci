//go:build !linux

package statefile

// Elsewhere nothing is encrypted.
func kernelCrypt(string) Crypt { return Plain }

func noKey(error) bool { return false }
