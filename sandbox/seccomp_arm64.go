package sandbox

import "golang.org/x/sys/unix"

const auditArch = unix.AUDIT_ARCH_AARCH64

// x32Bit: arm64 has no such ABI; 32-bit calls come with AUDIT_ARCH_ARM.
const x32Bit = 0

var archDenied = []uintptr{unix.SYS_LOOKUP_DCOOKIE}
