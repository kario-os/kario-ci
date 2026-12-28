#!/usr/bin/env python3
"""phone-paint's idle cost and memory (37-motion.md §2.7), from /proc.

  tools/perf/paint-budget.py idle PAINT [--size 480x640@2] [--secs 10]
      Starts PAINT on a panel of no device (PHONE_PAINT_HEADLESS=paced,
      the live display's loop) and shows it one still screen after
      another: a list, a field being typed in (the cursor blinks), a
      spinner, the charging battery, the ringing pulse, the scan line,
      then the panel off over all of those; then pages pushed and popped
      (--pushes of each), the list still after them, and the panel off
      again. For each: the renderer's wake-ups a second (its threads'
      voluntary context switches), its CPU (ms a second, schedstat) and
      its resident memory.

  tools/perf/paint-budget.py watch EXE [--every 0.5] [--out FILE]
      Follows the renderer running EXE (the one without --headless: the
      Shell's snapshot renderers are left out) until it exits, as during
      tools/perf/host.sh: its resident memory each sample, the highest
      (VmHWM), and its wake-ups and CPU over the run.

Linux only; a phone with python3 runs it too, otherwise 39-oneplus-6t.md
§8.1 reads the same files with the shell.
"""
import argparse
import json
import os
import subprocess
import sys
import tempfile
import time


def tasks(pid):
    try:
        return os.listdir(f"/proc/{pid}/task")
    except OSError:
        return []


def counters(pid):
    """Voluntary context switches and ns on a CPU, all threads; resident
    and highest resident memory (kB)."""
    switches, ns = 0, 0
    for t in tasks(pid):
        try:
            with open(f"/proc/{pid}/task/{t}/status") as f:
                for line in f:
                    if line.startswith("voluntary_ctxt_switches:"):
                        switches += int(line.split()[1])
            with open(f"/proc/{pid}/task/{t}/schedstat") as f:
                ns += int(f.read().split()[0])
        except (OSError, ValueError, IndexError):
            pass
    rss, hwm = 0, 0
    try:
        with open(f"/proc/{pid}/status") as f:
            for line in f:
                if line.startswith("VmRSS:"):
                    rss = int(line.split()[1])
                elif line.startswith("VmHWM:"):
                    hwm = int(line.split()[1])
    except OSError:
        pass
    return switches, ns, rss, hwm


def size_of(text):
    wh, _, s = text.partition("@")
    w, h = (int(v) for v in wh.split("x"))
    return w, h, float(s or 2)


def page(**extra):
    f = {"t": "frame", "screen": "t/note", "title": "Note", "status": {"time": "10:00", "battery": 50},
         "focus": 1, "body": [{"kind": "item", "title": "Row %d" % i, "subtitle": "Subtitle"} for i in range(6)]}
    f.update(extra)
    return f


TYPING = {"focus": 0, "body": [{"kind": "input", "label": "Text", "value": "abc", "focused": True}]}
INCOMING = {"overlay": {"kind": "incoming", "title": "Zhang San", "lines": ["Mobile"], "choices": ["Answer", "Decline"], "phase": 0.0, "period": 1500}}
SCAN = {"overlay": {"kind": "scan", "title": "Scan", "lines": ["Put the code in the frame"], "footer": ["Back cancel"], "phase": 0.0, "period": 2400}}
CHARGING = {"status": {"time": "10:00", "battery": 50, "charging": True}}

SCREENS = [
    ("still list", page()),
    ("cursor blinking", page(**TYPING)),
    ("spinner", page(busy=True)),
    ("battery charging", page(**CHARGING)),
    ("ringing pulse", page(**INCOMING)),
    ("scan line", page(**SCAN)),
]


