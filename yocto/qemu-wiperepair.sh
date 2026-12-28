#!/bin/sh
# Run inside `kas-container shell`: a factory reset on a damaged data
# partition on QEMU (31-lock-and-biometrics.md §11, 43-phone-partitions.md
# §8.7), on copies of the A/B disk image with a USB keyboard. qemu-rescue.py
# follows each boot's console and works rescue mode's screens through QMP;
# each boot ends with the guest (-no-reboot) or with QMP's quit a minute
# after its steps, which leaves the disk as a power cut does. The
# partitions are read here on copies, their journals replayed first:
#   up       the first boot, up to the health check: the keystore has made
#            the device's keys and the development certifier's files in
#            factory/ (phone-pushd asks it for an attestation)
#   shell    a copy of it with a factory reset's request on the state
#            partition as the Shell writes it and a file of the user's on
#            the data partition, then the data partition's primary
#            superblock zeroed (its backups intact): the initramfs repairs
#            it (slot-abl's data_repair) before it makes it anew; the
#            device's keys and the factory's files byte for byte (the
#            attestation key's public half the same; the store's root in
#            factory/stores/ only there, see ids), a new data salt, the
#            user's file and the request gone, the system up
#   rescue   another copy, the user's file and the superblock zeroed the
#            same, rescue mode (the keys held) and "Erase all data": the
#            screens main, wipe, busy wiping, busy checking, message wiped
#            and busy reboot in that order; then a boot of it, the identity
#            kept as in shell
#   lost     another copy with the request and the user's file, the data
#            partition's first MiB overwritten: e2fsck takes the backup
#            superblock and makes the orphan file (in that MiB) anew
#            unusable, slot-abl's orphan_mend makes it anew again and the
#            partition mounts; the log says the repair left no device key,
#            the partition is made anew, the system comes up with a device
#            key of its own
#   keyless  another copy with the request and the user's file, the
#            inodes of phone/keystore's entries zeroed (only they:
#            keyslots) and the primary superblock: e2fsck clears those
#            inodes and what it leaves mounts; the log says the repair
#            left no device key, the partition is made anew with what
#            survived (factory/'s files byte for byte), the system comes
#            up with a device key of its own
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/wiperepair-test
log=/work/build/qemu-wiperepair.log
rm -rf "$w" && mkdir -p "$w"
: > "$log"
# runqemu takes a disk image only by a name with ".rootfs." in it.
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
image=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.wic)
export QB_SLIRP_OPT="-netdev user,id=net0"
native=tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
# tool <name>: the build's e2fsprogs first (the image's version).
tool() {
	for t in "$native/sbin/$1" "$native/usr/sbin/$1" "$native/usr/bin/$1"; do
		[ -x "$t" ] && echo "$t" && return
	done
	command -v "$1"
}
debugfs=$(tool debugfs)
e2fsck=$(tool e2fsck)
dumpe2fs=$(tool dumpe2fs)
# The A/B disk is the only virtio disk: state, rootfs_a, rootfs_b, data.
dev=/dev/vda4
up='(Finished|Failed to start) .*(phone-ota-good|Mark the running)'
slotup="expect:phone-initramfs: slot [ab] \(.*verified"
marker=phone/wiperepair-notes.txt
lost="the device's keys and certificates are lost"

