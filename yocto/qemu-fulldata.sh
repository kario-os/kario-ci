#!/bin/sh
# Run inside `kas-container shell`: the data partition really full on QEMU
# (19-core-apps.md §1.6), on a copy of the A/B disk image kept across its
# two boots, each one step of phone-ota's fulldata-test
# (phone.fulldata-test=<step>). fill: one file in the calculator's data
# directory written as the calculator, in its sandbox, until the kernel
# refuses it, then by root until root is refused too; a Shell on the full
# partition; the services that keep their state there restarted and a new
# Shell; then the power cut, after which e2fsck here tells on copies what
# the initramfs's check will find. free: the initramfs checks the data and
# the state partitions before it mounts them and finds nothing to repair;
# still full, of three long messages the last at least is held; the file
# removed from the Shell, the storage notice, the messages and the camera
# come back without a restart; a clean power-off, after which e2fsck -fn
# here finds the partition clean.
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/fulldata-test
log=/work/build/qemu-fulldata.log
rm -rf "$w" && mkdir -p "$w"
# runqemu takes a disk image only by a name with ".rootfs." in it.
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
disk=$w/fulldata-disk.rootfs.wic
cp "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.wic)" "$disk" || exit 2
export QB_SLIRP_OPT="-netdev user,id=net0"
sysroot=tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
# The build's e2fsprogs first: the image's version.
e2fsck=$(ls $sysroot/sbin/e2fsck 2> /dev/null || command -v e2fsck)
: > "$log"

failed=0
result() {
	echo "PHONE-FULLDATA-TEST: $1: $2 ($3)" >> "$log"
	[ "$2" = PASS ] || failed=1
}

# boot <step>: one boot with phone.fulldata-test=<step>; its console in
# $w/<step>.log, the text the host reads of it (qemu-console.py) in
# $w/<step>.txt, what could not be mended in $w/<step>.wrong. The run
# lasts as long as the machine works; a cut-off is said as a failure,
# <step>-run (qemu-boot.sh).
boot() {
	echo "booting qemuarm64: phone.fulldata-test=$1; console: $w/$1.log"
	start=$(date +%s)
	qemu_boot "$1" "$w/$1.log" "$disk" "$conf" "$disk" nographic slirp bootparams="phone.fulldata-test=$1"
	code=$?
	took=$(($(date +%s) - start))
	python3 "$here"/qemu-console.py text "$w/$1.log" > "$w/$1.txt" 2> "$w/$1.wrong"
	{
		echo "== $1: qemu exited with $code after $took s"
		grep -a -e 'PHONE-FULLDATA' -e 'phone-initramfs: ' -e 'reboot: ' "$w/$1.txt"
	} >> "$log"
	[ -z "$qemu_cut" ] || result "$1-run" FAIL "$qemu_cut"
}

