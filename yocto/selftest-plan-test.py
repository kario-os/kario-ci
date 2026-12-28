#!/usr/bin/env python3
"""Test yocto/selftest-plan.py on made-up scenarios: every part on exactly
one machine, the heaviest first to the least loaded, the fd store check
packed among them; weights from the last run's reports, or the console of
a machine that handed none over, else the runs' before it, a case none has
at their pace; as many machines as parts, processors and memory allow, or
as PHONE_SELFTEST_VMS says, and of those the fewest that end as soon (one
running several parts with some slack), all of them where the parts must
share more; one machine is the whole scenario; each machine's plan and the
limit it is cut off at, a run of ONLY= cases its own; a run in one machine
keeps the last run's seconds too. A product's own parts (--extra) are
planned with the scenario's, and refused as phone-shell --extra refuses
them: above all a case whose first step is not require-app.

    selftest-plan-test.py
"""
import importlib.util
import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "selftest-plan.py")
_spec = importlib.util.spec_from_file_location("selftest_plan", SCRIPT)
plan = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(plan)

SELFTEST = """# the boot
sleep 800
snap 00-boot

#part a
== a1
key enter
key f4
#part b
== b1
key enter
#part a
== a2
key enter
key enter
key f4
#part c
== c1
key f4
"""
CTS = "#part cts\n== x1\nkey f4\n"
# A product's own part (--extra): every case begins with require-app.
EXTRA = """# Feiqian's timings, recorded only

#part wallet
== code
require-app com.phone.wallet
key enter
record com.phone.wallet PHONE-WALLET-TIMING: code-shown-cold
== scan
require-app com.phone.wallet
scan-code PAY|1
record com.phone.wallet PHONE-WALLET-TIMING: scan-confirm
"""

# A machine cut off before it handed its report over: its console, with
# a kernel line between a skip and its reason, colour, carriage returns
# and the fd store check's own result lines.
CONSOLE = (
    "[    0.000000] Booting Linux on physical CPU 0x0000000000 [0x411fd070]\r\n"
    "[   54.914663] selftest-boot.sh[524]: phone-shell selftest: screen 40x24, services in /tmp/run\r\n"
    "[   58.351574] selftest-boot.sh[524]: \x1b[0;32mPASS\x1b[0m  a1  (1.1s)\r\n"
    "[   58.363730] selftest-boot.sh[524]: SKIP  a2  (0.0s)\r\n"
    "[   58.366000] phone-heartbeat: up 58.36 s, MemAvailable: 1646584 kB\r\n"
    "[   58.371239] selftest-boot.sh[524]:   needs webview\r\n"
    "[   63.537920] selftest-boot.sh[524]: FAIL  b1  (5.1s)\r\n"
    "[   63.540000] selftest-boot.sh[524]:   line 30: wait x: text \"x\" did not appear\r\n"
    "[   63.600000] selftest-boot.sh[524]: SKIP  c1  (0.0s)\r\n"
    "[   63.610000] selftest-boot.sh[524]:   needs the case before it, which did not pass: b1\r\n"
    "[   63.700000] selftest-boot.sh[524]: SKIP  x1  (0.0s)\r\n"
    "[   70.100000] selftest-boot.sh[524]: PASS  d1  (6.3s)\r\n"
    "[  568.723608] selftest-boot.sh[2416]: phone-fdstore: PASS  e1  (0.7s)\r\n"
    "runqemu - INFO - Received signal: 15\n"
)


def run(d, *args, env=None, runs="runs"):
    p = subprocess.run([sys.executable, SCRIPT, os.path.join(d, "selftest.script"), os.path.join(d, "cts.script"), os.path.join(d, runs), *args],
                       capture_output=True, text=True, env={**os.environ, **(env or {})})
    return p.returncode, p.stdout, p.stderr


