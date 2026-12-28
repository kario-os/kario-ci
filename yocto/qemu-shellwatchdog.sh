#!/bin/sh
# Run inside `kas-container shell`: the Shell's watchdog on QEMU
# (17-app-sandbox.md §5.2). One boot of the image with phone.gui=1, so
# phone-display.service runs the Shell as on a phone, and
# phone.shellwatchdog-test=1 (phone-shellwatchdog-test.service): the Shell
# stopped by SIGSTOP must be ended by systemd's watchdog (WatchdogSec) and
# restarted, ExecStopPost's phone-lastboot shell-stopped must keep the stop
# ($SERVICE_RESULT=watchdog, this boot), the new Shell must show its notice
# once, and a clean restart after it must keep and show nothing
# (shellwatchdog-test.sh). PHONE_SCREEN_OFF keeps the screen on through
# the run: the notice waits for a lit screen, and the emulator's Shell
# takes long enough to start again that the usual 30 s could pass first.
# The machine powers off at the end; a run that gets stuck is cut off
# (qemu-boot.sh).
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/shellwatchdog-test
log=/work/build/qemu-shellwatchdog.log
rm -rf "$w" && mkdir -p "$w"
rootfs=$w/phone-image.rootfs.ext4
zstd -q -d -o "$rootfs" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" || exit 2
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
export QB_SLIRP_OPT="-netdev user,id=net0"
: > "$log"

failed=0
result() {
	echo "PHONE-SHELLWATCHDOG: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

# boot: the one boot, its console in $w/console.log; sets code, took and
# clean. The run lasts as long as the machine prints (its disk a snapshot,
# whose writes go to a temporary file); a cut-off is said as a failure,
# run (qemu-boot.sh).
boot() {
	params="phone.gui=1 phone.shellwatchdog-test=1 systemd.setenv=PHONE_SCREEN_OFF=1800"
	echo "booting qemuarm64: $params; console: $w/console.log"
	start=$(date +%s)
	qemu_boot shellwatchdog "$w/console.log" "" "$conf" "$rootfs" nographic slirp snapshot bootparams="$params"
	code=$?
	took=$(($(date +%s) - start))
	clean=$(python3 "$here"/qemu-console.py text "$w/console.log" 2> "$w/console.wrong")
	{
		echo "== qemu exited with $code after $took s"
		echo "$clean" | grep -a -e 'PHONE-SHELLWATCHDOG-TEST' -e 'reboot: '
	} >> "$log"
	[ -z "$qemu_cut" ] || result run FAIL "$qemu_cut"
}

boot
[ ! -s "$w/console.wrong" ] || result console FAIL "$(tr '\n' ';' < "$w/console.wrong")"
v=$(echo "$clean" | grep -a -o 'PHONE-SHELLWATCHDOG-TEST-RESULT: [A-Z]*' | tail -n 1)
if [ "$v" = "PHONE-SHELLWATCHDOG-TEST-RESULT: PASS" ]; then
	result watchdog PASS "ended by systemd's watchdog and restarted, the stop kept by ExecStopPost, told once, a clean restart keeps and tells nothing"
else
	result watchdog FAIL "${v:-no result}: $(echo "$clean" | grep -a -o 'PHONE-SHELLWATCHDOG-TEST: [^:]*: FAIL.*' | tr '\n' ';')"
fi
if [ "$code" = 0 ] && echo "$clean" | grep -aq 'reboot: Power down'; then
	result poweroff PASS "the machine powered off at the end"
else
	result poweroff FAIL "qemu exited with $code after $took s"
fi
rm -f "$rootfs"
cat "$log"
exit $failed
