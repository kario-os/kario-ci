//! The last layer of the renderer's sandbox: a seccomp filter. It refuses
//! what the app sandbox refuses (fw/sandbox/seccomp_linux.go: debugging other
//! processes, mounts, namespaces, kernel modules, BPF, keyrings, io_uring…)
//! and also what a renderer never needs: running programs (execve), sockets,
//! fork. Applied to every thread (TSYNC).

#[cfg(target_arch = "aarch64")]
const AUDIT_ARCH: u32 = 0xC000_00B7;
#[cfg(target_arch = "x86_64")]
const AUDIT_ARCH: u32 = 0xC000_003E;
// Set in the numbers of the x32 ABI's calls (Linux's __X32_SYSCALL_BIT).
#[cfg(target_arch = "x86_64")]
const X32_BIT: u32 = 0x4000_0000;

fn denied() -> Vec<libc::c_long> {
    let mut v = vec![
        libc::SYS_ptrace, libc::SYS_process_vm_readv, libc::SYS_process_vm_writev, libc::SYS_pidfd_getfd,
        libc::SYS_mount, libc::SYS_umount2, libc::SYS_pivot_root, libc::SYS_chroot,
        libc::SYS_fsopen, libc::SYS_fsconfig, libc::SYS_fsmount, libc::SYS_fspick,
        libc::SYS_move_mount, libc::SYS_open_tree, libc::SYS_mount_setattr,
        libc::SYS_unshare, libc::SYS_setns,
        libc::SYS_init_module, libc::SYS_finit_module, libc::SYS_delete_module,
        libc::SYS_kexec_load, libc::SYS_kexec_file_load, libc::SYS_reboot,
        libc::SYS_bpf, libc::SYS_perf_event_open, libc::SYS_userfaultfd,
        libc::SYS_keyctl, libc::SYS_add_key, libc::SYS_request_key,
        libc::SYS_io_uring_setup, libc::SYS_io_uring_enter, libc::SYS_io_uring_register,
        libc::SYS_swapon, libc::SYS_swapoff, libc::SYS_acct, libc::SYS_quotactl,
        libc::SYS_settimeofday, libc::SYS_clock_settime, libc::SYS_clock_adjtime, libc::SYS_adjtimex,
        libc::SYS_open_by_handle_at, libc::SYS_name_to_handle_at, libc::SYS_syslog,
        libc::SYS_fanotify_init, libc::SYS_vhangup,
        // Beyond the app sandbox: a renderer runs nothing and talks to no one
        // but the shell over its pipes.
        libc::SYS_execve, libc::SYS_execveat, libc::SYS_socket, libc::SYS_socketpair,
    ];
    #[cfg(target_arch = "x86_64")]
    v.extend([libc::SYS_fork, libc::SYS_vfork, libc::SYS_iopl, libc::SYS_ioperm, libc::SYS_modify_ldt]);
    v
}

const NAMESPACES: u32 = (libc::CLONE_NEWNS | libc::CLONE_NEWCGROUP | libc::CLONE_NEWUTS | libc::CLONE_NEWIPC
    | libc::CLONE_NEWUSER | libc::CLONE_NEWPID | libc::CLONE_NEWNET) as u32;

fn stmt(code: u32, k: u32) -> libc::sock_filter {
    libc::sock_filter { code: code as u16, jt: 0, jf: 0, k }
}

fn jump(code: u32, k: u32, jt: u8, jf: u8) -> libc::sock_filter {
    libc::sock_filter { code: code as u16, jt, jf, k }
}