def main():
    failures = []

    def check(what, cond, out=""):
        if not cond:
            failures.append(f"{what}\n{out}")

    with tempfile.TemporaryDirectory() as d:
        for name, text in (("selftest.script", SELFTEST), ("cts.script", CTS)):
            with open(os.path.join(d, name), "w", encoding="utf-8") as f:
                f.write(text)
        order, cases = plan.parts_of([os.path.join(d, "selftest.script"), os.path.join(d, "cts.script")])
        check("parts in their order", order == ["a", "b", "c", "cts"], order)
        check("a case's part and lines", cases["a2"] == ["a", 3] and cases["x1"] == ["cts", 1], cases)

        w = plan.weights(order, cases, {})
        check("weights by lines", abs(w["a"] - 5 * plan.PACE) < 1e-9 and abs(w["cts"] - plan.PACE) < 1e-9, w)
        os.makedirs(os.path.join(d, "runs", "vm1"))
        with open(os.path.join(d, "runs", "vm1", "cts-device.json"), "w") as f:
            json.dump({"cases": [{"name": "a1", "status": "PASS", "seconds": 40}, {"name": "b1", "status": "PASS", "seconds": 300},
                                 {"name": "c1", "status": "SKIP", "seconds": 0, "message": "not selected"},
                                 {"name": "x1", "status": "SKIP", "seconds": 0, "message": "needs webview"}]}, f)
        took = plan.last_seconds(os.path.join(d, "runs"))
        check("the last run's seconds, cases left out by ONLY= left out", took == {"a1": 40.0, "b1": 300.0, "x1": 0.0}, took)
        w = plan.weights(order, cases, took)
        # 340 s over the 4 lines of a1, b1 and x1: a2's 3 lines and c1's 1 at that pace.
        check("a case the last run lacks at its pace", abs(w["a"] - (40 + 3 * 340 / 4)) < 1e-6 and abs(w["c"] - 340 / 4) < 1e-6 and w["cts"] == 0, w)
        took = plan.known_seconds(os.path.join(d, "runs"))
        check("the runs' seconds: the last run's", took == {"a1": 40.0, "b1": 300.0, "x1": 0.0}, took)
        with open(os.path.join(d, "runs", "vm1", "cts-device.json"), "w") as f:
            json.dump({"cases": [{"name": "a1", "status": "PASS", "seconds": 50}, {"name": "b1", "status": "SKIP", "seconds": 0, "message": "not selected"}]}, f)
        took = plan.known_seconds(os.path.join(d, "runs"))
        check("after a run of a few cases the others' as the run before had them", took == {"a1": 50.0, "b1": 300.0, "x1": 0.0}, took)
        os.makedirs(os.path.join(d, "cut", "vm1"))
        os.makedirs(os.path.join(d, "cut", "vm2"))
        with open(os.path.join(d, "cut", "vm1", "cts-device.json"), "w") as f:
            json.dump({"cases": [{"name": "x1", "status": "PASS", "seconds": 12}]}, f)
        with open(os.path.join(d, "cut", "vm1", "console.log"), "w", encoding="utf-8") as f:
            f.write(CONSOLE.replace("(1.1s)", "(99.0s)"))
        with open(os.path.join(d, "cut", "vm2", "console.log"), "w", encoding="utf-8") as f:
            f.write(CONSOLE)
        took = plan.last_seconds(os.path.join(d, "cut"))
        check("a machine without a report: its console's result lines, a skip for the emulator as it took, one not selected "
              "or after a failure left out, the report where there is one",
              took == {"a1": 1.1, "a2": 0.0, "b1": 5.1, "d1": 6.3, "x1": 12.0}, took)
        os.makedirs(os.path.join(d, "one", "vm1"))
        with open(os.path.join(d, "one", "vm1", "cts-device.json"), "w") as f:
            json.dump({"cases": [{"name": "a1", "status": "PASS", "seconds": 7}]}, f)
        rc, out, err = run(d, env={"PHONE_SELFTEST_VMS": "1"}, runs="one")
        try:
            with open(os.path.join(d, "one.seconds.json"), encoding="utf-8") as f:
                kept = json.load(f)
        except OSError as e:
            kept = e
        check("a run in one machine keeps the last run's seconds", rc == 0 and kept == {"a1": 7.0}, f"{kept}\n{out}{err}")

        bins, fd, load = plan.plan(order, {"a": 400, "b": 300, "c": 200, "cts": 100}, 2)
        check("heaviest first to the least loaded", bins == [["a", "cts"], ["b", "c"]], bins)
        check("the fd store check on the lightest", fd == 0 and load == [500 + plan.FDSTORE_S, 500], (fd, load))
        bins, fd, _ = plan.plan(order, {"a": 400, "b": 300, "c": 200, "cts": 100}, 4)
        check("one part a machine", bins == [["a"], ["b"], ["c"], ["cts"]] and fd == 3, (bins, fd))
        bins, fd, load = plan.plan(order, {"a": 100, "b": 70, "c": 30, "cts": 10}, 2)
        check("the fd store check packed among the parts", bins == [["a", "c", "cts"], ["b"]] and fd == 1 and load == [140, 70 + plan.FDSTORE_S], (bins, fd, load))
        bins, fd, load = plan.fewest(order, {"a": 400, "b": 300, "c": 200, "cts": 40}, 4)
        check("light parts share a machine that ends no later", bins == [["a"], ["b"], ["c", "cts"]] and fd == 2 and max(load) == 400, (bins, fd, load))
        bins, _, _ = plan.fewest(order, {"a": 400, "b": 390, "c": 380, "cts": 100}, 4)
        check("a machine each when sharing would end later", len(bins) == 4, bins)
        bins, _, _ = plan.fewest(order, {"a": 400, "b": 300, "c": 300, "cts": 40}, 4)
        check("a shared machine keeps its slack", len(bins) == 4, bins)
        got = plan.fewest(order, {"a": 400, "b": 300, "c": 300, "cts": 40}, 2)
        check("fewer machines than the slack wants: all of them", got is not None and got[0] == [["a", "cts"], ["b", "c"]] and got[1] == 0, got)

        check("machines: the parts", plan.machines(4, 48, 251 << 30) == 4)
        check("machines: the processors", plan.machines(8, 8, 251 << 30) == 2)
        check("machines: the memory", plan.machines(8, 48, 10 << 30) == 3)
        check("machines: at least one", plan.machines(8, 2, 1 << 30) == 1)

        check("the limit: twice the plan", plan.limit(5000) == 10000 and plan.limit(1933.2) == 3867)
        check("the limit: no less than the floor", plan.limit(1) == plan.LIMIT_FLOOR and plan.limit(0) == plan.LIMIT_FLOOR)
        check("a machine planned as long as one that ran 2405 s (2026-12-05) is not cut off", plan.limit(1933) > 2405)

        rc, out, err = run(d, "--vms", "3")
        lines = [l.split() for l in out.splitlines()]
        check("three machines: limit, plan, parts, fd store", rc == 0 and len(lines) == 3 and all(len(l) == 4 for l in lines), out + err)
        ran = sorted(p for l in lines if len(l) == 4 for p in l[2].split(","))
        check("every part once", ran == ["a", "b", "c", "cts"], out)
        check("one fd store check", [l[3] for l in lines if len(l) == 4].count("1") == 1, out)
        w = plan.weights(order, cases, plan.known_seconds(os.path.join(d, "runs")))
        bins, fd, load = plan.fewest(order, w, 3)
        want = [[str(plan.limit(round(s + plan.BOOT_S + plan.END_S))), str(round(s + plan.BOOT_S + plan.END_S)), ",".join(b), str(int(i == fd))]
                for i, (b, s) in enumerate(zip(bins, load))]
        check("each machine's plan: its parts, the fd store check where it runs, the boot and the end; cut off at its limit",
              lines == want, f"{lines}\n{want}")
        rc, out, err = run(d, "--vms", "2")
        lines = [l.split() for l in out.splitlines()]
        check("two machines, the parts sharing them beyond the slack", rc == 0 and len(lines) == 2, out + err)
        check("every part once on two", sorted(p for l in lines if len(l) == 4 for p in l[2].split(",")) == ["a", "b", "c", "cts"], out)
        rc, out, err = run(d, env={"PHONE_SELFTEST_VMS": "1"})
        whole = round(sum(w.values()) + plan.FDSTORE_S + plan.BOOT_S + plan.END_S)
        check("one machine: the whole scenario, its limit and plan only",
              rc == 0 and out == f"{plan.limit(whole)} {whole}\n" and "whole scenario" in err, repr(out) + err)
        rc, out, err = run(d, "--only")
        check("a run of ONLY= cases: one machine, its own limit", rc == 0 and out == f"{plan.ONLY_LIMIT} 0\n", repr(out) + err)
        rc, out, err = run(d, env={"PHONE_SELFTEST_VMS": "9"})
        check("no more machines than parts, the fewest that end as soon", rc == 0 and len(out.splitlines()) == 3, out + err)
        rc, out, err = run(d, env={"PHONE_SELFTEST_VMS": "x"})
        check("a bad PHONE_SELFTEST_VMS", rc != 0, out + err)
        p = subprocess.run([sys.executable, SCRIPT, "--machines", os.path.join(d, "selftest.script"), os.path.join(d, "cts.script")],
                           capture_output=True, text=True)
        check("--machines: a number, at most the parts", p.returncode == 0 and p.stdout.strip() in ("1", "2", "3", "4"), p.stdout + p.stderr)

        # A product's own parts (--extra): planned as the scenario's, after them.
        def extra(name, text):
            path = os.path.join(d, name)
            with open(path, "w", encoding="utf-8") as f:
                f.write(text)
            return path

        wallet = extra("wallet.script", EXTRA)
        more = extra("more.script", "#part wallet\n== pay\nrequire-app com.phone.wallet\nkey s\n#part chat\n== send\nrequire-app com.example.chat\n")
        order, cases = plan.extra_parts([wallet, more], *plan.parts_of([os.path.join(d, "selftest.script"), os.path.join(d, "cts.script")]))
        check("the extra parts after the scenario's, a part again in another file the same",
              order == ["a", "b", "c", "cts", "wallet", "chat"] and cases["scan"] == ["wallet", 3] and cases["pay"] == ["wallet", 2]
              and cases["send"] == ["chat", 1] and cases["a2"] == ["a", 3], (order, cases))
        rc, out, err = run(d, "--vms", "9", "--extra", wallet, more)
        lines = [l.split() for l in out.splitlines()]
        check("an extra part planned on a machine as the scenario's are", rc == 0
              and sorted(p for l in lines if len(l) == 4 for p in l[2].split(",")) == ["a", "b", "c", "chat", "cts", "wallet"]
              and "a product's parts (--extra): wallet, chat" in err, out + err)
        rc, out, err = run(d, "--only", "--extra", wallet)
        check("ONLY=: the extra parts checked, one machine", rc == 0 and out == f"{plan.ONLY_LIMIT} 0\n", repr(out) + err)
        p = subprocess.run([sys.executable, SCRIPT, "--machines", os.path.join(d, "selftest.script"), os.path.join(d, "cts.script"), "--extra", wallet, more],
                           capture_output=True, text=True)
        check("--machines counts the extra parts", p.returncode == 0 and p.stdout.strip() in ("1", "2", "3", "4", "5", "6"), p.stdout + p.stderr)
        for what, text, want in (
                ("a case without require-app first", "#part wallet\n== code\n# a comment\nkey enter\nrequire-app com.phone.wallet\n",
                 "bad.script:4: case 'code' begins with 'key enter': a product's case begins with require-app <app-id>"),
                ("require-app without an app", "#part wallet\n== code\nrequire-app\n", "bad.script:3: case 'code' begins with 'require-app'"),
                ("a case without steps", "#part wallet\n== code\n== scan\nrequire-app com.phone.wallet\n",
                 "bad.script: case 'code' has no steps: its first must be require-app"),
                ("a step before the first part", "key f4\n#part wallet\n", "bad.script:1: 'key f4' before the first #part line"),
                ("a step before a part's first case", "#part wallet\nkey f4\n", "bad.script:2: 'key f4' before the first case of part 'wallet'"),
                ("a part of the scenario's", "#part cts\n== code\nrequire-app com.phone.wallet\n", "bad.script:1: part 'cts' is one of the scenario's"),
                ("a part the boot cannot name", "#part Wallet\n", "bad.script:1: part 'Wallet': a part's name is lower-case letters"),
                ("a case of the scenario's", "#part wallet\n== a2\nrequire-app com.phone.wallet\n", "bad.script:2: case 'a2' is the scenario's or another before it"),
                ("no part", "# nothing\n", "bad.script: no #part line: nothing to add")):
            bad = extra("bad.script", text)
            rc, out, err = run(d, "--vms", "2", "--extra", bad)
            check(f"refused: {what}", rc != 0 and out == "" and want in err, out + err)
        rc, out, err = run(d, "--vms", "2", "--extra", wallet, wallet)
        check("refused: the same case twice", rc != 0 and "wallet.script:4: case 'code' is the scenario's or another before it" in err, out + err)
        rc, out, err = run(d, "--vms", "2", "--extra")
        check("refused: --extra without a file", rc != 0 and "--extra: no file" in err, out + err)
        shell = os.path.join(HERE, "..", "shell")
        p = subprocess.run([sys.executable, SCRIPT, os.path.join(shell, "selftest.script"), os.path.join(shell, "cts.script"), os.path.join(d, "real"),
                            "--vms", "4", "--extra", os.path.join(HERE, "testdata", "selftest-extra-example.script")], capture_output=True, text=True)
        check("kario's example of a product's part taken with the real scenario and planned",
              p.returncode == 0 and "extra-example" in [x for l in p.stdout.splitlines() for x in l.split()[2].split(",")], p.stdout + p.stderr)

        with open(os.path.join(d, "selftest.script"), "w", encoding="utf-8") as f:
            f.write("== early\nkey f4\n#part a\n== a1\n")
        rc, out, err = run(d, "--vms", "2")
        check("a case before the first part", rc != 0 and "before the first" in err, out + err)

    for f in failures:
        print("FAIL:", f)
    print(f"selftest-plan-test: {'FAIL' if failures else 'PASS'}")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
