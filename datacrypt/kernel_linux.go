package datacrypt

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux is Kernel through linux/fscrypt.h's ioctls.
type Linux struct{}

var _ Kernel = Linux{}

// ioctl opens path read-only (and with flags) and calls req on it.
func ioctl(path string, flags int, req uintptr, arg unsafe.Pointer) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|flags, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(arg)); errno != 0 {
		return errno
	}
	return nil
}

func fail(what, path string, err error) error {
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTTY) {
		err = fmt.Errorf("%w (%w)", ErrUnsupported, err)
	}
	return fmt.Errorf("%s %s: %w", what, path, err)
}

func spec(id Identifier) unix.FscryptKeySpecifier {
	s := unix.FscryptKeySpecifier{Type: unix.FSCRYPT_KEY_SPEC_TYPE_IDENTIFIER}
	copy(s.U[:], id[:])
	return s
}

func (Linux) AddKey(mnt string, raw []byte) (Identifier, error) {
	if len(raw) == 0 || len(raw) > MaxKeySize {
		return Identifier{}, fmt.Errorf("adding a key of %d bytes to %s", len(raw), mnt)
	}
	head := int(unsafe.Sizeof(unix.FscryptAddKeyArg{}))
	buf := make([]byte, head+len(raw))
	defer clear(buf)
	arg := (*unix.FscryptAddKeyArg)(unsafe.Pointer(&buf[0]))
	arg.Key_spec.Type = unix.FSCRYPT_KEY_SPEC_TYPE_IDENTIFIER
	arg.Raw_size = uint32(len(raw))
	copy(buf[head:], raw)
	if err := ioctl(mnt, 0, unix.FS_IOC_ADD_ENCRYPTION_KEY, unsafe.Pointer(&buf[0])); err != nil {
		return Identifier{}, fail("adding a key to", mnt, err)
	}
	var id Identifier
	copy(id[:], arg.Key_spec.U[:])
	return id, nil
}

func (Linux) RemoveKey(mnt string, id Identifier) error {
	arg := unix.FscryptRemoveKeyArg{Key_spec: spec(id)}
	if err := ioctl(mnt, 0, unix.FS_IOC_REMOVE_ENCRYPTION_KEY, unsafe.Pointer(&arg)); err != nil {
		return fail("removing key "+id.String()+" from", mnt, err)
	}
	if arg.Removal_status_flags&unix.FSCRYPT_KEY_REMOVAL_STATUS_FLAG_FILES_BUSY != 0 {
		return fmt.Errorf("removing key %s from %s: %w", id, mnt, ErrKeyBusy)
	}
	return nil
}

func (Linux) KeyStatus(mnt string, id Identifier) (KeyStatus, error) {
	arg := unix.FscryptGetKeyStatusArg{Key_spec: spec(id)}
	if err := ioctl(mnt, 0, unix.FS_IOC_GET_ENCRYPTION_KEY_STATUS, unsafe.Pointer(&arg)); err != nil {
		return 0, fail("reading the status of key "+id.String()+" in", mnt, err)
	}
	return KeyStatus(arg.Status), nil
}

func (Linux) SetPolicy(dir string, p Policy) error {
	b := p.bytes()
	if err := ioctl(dir, unix.O_DIRECTORY|unix.O_NOFOLLOW, unix.FS_IOC_SET_ENCRYPTION_POLICY, unsafe.Pointer(&b)); err != nil {
		return fail("setting the policy of", dir, err)
	}
	return nil
}

func (Linux) Policy(dir string) (Policy, error) {
	var arg unix.FscryptGetPolicyExArg
	arg.Size = uint64(len(arg.Policy))
	if err := ioctl(dir, unix.O_DIRECTORY|unix.O_NOFOLLOW, unix.FS_IOC_GET_ENCRYPTION_POLICY_EX, unsafe.Pointer(&arg)); err != nil {
		if errors.Is(err, unix.ENODATA) {
			return Policy{}, fmt.Errorf("%s: %w", dir, ErrNotEncrypted)
		}
		return Policy{}, fail("reading the policy of", dir, err)
	}
	return parsePolicy(arg.Policy[:min(arg.Size, uint64(len(arg.Policy)))])
}
