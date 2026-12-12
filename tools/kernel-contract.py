#!/usr/bin/env python3
"""Kario's kernel contract (24-sku-framework.md §8.10) held against a
kernel's .config: what every Kario kernel must have, an error without it,
and what Kario does without, one warning each naming what is lost, under
the name the Shell logs it as (`kernel: missing <name>`, `kernel: fallback
<name>`) or the line of the part that goes without (`boost: off`,
`traffic: off`).

    tools/kernel-contract.py check <.config> [--tier 1|2] [--version X.Y[.Z]]
                                           [--require "CONFIG_X=v ..."]

Tier 1 (the default) is a mainline kernel Kario configures itself (QEMU,
the OnePlus 6T, the reference phones): there the sandbox's degradable
layers are errors too. Tier 2 is a vendor kernel: supported from 5.10
(Android's GKI kernels), 5.4 to 5.9 case by case. Below 5.4, systemd
259's floor, is an error on either. The version comes from the .config's
header line (`# Linux/arm64 5.10.198 Kernel Configuration`) or --version.
What depends on the version alone is the Shell's estimate too: it probes
the running kernel, and a vendor may have backported a feature. --require
adds what one build needs besides the contract (the emulator's dummy_hcd,
phone-kernel.inc's PHONE_KERNEL_KCONFIG), an error each where it lacks:
=y built in, =m a module or built in, any other value exactly.

Exit status: 0 the contract holds (warnings or not), 1 an error, 2 the
arguments or the file are wrong.
"""
import argparse
import re
import sys

FLOOR = (5, 4)
TIER2_OFFICIAL = (5, 10)
# systemd 259's README: below it "significant gaps", taint old-kernel.
SYSTEMD_RECOMMENDED = (5, 7)


def vstr(v):
    return ".".join(str(n) for n in v)


class Config:
    """A .config: each option's value ("y", "m", a number or a quoted
    string); an option absent or "is not set" has none."""

    def __init__(self, text, version=None):
        self.opts = {}
        self.version = version
        self.header = None
        for line in text.splitlines():
            line = line.strip()
            m = re.match(r"^# Linux/\S+ (\d+)\.(\d+)(?:\.(\d+))?\S* Kernel Configuration$", line)
            if m and self.header is None:
                self.header = tuple(int(n or 0) for n in m.groups())
                continue
            m = re.match(r"^(CONFIG_\w+)=(.*)$", line)
            if m:
                self.opts[m.group(1)] = m.group(2)
        if self.version is None:
            self.version = self.header

    def get(self, opt):
        return self.opts.get("CONFIG_" + opt)


# A test looks at a Config and says what is lacking, None when nothing is.

def opt(name, want="ym"):
    """CONFIG_name set: built in or a module ("ym"), built in ("y"), or
    exactly want (a number, a quoted string)."""
    def test(c):
        got = c.get(name)
        if want == "ym" and got in ("y", "m"):
            return None
        if got == want:
            return None
        if got is None:
            return f"CONFIG_{name} is not set"
        if want == "y" and got == "m":
            return f"CONFIG_{name} is a module, not built in"
        return f"CONFIG_{name}={got}, not {want}"
    return test


def off(name):
    def test(c):
        got = c.get(name)
        return f"CONFIG_{name}={got}" if got in ("y", "m") else None
    return test


def every(*tests):
    def test(c):
        lacking = [w for w in (t(c) for t in tests) if w]
        return "; ".join(lacking) if lacking else None
    return test


def either(*tests):
    def test(c):
        lacking = [t(c) for t in tests]
        return None if None in lacking else " and ".join(lacking)
    return test


def since(*v):
    def test(c):
        return f"Linux {vstr(c.version)} < {vstr(v)}" if c.version < v else None
    return test


def below(*v):
    """Holds on a kernel older than v (a condition for given)."""
    def test(c):
        return None if c.version < v else f"Linux {vstr(c.version)} >= {vstr(v)}"
    return test


def given(cond, then):
    """then, where cond holds (nothing is lacking where it does not)."""
    def test(c):
        return then(c) if cond(c) is None else None
    return test


