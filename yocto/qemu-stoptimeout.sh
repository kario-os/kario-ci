#!/bin/sh
# Run inside `kas-container shell`: how long a power-off takes on QEMU
# (11-platform-architecture.md §5, 28-battery.md §7). Two boots of the
# image with phone.gui=1, so the Shell runs under phone-display.service as
# on a phone, and phone.stoptimeout-test (phone-stoptimeout-test.service,
# stoptimeout-test.sh), which powers the machine off once the Shell is up:
# plain, every service as it is; stubborn, with a service beside them that
# ignores SIGTERM. systemd.log_target=kmsg puts PID 1's Stopping and
# Stopped lines in the kernel's log, so they reach the console with the
# kernel's time stamps (systemd.log_ratelimit_kmsg=0: else it drops all
# but 200 lines in 5 s, a power-off's first second): from the test's mark
# to "reboot: Power down" is the power-off, from a unit's Stopping to its
# Stopped its stop. Checks:
# the machine powered off; plain, no unit's stop timed out (nothing cut
# short by the stop timeouts); stubborn, the stubborn service's stop timed
# out and held the power-off for at most $stubborn_max s, no other unit's
# did; both power-offs within $poweroff_max s (systemd's own 90 s before
# SIGKILL fails the stubborn boot). A boot that gets stuck is cut off
# (qemu-boot.sh).
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/stoptimeout-test
log=/work/build/qemu-stoptimeout.log
rm -rf "$w" && mkdir -p "$w"
rootfs=$w/phone-image.rootfs.ext4
zstd -q -d -o "$rootfs" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" || exit 2
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
export QB_SLIRP_OPT="-netdev user,id=net0"
: > "$log"
stubborn=phone-stoptimeout-stubborn.service
stubborn_says=phone-stoptimeout-stubborn
stubborn_max=20
poweroff_max=60

failed=0
result() {
	echo "PHONE-STOPTIMEOUT: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}
# stops: of the console's text from the test's mark on, "<seconds>
# <description>" for each unit stopped (PID 1's Stopping and Stopped lines
# name units by their description), "timeout <unit>" for each whose stop
# timed out, and "total <seconds>" once the machine powered down. A
# kernel line can start after systemd's own status line on the same console
# line ("Stopping <description>..." with no newline yet).
stops() {
	awk '
	!match($0, /\[ *[0-9]+\.[0-9]+\] /) { next }
	{ t = substr($0, RSTART + 1, RLENGTH - 3) + 0; rest = substr($0, RSTART + RLENGTH) }
	!start { if (rest == "PHONE-STOPTIMEOUT-TEST: poweroff") start = t; next }
	rest ~ /^systemd\[1\]: Stopping / { k = substr(rest, 22); sub(/\.\.\.$/, "", k); began[k] = t; next }
	rest ~ /^systemd\[1\]: Stopped / { k = substr(rest, 21); sub(/\.$/, "", k); if (k in began) took[k] = t - began[k]; next }
	rest ~ /^systemd\[1\]: [^ ]+: .*timed out\. (Killing|Skipping)/ { u = substr(rest, 13); sub(/: .*/, "", u); out[u] = 1; next }
	rest ~ /^reboot: Power down/ { end = t }
	END {
		for (k in took) printf "%.1f %s\n", took[k], k
		for (u in out) print "timeout " u
		if (start && end) printf "total %.1f\n", end - start
	}'
}
within() { awk -v a="$1" -v b="$2" 'BEGIN { exit !(a <= b) }'; }

# boot <mode>: one boot, its console in $w/console-<mode>.log; sets code,
# took, clean, stopped, total and timeouts. The run lasts as long as the
# machine prints (its disk a snapshot, whose writes go to a temporary
# file); a cut-off is said as a failure, <mode> run (qemu-boot.sh).
boot() {
	c=$w/console-$1.log
	params="phone.gui=1 phone.stoptimeout-test=$1 systemd.log_target=kmsg systemd.log_ratelimit_kmsg=0 printk.devkmsg=on"
	echo "booting qemuarm64: $params; console: $c"
	start=$(date +%s)
	qemu_boot "$1" "$c" "" "$conf" "$rootfs" nographic slirp snapshot bootparams="$params"
	code=$?
	took=$(($(date +%s) - start))
	clean=$(python3 "$here"/qemu-console.py text "$c" 2> "$w/console-$1.wrong")
	stopped=$(echo "$clean" | stops)
	total=$(echo "$stopped" | sed -n 's/^total //p')
	timeouts=$(echo "$stopped" | sed -n 's/^timeout //p' | sort | tr '\n' ' ')
	{
		echo "== $1: qemu exited with $code after $took s"
		echo "$clean" | grep -a -e 'PHONE-STOPTIMEOUT-TEST' -e 'timed out' -e 'reboot: '
		echo "== $1: the power-off took ${total:-?} s; the slowest stops:"
		echo "$stopped" | grep -E '^[0-9.]+ ' | sort -g -r | head -n 10
	} >> "$log"
	[ -z "$qemu_cut" ] || result "$1 run" FAIL "$qemu_cut"
}

for mode in plain stubborn; do
	boot $mode
	[ ! -s "$w/console-$mode.wrong" ] || result "$mode console" FAIL "$(tr '\n' ';' < "$w/console-$mode.wrong")"
	if [ "$code" = 0 ] && echo "$clean" | grep -aq 'reboot: Power down'; then
		result "$mode poweroff" PASS "the machine powered off"
	else
		result "$mode poweroff" FAIL "qemu exited with $code after $took s"
	fi
	if [ -z "$total" ]; then
		result "$mode took" FAIL "no PHONE-STOPTIMEOUT-TEST: poweroff mark, or no power-down after it"
	elif within "$total" $poweroff_max; then
		result "$mode took" PASS "the power-off took $total s, at most $poweroff_max"
	else
		result "$mode took" FAIL "the power-off took $total s, more than $poweroff_max"
	fi
	case $mode in
	plain)
		if [ -z "$timeouts" ]; then
			result "$mode no-timeout" PASS "no unit's stop timed out"
		else
			result "$mode no-timeout" FAIL "timed out: $timeouts"
		fi
		;;
	stubborn)
		held=$(echo "$stopped" | awk -v d=$stubborn_says '$1 ~ /^[0-9.]+$/ && substr($0, index($0, " ") + 1) == d { print $1 }')
		if [ "$timeouts" = "$stubborn " ] && [ -n "$held" ] && within "$held" $stubborn_max; then
			result "$mode held" PASS "the stubborn service killed after its stop timed out, $held s after its stop began; no other unit's timed out"
		else
			result "$mode held" FAIL "the stubborn service's stop took ${held:-?} s (at most $stubborn_max); timed out: ${timeouts:-none}"
		fi
		;;
	esac
done
rm -f "$rootfs"
cat "$log"
exit $failed
