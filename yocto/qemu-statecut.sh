#!/bin/sh
# Run inside `kas-container shell`: power cuts in the middle of state
# writes on QEMU (11-platform-architecture.md §17, 47-6t-checklist-part1.md §14.41).
# One QEMU, a boot for each of phone-statecut's cuts (statecut-test.sh with
# phone.statecut-test=1): each boot checks what the cut before left, read
# as the phone's readers read it, then cuts the power (sysrq b, nothing
# synced) at the next point of package statefile's writes: a file's data
# written, before its temporary file is synced; a file renamed, before its
# directory is synced; a file renamed, before its copy is synced; three
# files written in place the old way; three times at a random moment among
# rounds of writes. The machine powers off after the last check; a run
# that gets stuck is cut off (qemu-boot.sh).
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/statecut-test
log=/work/build/qemu-statecut.log
rm -rf "$w" && mkdir -p "$w"
rootfs=$w/phone-image.rootfs.ext4
zstd -q -d -o "$rootfs" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" || exit 2
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
export QB_SLIRP_OPT="-netdev user,id=net0"
: > "$log"

failed=0
result() {
	echo "PHONE-STATECUT-TEST: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

# boot: the one run of all the cuts' boots, its console in
# $w/console.log; sets code, took and clean. The run lasts as long as the
# machine prints (its writes go to the snapshot); a cut-off is said as a
# failure, run (qemu-boot.sh).
boot() {
	params="phone.statecut-test=1"
	echo "booting qemuarm64: $params; console: $w/console.log"
	start=$(date +%s)
	# runqemu gives an ext4 rootfs -no-reboot, which would end QEMU at the
	# cut's reset; its qemuparams come after it, and the last reboot action
	# wins. snapshot: the disk's writes go to a file QEMU keeps across the
	# resets and drops when it ends.
	qemu_boot statecut "$w/console.log" "" "$conf" "$rootfs" nographic slirp snapshot bootparams="$params" qemuparams="-action reboot=reset"
	code=$?
	took=$(($(date +%s) - start))
	clean=$(python3 "$here"/qemu-console.py text "$w/console.log" 2> "$w/console.wrong")
	{
		echo "== qemu exited with $code after $took s"
		echo "$clean" | grep -a -e 'PHONE-STATECUT' -e 'EXT4-fs (vda)' -e 'reboot: '
	} >> "$log"
	[ -z "$qemu_cut" ] || result run FAIL "$qemu_cut"
}

boot
[ ! -s "$w/console.wrong" ] || result console FAIL "$(tr '\n' ';' < "$w/console.wrong")"
said=$(echo "$clean" | grep -a 'PHONE-STATECUT: ' | grep -a -v 'PHONE-STATECUT: journal: ')
wrong=$(echo "$said" | grep -a -e ': FAIL' | tr '\n' ';')
if [ -z "$wrong" ]; then
	result failures PASS "no check failed"
else
	result failures FAIL "$wrong"
fi
for want in data:1 renamed:1 copy:1 torn:1 stream:3; do
	point=${want%:*} cuts=${want#*:}
	n=$(echo "$said" | grep -a -c "PHONE-STATECUT: cut [0-9]* ($point): PASS")
	if [ "$n" = "$cuts" ]; then
		result "$point" PASS "$n cut(s), each checked at the boot after it"
	else
		result "$point" FAIL "$n of $cuts cut(s) checked and passed"
	fi
done
# Each cut lost the page cache: the control file written right before it
# and never synced did not come back whole (a check fails otherwise).
lost=$(echo "$said" | grep -a -c 'unsynced.txt: .*lost with the page cache')
boots=$(echo "$said" | grep -a -c 'PHONE-STATECUT: boot: ')
if [ "$boots" = 8 ] && [ "$lost" = 7 ] && echo "$said" | grep -aq 'PHONE-STATECUT: done: 7 cuts'; then
	result boots PASS "8 boots, 7 cuts, the page cache lost at each"
else
	result boots FAIL "$boots boots of 8, the page cache lost at $lost cuts of 7"
fi
if [ "$code" = 0 ] && echo "$clean" | grep -aq 'reboot: Power down'; then
	result poweroff PASS "the machine powered off at the end, after $took s"
else
	result poweroff FAIL "qemu exited with $code after $took s"
fi
echo "$clean" | grep -a 'PHONE-STATECUT: journal: ' | sort | uniq -c | sed 's/^/what the services read: /' >> "$log"
rm -f "$rootfs"
cat "$log"
exit $failed
