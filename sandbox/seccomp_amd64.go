package sandbox

import "golang.org/x/sys/unix"

const auditArch = unix.AUDIT_ARCH_X86_64

// x32Bit marks the x32 ABI's calls (Linux's __X32_SYSCALL_BIT): they come
// with x86_64's audit arch but numbers of their own.
const x32Bit = 0x40000000

var archDenied = []uintptr{unix.SYS_IOPL, unix.SYS_IOPERM, unix.SYS_USELIB, unix.SYS_MODIFY_LDT, unix.SYS_LOOKUP_DCOOKIE}