def in_lsm(name):
    """name in CONFIG_LSM, the security modules started without lsm= on the
    command line (the option exists from 5.1)."""
    def test(c):
        lsm = c.get("LSM")
        if lsm is None or name in lsm.strip('"').split(","):
            return None
        return f"CONFIG_LSM={lsm} lacks {name} (unless the command line's lsm= names it)"
    return test


def not_on_cmdline(param):
    """param, "key=value", not on the built-in command line (CONFIG_CMDLINE;
    value one of a comma-separated list there) where the boot loader's
    extends it or it replaces the boot loader's, as gki_defconfig's does
    (otherwise it counts only where the boot loader passes none, which no
    phone's does). The boot loader's own is not seen here."""
    key, value = param.split("=", 1)
    def test(c):
        cmdline = (c.get("CMDLINE") or '""').strip('"')
        found = [w for w in cmdline.split() if w.startswith(key + "=") and value in w[len(key) + 1:].split(",")]
        how = next((o for o in ("CMDLINE_EXTEND", "CMDLINE_FORCE") if c.get(o) == "y"), None)
        return f"CONFIG_CMDLINE has {found[0]} (CONFIG_{how}=y)" if found and how else None
    return test


def loads(*names):
    """Those of the options named that are modules load when a rule needs
    them: the kernel runs modprobe, or with a static usermode helper the
    one program it names, and with an empty name, gki_defconfig's, none (a
    vendor's program is not seen here)."""
    def test(c):
        mods = [n for n in names if c.get(n) == "m"]
        runs_none = c.get("STATIC_USERMODEHELPER") == "y" and c.get("STATIC_USERMODEHELPER_PATH") in (None, '""')
        if not mods or not runs_none:
            return None
        return (f'CONFIG_{mods[0]}=m and CONFIG_STATIC_USERMODEHELPER=y with CONFIG_STATIC_USERMODEHELPER_PATH="": '
                "the kernel runs nothing to load a module")
    return test


