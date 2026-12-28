#!/bin/sh
# Run inside `kas-container shell`: a new phone's setup wizard on QEMU
# (19-core-apps.md §1.7) in both ways the OnePlus 6T's images take the
# coprocessors' firmware (39-oneplus-6t.md §10): "closedfw", the image's
# own (yocto/kas/fajita-closedfw.yml: no firmware.conf in the ramdisk, the
# phone's partitions left alone), and "parts", the phone's own partitions
# linked before switch_root (the default since 2026-12-19, as
# qemu-fwparts.sh checks it). Report 019-power §1.2 had the closedfw
# image's wizard at its language step. One disk for both: the userdata
# layout with qemu-fwparts.sh's fakes of the modem, bluetooth and vendor
# partitions, slot b started; the image's root file system with the 6T's
# /init link and fstab, and a profile layer turning the wizard on, as the
# products' layers do (the emulator's SKU turns it off for the GUI run).
# The 6T's ramdisk without firmware.conf, then with it. Each boot is
# phone.gui=1 on a snapshot, a new data partition, its screen kept lit
# (PHONE_SCREEN_OFF); qemu-setupwizard.py walks the language step (OK on
# Automatic, another language, a tap on the middle and on the right soft
# key), each way to the next step and Back, and quits the emulator. The
# closedfw boot's initramfs must say nothing of firmware, the parts
# boot's must link the fakes. A run that gets stuck is cut off
# (qemu-boot.sh).
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/setupwizard-test
log=/work/build/qemu-setupwizard.log
rm -rf "$w" && mkdir -p "$w"
: > "$log"
sysroot=tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
debugfs=$(command -v debugfs || ls $sysroot/sbin/debugfs)
mke2fs=$(command -v mke2fs || ls $sysroot/sbin/mke2fs)
zstd=$(command -v zstd || ls $sysroot/usr/bin/zstd)
export QB_SLIRP_OPT="-netdev user,id=net0"
failed=0

# result <name> <PASS|FAIL> <what>
result() {
	echo "PHONE-SETUPWIZARD: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

"$zstd" -q -d -f "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" -o "$w/rootfs.ext4" || exit 1
"$debugfs" -R "dump /etc/fstab $w/fstab" "$w/rootfs.ext4" 2> /dev/null
echo "/dev/root / auto defaults,x-systemd.growfs 1 1" >> "$w/fstab"
layer=90-setupwizard-test.json
echo '{"setup": true}' > "$w/$layer"
printf '%s\n' 'rm /etc/fstab' "write $w/fstab /etc/fstab" 'sif /etc/fstab uid 0' 'sif /etc/fstab gid 0' \
	'sif /etc/fstab mode 0100644' 'symlink /init /sbin/init' 'cd /usr/share/phone/profile.d' "write $w/$layer $layer" \
	"sif $layer uid 0" "sif $layer gid 0" "sif $layer mode 0100644" > "$w/debugfs.cmds"
"$debugfs" -w -f "$w/debugfs.cmds" "$w/rootfs.ext4" > /dev/null 2>&1 || exit 1
if [ "$("$debugfs" -R "cat /usr/share/phone/profile.d/$layer" "$w/rootfs.ext4" 2> /dev/null)" != '{"setup": true}' ]; then
	echo "the profile layer did not go into the root file system" | tee -a "$log"
	exit 1
fi
python3 "$here/qemu-userdata.py" fwparts "$w" "$mke2fs" >> "$log" || exit 1
disk=$w/disk.rootfs.wic
python3 "$here/qemu-userdata.py" fwdisk "$disk" "$w/rootfs.ext4" 256 "$w" > "$w/disk.txt" || exit 1
cat "$w/disk.txt" >> "$log"
system_a=$(sed -n 's/^system_a: .*, partuuid //p' "$w/disk.txt")
rm -f "$w/rootfs.ext4"
initramfs=$(readlink -f $deploy/phone-initramfs-qemuarm64.cpio.gz)
python3 "$here/qemu-userdata.py" ramdisk "$w/closedfw.ramdisk" "$initramfs" >> "$log" || exit 1
python3 "$here/qemu-userdata.py" fwramdisk "$w/parts.ramdisk" "$initramfs" >> "$log" || exit 1
conf=$w/disk.rootfs.qemuboot.conf
python3 "$here/qemu-userdata.py" conf "$conf" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)" || exit 1
kernel=$(readlink -f $deploy/Image-qemuarm64.bin)
# What the 6T's ABL appends (qemu-fwparts.sh), slot b started.
abl="androidboot.verifiedbootstate=orange androidboot.keymaster=1 root=PARTUUID=$system_a androidboot.bootdevice=1d84000.ufshc androidboot.serialno=0123456789abcdef androidboot.mode=normal androidboot.platform_name=SDM845 androidboot.slot_suffix=_b"
params="phone.gui=1 phone.gui-console systemd.setenv=PHONE_SCREEN_OFF=1800"

# boot <name>: the disk on a snapshot with <name>'s ramdisk, driven by
# qemu-setupwizard.py until it quits the emulator (ended if it is still
# there 120 s after); its console in $w/<name>.txt.
boot() {
	name=$1
	echo "=== $name: root=PARTLABEL=userdata $params $abl" >> "$log"
	qemu_start "$name" "$w/$name.log" "" "$conf" "$kernel" "$disk" nographic slirp snapshot \
		"qemuparams=-initrd $w/$name.ramdisk -monitor unix:$w/$name.mon,server,nowait -qmp unix:$w/$name.qmp,server,nowait" \
		bootparams="root=PARTLABEL=userdata $params $abl"
	# shellcheck disable=SC2154 # set by qemu_start (qemu-boot.sh)
	q=$qemu_pid
	python3 "$here/qemu-setupwizard.py" "$name" "$w/$name.log" "$w/$name.mon" "$w/$name.qmp" "$w/$name-shots" > "$w/$name.drive" 2>&1
	[ $? = 0 ] || failed=1
	tee -a "$log" < "$w/$name.drive"
	grep -q '^PHONE-SETUPWIZARD: ' "$w/$name.drive" || result "$name" FAIL "the drive said nothing: $(tail -n 1 "$w/$name.drive")"
	n=0
	while kill -0 $q 2> /dev/null && [ $n -lt 120 ]; do
		sleep 1
		n=$((n + 1))
	done
	kill $q 2> /dev/null
	qemu_end
	[ -z "$qemu_cut" ] || result "$name-run" FAIL "$qemu_cut"
	sed 's/\x1b\[[0-9;]*m//g' "$w/$name.log" | tr -d '\r' > "$w/$name.txt"
}

boot closedfw
if grep -aq 'phone-initramfs: firmware:' "$w/closedfw.txt"; then
	result closedfw-firmware FAIL "$(grep -a 'phone-initramfs: firmware:' "$w/closedfw.txt" | head -n 3 | tr '\n' ' ')"
else
	result closedfw-firmware PASS "no firmware.conf: the initramfs left the phone's partitions alone"
fi
boot parts
if grep -aq 'phone-initramfs: firmware: 22 linked; the kernel looks in /run/phone-firmware/lib first' "$w/parts.txt"; then
	result parts-firmware PASS "slot b's fakes linked before switch_root"
else
	result parts-firmware FAIL "$(grep -a 'phone-initramfs: firmware:' "$w/parts.txt" | head -n 6 | tr '\n' ' ')"
fi
grep -a -h 'phone-initramfs: firmware:' "$w/parts.txt" | sed 's/^/  /' | tee -a "$log"
exit $failed
