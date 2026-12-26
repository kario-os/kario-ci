#!/bin/sh
# Run inside `kas-container shell`: the OnePlus 6T's coprocessor firmware
# read from its own partitions at boot on QEMU (39-oneplus-6t.md §10). An
# image built without firmware-oneplus-sdm845 links what OxygenOS keeps in
# the started slot's modem, bluetooth and vendor partitions (fw-parts). The
# userdata layout's disk (qemu-userdata.py, as qemu-userdata.sh makes it)
# with fakes of those partitions in both slots, each file saying whose it
# is: the modem's and bluetooth's vfat with upper-case short names, as
# OxygenOS writes them, the vendor's ext4 (the amplifier's settings in its
# etc/firmware/, as report 019 found them); the 6T's ramdisk with its
# firmware.conf (tools/sku.py); the command line the 6T's bootloader
# appends, with the slot suffix _b. Before switch_root the initramfs must
# mount slot b's read-only and link their files where the kernel looks
# first (firmware_class.path); logged in over SSH, the started system must
# find them there under the names the kernel and rmtfs/tqftpserv ask for,
# and once it has powered off the partitions must be as they were, byte for
# byte. Not here: a driver asking the kernel for one (QEMU's machine has no
# coprocessors), which the phone's checklist does (45-6t-checklist.md
# §14.135).
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/fwparts-test
log=/work/build/qemu-fwparts.log
rm -rf "$w" && mkdir -p "$w"
: > "$log"
sysroot=tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
debugfs=$(command -v debugfs || ls $sysroot/sbin/debugfs)
mke2fs=$(command -v mke2fs || ls $sysroot/sbin/mke2fs)
zstd=$(command -v zstd || ls $sysroot/usr/bin/zstd)
failed=0

# result <name> <PASS|FAIL> <what>
result() {
	echo "PHONE-FWPARTS: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

"$zstd" -q -d -f "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" -o "$w/rootfs.ext4" || exit 1
# The 6T's image has these (base-files' bbappend, PHONE_ROOT_FSTAB), the
# emulator's not.
"$debugfs" -R "dump /etc/fstab $w/fstab" "$w/rootfs.ext4" 2> /dev/null
echo "/dev/root / auto defaults,x-systemd.growfs 1 1" >> "$w/fstab"
printf 'rm /etc/fstab\nwrite %s /etc/fstab\nsif /etc/fstab uid 0\nsif /etc/fstab gid 0\nsif /etc/fstab mode 0100644\nsymlink /init /sbin/init\n' \
	"$w/fstab" > "$w/debugfs.cmds"
"$debugfs" -w -f "$w/debugfs.cmds" "$w/rootfs.ext4" > /dev/null 2>&1 || exit 1
python3 "$here/qemu-userdata.py" fwparts "$w" "$mke2fs" >> "$log" || exit 1
disk=$w/disk.rootfs.wic
python3 "$here/qemu-userdata.py" fwdisk "$disk" "$w/rootfs.ext4" 256 "$w" > "$w/disk.txt" || exit 1
cat "$w/disk.txt" >> "$log"
system_a=$(sed -n 's/^system_a: .*, partuuid //p' "$w/disk.txt")
rm -f "$w/rootfs.ext4"
python3 "$here/qemu-userdata.py" fwramdisk "$w/ramdisk" "$(readlink -f $deploy/phone-initramfs-qemuarm64.cpio.gz)" >> "$log" || exit 1
conf=$w/disk.rootfs.qemuboot.conf
python3 "$here/qemu-userdata.py" conf "$conf" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)" || exit 1
kernel=$(readlink -f $deploy/Image-qemuarm64.bin)
# What the 6T's ABL appends (qemu-userdata.sh), slot b started.
abl="androidboot.verifiedbootstate=orange androidboot.keymaster=1 root=PARTUUID=$system_a androidboot.bootdevice=1d84000.ufshc androidboot.serialno=0123456789abcdef androidboot.mode=normal androidboot.platform_name=SDM845 androidboot.slot_suffix=_b"