failed=0
result() {
	echo "PHONE-WIPEREPAIR-TEST: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

# part <disk> <name>: "<first byte> <size in bytes>" of a GPT partition of
# the disk (qemu-rescue.sh's).
part() {
	python3 - "$1" "$2" << 'EOF'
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

# extract <disk> <partition> <file>: the partition copied into <file>, its
# journal replayed as the next mount would replay it (a boot cut off
# leaves one).
extract() {
	# shellcheck disable=SC2046 # the offset and the size
	set -- $(part "$1" "$2") "$1" "$3" "$2"
	dd if="$3" of="$4" bs=1M iflag=skip_bytes,count_bytes skip="$1" count="$2" 2> /dev/null
	"$e2fsck" -y -E journal_only "$4" > /dev/null 2>&1 || [ $? -lt 4 ] || echo "qemu-wiperepair: the $5 partition's journal was not replayed" >&2
}

# put <disk> <partition> <offset> <file>: the file's bytes at that offset
# in the partition.
put() {
	# shellcheck disable=SC2046 # the offset and the size
	set -- $(part "$1" "$2") "$1" "$3" "$4"
	dd if="$5" of="$3" bs=1M oflag=seek_bytes seek=$(($1 + $4)) conv=notrunc 2> /dev/null
}

# at <disk> <partition> <offset> <count>: those bytes of the partition, in hex.
at() {
	# shellcheck disable=SC2046 # the offset and the size
	set -- $(part "$1" "$2") "$1" "$3" "$4"
	dd if="$3" bs=1M iflag=skip_bytes,count_bytes skip=$(($1 + $4)) count="$5" 2> /dev/null | od -An -tx1 | tr -d ' \n'
}

# fs <disk> <partition> <debugfs request> [w]: debugfs on a copy of the
# partition; w: the requests (one a line) written, the copy put back.
fs() {
	extract "$1" "$2" "$w/$2.img"
	if [ "${4:-}" = w ]; then
		printf '%s\n' "$3" > "$w/$2.req"
		"$debugfs" -w -f "$w/$2.req" "$w/$2.img" > /dev/null 2>&1
		put "$1" "$2" 0 "$w/$2.img"
	else
		"$debugfs" -R "$3" "$w/$2.img" 2> /dev/null
	fi
	rm -f "$w/$2.img" "$w/$2.req"
}

# pull <disk> <dir>: of the data partition, phone/factory and the files of
# phone/keystore a wipe keeps or makes anew (data.salt) copied into <dir>,
# the user's file where it is still there (marker), the file system's UUID
# (uuid).
pull() {
	rm -rf "$2" && mkdir -p "$2/keystore"
	extract "$1" data "$w/data.img"
	{
		echo "rdump phone/factory $2"
		for k in device.key device-sm2.key device-p256.key device-tee.json seed.key ever-unlocked data.salt; do
			echo "dump phone/keystore/$k $2/keystore/$k"
		done
		echo "dump $marker $2/marker"
	} > "$w/pull.req"
	"$debugfs" -f "$w/pull.req" "$w/data.img" > /dev/null 2>&1
	"$dumpe2fs" -h "$w/data.img" 2> /dev/null | sed -n 's/^Filesystem UUID: *//p' > "$2/uuid"
	rm -f "$w/data.img" "$w/pull.req"
}

# ids <dir>: the SHA-256 of each file of the identity pull copied (all but
# the data salt, the UUID and the user's file), by path. Not factory/stores/:
# the development image's simulated store backend keeps its own data on the
# data partition, and once that is made anew it puts a new store root there
# as it starts.
ids() { (cd "$1" && find factory keystore -type f ! -name data.salt ! -path 'factory/stores/*' 2> /dev/null | sort | xargs -r sha256sum); }

# pub <dir>: the device key's public half and device ID (qemu-wiperepair.py).
pub() { python3 "$here"/qemu-wiperepair.py pub "$1/keystore/device.key" 2> /dev/null; }

# boot <disk> <name> <qemu-rescue.py step>...: one boot of the disk to its
# end, its console in $w/<name>/console.log and as the host reads it
# (qemu-console.py) in $w/<name>/text, QEMU's exit code in $w/<name>/code;
# one whose steps fail, or that still runs 60 s after them, is ended there
# ($w/<name>/ended): the minute lets the services started last write
# (the keystore its keys, synced as it writes them). The run lasts as long
# as the machine works; a cut-off is said as a failure, <name>-run
# (qemu-boot.sh).
boot() {
	disk=$1 name=$2 d=$w/$2
	shift 2
	mkdir -p "$d"
	start=$(date +%s)
	qemu_start "$name" "$d/console.log" "$disk" "$conf" "$disk" nographic novga slirp \
		bootparams="printk.devkmsg=on systemd.log_target=kmsg systemd.log_ratelimit_kmsg=0" \
		qemuparams="-no-reboot -qmp unix:$d/qmp.sock,server,nowait -device qemu-xhci,id=xhci -device usb-kbd,bus=xhci.0,id=kbd"
	# shellcheck disable=SC2154 # set by qemu_start (qemu-boot.sh)
	qemu=$qemu_pid
	python3 "$here"/qemu-rescue.py "$d/console.log" "$d/qmp.sock" "$qemu" "$@" > "$d/steps.log" 2>&1
	rc=$?
	n=0
	while [ $rc = 0 ] && [ $n -lt 60 ] && kill -0 $qemu 2> /dev/null; do
		sleep 1
		n=$((n + 1))
	done
	if kill -0 $qemu 2> /dev/null; then
		echo "ended by QMP's quit" > "$d/ended"
		python3 "$here"/qemu-rescue.py "$d/console.log" "$d/qmp.sock" "$qemu" quit > /dev/null 2>&1
	fi
	qemu_end
	echo $? > "$d/code"
	python3 "$here"/qemu-console.py text "$d/console.log" > "$d/text" 2> /dev/null
	{
		echo "=== boot $name: qemu exited with $(cat "$d/code") after $(($(date +%s) - start)) s $(cat "$d/ended" 2> /dev/null)"
		cat "$d/steps.log"
		grep -a -E -e 'phone-initramfs: ' -e 'phone-wipe: ' -e 'phone-rescue: screen' -e 'EXT4-fs \(vda4\)' -e 'reboot: ' -e "$up" "$d/text"
	} >> "$log"
	[ -z "$qemu_cut" ] || { result "$name-run" FAIL "$qemu_cut"; rc=1; }
	return $rc
}

# said <boot> <regex>: the lines of that boot's console matching it.
said() { grep -a -E "$2" "$w/$1/text"; }

# damage <disk> <name>: the user's file on the data partition, then its
# primary superblock zeroed (unsuper).
damage() {
	fs "$1" data "write $w/marker $marker" w
	unsuper "$1" "$2"
}

# unsuper <disk> <name>: the data partition's primary superblock zeroed,
# its first backup checked intact.
unsuper() {
	extract "$1" data "$w/data.img"
	bs=$("$dumpe2fs" -h "$w/data.img" 2> /dev/null | sed -n 's/^Block size: *//p')
	backup=$("$dumpe2fs" "$w/data.img" 2> /dev/null | sed -n 's/^ *Backup superblock at \([0-9]*\).*/\1/p' | head -n 1)
	rm -f "$w/data.img"
	put "$1" data 1024 "$w/zero"
	primary=$(at "$1" data 1080 2)
	second=$(at "$1" data $((${backup:-0} * ${bs:-0} + 56)) 2)
	if [ -n "$backup" ] && [ "$primary" = 0000 ] && [ "$second" = 53ef ]; then
		echo "$2: the data partition's primary superblock zeroed; its first backup at block $backup ($bs-byte blocks)" >> "$log"
		return 0
	fi
	result "$2-damage" FAIL "no backup superblock (block '$backup', $bs-byte blocks: $second), or the primary not zeroed ($primary)"
	return 1
}

# islots <image> <block size> <inode>...: the byte offsets of those inodes
# in the partition (debugfs' imap: the inode-table block and the offset in
# it).
islots() {
	img=$1 size=$2
	shift 2
	for i; do echo "imap <$i>"; done > "$w/imap.req"
	"$debugfs" -f "$w/imap.req" "$img" 2> /dev/null | sed -n 's/^.*located at block \([0-9]*\), offset \(0x[0-9a-fA-F]*\).*$/\1 \2/p' |
		while read -r b o; do echo $((b * size + $(printf %d "$o"))); done
	rm -f "$w/imap.req"
}

# keyslots <disk> <name>: of the data partition, the byte offsets of the
# inodes of phone/keystore's entries, in slots (isize the inode size). Only
# those inodes are zeroed, never their whole block: with 1 KiB blocks one
# holds phone/factory's inodes and the orphan file's too (lost has that).
keyslots() {
	extract "$1" data "$w/data.img"
	bs=$("$dumpe2fs" -h "$w/data.img" 2> /dev/null | sed -n 's/^Block size: *//p')
	isize=$("$dumpe2fs" -h "$w/data.img" 2> /dev/null | sed -n 's/^Inode size: *//p')
	inos=$("$debugfs" -R "ls -p phone/keystore" "$w/data.img" 2> /dev/null | awk -F/ '$6 != "." && $6 != ".." && $2 > 0 { print $2 }' | xargs)
	# shellcheck disable=SC2086 # the inode numbers
	slots=$([ -z "$bs" ] || islots "$w/data.img" "$bs" $inos | xargs)
	rm -f "$w/data.img"
	if [ -z "$slots" ] || [ -z "$isize" ]; then
		result "$2-damage" FAIL "phone/keystore's entries (inodes ${inos:-none}) not found in the inode table ('$slots', $bs-byte blocks, $isize-byte inodes)"
		return 1
	fi
	echo "$2: phone/keystore's entries (inodes $inos) zeroed in the inode table, only they: $isize bytes at each of $slots ($bs-byte blocks)" >> "$log"
}

# request <disk>: a factory reset's request on the state partition, as
# package wipe's Request writes it for the Shell (wipe/, 0700; request,
# 0600, "kario-wipe/1 <why> <time>").
request() {
	printf 'kario-wipe/1 settings %s\n' "$(date +%s)" > "$w/request"
	chmod 600 "$w/request"
	fs "$1" state "mkdir wipe
sif wipe mode 040700
write $w/request wipe/request" w
	fs "$1" state "cat wipe/request" | grep -q '^kario-wipe/1 settings '
}

# kept <case> <boot> <dir>: the identity read after the reset (pull) the
# same as before it, the user's file gone, the file system made anew.
kept() {
	before_pub=$(pub "$w/before") after_pub=$(pub "$3")
	n=$(ids "$w/before" | grep -c .)
	store=factory/stores/store.pub
	if [ -n "$before_pub" ] && [ "$after_pub" = "$before_pub" ] && [ "$(ids "$3")" = "$(ids "$w/before")" ] &&
		{ [ ! -e "$w/before/$store" ] || [ -s "$3/$store" ]; } &&
		[ -s "$3/keystore/data.salt" ] && ! cmp -s "$3/keystore/data.salt" "$w/before/keystore/data.salt"; then
		result "$1-identity" PASS "the device key's public half and ID ${after_pub} as before, its $n files byte for byte ($(ids "$3" | awk '{print $2}' | tr '\n' ' ')), $store there, a new data salt$(said "$2" 'Started (phone-keystored|Phone keystore)' > /dev/null && echo '; the keystore started on them')"
	else
		result "$1-identity" FAIL "the public half and ID before '${before_pub}', after '${after_pub}'; files before: $(ids "$w/before" | awk '{print $2}' | tr '\n' ' '); differing or missing after: $(ids "$w/before" | while read -r s f; do [ "$(sha256sum < "$3/$f" 2> /dev/null | cut -d ' ' -f 1)" = "$s" ] || printf '%s ' "$f"; done)$([ -s "$3/$store" ] || echo "$store")"
	fi
	if [ ! -e "$3/marker" ] && [ -s "$3/uuid" ] && [ "$(cat "$3/uuid")" != "$(cat "$w/before/uuid")" ]; then
		result "$1-anew" PASS "the data partition made anew (UUID $(cat "$w/before/uuid") before, $(cat "$3/uuid") after), the user's file gone"
	else
		result "$1-anew" FAIL "the user's file $([ -e "$3/marker" ] && echo still there || echo gone); UUID before $(cat "$w/before/uuid"), after '$(cat "$3/uuid")'"
	fi
}

# gone <case> <disk>: the request, and the wipe's copies with it, gone from
# the state partition.
gone() {
	if fs "$2" state "stat wipe" | grep -q Inode; then
		result "$1-request" FAIL "the state partition still has wipe/: $(fs "$2" state "ls wipe" | tr -s ' \n' ' ')"
	else
		result "$1-request" PASS "wipe/ gone from the state partition"
	fi
}

# came <case> <boot>: that boot's system up.
came() {
	if said "$2" "$up" > /dev/null; then
		result "$1-up" PASS "$(said "$2" "$up" | tail -n 1 | sed 's/^.*\(Finished\|Failed\)/\1/')"
	else
		result "$1-up" FAIL "the system did not come up: $(tail -n 1 "$w/$2/steps.log")"
	fi
}

head -c 1024 /dev/zero > "$w/zero"
echo "the user's notes" > "$w/marker"
first=$w/up.rootfs.wic
cp --sparse=always "$image" "$first" || exit 2
boot "$first" up "$slotup" "expect:$up"
# The power cut left both partitions' journals to replay: replayed here, as
# a clean power-off leaves them, so that no boot below checks them for it
# (rescue mode's screens would start with the state partition's check).
for p in state data; do
	extract "$first" $p "$w/$p.img" && put "$first" $p 0 "$w/$p.img"
	rm -f "$w/$p.img"
done
pull "$first" "$w/before"
if pub "$w/before" > /dev/null && [ -s "$w/before/factory/root.pub" ] && [ -s "$w/before/uuid" ]; then
	result up PASS "the device key $(pub "$w/before"), $(ids "$w/before" | grep -c .) files of the identity, the data partition's UUID $(cat "$w/before/uuid")"
else
	result up FAIL "after the first boot no device key or factory/root.pub on the data partition ($(cd "$w/before" && find . -type f | tr '\n' ' ')); the system $(said up "$up" > /dev/null && echo came || echo did not come) up"
fi

# shell
disk=$w/shell.rootfs.wic
cp --sparse=always "$first" "$disk"
if request "$disk" && damage "$disk" shell; then
	boot "$disk" shell "$slotup" "expect:$up"
	lines=$(said shell 'phone-initramfs: data: e2fsck -y: ' | wc -l)
	if said shell 'phone-initramfs: factory reset: making the data partition anew' > /dev/null &&
		said shell "phone-initramfs: data: $dev does not mount: repairing it before it is made anew" > /dev/null &&
		said shell 'phone-initramfs: data: checked and repaired' > /dev/null && [ "$lines" -gt 0 ] &&
		! said shell "$lost" > /dev/null; then
		result shell-repair PASS "repaired before it was made anew, e2fsck -f -y's $lines lines in the kernel log"
	else
		result shell-repair FAIL "the initramfs: $(said shell 'phone-(initramfs: (factory|data: [^e])|wipe: )' | sed 's/^.*phone-/phone-/' | tr '\n' ';')"
	fi
	pull "$disk" "$w/shell/after"
	kept shell shell "$w/shell/after"
	gone shell "$disk"
	came shell shell
else
	result shell-request FAIL "the request did not read back from the state partition, or the damage failed"
fi
rm -f "$disk"

# rescue
disk=$w/rescue.rootfs.wic
cp --sparse=always "$first" "$disk"
if damage "$disk" rescue; then
	boot "$disk" rescue hold choose:wipe choose:wipe 'expect:phone-initramfs: rescue mode: factory reset done' choose:ok
	seen=$(said rescue 'phone-rescue: screen ([a-z]+: chose [a-z]+|busy [a-z]+: |message [a-z-]+, selected)' |
		sed 's/^.*phone-rescue: screen //; s/, selected.*$//; s/^\(busy [a-z]*\): .*$/\1/' | tr '\n' ';')
	if [ "$seen" = 'main: chose wipe;wipe: chose wipe;busy wiping;busy checking;message wiped;busy reboot;' ] &&
		[ ! -e "$w/rescue/ended" ] && [ "$(cat "$w/rescue/code")" = 0 ]; then
		result rescue-screens PASS "$seen then the restart ended QEMU"
	else
		result rescue-screens FAIL "the screens: $seen; the steps: $(tail -n 1 "$w/rescue/steps.log"); qemu exited with $(cat "$w/rescue/code") $(cat "$w/rescue/ended" 2> /dev/null)"
	fi
	if said rescue "phone-initramfs: data: $dev does not mount: repairing it before it is made anew" > /dev/null &&
		said rescue 'phone-initramfs: data: checked and repaired' > /dev/null && ! said rescue "$lost" > /dev/null; then
		result rescue-repair PASS "repaired before it was made anew, e2fsck -f -y's $(said rescue 'phone-initramfs: data: e2fsck -y: ' | wc -l) lines in the kernel log"
	else
		result rescue-repair FAIL "the initramfs: $(said rescue 'phone-(initramfs: (rescue mode|data: [^e])|wipe: )' | sed 's/^.*phone-/phone-/' | tr '\n' ';')"
	fi
	boot "$disk" after "$slotup" "expect:$up"
	pull "$disk" "$w/after/data"
	kept rescue after "$w/after/data"
	gone rescue "$disk"
	came rescue after
fi
rm -f "$disk"

# lost
disk=$w/lost.rootfs.wic
cp --sparse=always "$first" "$disk"
fs "$disk" data "write $w/marker $marker" w
python3 -c 'import random, sys; random.seed(6490); sys.stdout.buffer.write(random.randbytes(1 << 20))' > "$w/garbage"
put "$disk" data 0 "$w/garbage"
if request "$disk" && [ "$(at "$disk" data 1080 2)" != 53ef ]; then
	echo "lost: the data partition's first MiB overwritten (random.seed(6490))" >> "$log"
	boot "$disk" lost "$slotup" "expect:$up"
	if said lost 'phone-initramfs: factory reset: making the data partition anew' > /dev/null &&
		said lost 'phone-initramfs: data: e2fsck left the orphan file unusable: made anew' > /dev/null &&
		said lost "phone-wipe: the data partition's repair left no device key: $lost" > /dev/null &&
		! said lost 'phone-wipe: the data partition does not mount' > /dev/null; then
		result lost-log PASS "the orphan file made anew, mounted, then $(said lost "phone-wipe: .*: $lost" | sed 's/^.*phone-wipe: //')$(said lost 'phone-initramfs: data: (checked|not repaired)' | sed 's/^.*phone-initramfs: data: /; data_repair: /' | tr -d '\n')"
	else
		result lost-log FAIL "the initramfs: $(said lost 'phone-(initramfs: (factory|data: [^e])|wipe: )' | sed 's/^.*phone-/phone-/' | tr '\n' ';')"
	fi
	pull "$disk" "$w/lost/after"
	after_pub=$(pub "$w/lost/after")
	if [ ! -e "$w/lost/after/marker" ] && [ "$(cat "$w/lost/after/uuid")" != "$(cat "$w/before/uuid")" ] &&
		[ -s "$w/lost/after/uuid" ] && [ -n "$after_pub" ] && [ "$after_pub" != "$(pub "$w/before")" ]; then
		result lost-anew PASS "made anew (UUID $(cat "$w/lost/after/uuid")), the user's file gone, the keystore's new device key $after_pub"
	else
		result lost-anew FAIL "the user's file $([ -e "$w/lost/after/marker" ] && echo still there || echo gone); UUID before $(cat "$w/before/uuid"), after '$(cat "$w/lost/after/uuid")'; the device key after: '$after_pub'"
	fi
	gone lost "$disk"
	came lost lost
else
	result lost-request FAIL "the request did not read back, or the overwritten first MiB still holds an ext4 magic"
fi
rm -f "$disk"

# keyless
disk=$w/keyless.rootfs.wic
cp --sparse=always "$first" "$disk"
fs "$disk" data "write $w/marker $marker" w
if request "$disk" && keyslots "$disk" keyless && unsuper "$disk" keyless; then
	head -c "$isize" /dev/zero > "$w/zeroinode"
	for at in $slots; do
		put "$disk" data "$at" "$w/zeroinode"
	done
	boot "$disk" keyless "$slotup" "expect:$up"
	nokey="phone-wipe: the data partition's repair left no device key: $lost"
	if said keyless 'phone-initramfs: factory reset: making the data partition anew' > /dev/null &&
		said keyless "phone-initramfs: data: $dev does not mount: repairing it before it is made anew" > /dev/null &&
		said keyless 'phone-initramfs: data: checked and repaired' > /dev/null && said keyless "$nokey" > /dev/null &&
		! said keyless 'phone-wipe: the data partition does not mount' > /dev/null; then
		result keyless-log PASS "repaired (e2fsck -f -y's $(said keyless 'phone-initramfs: data: e2fsck -y: ' | wc -l) lines, checked and repaired), mounted, then $(said keyless "$nokey" | sed 's/^.*phone-wipe: //')"
	else
		result keyless-log FAIL "the initramfs: $(said keyless 'phone-(initramfs: (factory|data: [^e])|wipe: )' | sed 's/^.*phone-/phone-/' | tr '\n' ';')"
	fi
	pull "$disk" "$w/keyless/after"
	after_pub=$(pub "$w/keyless/after")
	if [ ! -e "$w/keyless/after/marker" ] && [ -s "$w/keyless/after/uuid" ] && [ "$(cat "$w/keyless/after/uuid")" != "$(cat "$w/before/uuid")" ] &&
		[ -n "$after_pub" ] && [ "$after_pub" != "$(pub "$w/before")" ]; then
		result keyless-anew PASS "made anew (UUID $(cat "$w/keyless/after/uuid")), the user's file gone, the keystore's new device key $after_pub"
	else
		result keyless-anew FAIL "the user's file $([ -e "$w/keyless/after/marker" ] && echo still there || echo gone); UUID before $(cat "$w/before/uuid"), after '$(cat "$w/keyless/after/uuid")'; the device key after: '$after_pub'"
	fi
	# What survived the repair is kept: factory/'s files (not stores/, see ids).
	fac=$(cd "$w/before" && find factory -type f ! -path 'factory/stores/*' | sort | xargs)
	same=$(cd "$w/before" && find factory -type f ! -path 'factory/stores/*' | sort | while read -r f; do cmp -s "$f" "$w/keyless/after/$f" && echo "$f"; done | xargs)
	if [ -n "$fac" ] && [ "$same" = "$fac" ]; then
		result keyless-kept PASS "what survived the repair kept byte for byte: $same"
	else
		result keyless-kept FAIL "factory/ before: ${fac:-nothing}; the same after the reset: ${same:-none}"
	fi
	gone keyless "$disk"
	came keyless keyless
fi
rm -f "$disk" "$first" "$w/garbage" "$w/zero" "$w/zeroinode"

if [ $failed = 0 ]; then
	echo "PHONE-WIPEREPAIR-TEST-RESULT: PASS" | tee -a "$log"
else
	echo "PHONE-WIPEREPAIR-TEST-RESULT: FAIL" | tee -a "$log"
fi
exit $failed
