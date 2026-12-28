#!/bin/sh
# Run inside `kas-container shell`: the last restart's reason on QEMU
# (hal/lastboot, 17-app-sandbox.md §5.2). One QEMU, five boots of the image
# with phone.lastboot-test=1 (phone-lastboot-test.service): a kernel panic
# (sysrq c) after which the kernel restarts itself and QEMU keeps the RAM,
# as a phone's warm reset does; the boot after it must show the panic and
# keep its log; a clean reboot after that must show a normal restart, shut
# down to restart, and keep the panic no second time, then resets at once (sysrq b: no panic,
# the RAM kept); the boot after must read a reset of unknown cause, not a
# watchdog's, then leaves the hardware watchdog (QEMU's i6300esb) without
# a ping; the boot after that must read the watchdog's reset from its
# driver. The machine powers off at the end; a run that gets stuck is cut
# off (qemu-boot.sh).
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/lastboot-test
log=/work/build/qemu-lastboot.log
rm -rf "$w" && mkdir -p "$w"
rootfs=$w/phone-image.rootfs.ext4
zstd -q -d -o "$rootfs" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" || exit 2
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
export QB_SLIRP_OPT="-netdev user,id=net0"
: > "$log"

failed=0
result() {
	echo "PHONE-LASTBOOT: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

# boot: the one run of the five boots, its console in $w/console.log; sets
# code, took and clean. The run lasts as long as the machine prints (its
# disk a snapshot, whose writes go to a temporary file); a cut-off is said
# as a failure, run (qemu-boot.sh).
boot() {
	params="phone.lastboot-test=1 printk.devkmsg=on"
	echo "booting qemuarm64: $params; console: $w/console.log"
	start=$(date +%s)
	# runqemu gives an ext4 rootfs -no-reboot, which would end QEMU (and the
	# RAM ramoops is in) at the restart and at the watchdog's reset; its
	# qemuparams come after it, and the last reboot action wins.
	qemu_boot lastboot "$w/console.log" "" "$conf" "$rootfs" nographic slirp snapshot bootparams="$params" qemuparams="-action reboot=reset -device i6300esb"
	code=$?
	took=$(($(date +%s) - start))
	clean=$(python3 "$here"/qemu-console.py text "$w/console.log" 2> "$w/console.wrong")
	{
		echo "== qemu exited with $code after $took s"
		echo "$clean" | grep -a -e 'PHONE-LASTBOOT-TEST' -e 'phone-lastboot' -e 'Kernel panic' -e 'Rebooting in' -e 'reboot: ' -e 'ramoops: using' -e 'i6300ESB'
	} >> "$log"
	[ -z "$qemu_cut" ] || result run FAIL "$qemu_cut"
}

boot
[ ! -s "$w/console.wrong" ] || result console FAIL "$(tr '\n' ';' < "$w/console.wrong")"
if echo "$clean" | grep -aq 'Kernel panic - not syncing: sysrq triggered crash' && echo "$clean" | grep -aq 'Rebooting in 5 seconds'; then
	result panic PASS "the kernel panicked and restarted itself"
else
	result panic FAIL "no panic, or no restart after it (CONFIG_PANIC_TIMEOUT)"
fi
# sysrq b's own line reaches pstore's console but not the serial one
# before the reset (lastboot-test.sh finds it in the kept console): here
# the next boot starts right after the test's line, with no shutdown and
# no panic in between.
if echo "$clean" | awk '/PHONE-LASTBOOT-TEST: reset: sysrq b/ { r = 1; next } r && /reboot: |systemd-shutdown|Kernel panic|Rebooting in/ { exit } r && /Booting Linux/ { ok = 1; exit } END { exit !ok }'; then
	result reset PASS "the kernel reset at once (sysrq b): the next boot right after it"
else
	result reset FAIL "no sysrq b, or a shutdown or a panic after it"
fi
regions=$(echo "$clean" | grep -a -o 'ramoops: using 0x[0-9a-f]*@0x[0-9a-f]*' | sort -u)
if [ "$(echo "$clean" | grep -a -c 'ramoops: using 0x')" -ge 5 ] && [ "$(echo "$regions" | wc -l)" = 1 ]; then
	result region PASS "the same region in the five boots: $regions"
else
	result region FAIL "$(echo "$regions" | tr '\n' ';')"
fi
v=$(echo "$clean" | grep -a -o 'PHONE-LASTBOOT-TEST-RESULT: [A-Z]*' | tail -n 1)
if [ "$v" = "PHONE-LASTBOOT-TEST-RESULT: PASS" ] && echo "$clean" | grep -aq 'PHONE-LASTBOOT-TEST: boot 5'; then
	result boots PASS "the panic shown and kept after the restart, kept once after a clean reboot, which reads as shut down to restart; the reset and the watchdog's reset told apart"
else
	result boots FAIL "${v:-no result}: $(echo "$clean" | grep -a -o 'PHONE-LASTBOOT-TEST: [^:]*: FAIL.*' | tr '\n' ';')"
fi
if [ "$code" = 0 ] && echo "$clean" | grep -aq 'reboot: Power down'; then
	result poweroff PASS "the machine powered off at the end"
else
	result poweroff FAIL "qemu exited with $code after $took s"
fi
rm -f "$rootfs"
cat "$log"
exit $failed
