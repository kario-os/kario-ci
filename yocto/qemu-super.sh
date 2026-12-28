#!/bin/sh
# Run inside `kas-container shell`: dynamic partitions on QEMU
# (43-phone-partitions.md §7.2). The A/B disk's root pair moved into a
# super partition (qemu-super.py): its state and data partitions around a
# super partition whose metadata phone-lpmake.py writes, the slot image in
# both rootfs_a and rootfs_b. phone-initramfs gets the board's
# partitions.conf (super=super) from a small ramdisk before its own, maps
# both slots from the metadata (slot-super), and opens the slot the state
# partition chooses through dm-verity on its dm-linear device: slot a,
# then slot b. Each boot must say so and pass the first selftest case.
# The initramfs before slot-super found no root slot on this disk and
# stopped in a shell. A boot that gets stuck is cut off (qemu-boot.sh).
# SUPER_ONLY: the selftest's cases (a regular expression of their names);
# by default the first one, the standby screen after the boot animation.
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/super-test
log=/work/build/qemu-super.log
rm -rf "$w" && mkdir -p "$w"
: > "$log"
sysroot=tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
debugfs=$(command -v debugfs || ls $sysroot/sbin/debugfs)

# runqemu takes a disk image only by a name with ".rootfs." in it.
disk=$w/super.rootfs.wic
python3 "$here/qemu-super.py" disk "$disk" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.wic)" \
	"$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.verity)" > "$w/disk.txt" || exit 1
cat "$w/disk.txt" >> "$log"
python3 "$here/qemu-super.py" ramdisk "$w/ramdisk" "$(readlink -f $deploy/phone-initramfs-qemuarm64.cpio.gz)" >> "$log" || exit 1
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
kernel=$(readlink -f $deploy/Image-qemuarm64.bin)

only=5ee5be85e69cba
if [ -n "${SUPER_ONLY:-}" ]; then
	only=$(printf %s "$SUPER_ONLY" | od -An -tx1 | tr -d ' \n')
fi
failed=0

# boot <slot>: one boot of the disk with the state partition's boot state
# choosing <slot>, its console in $w/<slot>.log. The run lasts as long as
# the machine prints (its writes go to the snapshot); a cut-off is said as
# a failure, slot <slot> run (qemu-boot.sh).
boot() {
	# shellcheck disable=SC2046 # the state partition's first byte and size
	set -- "$1" $(sed -n 's/^state: partition [0-9]*, byte \([0-9]*\), \([0-9]*\) bytes$/\1 \2/p' "$w/disk.txt")
	dd if="$disk" of="$w/state.img" bs=1M iflag=skip_bytes,count_bytes skip="$2" count="$3" 2> /dev/null
	printf 'slot=%s\ngood=%s\ntries=0\n' "$1" "$1" > "$w/boot"
	"$debugfs" -w -R "rm boot" "$w/state.img" > /dev/null 2>&1
	"$debugfs" -w -R "write $w/boot boot" "$w/state.img" > /dev/null 2>&1
	dd if="$w/state.img" of="$disk" bs=1M oflag=seek_bytes seek="$2" conv=notrunc 2> /dev/null
	echo "=== slot $1: phone.selftest=1 ..." >> "$log"
	qemu_boot "slot $1" "$w/$1.log" "" "$conf" "$kernel" "$disk" nographic slirp snapshot "qemuparams=-initrd $w/ramdisk" \
		bootparams="phone.selftest=1 phone.selftest-only=$only"
	sed 's/\x1b\[[0-9;]*m//g' "$w/$1.log" | tr -d '\r' > "$w/$1.txt"
	cat "$w/$1.txt" >> "$log"
	python3 "$here/qemu-console.py" files "$w/$1.log" "$w/$1" | tee -a "$log"
	[ -z "$qemu_cut" ] || {
		echo "PHONE-SUPER: slot $1 run: FAIL ($qemu_cut)" | tee -a "$log"
		failed=1
	}
}

# selftest_result <slot>: the selftest's result line, from the results its
# console handed over (selftest-boot.sh, qemu-console.py), or why none.
selftest_result() {
	r=$(grep -a '^PHONE-SELFTEST-RESULT: ' "$w/$1/results.txt" 2> /dev/null | tail -n 1)
	echo "${r:-no PHONE-SELFTEST-RESULT in a results.txt its console handed over}"
}

# started <slot>: both slots mapped from super, the slot opened through
# dm-verity on its dm-linear device, and the selftest passed on it.
started() {
	t=$w/$1.txt
	mapped=$(grep -a -c 'phone-initramfs: super: rootfs_[ab], [0-9]* sectors of /dev/vda2 (dm-linear): ' "$t")
	how=$(grep -a -o "phone-initramfs: slot $1 (/dev/dm-[0-9]*, verified)" "$t" | head -n 1)
	r=$(selftest_result "$1")
	case $mapped/$how/$r in
	2/?*/"PHONE-SELFTEST-RESULT: PASS"*) line="PASS (${how#phone-initramfs: }; selftest passed)" ;;
	*)
		line="FAIL ($mapped slots mapped; ${how:-the slot did not open}; $r)"
		failed=1
		;;
	esac
	echo "PHONE-SUPER: slot $1: $line" | tee -a "$log"
}

boot a
started a
boot b
started b
grep -a -h -e 'phone-initramfs:' "$w/a.txt" | sed 's/^/  /' | tee -a "$log"
[ $failed = 0 ] && echo "PHONE-SUPER-RESULT: PASS" || echo "PHONE-SUPER-RESULT: FAIL"
rm -f "$disk"
exit $failed