def idle(args):
    w, h, s = size_of(args.size)
    stats = tempfile.NamedTemporaryFile(prefix="paint-budget-", suffix=".json", delete=False).name
    env = dict(os.environ, PHONE_PAINT_HEADLESS="paced")
    p = subprocess.Popen([args.paint], stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, env=env, text=True)

    def send(m):
        p.stdin.write(json.dumps(m) + "\n")
        p.stdin.flush()

    send({"t": "hello", "proto": "phone.frame/1", "stats": stats, "device": {"width": w, "height": h, "scale": s}})
    rows = []

    def measure(name):
        time.sleep(1.0)
        a, t0 = counters(p.pid), time.monotonic()
        time.sleep(args.secs)
        b, t1 = counters(p.pid), time.monotonic()
        dt = t1 - t0
        rows.append((name, (b[0] - a[0]) / dt, (b[1] - a[1]) / dt / 1e6, b[2], b[3]))

    for name, f in SCREENS:
        send(f)
        measure(name)
    busy = page(busy=True, **dict(TYPING, **CHARGING))
    busy.update(INCOMING)
    send(busy)
    time.sleep(0.5)
    send({"t": "power", "on": False})
    send(dict(busy, status={"time": "10:01", "battery": 50, "charging": True}))
    measure("panel off (all of them under it)")
    send({"t": "power", "on": True})
    send(page())
    time.sleep(0.5)
    n = 0
    for _ in range(args.pushes):
        for kind, screen in (("push", "t/next"), ("pop", "t/note")):
            n += 1
            send(page(screen=screen, title=screen, transition={"kind": kind, "n": n}))
            time.sleep(0.4)
    measure(f"list still after {args.pushes} pushes and pops")
    send({"t": "power", "on": False})
    measure("panel off after them")
    send({"t": "quit"})
    p.stdin.close()
    p.wait(timeout=10)
    os.unlink(stats)
    print(f"phone-paint idle, {w}x{h}@{s:g}, {args.secs:g} s each")
    print(f"{'screen':36} {'wake-ups/s':>10} {'CPU ms/s':>9} {'RSS MB':>7} {'HWM MB':>7}")
    for name, wakes, cpu, rss, hwm in rows:
        print(f"{name:36} {wakes:10.1f} {cpu:9.2f} {rss / 1024:7.1f} {hwm / 1024:7.1f}")


def renderer(exe):
    exe = os.path.realpath(exe)
    for pid in os.listdir("/proc"):
        if not pid.isdigit():
            continue
        try:
            if os.path.realpath(f"/proc/{pid}/exe") != exe:
                continue
            with open(f"/proc/{pid}/cmdline", "rb") as f:
                if b"--headless" in f.read().split(b"\0"):
                    continue
        except OSError:
            continue
        return int(pid)
    return None


def watch(args):
    pid = None
    while pid is None:
        pid = renderer(args.exe)
        time.sleep(0.1)
    first, t0 = counters(pid), time.monotonic()
    last, samples = first, []
    while os.path.exists(f"/proc/{pid}"):
        c = counters(pid)
        if c[2]:
            last = c
            samples.append((round(time.monotonic() - t0, 2), c[2]))
        time.sleep(args.every)
    dt = time.monotonic() - t0
    rss = [r for _, r in samples]
    out = {"secs": round(dt, 1), "rss_kb": {"first": rss[0] if rss else 0, "last": rss[-1] if rss else 0, "max": max(rss, default=0)},
           "hwm_kb": last[3], "wakes_per_s": round((last[0] - first[0]) / dt, 1), "cpu_ms_per_s": round((last[1] - first[1]) / dt / 1e6, 2),
           "samples": samples}
    if args.out:
        with open(args.out, "w") as f:
            json.dump(out, f)
    print(json.dumps({k: v for k, v in out.items() if k != "samples"}))


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd", required=True)
    a = sub.add_parser("idle")
    a.add_argument("paint")
    a.add_argument("--size", default="480x640@2")
    a.add_argument("--secs", type=float, default=10.0)
    a.add_argument("--pushes", type=int, default=10)
    b = sub.add_parser("watch")
    b.add_argument("exe")
    b.add_argument("--every", type=float, default=0.5)
    b.add_argument("--out")
    args = ap.parse_args()
    {"idle": idle, "watch": watch}[args.cmd](args)


if __name__ == "__main__":
    sys.exit(main())
