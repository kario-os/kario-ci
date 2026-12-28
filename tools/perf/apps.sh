#!/bin/sh
# Speed as the user feels it on this machine (docs/37-motion.md §9): a heavy
# user's data (seed.py) in the simulated phone, apps.play played into
# phone-paint on a panel that flips at 60 Hz (host.sh --vblank) --runs
# times, the Shell and its apps started afresh each run; the report
# (apps.py) over all of them, also in DIR/apps.txt. Pinned to two of the
# machine's CPUs (taskset), its numbers scale to the phone's (37-motion.md
# §9.1). Needs make build and make paint.
#
#   tools/perf/apps.sh [--runs N] [--out DIR] [--paint FILE]
#                      [--contacts N] [--threads N] [--long N] [--photos N]
set -eu
here=$(cd "$(dirname "$0")" && pwd)
FW=$(cd "$here/../.." && pwd)
N=3
OUT=$FW/build/perf-apps
paint=
seed=

die() {
	echo "apps: $*" >&2
	exit 2
}

while [ $# -gt 0 ]; do
	[ $# -ge 2 ] || die "$1 needs a value"
	case $1 in
	--runs) N=$2 ;;
	--out) OUT=$2 ;;
	--paint) paint="--paint $2" ;;
	--contacts | --threads | --long | --photos) seed="$seed $1 $2" ;;
	*) die "usage: $0 [--runs N] [--out DIR] [--paint FILE] [--contacts N] [--threads N] [--long N] [--photos N]" ;;
	esac
	shift 2
done
rm -rf "$OUT"
mkdir -p "$OUT"
# shellcheck disable=SC2086 # the options, each a word
python3 "$here/seed.py" $seed --examples "$FW/examples" "$OUT/seed"
i=1
dirs=
while [ "$i" -le "$N" ]; do
	# A run over the gate's limits still counts: the report says why.
	# shellcheck disable=SC2086
	sh "$here/host.sh" --vblank --runs cpu-full --play "$here/apps.play" --seed "$OUT/seed" --out "$OUT/run$i" $paint \
		> "$OUT/run$i.txt" 2>&1 || true
	dirs="$dirs $OUT/run$i"
	i=$((i + 1))
done
# shellcheck disable=SC2086
python3 "$here/apps.py" report $dirs | tee "$OUT/apps.txt"
