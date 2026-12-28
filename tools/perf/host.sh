#!/bin/sh
# The gate's run on this machine (39-oneplus-6t.md §8.1): the Shell in its
# device mode with phone-paint headless (PHONE_PAINT_HEADLESS=1), the fixed
# sequence (gate.play) played into it once a run, each run a GPU path (cpu,
# compose, raster; soft for Mesa's software GPU) at the SKU's screen size
# (full) or the product's (target, PHONE_PAINT_TARGET); each run's numbers
# (paint-stats.json) and one table against the gate. Each run starts the
# Shell afresh, so the apps start cold. Nothing is shown, so there are no
# page flips: the times are to the frame drawn, on this machine's CPU and
# GPU (the table's gl lines say which). It tests the run, the metrics and
# the sequence; the phone's numbers come from the kit's perf step.
#
#   tools/perf/host.sh [--sku SKU] [--runs "cpu-full cpu-target ... idle"]
#                      [--target WxH] [--wait S] [--out DIR] [--play FILE]
#                      [--idle S] [--paint FILE] [--seed DIR]
#                      [--paced | --vblank | --gestures]
#
# --paint runs another phone-paint than make paint's (an older build to
# compare with, one built with symbols to profile: 23-renderer-protocol.md
# §11). --seed copies DIR into the phone's state before the first run: a
# heavy user's contacts, conversations and photos (seed.py). The memory of
# each run's processes as it ends: RUN.mem.json (apps.py mem).
#
# The run "idle" (one of the default runs) plays nothing and does not keep
# the screen on: once the Shell's screen has gone off by itself (its dump's
# screen_off_wakes) and IDLE_SETTLE seconds more, idle.py counts the
# wake-ups of the Shell and every process it started over --idle seconds
# (300) against idle-budget.txt (28-battery.md §3): idle.txt, and the
# table's last lines.
#
# --gestures plays gestures.play on the --vblank panel, the CPU and Mesa's
# software GPU (soft: llvmpipe here) at both sizes unless --runs says
# otherwise: each gesture's frames apart (the table's scene lines,
# 37-motion.md §2.15).
#
# --play plays another sequence (the comparison's tasks,
# tools/android-compare/tasks.play). --paced: on a panel of no device
# (PHONE_PAINT_HEADLESS=paced; the CPU runs unless --runs says otherwise):
# the frames go through the live display's loop and are handed over a
# period of 60 Hz apart, as on a panel whose flips do not wait for a
# vertical blank, so what a running motion holds up shows (the keys made
# during a transition). --vblank: the same on a panel whose page flips
# complete at its next vertical blank, one at a time, at 60 Hz only
# (PHONE_PAINT_HEADLESS=vblank), as the 6T's: a frame waits for the flip
# before it, and show's parts (wait, flip) are a panel's. There a GPU run
# presents into textures that stand for a GBM surface's buffers, aged as
# Mesa ages them, so its present step (what it draws, its hand-over's
# parts) is measured as on a phone's panel. On a SKU with a touchscreen
# the renderer reports the one it plays, so the Shell lays the screen out
# as on the phone (the on-screen keypad under a field). Needs make build
# and make paint. Exit status: 0 when every run passed the gate, 1 when one
# did not, 2 when a run could not be made.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
FW=$(cd "$here/../.." && pwd)
SKU=oneplus-fajita-t9
RUNS=
TARGET=480x640
WAIT=600
OUT=$FW/build/perf
PLAY=$here/gate.play
HEADLESS=1
IDLE=300
IDLE_SETTLE=${IDLE_SETTLE:-20}
SEED=
paint=$FW/paint/target/release/phone-paint

die() {
	echo "perf: $*" >&2
	exit 2
}

