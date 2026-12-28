package ta

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// device is a session with Kario's TA through the kernel's TEE driver,
// its memrefs in one block of shared memory from the driver.
type device struct {
	fd      int
	ta      [16]byte
	session uint32
	open    bool
	shm     []byte
	shmID   int32
	// arg is the ioctls' argument: on the heap, which the garbage
	// collector does not move, as the kernel reads and writes it by the
	// address in a tee_ioctl_buf_data.
	arg []byte
}

func openDevice(path string) (transport, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	d := &device{fd: fd, ta: uuidBytes(UUID), arg: make([]byte, openSessionSize+numParams*paramSize)}
	if err := d.start(); err != nil {
		d.close()
		return nil, err
	}
	return d, nil
}

func (d *device) ioctl(req uintptr, arg unsafe.Pointer) (int, error) {
	r, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(d.fd), req, uintptr(arg))
	if errno != 0 {
		return 0, errno
	}
	return int(r), nil
}

// call is TEE_IOC_OPEN_SESSION or TEE_IOC_INVOKE with arg.
func (d *device) call(req uintptr, arg []byte) error {
	buf := [2]uint64{uint64(uintptr(unsafe.Pointer(&arg[0]))), uint64(len(arg))}
	_, err := d.ioctl(req, unsafe.Pointer(&buf))
	return err
}

func (d *device) start() error {
	var v [versionSize / 4]uint32
	if _, err := d.ioctl(iocVersion, unsafe.Pointer(&v)); err != nil {
		return fmt.Errorf("the TEE driver's version: %w", err)
	}
	if v[0] != implOPTEE {
		return fmt.Errorf("the TEE is not OP-TEE (implementation %d): Kario's TA has run on OP-TEE only", v[0])
	}
	if v[2]&genCapGP == 0 {
		return errors.New("the TEE driver is not a GlobalPlatform client's")
	}
	var a struct {
		Size  uint64
		Flags uint32
		ID    int32
	}
	a.Size = shmSize
	shm, err := d.ioctl(iocShmAlloc, unsafe.Pointer(&a))
	if err != nil {
		return fmt.Errorf("the TEE's shared memory: %w", err)
	}
	mem, err := unix.Mmap(shm, 0, int(a.Size), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	unix.Close(shm)
	if err != nil {
		return fmt.Errorf("the TEE's shared memory: %w", err)
	}
	d.shm, d.shmID = mem, a.ID
	return d.reopen()
}

func (d *device) reopen() error {
	d.end()
	arg := d.arg[:openSessionSize+numParams*paramSize]
	openSessionArg(arg, d.ta)
	if err := d.call(iocOpenSession, arg); err != nil {
		return fmt.Errorf("opening a session with Kario's TA: %w", err)
	}
	session, result, origin := openSessionResult(arg)
	if result != 0 {
		return sessionErr(result, origin, os.Geteuid())
	}
	d.session, d.open = session, true
	return nil
}

func (d *device) invoke(cmd uint32, p []param) (uint32, uint32, error) {
	offs, ok := layout(p, len(d.shm))
	if !ok {
		return 0, 0, errors.New("the parameters do not fit in the shared memory")
	}
	// A data key or a stretched PIN stays in the shared memory no longer
	// than its command.
	defer clear(d.shm)
	for i := range p {
		if p[i].kind == paramMemrefIn {
			copy(d.shm[offs[i]:], p[i].buf)
		}
	}
	arg := d.arg[:invokeSize+numParams*paramSize]
	invokeArg(arg, d.session, cmd, p, offs, d.shmID)
	if err := d.call(iocInvoke, arg); err != nil {
		return 0, 0, err
	}
	result, origin := invokeResult(arg, p)
	if result == 0 {
		for i := range p {
			if p[i].kind == paramMemrefOut {
				p[i].n = min(p[i].n, len(p[i].buf))
				copy(p[i].buf, d.shm[offs[i]:offs[i]+p[i].n])
			}
		}
	}
	return result, origin, nil
}

// end closes the session, if one is open.
func (d *device) end() {
	if d.open {
		s := d.session
		d.ioctl(iocCloseSession, unsafe.Pointer(&s))
		d.open = false
	}
}

func (d *device) close() error {
	d.end()
	if d.shm != nil {
		unix.Munmap(d.shm)
		d.shm = nil
	}
	return unix.Close(d.fd)
}
