//go:build !linux

package datacrypt

// Linux is Kernel through linux/fscrypt.h's ioctls: elsewhere every call
// fails with ErrUnsupported.
type Linux struct{}

var _ Kernel = Linux{}

func (Linux) AddKey(string, []byte) (Identifier, error) { return Identifier{}, ErrUnsupported }

func (Linux) RemoveKey(string, Identifier) error { return ErrUnsupported }

func (Linux) KeyStatus(string, Identifier) (KeyStatus, error) { return 0, ErrUnsupported }

func (Linux) SetPolicy(string, Policy) error { return ErrUnsupported }

func (Linux) Policy(string) (Policy, error) { return Policy{}, ErrUnsupported }
