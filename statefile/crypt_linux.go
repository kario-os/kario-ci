package statefile

import (
	"errors"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

// kernelCrypt asks fscrypt's ioctls (linux/fscrypt.h) about dir, or the
// nearest directory above it that is there. Only a policy read back makes
// a directory encrypted, and only its key's status read back as present
// makes it open.
func kernelCrypt(dir string) Crypt {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	for errors.Is(err, unix.ENOENT) && filepath.Dir(dir) != dir {
		dir = filepath.Dir(dir)
		fd, err = unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		return Plain
	}
	defer unix.Close(fd)
	var p unix.FscryptGetPolicyExArg
	p.Size = uint64(len(p.Policy))
	if ioctl(fd, unix.FS_IOC_GET_ENCRYPTION_POLICY_EX, unsafe.Pointer(&p)) != nil {
		return Plain
	}
	const v2Size, v2Key = 24, 8
	if p.Size < v2Size || p.Policy[0] != unix.FSCRYPT_POLICY_V2 {
		return Locked
	}
	st := unix.FscryptGetKeyStatusArg{Key_spec: unix.FscryptKeySpecifier{Type: unix.FSCRYPT_KEY_SPEC_TYPE_IDENTIFIER}}
	copy(st.Key_spec.U[:], p.Policy[v2Key:v2Size])
	if ioctl(fd, unix.FS_IOC_GET_ENCRYPTION_KEY_STATUS, unsafe.Pointer(&st)) != nil || st.Status != unix.FSCRYPT_KEY_STATUS_PRESENT {
		return Locked
	}
	return Open
}

func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

// noKey: err is the kernel's refusal of a file, or of a new name, in an
// encrypted directory whose key it does not have.
func noKey(err error) bool { return errors.Is(err, unix.ENOKEY) }
