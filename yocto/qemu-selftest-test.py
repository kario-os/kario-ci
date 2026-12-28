#!/usr/bin/env python3
"""Test yocto/qemu-selftest.sh outside kas-container: a copy of it with its
build directory in a temporary one, the plan, qemu-buttons.py and
qemu-console.py beside it made up, runqemu and zstd on PATH made up (a
machine prints a result line and hands its files over, or hangs). Each
machine is cut off at the limit its plan line gives; one cut off is named
in the report and in the result line; the whole scenario in one machine and
a run of ONLY= cases (the plan asked with --only) keep working. Each
machine gets a disk of its own with a partition named frp (the real
qemu-frp.py), the bit clear. The image is the machine's kas wrote in
conf/local.conf (an overlay's, yocto/kas/tee-qemu.yml), qemuarm64's
without one. Each machine is judged by its watchdog check too, which the
image's watchdog-check.sh makes of a made-up journal: a phone-* unit's
watchdog timeout fails it but one per hang a case caused on purpose. The
snapshots the machines hand over are kept, a flip's outer display's
beside them, and each machine's lid step makes its own lid. A product's
own parts (PHONE_SELFTEST_EXTRA) go to the plan in name order and onto a
disk of each machine's own (the real qemu-extra.py), the boot told; every
machine's record steps' lines are kept in records.txt and its log printed
to its result line, the runner's own lines, not the heartbeat's quotes of
them.

    qemu-selftest-test.py
"""
import importlib.util
import os
import subprocess
import sys
import tempfile
import time

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "qemu-selftest.sh")

PLAN = """import os, sys
with open(os.environ["FAKE_ARGS"], "w") as f:
    f.write(" ".join(sys.argv[1:]))
with open(os.environ["FAKE_PLAN"]) as f:
    sys.stdout.write(f.read())
"""
BUTTONS = "import sys\nsys.exit(0)\n"
# files <console.log> <dir>: a "FAKE-FILE <name> <line>" on the console is a line of that file.
CONSOLE = """import os, sys
os.makedirs(sys.argv[3], exist_ok=True)
for line in open(sys.argv[2], encoding="utf-8"):
    if line.startswith("FAKE-FILE "):
        _, name, text = line.split(" ", 2)
        with open(os.path.join(sys.argv[3], name), "a") as f:
            f.write(text)
"""
RUNQEMU = """#!/bin/sh
for a; do case $a in bootparams=*) params=${a#bootparams=} ;; qemuparams=*) qemu=${a#qemuparams=} ;; esac; done
parts=$(printf '%s\\n' "$params" | tr ' ' '\\n' | sed -n 's/^phone.selftest-parts=//p')
name=${parts:-whole}
printf '%s\\n' "$params" > "$FAKE_DIR/params.$name"
printf '%s\\n' "$qemu" > "$FAKE_DIR/qemu.$name"
printf '%s\\n' "$1" > "$FAKE_DIR/conf.$name"
printf '[   54.900000] selftest-boot.sh[524]: phone-shell selftest: %s\\r\\n' "$name"
printf '[   55.000000] selftest-boot.sh[524]: \\033[0;32mPASS\\033[0m  %s1  (2.0s)\\r\\n' "$name"
printf '[   55.100000] selftest-boot.sh[524]: PHONE-SELFTEST-RECORD: shell: spawned %s pid=7\\r\\n' "$name"
printf '[   55.200000] phone-heartbeat: up 55 s, MemAvailable: 1 kB, last: PHONE-SELFTEST-RECORD: shell: spawned %s pid=7\\r\\n' "$name"
case " $FAKE_HANG " in *" $name "*) exec sleep 20 ;; esac
printf '[   55.300000] phone-heartbeat: up 55 s, MemAvailable: 1 kB, last: PHONE-SELFTEST-RESULT: PASS (1/1 cases)\\r\\n'
printf '[   55.400000] selftest-boot.sh[524]: PHONE-SELFTEST-RESULT: PASS (1/1 cases)\\r\\n'
echo "FAKE-FILE results.txt PHONE-SELFTEST-RESULT: PASS (1/1 cases)"
echo "FAKE-FILE results.txt PHONE-CTS: PASS"
echo "FAKE-FILE results.txt PHONE-MODULES: PASS"
echo "FAKE-FILE cts-device.json {}"
echo "FAKE-FILE $name.png PNG"
echo "FAKE-FILE $name.outer.pbm P4"
case " $params " in *" phone.selftest-fdstore=1 "*) fd=1 ;; *) fd=${parts:+0} ;; esac
[ "${fd:-1}" = 1 ] && echo "FAKE-FILE fdstore.txt PHONE-FDSTORE: PASS"
case " $FAKE_WATCHDOGS " in
*" $name=none "*) ;;
*" $name=fail "*) echo "FAKE-FILE watchdogs.txt PHONE-WATCHDOGS: FAIL (systemd's watchdog ended: phone-nfcd.service (1 timeouts, 0 hung on purpose))" ;;
*) echo "FAKE-FILE watchdogs.txt PHONE-WATCHDOGS: PASS (no watchdog timeout of a phone-* unit in this boot)" ;;
esac
exit 0
"""
# journalctl for watchdog-check.sh: systemd's lines (_PID=1) from
# $FAKE_PID1, a unit's (-u) from $FAKE_UNIT; nothing for systemd's with
# FAKE_NO_JOURNAL set.
JOURNALCTL = """#!/bin/sh
case " $* " in
*" _PID=1 "*) [ -z "$FAKE_NO_JOURNAL" ] && cat "$FAKE_PID1" ;;
*" -u "*) cat "$FAKE_UNIT" ;;
esac
exit 0
"""
GUEST = os.path.join(HERE, "meta-phone", "recipes-phone", "phone-fw", "files", "watchdog-check.sh")
ZSTD = """#!/bin/sh
while [ $# -gt 0 ]; do [ "$1" = -o ] && out=$2; shift; done
: > "$out"
"""
# The real qemu-frp.py and qemu-extra.py, run from beside the copy.
FRP = f"import runpy\nrunpy.run_path({os.path.join(HERE, 'qemu-frp.py')!r}, run_name='__main__')\n"
EXTRA = f"import runpy\nrunpy.run_path({os.path.join(HERE, 'qemu-extra.py')!r}, run_name='__main__')\n"
spec = importlib.util.spec_from_file_location("qemu_frp", os.path.join(HERE, "qemu-frp.py"))
qfrp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(qfrp)
spec = importlib.util.spec_from_file_location("qemu_extra", os.path.join(HERE, "qemu-extra.py"))
qextra = importlib.util.module_from_spec(spec)
spec.loader.exec_module(qextra)