fn filter() -> Vec<libc::sock_filter> {
    const LD: u32 = libc::BPF_LD | libc::BPF_W | libc::BPF_ABS;
    const JEQ: u32 = libc::BPF_JMP | libc::BPF_JEQ | libc::BPF_K;
    #[cfg(target_arch = "x86_64")]
    const JGE: u32 = libc::BPF_JMP | libc::BPF_JGE | libc::BPF_K;
    const JSET: u32 = libc::BPF_JMP | libc::BPF_JSET | libc::BPF_K;
    const RET: u32 = libc::BPF_RET | libc::BPF_K;
    let eperm = libc::SECCOMP_RET_ERRNO | libc::EPERM as u32;
    // struct seccomp_data: nr at 0, arch at 4, args[0] at 16 (low half on
    // little-endian, which both supported architectures are).
    let mut p = vec![stmt(LD, 4), jump(JEQ, AUDIT_ARCH, 1, 0), stmt(RET, libc::SECCOMP_RET_KILL_PROCESS), stmt(LD, 0)];
    // An x32 call comes with x86_64's audit arch but a number no check
    // below knows, so it kills too; -1, a call a debugger skipped, passes.
    #[cfg(target_arch = "x86_64")]
    p.extend([jump(JGE, X32_BIT, 0, 2), jump(JEQ, u32::MAX, 1, 0), stmt(RET, libc::SECCOMP_RET_KILL_PROCESS)]);
    for nr in denied() {
        p.push(jump(JEQ, nr as u32, 0, 1));
        p.push(stmt(RET, eperm));
    }
    // clone3 passes its flags in memory the filter cannot read; ENOSYS makes
    // libc fall back to clone, whose flags are checked here.
    p.push(jump(JEQ, libc::SYS_clone3 as u32, 0, 1));
    p.push(stmt(RET, libc::SECCOMP_RET_ERRNO | libc::ENOSYS as u32));
    p.push(jump(JEQ, libc::SYS_clone as u32, 0, 3));
    p.push(stmt(LD, 16));
    p.push(jump(JSET, NAMESPACES, 0, 1));
    p.push(stmt(RET, eperm));
    p.push(stmt(RET, libc::SECCOMP_RET_ALLOW));
    p
}

