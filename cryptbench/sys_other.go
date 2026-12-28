//go:build !linux

package cryptbench

import (
	"crypto/rand"
	"errors"
	"os"
	"time"

	"github.com/kario-os/kario/datacrypt"
)

var errLinux = errors.New("phone-cryptbench runs on Linux")

// System is the phone's; here, where none is, each step fails.
func System() *Env {
	return &Env{
		Root:       "/",
		Kernel:     datacrypt.Linux{},
		KernelLog:  func() ([]string, error) { return nil, errLinux },
		DropCaches: func() error { return errLinux },
		Free:       func(string) (int64, error) { return 0, errLinux },
		Dev:        func(string) (uint32, uint32, error) { return 0, 0, errLinux },
		Rdev:       func(string) (uint32, uint32, error) { return 0, 0, errLinux },
		Mount:      func(string, string, string) error { return errLinux },
		Remount:    func(Mount, string) error { return errLinux },
		Unmount:    func(string) error { return errLinux },
		Mkfs:       func(string) error { return errLinux },
		Loop:       func(string) (string, func() error, error) { return "", nil, errLinux },
		Discard:    func(string) error { return errLinux },
		Own:        func() time.Duration { return 0 },
		Now:        time.Now,
		Rand:       rand.Reader,
	}
}

func adviseRandom(*os.File) error { return nil }

func isNoKey(error) bool { return false }