# What every Kario kernel must have: (part, test, why).
REQUIRED = [
    # systemd 259's README, "Kernel Config Options" (258 removed cgroup v1).
    ("systemd", every(*(opt(o) for o in ("DEVTMPFS", "INOTIFY_USER", "SIGNALFD", "TIMERFD", "EPOLL", "UNIX",
                                          "SYSFS", "PROC_FS", "FHANDLE"))),
     "systemd 259 needs it (its README's kernel options)"),
    ("cgroups", opt("CGROUPS"),
     "cgroup v2: systemd mounts nothing else since 258, and the apps' groups are in it (kernel: missing cgroups)"),
    ("systemd", off("SYSFS_DEPRECATED"), "udev does not work with the old sysfs layout"),
    ("systemd", opt("NET_NS"), "PrivateNetwork= of systemd's and Kario's services"),
    ("initramfs", opt("BLK_DEV_INITRD", "y"), "phone-initramfs chooses and verifies the system slot"),
    # The layers the launcher has no stand-in for (shell/kernel.go refuses
    # every app without them): kernel: missing seccomp, namespaces.
    ("sandbox", every(opt("SECCOMP"), opt("SECCOMP_FILTER")),
     "seccomp filters: without them no app starts (kernel: missing seccomp)"),
    ("sandbox", every(opt("NAMESPACES"), opt("PID_NS"), opt("IPC_NS"), opt("UTS_NS"), opt("NET_NS")),
     "the apps' namespaces: without them no app starts (kernel: missing namespaces)"),
    # Kconfig drops IPC_NS without either, saying nothing: gki_defconfig
    # has neither.
    ("sandbox", either(opt("SYSVIPC"), opt("POSIX_MQUEUE")),
     "the apps' IPC namespace exists only with SysV IPC or POSIX message queues: without it no app starts "
     "(kernel: missing namespaces)"),
    ("memfd", either(opt("MEMFD_CREATE"), opt("TMPFS")),
     "sealed memfd: the sound rings, video and camera frames, web pages' surfaces (kernel: missing memfd-seal)"),
    ("display", opt("DRM"), "phone-paint draws into a DRM/KMS dumb buffer (the first of /dev/dri/card0..card7 with a panel)"),
    ("sound", every(opt("SND"), opt("SND_PCM")), "phone-audiod plays through ALSA"),
    ("battery", opt("POWER_SUPPLY"), "hal/power reads the battery and the chargers from the power supply class"),
    ("sleep", every(opt("PM_SLEEP"), opt("SUSPEND")),
     "hal/pm suspends through /sys/power/state with the wakeup_count handshake"),
    ("sleep", every(opt("RTC_CLASS"), opt("RTC_INTF_SYSFS")),
     "hal/pm sleeps only with an RTC wake alarm (/sys/class/rtc/rtc*/wakealarm): alarms and jobs wake the phone"),
    # phone-ota.cfg: RAUC's bundles (squashfs on a loop device, dm-verity,
    # nbd to stream them); the slots are ext4 under dm-verity.
    ("updates", every(*(opt(o) for o in ("BLK_DEV_DM", "DM_VERITY", "EXT4_FS", "BLK_DEV_LOOP", "BLK_DEV_NBD",
                                          "SQUASHFS", "SQUASHFS_ZLIB", "SQUASHFS_XZ", "SQUASHFS_ZSTD"))),
     "system updates: ext4 slots under dm-verity, RAUC's squashfs bundles streamed over nbd"),
    ("usb", every(opt("USB_GADGET"), opt("USB_CONFIGFS"), opt("USB_CONFIGFS_NCM")),
     "hal/usbgadget: the phone as a USB device (configfs, file sharing over CDC-NCM)"),
    # The rest is what phone-kernel.inc's own fragments are for.
    ("lockdown", every(opt("MODULE_SIG", "y"), opt("MODULE_SIG_ALL", "y"),
                       opt("MODULE_SIG_KEY", '"certs/kario-modules.pem"'), opt("SECURITY_LOCKDOWN_LSM", "y"),
                       opt("LOCK_DOWN_KERNEL_FORCE_INTEGRITY", "y"), opt("SECURITYFS", "y")),
     "lockdown (integrity) and modules signed with the build's key (phone-kernel.inc, phone-lockdown.cfg)"),
    ("usb", opt("USB_CONFIGFS_F_FS", "y"), "file transfer over MTP (FunctionFS; phone-kernel.inc)"),
    ("vpn", every(opt("WIREGUARD", "y"), opt("IP_MULTIPLE_TABLES", "y"), opt("VETH", "y")),
     "the VPN: WireGuard and the full tunnel's policy routing (phone-kernel.inc)"),
    ("rescue", every(*(opt(o, "y") for o in ("INPUT_EVDEV", "BLK_DEV_SD", "USB_STORAGE", "MMC_BLOCK", "VFAT_FS",
                                              "NLS_CODEPAGE_437", "NLS_ISO8859_1"))),
     "rescue mode reads its keys and finds USB storage and SD cards before any module loads (phone-kernel.inc)"),
    ("pstore", every(opt("PSTORE", "y"), opt("PSTORE_RAM", "y"), opt("PSTORE_CONSOLE", "y"),
                     opt("PANIC_TIMEOUT", "5")),
     "the last crash's log across the restart: without it every panic reads as a power loss (phone-kernel.inc)"),
    ("console", given(opt("FRAMEBUFFER_CONSOLE", "y"), opt("FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER", "y")),
     "fbcon would paint over the bootloader's picture before the Shell draws (phone-kernel.inc)"),
]