def text(path):
    try:
        with open(path, encoding="utf-8") as f:
            return f.read()
    except OSError:
        return ""


def write(path, text, mode=0o644):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        f.write(text)
    os.chmod(path, mode)


def main():
    failures = []

    def check(what, cond, out=""):
        if not cond:
            failures.append(f"{what}\n{out}")

    with tempfile.TemporaryDirectory() as d:
        build = os.path.join(d, "build")
        with open(SCRIPT, encoding="utf-8") as f:
            write(os.path.join(d, "yocto", "qemu-selftest.sh"), f.read().replace("/work/build", build))
        write(os.path.join(d, "yocto", "selftest-plan.py"), PLAN)
        write(os.path.join(d, "yocto", "qemu-buttons.py"), BUTTONS)
        write(os.path.join(d, "yocto", "qemu-console.py"), CONSOLE)
        write(os.path.join(d, "yocto", "qemu-frp.py"), FRP)
        write(os.path.join(d, "yocto", "qemu-extra.py"), EXTRA)
        write(os.path.join(d, "bin", "runqemu"), RUNQEMU, 0o755)
        write(os.path.join(d, "bin", "zstd"), ZSTD, 0o755)
        deploy = os.path.join(build, "tmp", "deploy", "images", "qemuarm64")
        write(os.path.join(deploy, "phone-image-qemuarm64.rootfs.ext4.zst"), "")
        write(os.path.join(deploy, "phone-image-qemuarm64.rootfs.qemuboot.conf"), "")
        runs = os.path.join(build, "selftest")

        def run(plan, hang="", only="", watchdogs="", extra=""):
            write(os.path.join(d, "plan"), plan)
            env = {**os.environ, "PATH": os.path.join(d, "bin") + os.pathsep + os.environ["PATH"], "FAKE_PLAN": os.path.join(d, "plan"),
                   "FAKE_ARGS": os.path.join(d, "args"), "FAKE_DIR": d, "FAKE_HANG": hang, "PHONE_SELFTEST_ONLY": only,
                   "FAKE_WATCHDOGS": watchdogs, "PHONE_SELFTEST_EXTRA": extra}
            t0 = time.monotonic()
            p = subprocess.run(["sh", os.path.join(d, "yocto", "qemu-selftest.sh")], capture_output=True, text=True, env=env, timeout=120)
            out = p.stdout + p.stderr
            last = [l for l in out.splitlines() if l.startswith("PHONE-SELFTEST-RESULT: ")]
            return p.returncode, out, last[-1] if last else "", time.monotonic() - t0

        rc, out, last, took = run("60 30 a 1\n2 1 b 0\n", hang="b")
        check("each machine's limit and plan as it starts", "vm1: a, planned about 30 s, cut off after 60 s" in out
              and "vm2: b, planned about 1 s, cut off after 2 s" in out, out)
        check("a hung machine cut off at its own limit", took < 15 and text(os.path.join(runs, "vm2", "qemu.exit")).startswith("qemu exited with 124 "), out)
        check("the cut-off machine named in the report, with what its console shows",
              "vm2: CUT OFF: still running after its limit of 2 s (planned about 1 s), 1 case results on its console; its report and files never came" in out
              and "vm1: CUT OFF" not in out, out)
        check("and in the result line", rc != 0 and last == "PHONE-SELFTEST-RESULT: FAIL (1/1 cases), in 2 machines; vm2 cut off by the time limit", out)

        rc, out, last, _ = run("60 30 a 1\n60 30 b 0\n")
        check("machines that end in time", rc == 0 and last == "PHONE-SELFTEST-RESULT: PASS (2/2 cases), in 2 machines" and "CUT OFF" not in out
              and not os.path.exists(os.path.join(runs, "vm1", "cutoff")), out)
        check("each machine's watchdog check in the report", out.count("PHONE-WATCHDOGS: PASS") == 2, out)
        pixel = os.path.join(build, "device-pixel")
        check("the snapshots kept, a flip's outer display beside each",
              sorted(os.listdir(pixel)) == ["a.outer.pbm", "a.png", "b.outer.pbm", "b.png"]
              and "device pixel snapshot: a\n" in out and "device outer display snapshot: b\n" in out, out)
        check("each machine's lid step makes the lid it moves",
              all("systemd.setenv=PHONE_SELFTEST_LID=1" in text(os.path.join(d, "params." + n)).split() for n in "ab"), out)
        check("the fd store check where the plan puts it", "phone.selftest-fdstore=1" in text(os.path.join(d, "params.a"))
              and "phone.selftest-parts=b" in text(os.path.join(d, "params.b")) and "phone.selftest-fdstore" not in text(os.path.join(d, "params.b")), out)
        for vm, name in (("vm1", "a"), ("vm2", "b")):
            img = os.path.join(runs, vm, "frp.img")
            check(f"{vm}: a disk of its own with frp, the bit clear", os.path.exists(img) and qfrp.bit(img) == 0
                  and f"-drive if=virtio,format=raw,file={img} " in text(os.path.join(d, "qemu." + name)), out)
        check("no product's parts: no disk of theirs, nothing on the command line",
              all("extra.img" not in text(os.path.join(d, "qemu." + n)) and "phone.selftest-extra" not in text(os.path.join(d, "params." + n))
                  for n in "ab") and not os.path.exists(os.path.join(runs, "vm1", "extra.img")) and " --extra" not in text(os.path.join(d, "args")), out)
        check("every machine's record steps' lines in records.txt, not judged",
              text(os.path.join(runs, "records.txt")) == "PHONE-SELFTEST-RECORD: shell: spawned a pid=7\nPHONE-SELFTEST-RECORD: shell: spawned b pid=7\n"
              and f"record steps' lines, not judged: 2 in {runs}/records.txt" in out, out)
        check("each machine's log printed from the runner's first line to its own result line, past a heartbeat's quote of it",
              all(f"] selftest-boot.sh[524]: phone-shell selftest: {n}\n" in out for n in "ab")
              and out.count("] selftest-boot.sh[524]: PHONE-SELFTEST-RESULT: PASS (1/1 cases)\n") == 2, out)

        # A product's own parts (PHONE_SELFTEST_EXTRA): planned with the
        # scenario's, the files in name order, and on every machine's disk.
        extra = os.path.join(d, "extra")
        wallet = "#part wallet\n== w1\nrequire-app com.phone.wallet\nrecord com.phone.wallet PHONE-WALLET-TIMING: code-shown-cold"
        more = "# more\n#part more\n== m1\nrequire-app com.phone.wallet\nkey s\n"
        write(os.path.join(extra, "002-more.script"), more)
        write(os.path.join(extra, "001-wallet.script"), wallet)
        write(os.path.join(extra, "notes.txt"), "not a part")
        rc, out, last, _ = run("60 30 a,wallet 1\n60 30 b,more 0\n", extra=extra)
        files = [os.path.join(extra, "001-wallet.script"), os.path.join(extra, "002-more.script")]
        check("the product's parts planned with the scenario's, in name order", rc == 0 and last == "PHONE-SELFTEST-RESULT: PASS (2/2 cases), in 2 machines"
              and text(os.path.join(d, "args")).endswith(" --extra " + " ".join(files)), text(os.path.join(d, "args")) + "\n" + out)
        for vm, name in (("vm1", "a,wallet"), ("vm2", "b,more")):
            img = os.path.join(runs, vm, "extra.img")
            got = qextra.text(img) if os.path.exists(img) else None
            check(f"{vm}: the product's parts on a disk of its own, the boot told", got == wallet + "\n" + more
                  and f"-drive if=virtio,format=raw,file={img} " in text(os.path.join(d, "qemu." + name))
                  and "phone.selftest-extra=1" in text(os.path.join(d, "params." + name)).split()
                  and f"phone.selftest-parts={name}" in text(os.path.join(d, "params." + name)).split(), f"{got!r}\n{out}")
        empty = os.path.join(d, "empty")
        os.makedirs(empty)
        rc, out, last, _ = run("60 30\n", extra=empty)
        check("a directory of no product's parts refused", rc == 2 and f"PHONE_SELFTEST_EXTRA={empty}: no *.script in it" in out, out)
        img = os.path.join(d, "zero.img")
        write(os.path.join(d, "zero.script"), "#part z\n\0")
        p = subprocess.run([sys.executable, os.path.join(HERE, "qemu-extra.py"), "make", img, os.path.join(d, "zero.script")], capture_output=True, text=True)
        check("qemu-extra.py: a zero byte refused (the image reads up to the zeros)", p.returncode != 0 and "a zero byte" in p.stderr, p.stderr)
        qextra.make(img, [os.path.join(extra, "002-more.script")])
        parts = qextra.qsuper.gpt_parts(img)
        check("qemu-extra.py: one partition named selftest-extra, the text at its start, zeros after it",
              list(parts) == ["selftest-extra"] and parts["selftest-extra"][1] == 1 << 20 and qextra.text(img) == more, str(parts))
        rc, out, last, _ = run("60 30 a 1\n60 30 b 0\n", watchdogs="b=fail")
        check("a machine whose watchdog check failed", rc != 0 and last == "PHONE-SELFTEST-RESULT: FAIL (2/2 cases), in 2 machines"
              and "PHONE-WATCHDOGS: FAIL (systemd's watchdog ended: phone-nfcd.service" in out, out)
        rc, out, last, _ = run("60 30 a 1\n60 30 b 0\n", watchdogs="a=none")
        check("a machine with no watchdog check", rc != 0 and last == "PHONE-SELFTEST-RESULT: FAIL (2/2 cases), in 2 machines"
              and "vm1: no watchdogs.txt on its console" in out, out)
        rc, out, last, _ = run("2400 0\n", only="61", watchdogs="whole=fail")
        check("ONLY=: judged by the watchdog check too", rc != 0 and last == "PHONE-SELFTEST-RESULT: FAIL (1/1 cases)", out)

        rc, out, last, _ = run("60 30\n")
        check("one machine: the whole scenario", rc == 0 and last == "PHONE-SELFTEST-RESULT: PASS (1/1 cases)"
              and "vm1: the whole scenario, planned about 30 s, cut off after 60 s" in out
              and "phone.selftest=1" in text(os.path.join(d, "params.whole")) and "phone.selftest-parts" not in text(os.path.join(d, "params.whole")), out)
        rc, out, last, _ = run("2 1\n", hang="whole")
        check("the whole scenario cut off", rc != 0 and last == "PHONE-SELFTEST-RESULT: FAIL (0/0 cases); vm1 cut off by the time limit"
              and "vm1: CUT OFF: still running after its limit of 2 s (planned about 1 s)" in out, out)

        rc, out, last, _ = run("2400 0\n", only="61")
        check("ONLY=: the plan asked for its own limit", rc == 0 and text(os.path.join(d, "args")).endswith(" --only")
              and "vm1: the whole scenario, cut off after 2400 s" in out and "phone.selftest-only=61" in text(os.path.join(d, "params.whole")), out)
        check("no machine in local.conf: qemuarm64's image", "booting qemuarm64 " in out
              and text(os.path.join(d, "conf.whole")).strip() == os.path.realpath(os.path.join(deploy, "phone-image-qemuarm64.rootfs.qemuboot.conf")), out)

        # An overlay's machine (yocto/kas/tee-qemu.yml): its deploy directory and image.
        write(os.path.join(build, "conf", "local.conf"), 'MACHINE ??= "qemuarm64-secureboot"\nDISTRO ??= "poky"\n')
        secure = os.path.join(build, "tmp", "deploy", "images", "qemuarm64-secureboot")
        write(os.path.join(secure, "phone-image-qemuarm64-secureboot.rootfs.ext4.zst"), "")
        write(os.path.join(secure, "phone-image-qemuarm64-secureboot.rootfs.qemuboot.conf"), "")
        rc, out, last, _ = run("2400 0\n", only="61")
        check("the machine kas wrote: its image", rc == 0 and "booting qemuarm64-secureboot " in out
              and text(os.path.join(d, "conf.whole")).strip() == os.path.realpath(os.path.join(secure, "phone-image-qemuarm64-secureboot.rootfs.qemuboot.conf")), out)
        os.remove(os.path.join(build, "conf", "local.conf"))

        img = os.path.join(d, "frp.img")
        qfrp.make(img, 1)
        parts = qfrp.qsuper.gpt_parts(img)
        with open(img, "rb") as f:
            raw = f.read()
        at, size = parts["frp"]
        check("qemu-frp.py: one 1 MiB partition named frp, zero but its last byte's bit",
              list(parts) == ["frp"] and size == 1 << 20 and qfrp.bit(img) == 1 and raw[at:at + size] == bytes(size - 1) + b"\x01", str(parts))

        # The image's watchdog check (watchdog-check.sh) against a made-up journal.
        write(os.path.join(d, "bin", "journalctl"), JOURNALCTL, 0o755)
        pid1, unit, selftest = os.path.join(d, "pid1"), os.path.join(d, "unit"), os.path.join(d, "selftest.out")
        write(unit, "[  901.000000] phone-nfcd[612]: phone-nfcd.service: Watchdog timeout (limit 1min)!\n"
              "[  901.010000] phone-nfcd[612]: SIGABRT: abort\n[  901.020000] phone-nfcd[612]: goroutine 1 gp=0x4000002380 m=0 [select]:\n")
        hang = "PHONE-WATCHDOG-HUNG: phone-smsd.service 1f2e3d\n"
        started = "Started phone-smsd.service - Phone messages service.\nStarting phone-nfcd.service...\n"

        def guest(journal, out, no_journal=""):
            write(pid1, journal)
            write(selftest, out)
            env = {**os.environ, "PATH": os.path.join(d, "bin") + os.pathsep + os.environ["PATH"], "FAKE_PID1": pid1, "FAKE_UNIT": unit,
                   "FAKE_NO_JOURNAL": no_journal}
            p = subprocess.run(["sh", GUEST, selftest, os.path.join(d, "no-such.out")], capture_output=True, text=True, env=env, timeout=30)
            lines = (p.stdout + p.stderr).splitlines()
            return p.returncode, p.stdout + p.stderr, lines[-1] if lines else ""

        rc, out, last = guest(started, "PASS  a case\n")
        check("watchdog-check.sh: no timeout", rc == 0 and last == "PHONE-WATCHDOGS: PASS (no watchdog timeout of a phone-* unit in this boot)", out)
        rc, out, last = guest(started + "phone-smsd.service: Watchdog timeout (limit 1min)!\n", hang)
        check("watchdog-check.sh: the one a case hung on purpose", rc == 0 and last ==
              "PHONE-WATCHDOGS: PASS (no watchdog timeout of a phone-* unit in this boot but of the ones cases hung on purpose: phone-smsd.service)", out)
        rc, out, last = guest(started + "phone-smsd.service: Watchdog timeout (limit 1min)!\n" * 2 + "phone-nfcd.service: Watchdog timeout (limit 1min)!\n", hang)
        check("watchdog-check.sh: one more than hung and one not hung", rc == 1 and last == "PHONE-WATCHDOGS: FAIL (systemd's watchdog ended: "
              "phone-nfcd.service (1 timeouts, 0 hung on purpose) phone-smsd.service (2 timeouts, 1 hung on purpose))"
              and "phone-watchdogs: [  901.010000] phone-nfcd[612]: SIGABRT: abort" in out, out)
        rc, out, last = guest("Started phone-x.service.\nphone-x.service: Watchdog timeout (limit 1min)! said someone else\n", "", no_journal="1")
        check("watchdog-check.sh: no journal is no pass", rc == 1 and last == "PHONE-WATCHDOGS: FAIL (journalctl has no line of systemd's in this boot)", out)
        rc, out, last = guest(started + "phone-imed.service: Main process exited, code=killed, status=6/ABRT\nsystemd-foo.service: Watchdog timeout (limit 3min)!\n", "")
        check("watchdog-check.sh: other units' and other lines", rc == 0 and last.startswith("PHONE-WATCHDOGS: PASS ("), out)

    for f in failures:
        print("FAIL:", f)
    print(f"qemu-selftest-test: {'FAIL' if failures else 'PASS'}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
