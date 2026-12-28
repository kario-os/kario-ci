package ta

import (
	"encoding/binary"
	"encoding/hex"
	"strings"
)

// The kernel's TEE subsystem as its clients see it (include/uapi/linux/
// tee.h): the ioctls on /dev/tee0 and the layout of their arguments, in
// the machine's byte order. libteec makes the same calls.
const (
	iocMagic = 0xa4

	// The structs' sizes: tee_ioctl_version_data, tee_ioctl_shm_alloc_data,
	// tee_ioctl_buf_data, tee_ioctl_close_session_arg, tee_ioctl_param,
	// and tee_ioctl_open_session_arg's and tee_ioctl_invoke_arg's fields
	// before their parameters.
	versionSize      = 12
	shmAllocSize     = 16
	bufDataSize      = 16
	closeSessionSize = 4
	paramSize        = 32
	openSessionSize  = 56
	invokeSize       = 24

	// numParams: a GP client's commands always carry four parameters.
	numParams = 4

	// implOPTEE is tee_ioctl_version_data's impl_id for OP-TEE, genCapGP
	// its gen_caps bit of a GlobalPlatform TEE; loginUser is
	// TEE_IOCTL_LOGIN_USER (TEEC_LOGIN_USER).
	implOPTEE = 1
	genCapGP  = 1
	loginUser = 1

	// shmSize is the shared memory a session's memrefs go in: a message
	// and the TA's answer.
	shmSize = 2 * MsgMax
)

// ior and iowr are the kernel's _IOR and _IOWR for the TEE's ioctls.
func ior(nr, size uintptr) uintptr  { return 2<<30 | size<<16 | iocMagic<<8 | nr }
func iowr(nr, size uintptr) uintptr { return 3<<30 | size<<16 | iocMagic<<8 | nr }

var (
	iocVersion      = ior(0, versionSize)
	iocShmAlloc     = iowr(1, shmAllocSize)
	iocOpenSession  = ior(2, bufDataSize)
	iocInvoke       = ior(3, bufDataSize)
	iocCloseSession = ior(5, closeSessionSize)
)

var ne = binary.NativeEndian

// uuidBytes is a UUID as the TEE takes it: its 16 bytes in the order the
// string writes them.
func uuidBytes(s string) [16]byte {
	var u [16]byte
	hex.Decode(u[:], []byte(strings.ReplaceAll(s, "-", "")))
	return u
}

// openSessionArg fills arg (openSessionSize + numParams*paramSize bytes)
// for TEE_IOC_OPEN_SESSION: the TA, the user's login, no parameters.
func openSessionArg(arg []byte, ta [16]byte) {
	clear(arg)
	copy(arg, ta[:])
	ne.PutUint32(arg[32:], loginUser)
	ne.PutUint32(arg[52:], numParams)
}

// openSessionResult is what the kernel wrote back into arg: the session,
// the TEE's result and its origin.
func openSessionResult(arg []byte) (session, result, origin uint32) {
	return ne.Uint32(arg[40:]), ne.Uint32(arg[44:]), ne.Uint32(arg[48:])
}

// layout places p's memrefs in shared memory of n bytes, one after
// another at 8-byte boundaries: each one's offset; false when they do not
// fit.
func layout(p []param, n int) ([]int, bool) {
	offs := make([]int, len(p))
	at := 0
	for i := range p {
		if p[i].kind != paramMemrefIn && p[i].kind != paramMemrefOut {
			continue
		}
		offs[i] = at
		at += (len(p[i].buf) + 7) &^ 7
		if at > n {
			return nil, false
		}
	}
	return offs, len(p) <= numParams
}

// invokeArg fills arg (invokeSize + numParams*paramSize bytes) for
// TEE_IOC_INVOKE: cmd in session with p, its memrefs at offs in the
// shared memory shm.
func invokeArg(arg []byte, session, cmd uint32, p []param, offs []int, shm int32) {
	clear(arg)
	ne.PutUint32(arg[0:], cmd)
	ne.PutUint32(arg[4:], session)
	ne.PutUint32(arg[20:], numParams)
	for i := range p {
		q := arg[invokeSize+i*paramSize:]
		ne.PutUint64(q[0:], uint64(p[i].kind))
		switch p[i].kind {
		case paramValueIn, paramValueOut:
			ne.PutUint64(q[8:], uint64(p[i].a))
			ne.PutUint64(q[16:], uint64(p[i].b))
		case paramMemrefIn, paramMemrefOut:
			ne.PutUint64(q[8:], uint64(offs[i]))
			ne.PutUint64(q[16:], uint64(len(p[i].buf)))
			ne.PutUint64(q[24:], uint64(uint32(shm)))
		}
	}
}

// invokeResult reads what the kernel wrote back into arg: the outputs
// into p (values; a memref's size into n), the TEE's result and its
// origin.
func invokeResult(arg []byte, p []param) (result, origin uint32) {
	for i := range p {
		q := arg[invokeSize+i*paramSize:]
		switch p[i].kind {
		case paramValueOut:
			p[i].a, p[i].b = uint32(ne.Uint64(q[8:])), uint32(ne.Uint64(q[16:]))
		case paramMemrefOut:
			p[i].n = int(ne.Uint64(q[16:]))
		}
	}
	return ne.Uint32(arg[12:]), ne.Uint32(arg[16:])
}
