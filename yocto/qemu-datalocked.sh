#!/bin/sh
# Run inside `kas-container shell`, on a build with yocto/kas/crypt-qemu.yml:
# the data locked screen on QEMU (43-phone-partitions.md §11.6). One copy of
# the image's root file system (the selftest's boot keeps /var/lib there,
# encrypted directories and all) kept across five boots with phone.gui=1,
# a USB keyboard and a sound card; qemu-datalocked.py logs in on each
# console and works the screen through QMP. Each boot ends with the guest
# (-no-reboot):
#   shell   the Shell runs, the screen does not; shell/ swapped for a plain
#           directory holding settings.json (the language, the Shell's
#           call volumes), the encrypted one kept beside it
#   locked  phone-datakeys holds the Shell back and says why, the data
#           locked screen up instead and phone-telephonyd with it;
#           phone-hal-audio's socket awaited; the screen dumped
#           (datalocked-test/locked/*.ppm); 112 dialled from it on
#           telephonyd's simulated modem, its far end made to ring a
#           while: the saved call volume on the fake audio HAL, and
#           phone-audiod restarted, the ringback playing again on its new
#           run; once answered the ringback stopped and the far end's
#           voice playing, Speaker on at the saved volume, muted and
#           unmuted, the volume keys on the call's volume (not media's), a
#           keypad tone sent, hung up with the end key and no call tone
#           left; shell/ swapped back
#   back    the Shell runs again, the screen does not; its screen lit and
#           dumped; a drop-in makes phone-datakeys.service fail
#   failed  phone-datakeys failed, no held directory, the Shell not
#           started, no key for telephonyd's telephony/; the screen up
#           saying so (datalocked-test/failed/*.ppm), phone-telephonyd
#           with it; 112 dialled from it, its ringback and voice, and hung
#           up; the drop-in removed
#   restored  the Shell runs, the screen does not
# The selftest's boots cannot do this: its reboot is a restart in place,
# and its cases run under the Shell, which this boot holds back. A boot
# that gets stuck is cut off (qemu-boot.sh).
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/datalocked-test
log=/work/build/qemu-datalocked.log
rm -rf "$w" && mkdir -p "$w"
: > "$log"
sysroot=tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
zstd=$(command -v zstd || ls $sysroot/usr/bin/zstd)
# runqemu takes a disk image only by a name with ".rootfs." in it.
rootfs=$w/phone-image.rootfs.ext4
"$zstd" -q -d -f -o "$rootfs" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" || exit 2
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
export QB_SLIRP_OPT="-netdev user,id=net0"
failed=0

# boot <name>: one boot of the kept root file system to its end, its
# console in $w/<name>/console.log, fed from a FIFO qemu-datalocked.py
# types into; what it found in the log. The run lasts as long as the
# machine works; a cut-off is said as a failure, <name>-run (qemu-boot.sh).
boot() {
	d=$w/$1
	mkdir -p "$d"
	in=$d/console.in
	mkfifo "$in"
	exec 3<> "$in"
	echo "=== boot $1" >> "$log"
	qemu_start -i "$in" "$1" "$d/console.log" "$rootfs" "$conf" "$rootfs" nographic slirp bootparams="phone.gui=1 printk.devkmsg=on" \
		qemuparams="-no-reboot -qmp unix:$d/qmp.sock,server,nowait -device qemu-xhci,id=xhci -device usb-kbd,bus=xhci.0,id=kbd -audiodev none,id=snd0 -device virtio-sound-pci,audiodev=snd0"
	# shellcheck disable=SC2154 # set by qemu_start (qemu-boot.sh)
	qemu=$qemu_pid
	python3 "$here"/qemu-datalocked.py "$d/console.log" "$in" "$d/qmp.sock" "$qemu" "$d" "$1" > "$d/steps.log" 2>&1
	steps=$?
	n=0
	while kill -0 $qemu 2> /dev/null && [ $n -lt 300 ]; do
		sleep 1
		n=$((n + 1))
	done
	kill $qemu 2> /dev/null
	qemu_end
	exec 3>&-
	rm -f "$in"
	tee -a "$log" < "$d/steps.log"
	sed 's/\x1b\[[0-9;]*m//g' "$d/console.log" | tr -d '\r' | grep -a -e 'phone-charger' -e 'phone-datakeys' -e 'phone-datalocked' >> "$log"
	[ $steps = 0 ] || failed=1
	[ -z "$qemu_cut" ] || {
		echo "PHONE-DATALOCKED: $1-run: FAIL ($qemu_cut)" | tee -a "$log"
		failed=1
	}
}

boot shell
if grep -q '^PHONE-DATALOCKED: swap: PASS' "$w/shell/steps.log"; then
	boot locked
	boot back
else
	echo "PHONE-DATALOCKED: locked: FAIL (not booted: shell/ was not swapped)" | tee -a "$log"
	failed=1
fi
if grep -q '^PHONE-DATALOCKED: break: PASS' "$w/back/steps.log" 2> /dev/null; then
	boot failed
	if grep -q '^PHONE-DATALOCKED: restore: PASS' "$w/failed/steps.log"; then
		boot restored
	else
		echo "PHONE-DATALOCKED: restored: FAIL (not booted: phone-datakeys.service's drop-in was not removed)" | tee -a "$log"
		failed=1
	fi
else
	echo "PHONE-DATALOCKED: failed: FAIL (not booted: phone-datakeys.service was not made to fail)" | tee -a "$log"
	failed=1
fi
rm -f "$rootfs"
if [ $failed = 0 ]; then
	echo "PHONE-DATALOCKED-TEST-RESULT: PASS" | tee -a "$log"
else
	echo "PHONE-DATALOCKED-TEST-RESULT: FAIL" | tee -a "$log"
fi
exit $failed
