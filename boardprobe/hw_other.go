//go:build !linux

package boardprobe

import (
	"errors"
	"os"
	"time"
)

var errNotLinux = errors.New("not Linux")

// System is the running kernel's hardware: only Linux's is known.
func System(root string) Hardware { return otherHW{} }

type otherHW struct{}

func (otherHW) Ask(bus, addr int) error                    { return errNotLinux }
func (otherHW) Controls(card int) ([]string, error)        { return nil, errNotLinux }
func (otherHW) Services() ([]Service, error)               { return nil, errNotLinux }
func (otherHW) Revision(node, port uint32) (string, error) { return "", errNotLinux }
func (otherHW) Clocks() (mono, boot time.Duration)         { return 0, 0 }
func (otherHW) Suspend(state string) error                 { return errNotLinux }
func (otherHW) ReadDirect(dev string) error                { return errNotLinux }

func grab(f *os.File) error { return errNotLinux }