# What Kario goes without: (kind, name, test, loss, an error on tier 1).
# kind and name are the Shell's (kernel.go) where it logs the item.
BY_VERSION = " (by version: the Shell probes the running kernel)"
LANDLOCK = opt("SECURITY_LANDLOCK")
TRAFFIC = ("NF_TABLES", "NF_TABLES_INET", "NF_CONNTRACK", "NF_CONNTRACK_MARK", "NFT_CT", "NFT_REJECT")
# The per-app counters and the rules that count into them: options of
# their own before 5.17 and 6.2 (built in later), built in as the image
# carries no module of theirs (phone-kernel.inc's PHONE_KERNEL_BEFORE).
NFT_OBJECTS = every(given(below(5, 17), opt("NFT_COUNTER", "y")), given(below(6, 2), opt("NFT_OBJREF", "y")))
HOTSPOT = ("NF_NAT", "NFT_NAT", "NFT_MASQ")
DEGRADABLE = [
    ("missing", "landlock", every(since(5, 13), LANDLOCK),
     "files are guarded by the apps' uids alone", True),
    ("missing", "landlock", given(LANDLOCK, in_lsm("landlock")),
     "Landlock is built but not enabled at boot: files are guarded by the apps' uids alone", False),
    ("missing", "landlock-tcp", given(LANDLOCK, since(6, 7)),
     "an app with the network may listen on TCP ports (Landlock ABI 4)" + BY_VERSION, False),
    ("missing", "landlock-scope", given(LANDLOCK, since(6, 12)),
     "an app with the network may reach abstract sockets outside its sandbox, and signals are limited by uid "
     "alone (Landlock ABI 6)" + BY_VERSION, False),
    ("missing", "cgroup-memory", opt("MEMCG"), "no per-app memory limit", True),
    ("missing", "cgroup-kmem", given(opt("MEMCG"), not_on_cmdline("cgroup.memory=nokmem")),
     "the kernel memory an app takes (page tables, pipe buffers, kernel objects) does not count against its memory "
     "limit", True),
    ("missing", "cgroup-pids", opt("CGROUP_PIDS"), "no per-app process limit (the per-uid one of 256 stays)", True),
    ("missing", "cgroup-cpu", every(opt("CGROUP_SCHED"), opt("FAIR_GROUP_SCHED")),
     "the app on the screen gets no larger share of the CPU", True),
    ("missing", "cgroup-freezer", since(5, 2), "background apps stop with SIGSTOP to their process group", False),
    ("fallback", "psi", opt("PSI"),
     "low memory is judged by available memory alone, and an app stalled at its memory limit waits for the "
     "kernel's OOM killer", True),
    ("fallback", "psi", given(opt("PSI"), off("PSI_DEFAULT_DISABLED")),
     "PSI is off unless the command line has psi=1: low memory is judged by available memory alone", False),
    ("fallback", "psi", given(opt("PSI"), not_on_cmdline("cgroup_disable=pressure")),
     "the apps' groups have no memory.pressure: an app stalled at its memory limit waits for the kernel's OOM killer",
     True),
    ("fallback", "psi-trigger", since(5, 2),
     "an app stalled at its memory limit is noticed by the housekeeping, every 5 s with the screen off" + BY_VERSION,
     False),
    ("fallback", "clone-into-cgroup", since(5, 7),
     "a new process waits in the launcher until the Shell has moved it into its group" + BY_VERSION, False),
    ("fallback", "cgroup-kill", since(5, 14), "the Shell kills a group's processes one by one" + BY_VERSION, False),
    ("fallback", "pidfd", since(5, 3), "processes are signalled by pid" + BY_VERSION, False),
    ("fallback", "seccomp-tsync", since(3, 17),
     "the USB sharing helper cannot filter its own threads and does not start" + BY_VERSION, False),
    ("fallback", "seccomp-kill-process", since(4, 14),
     "a call of another architecture ends its thread, not the whole app" + BY_VERSION, False),
    ("fallback", "mem-available", since(3, 14),
     "available memory is estimated from MemFree, Buffers and Cached" + BY_VERSION, False),
    ("fallback", "old-kernel", since(*SYSTEMD_RECOMMENDED),
     "systemd 259 marks itself tainted old-kernel (below its recommended 5.7: limited upstream support)", False),
    ("missing", "boost", opt("UCLAMP_TASK_GROUP"),
     "no CPU floor on a key, a touch or an animation (cpu.uclamp.min; the Shell logs boost: off)", False),
    ("missing", "uclamp-max", opt("UCLAMP_TASK"),
     "the renderer's glyph warm-up may raise a clock (phone-paint: glyph warm-up without uclamp_max)", False),
    ("missing", "traffic", every(*(opt(o) for o in TRAFFIC), loads(*TRAFFIC), NFT_OBJECTS),
     "no per-app firewall (traffic: off): data usage by network only; Wi-Fi only, background data and the apps' "
     "own limits are not enforced, and neither is the VPN's kill switch", False),
    ("missing", "hotspot", every(*(opt(o) for o in HOTSPOT), loads(*HOTSPOT)),
     "the personal hotspot's clients get no connection (hotspot: firewall: …)", False),
    ("missing", "wifi", every(*(opt(o) for o in ("CFG80211", "RFKILL", "CRYPTO_USER_API_HASH",
                                                  "CRYPTO_USER_API_SKCIPHER", "KEY_DH_OPERATIONS"))),
     "no Wi-Fi through iwd (nl80211, rfkill, the kernel crypto it uses through AF_ALG and keyctl)", False),
    ("missing", "wifi-aead", every(opt("CRYPTO_USER_API_AEAD"), opt("CRYPTO_GCM")),
     "iwd's TLS (802.1X networks) offers CBC cipher suites alone, no AES-GCM: a RADIUS server that takes only AEAD "
     "suites turns the phone away", False),
    ("missing", "bluetooth", every(opt("BT"), opt("BT_BREDR"), opt("BT_LE"), opt("BT_RFCOMM")),
     "no Bluetooth through BlueZ, or no file push and phone book over RFCOMM", False),
    ("missing", "camera", opt("VIDEO_DEV"), "no camera (V4L2: phone-mediad, libcamera in phone-camerad)", False),
    # DMABUF_HEAPS alone makes no heap (gki_defconfig's: vendors' modules
    # bring theirs).
    ("missing", "camera-buffers", either(every(opt("DMABUF_HEAPS"), either(opt("DMABUF_HEAPS_SYSTEM"),
                                                                            opt("DMABUF_HEAPS_CMA"))), opt("UDMABUF")),
     "libcamera's software ISP gets no buffers (phone-camerad opens /dev/dma_heap/* or /dev/udmabuf)", False),
    ("missing", "gnss", opt("GNSS"), "a board whose gnss is nmea:/dev/gnssN has no receiver", False),
    ("missing", "light-sensor", opt("IIO"),
     "no ambient light sensor (hal/sensor reads IIO): no automatic brightness", False),
    ("missing", "nfc", opt("NFC"), "a board whose nfc is netlink has no NFC (AF_NFC)", False),
    ("missing", "leds", every(opt("LEDS_CLASS"), opt("LEDS_TRIGGER_TIMER")),
     "no notification light, or one the CPU blinks (hal/led)", False),
    ("fallback", "backlight", opt("BACKLIGHT_CLASS_DEVICE"),
     "hal/backlight looks for an LED class lcd-backlight instead", False),
    ("missing", "usb-c", every(opt("TYPEC"), opt("USB_ROLE_SWITCH")),
     "the USB-C port's data role and partner are not known (hal/usbhost)", False),
    ("missing", "wake-irq", every(opt("PM_DEBUG"), opt("PM_SLEEP")),
     "what woke the phone is named by its wake-up sources only, not its interrupt (/sys/power/pm_wakeup_irq)", False),
    ("missing", "watchdog-reason", opt("WATCHDOG_SYSFS"),
     "a watchdog's reset reads as a reset of unknown cause (hal/lastboot reads bootstatus)", False),
    ("missing", "watchdog-panic", opt("WATCHDOG_PRETIMEOUT_GOV_PANIC"),
     "a hung phone leaves a bare reset instead of a panic's record", False),
    ("missing", "debugfs", opt("DEBUG_FS"),
     "the power log has no SoC sleep counters (qcom_stats) and no debugfs wakeup_sources (hal/powerlog)", False),
    ("missing", "rescue-screen", every(opt("VT"), opt("VT_CONSOLE"), opt("FRAMEBUFFER_CONSOLE"),
                                       given(opt("DRM"), opt("DRM_FBDEV_EMULATION"))),
     "rescue mode draws nothing: phone-rescue writes text to /dev/tty1", True),
]


