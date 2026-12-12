#!/usr/bin/env python3
"""Test yocto/qemu-selftest.sh outside kas-container: a copy of it with its
build directory in a temporary one, the plan, qemu-buttons.py and
qemu-console.py beside it made up, runqemu and zstd on PATH made up (a
machine prints a result line and hands its files over, or hangs). Each
machine is cut off at the limit its plan line gives; one cut off is named
in the report and in the result line; the whole scenario in one machine and
a run of ONLY= cases (the plan asked with --only) keep working. Each
machine gets a disk of its own with a partition named frp (the real
qemu-frp.py), the bit clear.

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
printf '[   55.000000] selftest-boot.sh[524]: \\033[0;32mPASS\\033[0m  %s1  (2.0s)\\r\\n' "$name"
case " $FAKE_HANG " in *" $name "*) exec sleep 20 ;; esac
echo "FAKE-FILE results.txt PHONE-SELFTEST-RESULT: PASS (1/1 cases)"
echo "FAKE-FILE results.txt PHONE-CTS: PASS"
echo "FAKE-FILE results.txt PHONE-MODULES: PASS"
echo "FAKE-FILE cts-device.json {}"
case " $params " in *" phone.selftest-fdstore=1 "*) fd=1 ;; *) fd=${parts:+0} ;; esac
[ "${fd:-1}" = 1 ] && echo "FAKE-FILE fdstore.txt PHONE-FDSTORE: PASS"
exit 0
"""
ZSTD = """#!/bin/sh
while [ $# -gt 0 ]; do [ "$1" = -o ] && out=$2; shift; done
: > "$out"
"""
# The real qemu-frp.py, run from beside the copy.
FRP = f"import runpy\nrunpy.run_path({os.path.join(HERE, 'qemu-frp.py')!r}, run_name='__main__')\n"
spec = importlib.util.spec_from_file_location("qemu_frp", os.path.join(HERE, "qemu-frp.py"))
qfrp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(qfrp)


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
        write(os.path.join(d, "bin", "runqemu"), RUNQEMU, 0o755)
        write(os.path.join(d, "bin", "zstd"), ZSTD, 0o755)
        deploy = os.path.join(build, "tmp", "deploy", "images", "qemuarm64")
        write(os.path.join(deploy, "phone-image-qemuarm64.rootfs.ext4.zst"), "")
        write(os.path.join(deploy, "phone-image-qemuarm64.rootfs.qemuboot.conf"), "")
        runs = os.path.join(build, "selftest")

        def run(plan, hang="", only=""):
            write(os.path.join(d, "plan"), plan)
            env = {**os.environ, "PATH": os.path.join(d, "bin") + os.pathsep + os.environ["PATH"], "FAKE_PLAN": os.path.join(d, "plan"),
                   "FAKE_ARGS": os.path.join(d, "args"), "FAKE_DIR": d, "FAKE_HANG": hang, "PHONE_SELFTEST_ONLY": only}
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
        check("the fd store check where the plan puts it", "phone.selftest-fdstore=1" in text(os.path.join(d, "params.a"))
              and "phone.selftest-parts=b" in text(os.path.join(d, "params.b")) and "phone.selftest-fdstore" not in text(os.path.join(d, "params.b")), out)
        for vm, name in (("vm1", "a"), ("vm2", "b")):
            img = os.path.join(runs, vm, "frp.img")
            check(f"{vm}: a disk of its own with frp, the bit clear", os.path.exists(img) and qfrp.bit(img) == 0
                  and f"-drive if=virtio,format=raw,file={img} " in text(os.path.join(d, "qemu." + name)), out)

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

        img = os.path.join(d, "frp.img")
        qfrp.make(img, 1)
        parts = qfrp.qsuper.gpt_parts(img)
        with open(img, "rb") as f:
            raw = f.read()
        at, size = parts["frp"]
        check("qemu-frp.py: one 1 MiB partition named frp, zero but its last byte's bit",
              list(parts) == ["frp"] and size == 1 << 20 and qfrp.bit(img) == 1 and raw[at:at + size] == bytes(size - 1) + b"\x01", str(parts))

    for f in failures:
        print("FAIL:", f)
    print(f"qemu-selftest-test: {'FAIL' if failures else 'PASS'}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