# What the started system must have in /run/phone-firmware/lib: each link,
# its target and the first line of the file there (a directory's names).
P=/run/phone-firmware/parts F=./qcom/sdm845/OnePlus/enchilada
{
	for f in a630_zap.mdt a630_zap.b00 a630_zap.b01 ipa_fws.mdt ipa_fws.b00 venus.mdt venus.b00; do
		echo "$F/$f -> $P/vendor_b/firmware/$f: vendor_b firmware/$f"
	done
	for f in a630_zap ipa_fws venus; do
		echo "$F/$f.mbn -> $P/vendor_b/firmware/$f.mdt: vendor_b firmware/$f.mdt"
	done
	for f in modem.mdt modem.b00 modem.b01 mba.mbn adsp.mdt adsp.b00 cdsp.mdt cdsp.b00 wlanmdsp.mbn; do
		echo "$F/$f -> $P/modem_b/image/$f: modem_b image/$f"
	done
	for f in modem adsp cdsp; do
		echo "$F/$f.mbn -> $P/modem_b/image/$f.mdt: modem_b image/$f.mdt"
	done
	echo "$F/modem_pr -> $P/modem_b/image/modem_pr: mcfg.txt"
	for d in qca/OnePlus/enchilada qca; do
		for f in crbtfw21.tlv crnv21.bin; do
			echo "./$d/$f -> $P/bluetooth_b/image/$f: bluetooth_b image/$f"
		done
	done
	echo "./tfa98xx.cnt -> $P/vendor_b/etc/firmware/tfa98xx.cnt: vendor_b etc/firmware/tfa98xx.cnt"
} | LC_ALL=C sort > "$w/links.want"
printf '%s\n' "$P/bluetooth_b vfat ro" "$P/modem_b vfat ro" "$P/vendor_b ext4 ro" > "$w/mounts.want"

name=fwparts

# seen <pattern> <seconds>: whether the console says that within <seconds>,
# read without its colour codes.
seen() {
	n=0
	until sed 's/\x1b\[[0-9;]*m//g' "$w/$name.log" | grep -aq "$1"; do
		[ $n -lt "$2" ] && kill -0 $q 2> /dev/null || return 1
		sleep 1
		n=$((n + 1))
	done
}

# The login (qemu-userdata.sh's ab_ssh): tried every 5 s, 36 times; the
# system powers itself off 3 s after it.
tries=0
login() {
	port=$(grep -a -o 'Port forward: hostfwd=tcp:127.0.0.1:[0-9]*-:22' "$w/$name.log" | tail -n 1 | sed 's/.*:\([0-9]*\)-:22$/\1/')
	while [ $tries -lt 36 ] && kill -0 $q 2> /dev/null; do
		tries=$((tries + 1))
		SSH_ASKPASS=/bin/true SSH_ASKPASS_REQUIRE=force timeout 120 ssh -F /dev/null -n -p "${port:-2222}" \
			-o UserKnownHostsFile=/dev/null -o StrictHostKeyChecking=no \
			-o ConnectTimeout=60 -o NumberOfPasswordPrompts=1 -o LogLevel=ERROR root@127.0.0.1 \
			'echo ssh-$((6 * 7)); echo "path=$(cat /sys/module/firmware_class/parameters/path)"; grep " /run/phone-firmware/" /proc/mounts; cd /run/phone-firmware/lib && find . -type l | while read -r l; do if [ -d "$l" ]; then c=$(ls "$l"); else c=$(head -n 1 "$l"); fi; echo "$l -> $(readlink "$l"): $c"; done; systemd-run -q --on-active=3 systemctl poweroff || :' \
			> "$w/$name.ssh" 2> "$w/$name.ssh-err" && return 0
		sleep 5
	done
	return 1
}