def requirement(item):
    """A --require item, "CONFIG_X=v", as a test; None if it is not one."""
    m = re.fullmatch(r"CONFIG_(\w+)=(\S+)", item)
    if not m:
        return None
    return opt(m.group(1), "ym" if m.group(2) == "m" else m.group(2))


def check(cfg, tier, require=()):
    """The errors and the warnings, each a line; require: --require's
    items."""
    errors, warnings = [], []
    v = cfg.version
    if v < FLOOR:
        errors.append(f"version: Linux {vstr(v)} is below {vstr(FLOOR)}, systemd 259's floor: not supported "
                      "(24-sku-framework.md §8.10)")
    elif tier == 2 and v < TIER2_OFFICIAL:
        warnings.append(f"tier 2: Linux {vstr(v)}: vendor kernels 5.4 to 5.9 are case by case, supported from "
                        f"{vstr(TIER2_OFFICIAL)} (Android's GKI kernels)")
    for part, test, why in REQUIRED:
        lacking = test(cfg)
        if lacking:
            errors.append(f"{part}: {lacking}: {why}")
    for item in require:
        lacking = requirement(item)(cfg)
        if lacking:
            errors.append(f"build: {lacking}: this build needs it besides the contract (--require)")
    for kind, name, test, loss, tier1 in DEGRADABLE:
        lacking = test(cfg)
        if not lacking:
            continue
        line = f"{kind} {name}: {lacking}: {loss}"
        if tier == 1 and tier1:
            errors.append(line + " (required on tier 1)")
        else:
            warnings.append(line)
    return errors, warnings