# part <name>: "<first byte> <size in bytes>" of a GPT partition of the
# disk (qemu-ota.sh's).
part() {
	python3 - "$disk" "$1" <<'EOF'
import struct, sys
with open(sys.argv[1], "rb") as d:
    d.seek(512)
    start, count, size = struct.unpack_from("<QII", d.read(92), 72)
    d.seek(start * 512)
    for _ in range(count):
        e = d.read(size)
        if e[56:128].decode("utf-16-le").rstrip("\0") == sys.argv[2]:
            first, last = struct.unpack_from("<QQ", e, 32)
            print(first * 512, (last - first + 1) * 512)
            break
EOF
}
# extract <name> <file>: that partition of the disk copied into <file>.
extract() {
	# shellcheck disable=SC2046 # the first byte and the size
	set -- $(part "$1") "$2"
	[ $# = 3 ] && dd if="$disk" of="$3" bs=1M iflag=skip_bytes,count_bytes skip="$1" count="$2" 2> /dev/null
}

boot fill
# What e2fsck finds after the cut, on copies, the disk left as the cut
# left it: the superblock, e2fsck -f -p's own exit code (slot-abl's check
# does not count the superblock's free counts as fixes: fsck_pass), and
# what e2fsck -f -y fixes, each fix said (a preen makes some unsaid).
for p in data state; do
	if extract "$p" "$w/$p.cut"; then
		cp "$w/$p.cut" "$w/$p.cut-y"
		"${e2fsck%/*}/dumpe2fs" -h "$w/$p.cut" > "$w/$p.cut-sb.txt" 2>&1
		"$e2fsck" -f -p "$w/$p.cut" > "$w/$p.cut-p.txt" 2>&1
		rp=$?
		"$e2fsck" -f -y "$w/$p.cut-y" > "$w/$p.cut-y.txt" 2>&1
		ry=$?
		{
			echo "== $p after the cut, on copies: e2fsck -f -p's own exit code $rp, e2fsck -f -y's $ry ($("$e2fsck" -V 2>&1 | head -n 1))"
			grep -a -e 'features:' -e 'state:' -e 'Block size:' -e 'Reserved block count:' "$w/$p.cut-sb.txt" | sed 's/^/  /'
			sed 's/^/  -p: /' "$w/$p.cut-p.txt"
			sed 's/^/  -y: /' "$w/$p.cut-y.txt"
		} >> "$log"
	fi
	rm -f "$w/$p.cut" "$w/$p.cut-y"
done
boot free

for s in fill free; do
	[ ! -s "$w/$s.wrong" ] || result "console of $s" FAIL "$(tr '\n' ';' < "$w/$s.wrong")"
done
said=$(cat "$w/fill.txt" "$w/free.txt" | grep -a 'PHONE-FULLDATA: ')
wrong=$(echo "$said" | grep -a ': FAIL' | tr '\n' ';')
if [ -z "$wrong" ]; then
	result failures PASS "no check failed"
else
	result failures FAIL "$wrong"
fi
# Each of fulldata-test's checks, passed once: fill's, then free's.
for name in apps app-full root-full shell-full shell-again restarted still-full no-repair services shell-free held kept room; do
	n=$(echo "$said" | grep -a -c "PHONE-FULLDATA: $name: PASS")
	if [ "$n" = 1 ]; then
		result "$name" PASS "$(echo "$said" | grep -a -m1 "PHONE-FULLDATA: $name: PASS" | sed 's/^.*: PASS (//; s/)$//')"
	else
		result "$name" FAIL "passed $n times of 1"
	fi
done
# The power cut left the data and the state partitions as a battery pulled
# out does (their journals to replay), and the initramfs checked each
# before its mount (slot-abl's data_check): nothing to repair, so nothing
# recorded.
fsck=$(grep -a -e 'phone-initramfs: state: ' -e 'phone-initramfs: data: ' "$w/free.txt" | sed 's/^.*phone-initramfs: //' | tr '\n' ';')
if echo "$said" | grep -aq 'PHONE-FULLDATA: power cut' &&
	grep -aq 'phone-initramfs: data: not unmounted cleanly' "$w/free.txt" &&
	grep -aq 'phone-initramfs: data: checked, nothing to repair' "$w/free.txt" &&
	grep -aq 'phone-initramfs: state: checked, nothing to repair' "$w/free.txt" &&
	! grep -aq -e 'phone-initramfs: [a-z]*: checked and repaired' -e 'phone-initramfs: [a-z]*: not repaired' "$w/free.txt"; then
	result data-check PASS "after the power cut on the full partition: $fsck"
else
	result data-check FAIL "the power cut $(echo "$said" | grep -aq 'PHONE-FULLDATA: power cut' && echo said || echo 'never said'); the initramfs: ${fsck:-nothing about the data and the state partitions}"
fi
if grep -aq 'reboot: Power down' "$w/fill.txt" && grep -aq 'reboot: Power down' "$w/free.txt"; then
	result poweroff PASS "both boots powered off: the cut, then systemctl poweroff"
else
	result poweroff FAIL "a boot did not power off"
fi
# After the clean power-off the partition needs no check: e2fsck -fn reads
# it whole and changes nothing.
if extract data "$w/data.img" && "$e2fsck" -fn "$w/data.img" > "$w/data.fsck" 2>&1; then
	result e2fsck PASS "the data partition clean after the test: $(tail -n 1 "$w/data.fsck")"
else
	result e2fsck FAIL "e2fsck -fn of the data partition: $(tail -n 3 "$w/data.fsck" 2> /dev/null | tr '\n' ' ')"
fi
rm -f "$disk" "$w/data.img"
if [ "$failed" = 0 ]; then
	echo "PHONE-FULLDATA-RESULT: PASS" >> "$log"
else
	echo "PHONE-FULLDATA-RESULT: FAIL" >> "$log"
fi
cat "$log"
exit $failed
