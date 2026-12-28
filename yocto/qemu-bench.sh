#!/bin/sh
# Run inside `kas-container shell` with the web overlay: boot with
# phone.bench=1, the image measures both routes and powers off. A run that
# gets stuck is cut off (qemu-boot.sh) and said as PHONE-BENCH-FAIL: run.
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
# bench-boot.sh prints a route once bench.py's three runs of it end, each up
# to 360 s (120 s for the standby screen and for each of two steps) and its
# measuring: some 1110 s with nothing on the console.
# shellcheck disable=SC2034 # read by qemu_watch (qemu-boot.sh)
qemu_quiet=1200
cd /work/build || exit 1
log=/work/build/qemu-bench.log
: > "$log"

# boot: the one run, its console in $log, and its report; whether it
# passed. The run lasts as long as the machine prints (its writes go to the
# snapshot).
boot() {
	echo "booting qemuarm64 for the semantic-vs-web benchmark; log: $log"
	qemu_boot bench "$log" "" qemuarm64 nographic slirp snapshot bootparams="phone.bench=1"
	echo "qemu exited with $?"
	# The report is a console file (an older image's plain lines are read as
	# they are, their prefixes on them).
	python3 "$here"/qemu-console.py report "$log" PHONE-BENCH
	rc=$?
	[ -z "$qemu_cut" ] || { echo "PHONE-BENCH-FAIL: run: $qemu_cut"; rc=1; }
	return $rc
}

boot