def main(argv=None):
    ap = argparse.ArgumentParser(prog="kernel-contract.py", description=__doc__.split("\n\n")[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    c = sub.add_parser("check", help="hold a kernel's .config against the contract")
    c.add_argument("config", help="the kernel's .config")
    c.add_argument("--tier", type=int, choices=(1, 2), default=1,
                   help="1: a mainline kernel Kario configures (the default); 2: a vendor kernel")
    c.add_argument("--version", help="the kernel's version, X.Y[.Z], where the .config's header lacks it")
    c.add_argument("--require", action="append", default=[], metavar='"CONFIG_X=v ..."',
                   help="options this build needs besides the contract, white-space separated (may be empty)")
    a = ap.parse_args(argv)
    require = [item for arg in a.require for item in arg.split()]
    for item in require:
        if requirement(item) is None:
            ap.error(f"--require {item}: not CONFIG_X=value")
    version = None
    if a.version:
        m = re.fullmatch(r"(\d+)\.(\d+)(?:\.(\d+))?", a.version)
        if not m:
            ap.error(f"--version {a.version}: not X.Y or X.Y.Z")
        version = tuple(int(n or 0) for n in m.groups())
    try:
        with open(a.config, encoding="utf-8", errors="replace") as f:
            cfg = Config(f.read(), version)
    except OSError as e:
        print(f"kernel-contract: {e}", file=sys.stderr)
        return 2
    if cfg.version is None:
        print(f"kernel-contract: {a.config}: no version (its header line `# Linux/<arch> X.Y.Z Kernel Configuration`): "
              "give --version", file=sys.stderr)
        return 2
    if not cfg.opts:
        print(f"kernel-contract: {a.config}: no CONFIG_ options", file=sys.stderr)
        return 2
    errors, warnings = check(cfg, a.tier, require)
    print(f"{a.config}: Linux {vstr(cfg.version)}, tier {a.tier}")
    for e in errors:
        print("error: " + e)
    for w in warnings:
        print("warning: " + w)
    broken = [e for e in errors if not e.startswith("build: ")]
    print(f"{len(errors)} errors, {len(warnings)} warnings: the contract {'does not hold' if broken else 'holds'}"
          f"{'' if len(broken) == len(errors) else ', this build needs more (--require)'} (24-sku-framework.md §8.10)")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