# boot: slot b's system started and logged in over SSH, then powered off
# or ended 120 s after; its console in $w/$name.txt. The run lasts as long
# as the machine works; a cut-off is said as a failure (qemu-boot.sh).
boot() {
	echo "=== $name: root=PARTLABEL=userdata ... $abl" >> "$log"
	qemu_start "$name" "$w/$name.log" "$disk" "$conf" "$kernel" "$disk" nographic slirp "qemuparams=-initrd $w/ramdisk" \
		bootparams="root=PARTLABEL=userdata $abl"
	# shellcheck disable=SC2154 # set by qemu_start (qemu-boot.sh)
	q=$qemu_pid
	if ! seen 'Listening on dropbear.socket' 600; then
		result system FAIL "dropbear's socket not up within 600 s"
	elif ! login; then
		result system FAIL "no login in $tries tries: $(tail -n 1 "$w/$name.ssh-err")"
	elif ! grep -aqx ssh-42 "$w/$name.ssh"; then
		result system FAIL "logged in, but: $(head -n 3 "$w/$name.ssh" | tr '\n' ' ')"
	else
		result system PASS "slot b's firmware linked, the system started and logged in over SSH (try $tries)"
	fi
	n=0
	while kill -0 $q 2> /dev/null && [ $n -lt 120 ]; do
		sleep 1
		n=$((n + 1))
	done
	kill $q 2> /dev/null
	qemu_end
	[ -z "$qemu_cut" ] || result run FAIL "$qemu_cut"
	sed 's/\x1b\[[0-9;]*m//g' "$w/$name.log" | tr -d '\r' > "$w/$name.txt"
	cat "$w/$name.txt" >> "$log"
}
boot

t=$w/$name.txt
lines=$(grep -a -c 'phone-initramfs: firmware: [a-z]*_b ([a-z0-9]*, /dev/[a-z0-9]*) mounted read-only' "$t")
if [ "$lines" = 3 ] && grep -aq 'phone-initramfs: firmware: vendor_b (ext4, ' "$t" &&
	grep -aq 'phone-initramfs: firmware: modem_b (vfat, ' "$t" && grep -aq 'phone-initramfs: firmware: bluetooth_b (vfat, ' "$t" &&
	grep -aq 'phone-initramfs: firmware: 22 linked; the kernel looks in /run/phone-firmware/lib first' "$t" &&
	grep -aq "phone-initramfs: firmware: 1 from vendor_b's etc/firmware/ into \." "$t" &&
	! grep -aq 'phone-initramfs: firmware: [a-z]*_a ' "$t"; then
	result initramfs PASS "slot b's vendor (ext4), modem and bluetooth (vfat) mounted read-only, 22 files linked, the amplifier's from vendor's etc/firmware/"
else
	result initramfs FAIL "$(grep -a 'phone-initramfs: firmware:' "$t" | head -n 12 | tr '\n' ' ')"
fi
grep -a -h 'phone-initramfs: firmware:' "$t" | sed 's/^/  /' | tee -a "$log"

if [ ! -s "$w/$name.ssh" ]; then
	result links FAIL "no login"
else
	grep -a '^\./' "$w/$name.ssh" | LC_ALL=C sort > "$w/links.got"
	awk '$2 ~ /^\/run\/phone-firmware\/parts\// { split($4, o, ","); print $2, $3, o[1] }' "$w/$name.ssh" | LC_ALL=C sort > "$w/mounts.got"
	if ! grep -aqx 'path=/run/phone-firmware/lib' "$w/$name.ssh"; then
		result links FAIL "firmware_class.path: $(grep -a '^path=' "$w/$name.ssh")"
	elif ! cmp -s "$w/links.want" "$w/links.got"; then
		result links FAIL "$(diff "$w/links.want" "$w/links.got" | grep '^[<>]' | head -n 6 | tr '\n' ' ')"
	elif ! cmp -s "$w/mounts.want" "$w/mounts.got"; then
		result links FAIL "the partitions mounted: $(tr '\n' ' ' < "$w/mounts.got")"
	else
		result links PASS "firmware_class.path is /run/phone-firmware/lib; $(wc -l < "$w/links.got") links there, read through: slot b's files; the three partitions read-only"
	fi
fi

if python3 "$here/qemu-userdata.py" same "$disk" "$w" > "$w/same.txt"; then
	result untouched PASS "$(tr '\n' ' ' < "$w/same.txt")"
else
	result untouched FAIL "$(tr '\n' ' ' < "$w/same.txt")"
fi
cat "$w/same.txt" >> "$log"
exit $failed