while [ $# -gt 0 ]; do
	case $1 in
	--paced | --vblank)
		HEADLESS=${1#--}
		shift
		continue
		;;
	--gestures)
		HEADLESS=vblank
		PLAY=$here/gestures.play
		RUNS=${RUNS:-cpu-full cpu-target soft-full soft-target}
		shift
		continue
		;;
	--sku) SKU=$2 ;;
	--runs) RUNS=$2 ;;
	--target) TARGET=$2 ;;
	--wait) WAIT=$2 ;;
	--out) OUT=$2 ;;
	--play) PLAY=$2 ;;
	--idle) IDLE=$2 ;;
	--paint) paint=$2 ;;
	--seed) SEED=$2 ;;
	*) die "usage: $0 [--sku SKU] [--runs \"cpu-full ... idle\"] [--target WxH] [--wait S] [--out DIR] [--play FILE] [--idle S] [--paint FILE] [--seed DIR] [--paced | --vblank | --gestures]" ;;
	esac
	[ $# -ge 2 ] || die "$1 needs a value"
	shift 2
done
if [ -z "$RUNS" ]; then
	RUNS="cpu-full cpu-target"
	[ "$HEADLESS" != 1 ] || RUNS="$RUNS compose-full compose-target raster-full raster-target idle"
fi
[ -f "$PLAY" ] || die "no $PLAY"
PLAY=$(cd "$(dirname "$PLAY")" && pwd)/$(basename "$PLAY")

shell=$FW/build/usr/bin/phone-shell
[ -x "$shell" ] || die "no $shell: make build"
[ -x "$paint" ] || die "no $paint: make paint"
rm -rf "$OUT"
mkdir -p "$OUT/sku"
python3 "$FW/tools/sku.py" files "$SKU" "$OUT/sku" > /dev/null || die "no SKU $SKU"
sim=$OUT/sim
stats=$sim/run/paint-stats.json
if [ -n "$SEED" ]; then
	[ -d "$SEED" ] || die "no seed $SEED"
	mkdir -p "$sim/state"
	cp -R "$SEED/." "$sim/state/"
fi

# played FILE: whether the sequence got to its end (or stopped on an error).
played() {
	grep -q -E '"state": "(done|failed)"' "$1" 2> /dev/null
}

# dumped PID: the Shell PID's dump, written afresh (SIGUSR1).
dumped() {
	rm -f "$sim/run/shell-dump.json"
	kill -USR1 "$1" 2> /dev/null || return 1
	n=0
	while [ ! -s "$sim/run/shell-dump.json" ] && kill -0 "$1" 2> /dev/null && [ "$n" -lt 50 ]; do
		sleep 0.2
		n=$((n + 1))
	done
	[ -s "$sim/run/shell-dump.json" ]
}

# idle_run: the run "idle" (above); its rc is idle.py's.
idle_rc=0
idle_run() {
	up=$OUT/idle.up
	rm -f "$sim/run/shell.log" "$sim/run/gui.log" "$up"
	PHONE_PAINT_HEADLESS=1 "$shell" --services spawn --sim-dir "$sim" --gui "$paint" --sku "$OUT/sku/sku.json" --health-file "$up" \
		> "$OUT/idle.log" 2>&1 < /dev/null &
	pid=$!
	t=0
	until [ -f "$up" ] && dumped "$pid" && tr -d ' \n' < "$sim/run/shell-dump.json" | grep -q '"screen_off_wakes":{"dark":true'; do
		kill -0 "$pid" 2> /dev/null || die "idle: the Shell ended (its output: $OUT/idle.log)"
		[ "$t" -lt "$WAIT" ] || die "idle: the screen still on after $WAIT s"
		sleep 5
		t=$((t + 5))
	done
	echo "perf: idle: the screen went off ${t}s after the start; counting for $IDLE s after $IDLE_SETTLE s more"
	sleep "$IDLE_SETTLE"
	python3 "$here/idle.py" count --secs "$IDLE" --tree "$pid" > "$OUT/idle.txt" 2>&1 || idle_rc=$?
	if dumped "$pid"; then
		cp "$sim/run/shell-dump.json" "$OUT/idle.dump.json"
		echo "the Shell's own count: $(tr -d ' \n' < "$OUT/idle.dump.json" | grep -o '"screen_off_wakes":{[^}]*}')" >> "$OUT/idle.txt"
	fi
	kill "$pid" 2> /dev/null || true
	wait "$pid" 2> /dev/null || true
	pkill -f -- "$sim/" 2> /dev/null || true
	cp "$sim/run/shell.log" "$OUT/idle.shell.log" 2> /dev/null || true
	[ "$idle_rc" -le 1 ] || die "idle: no count ($OUT/idle.txt)"
	echo "perf: idle: $OUT/idle.txt"
}

files=
for r in $RUNS; do
	if [ "$r" = idle ]; then
		idle_run
		continue
	fi
	case ${r%-*} in
	cpu) gpu=0 ;;
	compose) gpu=1 ;;
	raster | soft) gpu=${r%-*} ;;
	*) die "$r: the GPU path is one of cpu compose raster soft" ;;
	esac
	case ${r#*-} in
	full) target= ;;
	target) target=$TARGET ;;
	*) die "$r: the size is full or target" ;;
	esac
	rm -f "$stats" "$sim/run/shell.log" "$sim/run/gui.log" "$OUT/$r.inputs.jsonl"
	# Each input shown, with its parts: $r.inputs.jsonl.
	PHONE_PAINT_HEADLESS=$HEADLESS PHONE_PAINT_GPU=$gpu PHONE_PAINT_TARGET=$target PHONE_PAINT_PLAY=$PLAY PHONE_PAINT_INPUTS=$OUT/$r.inputs.jsonl \
		"$shell" --services spawn --sim-dir "$sim" --gui "$paint" --sku "$OUT/sku/sku.json" --stay-on \
		> "$OUT/$r.log" 2>&1 < /dev/null &
	pid=$!
	t=0
	while ! played "$stats" && kill -0 "$pid" 2> /dev/null && [ "$t" -lt "$WAIT" ]; do
		sleep 1
		t=$((t + 1))
	done
	if [ -f "$stats" ]; then
		cp "$stats" "$OUT/$r.json"
	fi
	# The Shell's own numbers (its dump's "go": the garbage collector, what
	# a frame allocates) and its allocation profile, before it stops.
	rm -f "$sim/run/shell-dump.json"
	kill -USR1 "$pid" 2> /dev/null || true
	t=0
	while [ ! -s "$sim/run/shell-dump.json" ] && kill -0 "$pid" 2> /dev/null && [ "$t" -lt 50 ]; do
		sleep 0.2
		t=$((t + 1))
	done
	cp "$sim/run/shell-dump.json" "$OUT/$r.dump.json" 2> /dev/null || true
	cp "$sim/run/shell-allocs.pprof" "$OUT/$r.allocs.pprof" 2> /dev/null || true
	python3 "$here/apps.py" mem "$OUT/$r.dump.json" "$pid" > "$OUT/$r.mem.json" 2> /dev/null || true
	kill "$pid" 2> /dev/null || true
	wait "$pid" 2> /dev/null || true
	# The services it started for this run (their run directory is ours).
	pkill -f -- "$sim/" 2> /dev/null || true
	cp "$sim/run/shell.log" "$OUT/$r.shell.log" 2> /dev/null || true
	cp "$sim/run/gui.log" "$OUT/$r.gui.log" 2> /dev/null || true
	[ -f "$OUT/$r.json" ] || die "$r: no numbers (the Shell's output: $OUT/$r.log)"
	played "$OUT/$r.json" || echo "perf: $r: the sequence did not end in $WAIT s" >&2
	echo "perf: $r: $OUT/$r.json"
	files="$files $OUT/$r.json"
done
rc=0
: > "$OUT/perf.txt"
if [ -n "$files" ]; then
	# shellcheck disable=SC2086 # a file an argument
	"$paint" --stats $files > "$OUT/perf.txt" || rc=$?
fi
# The Shell's garbage collector in each run (gc.py: its dump, and the
# gctrace lines in its output when GODEBUG=gctrace=1).
if command -v python3 > /dev/null; then
	for r in $RUNS; do
		[ "$r" != idle ] || continue
		python3 "$here/gc.py" --name "$r" "$OUT/$r.dump.json" "$OUT/$r.log" >> "$OUT/perf.txt" 2>&1 || true
	done
fi
if [ -f "$OUT/idle.txt" ]; then
	cat "$OUT/idle.txt" >> "$OUT/perf.txt"
	[ "$idle_rc" = 0 ] || rc=1
fi
cat "$OUT/perf.txt"
exit "$rc"