pub fn apply() -> Result<(), String> {
    let mut p = filter();
    let prog = libc::sock_fprog { len: p.len() as u16, filter: p.as_mut_ptr() };
    // SAFETY: prog points at p, which outlives the call; no_new_privs is set.
    let rc = unsafe {
        libc::syscall(libc::SYS_seccomp, libc::SECCOMP_SET_MODE_FILTER, libc::SECCOMP_FILTER_FLAG_TSYNC, &prog as *const _)
    };
    if rc != 0 {
        return Err(format!("seccomp: {}", std::io::Error::last_os_error()));
    }
    // A socket now fails with EPERM: proof the filter is in force.
    // SAFETY: a plain socket call; its result is closed if it succeeds.
    let fd = unsafe { libc::socket(libc::AF_UNIX, libc::SOCK_STREAM, 0) };
    if fd >= 0 {
        unsafe { libc::close(fd) };
        return Err("seccomp does not hold: socket() succeeded".into());
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    // The filter applies to the whole process, so it is tried in a child.
    #[test]
    fn blocks_exec_and_sockets() {
        if std::env::var_os("PAINT_SECCOMP_CHILD").is_some() {
            unsafe { libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) };
            super::apply().expect("apply");
            let exec = std::process::Command::new("/bin/true").status();
            std::process::exit(if exec.is_err() { 0 } else { 7 });
        }
        let me = std::env::current_exe().unwrap();
        let st = std::process::Command::new(me)
            .args(["--exact", "seccomp::tests::blocks_exec_and_sockets", "--nocapture"])
            .env("PAINT_SECCOMP_CHILD", "1")
            .status()
            .unwrap();
        assert_eq!(st.code(), Some(0), "exec or a socket still worked under the filter");
    }

    // The filter's answer to a call without arguments, run as the kernel
    // runs it on the call's struct seccomp_data.
    fn answer(arch: u32, nr: u32) -> u32 {
        const LD: u32 = libc::BPF_LD | libc::BPF_W | libc::BPF_ABS;
        const JEQ: u32 = libc::BPF_JMP | libc::BPF_JEQ | libc::BPF_K;
        const JGE: u32 = libc::BPF_JMP | libc::BPF_JGE | libc::BPF_K;
        const JSET: u32 = libc::BPF_JMP | libc::BPF_JSET | libc::BPF_K;
        const RET: u32 = libc::BPF_RET | libc::BPF_K;
        let mut data = [0u8; 64];
        data[..4].copy_from_slice(&nr.to_le_bytes());
        data[4..8].copy_from_slice(&arch.to_le_bytes());
        let p = super::filter();
        let (mut a, mut pc) = (0u32, 0);
        while let Some(ins) = p.get(pc) {
            pc += 1;
            let taken = match u32::from(ins.code) {
                LD => {
                    let k = ins.k as usize;
                    a = u32::from_le_bytes(data[k..k + 4].try_into().unwrap());
                    continue;
                }
                RET => return ins.k,
                JEQ => a == ins.k,
                JGE => a >= ins.k,
                JSET => a & ins.k != 0,
                code => panic!("instruction {}: code {code:#x}", pc - 1),
            };
            pc += usize::from(if taken { ins.jt } else { ins.jf });
        }
        panic!("the filter ran past its end on {nr:#x}");
    }

    // A call of another ABI kills the renderer whatever its number: another
    // architecture's, and on x86_64 the x32 ABI's, which comes with x86_64's
    // audit arch and would pass every check by number (520 is x32's own
    // execve). -1, a call a debugger skipped, is no such call.
    #[test]
    fn a_call_of_another_abi_kills() {
        let (arch, kill, allow) = (super::AUDIT_ARCH, libc::SECCOMP_RET_KILL_PROCESS, libc::SECCOMP_RET_ALLOW);
        // AUDIT_ARCH_I386 and AUDIT_ARCH_ARM.
        for other in [0x4000_0003, 0x4000_0028] {
            assert_eq!(answer(other, libc::SYS_getpid as u32), kill, "arch {other:#x}");
        }
        assert_eq!(answer(arch, u32::MAX), allow, "-1");
        assert_eq!(answer(arch, libc::SYS_getpid as u32), allow, "getpid");
        assert_eq!(answer(arch, libc::SYS_execve as u32), libc::SECCOMP_RET_ERRNO | libc::EPERM as u32, "execve");
        #[cfg(target_arch = "x86_64")]
        for nr in [libc::SYS_execve, libc::SYS_socket, libc::SYS_keyctl, libc::SYS_ptrace, libc::SYS_getpid, 520] {
            assert_eq!(answer(arch, super::X32_BIT | nr as u32), kill, "x32 call {nr}");
        }
    }

    // The kernel runs the filter before it looks the number up, so an x32
    // call kills even where the kernel lacks the x32 ABI (past the filter,
    // socket fails there with ENOSYS; where it has the ABI, it makes one).
    #[cfg(target_arch = "x86_64")]
    #[test]
    fn an_x32_call_kills_the_process() {
        use std::os::unix::process::ExitStatusExt;
        if std::env::var_os("PAINT_SECCOMP_X32_CHILD").is_some() {
            // SAFETY: plain prctls in the test's own child process; not
            // dumpable, it leaves no core when killed.
            unsafe {
                libc::prctl(libc::PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0);
                libc::prctl(libc::PR_SET_DUMPABLE, 0, 0, 0, 0);
            }
            super::apply().expect("apply");
            // SAFETY: socket(2) in the x32 ABI, with integer arguments only.
            let fd = unsafe { libc::syscall(super::X32_BIT as libc::c_long | libc::SYS_socket, libc::AF_UNIX, libc::SOCK_STREAM, 0) };
            eprintln!("an x32 socket call got past the filter: {fd} ({})", std::io::Error::last_os_error());
            std::process::exit(7);
        }
        let me = std::env::current_exe().unwrap();
        let st = std::process::Command::new(me)
            .args(["--exact", "seccomp::tests::an_x32_call_kills_the_process", "--nocapture"])
            .env("PAINT_SECCOMP_X32_CHILD", "1")
            .status()
            .unwrap();
        assert_eq!(st.signal(), Some(libc::SIGSYS), "the x32 call did not kill the process: {st}");
    }
}
