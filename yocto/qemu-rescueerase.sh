#!/bin/sh
# Run inside `kas-container shell` with yocto/kas/uboot-qemu.yml, after
# bitbake u-boot phone-image: rescue mode's "Erase all data" on a board
# without a state partition (43-phone-partitions.md §8.4, §8.7), on QEMU.
# There the persistent area is the data partition's slots/, and rescue
# mode empties that partition in place (rescue's rescue_erase, data-wipe's
# wipe_empty), repaired first where it does not mount (slot-abl's
# data_repair): the 6T's A/B layout. qemu-uboot.py nostate makes the disk,
# make yocto-uboot-test's without its state partition, with U-Boot as
# QEMU's firmware keeping the slot in misc; for misc's boot-recovery,
# written here, U-Boot adds kario.rescue=1 and the initramfs starts rescue
# mode. As in qemu-wiperepair.sh: copies of the disk with a USB keyboard,
# whose keys qemu-rescue.py sends through QMP to work rescue mode's
# screens; each boot ends with the guest (-no-reboot) or with QMP's quit a
# minute after its steps, which leaves the disk as a power cut does; the
# partitions are read here on copies, their journals replayed first:
#   up      the first boot, up to the health check: the keystore has made
#           the device's keys and the development certifier's files in
#           factory/, slot-init the boot state in slots/
#   repair  a copy of it with a file of the user's in phone/ and a Wi-Fi
#           network in iwd/, then the data partition's primary superblock
#           zeroed (its backups intact), rescue mode and "Erase all data":
#           the screens main, wipe, busy wiping, busy checking, message
#           wiped and busy reboot in that order; the partition repaired
#           before it is emptied in place: its UUID kept, the user's file
#           and the network gone (their inodes named nowhere, lost+found
#           included), slots/ as it was and the request gone; then a boot
#           of it: the device key's public half and ID and the factory's
#           files byte for byte, a new data salt, no record of a key made
#           anew, the system up
#   lost    another copy with the user's file and network, the data
#           partition's first MiB overwritten, rescue mode and "Erase all
#           data": e2fsck repairs it from a backup superblock and makes
#           the orphan file (in that MiB) anew unusable, slot-abl's
#           orphan_mend makes it anew again and the kernel takes the
#           partition, with no second pass (rescue_erase's, for one it
#           still refuses): the screens main, wipe, busy wiping, busy
#           checking, message wiped and busy reboot; emptied in place,
#           never made anew (its UUID
#           kept), the user's file and network named nowhere, lost+found
#           empty, the request gone; slots/ byte for byte (a repair that
#           loses the root directory moves it into lost+found under its
#           inode number, and the erase moves it back before it empties);
#           then a boot of it, the system up: a
#           device key the repair lost is made anew and recorded
#           (keystore/device-remade.json, the new key's ID); a key the
#           repair kept, no record. The keystore's line saying it (in the
#           journal, not on the console) and the Shell's mark of telling it
#           (shell/identity-told; no Shell without phone.gui=1) are noted,
#           as is what the repair left of the identity
#           (PHONE-RESCUEERASE-NOTE), not judged
#   lostboot another copy with a stand-in anti-theft record in slots/ and
#           the user's file, the same damage as lost, and a boot of it as
#           it comes (no rescue mode): slot-init's data check repairs it
#           from a backup superblock, and a repair that moves slots/ into
#           lost+found has it moved back before the boot state is written
#           (slot-abl's persist_point): the record byte for byte in slots/,
#           every file slots/ had there, no slots.lost, the system up
#   twice   another copy with the record, the Shell's mark that the phone
#           is bound (phone/shell/antitheft.json) and the user's file,
#           slots/ named only as lost+found/#301 and another directory
#           holding a boot state there (#300), as two repairs leave them: a
#           boot of it moves neither back and makes no slots/, saying why,
#           and leaves slots.lost; the system up (whatever made slots/
#           during the boot noted); then rescue mode's "Erase all data" is
#           refused, the phone bound (the screens main, wipe, busy wiping
#           and message no-persist), the user's file, the note, the mark
#           and the record in #301 as they were
#   unbound the same as twice without the mark (never bound): the boot
#           leaves slots.lost as there; then rescue mode's "Erase all data"
#           goes on, saying no binding is known (the screens main, wipe,
#           busy wiping, message wiped and busy reboot): the user's file
#           gone, lost+found empty, the device key as before, slots/ there
#           without the request, slots.lost as it was; then a boot of it,
#           the system up
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/rescueerase-test
src=$w/disk
log=/work/build/qemu-rescueerase.log
rm -rf "$w" && mkdir -p "$src"
: > "$log"
native=$(pwd)/tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
if ! python3 "$here"/qemu-uboot.py nostate "$(pwd)/$deploy" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.verity)" \
	"$native" /work/ota-keys "$src" >> "$log" 2>&1; then
	echo "PHONE-RESCUEERASE-TEST-RESULT: FAIL (qemu-uboot.py nostate made no disk)" | tee -a "$log"
	exit 1
fi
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
up='(Finished|Failed to start) .*(phone-ota-good|Mark the running)'
multi='Reached target .*Multi-User System'
slotup="expect:phone-initramfs: slot a \(/dev/.*, verified\)"
marker=phone/rescueerase-notes.txt
network=iwd/kario-rescueerase.psk
lost="the device's keys and certificates are lost"

failed=0
result() {
	echo "PHONE-RESCUEERASE-TEST: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

# part <disk> <name>: "<first byte> <size in bytes> <number>" of a GPT
# partition of the disk, its number the kernel's (vda<number>).
part() {
	python3 - "$1" "$2" << 'EOF'
import struct, sys
with open(sys.argv[1], "rb") as d:
    d.seek(512)
    start, count, size = struct.unpack_from("<QII", d.read(92), 72)
    d.seek(start * 512)
    for i in range(count):
        e = d.read(size)
        if e[56:128].decode("utf-16-le").rstrip("\0") == sys.argv[2]:
            first, last = struct.unpack_from("<QQ", e, 32)
            print(first * 512, (last - first + 1) * 512, i + 1)
            break
EOF
}

# extract <disk> <partition> <file>: the partition copied into <file>, its
# journal replayed as the next mount would replay it (a boot cut off
# leaves one).
extract() {
	# shellcheck disable=SC2046 # the offset, the size and the number
	set -- $(part "$1" "$2") "$1" "$3" "$2"
	dd if="$4" of="$5" bs=1M iflag=skip_bytes,count_bytes skip="$1" count="$2" 2> /dev/null
	"$e2fsck" -y -E journal_only "$5" > /dev/null 2>&1 || [ $? -lt 4 ] || echo "qemu-rescueerase: the $6 partition's journal was not replayed" >&2
}

# put <disk> <partition> <offset> <file>: the file's bytes at that offset
# in the partition.
put() {
	# shellcheck disable=SC2046 # the offset, the size and the number
	set -- $(part "$1" "$2") "$1" "$3" "$4"
	dd if="$6" of="$4" bs=1M oflag=seek_bytes seek=$(($1 + $5)) conv=notrunc 2> /dev/null
}

# at <disk> <partition> <offset> <count>: those bytes of the partition, in hex.
at() {
	# shellcheck disable=SC2046 # the offset, the size and the number
	set -- $(part "$1" "$2") "$1" "$3" "$4"
	dd if="$4" bs=1M iflag=skip_bytes,count_bytes skip=$(($1 + $5)) count="$6" 2> /dev/null | od -An -tx1 | tr -d ' \n'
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

# pull <disk> <dir>: of the data partition, phone/factory, the files of
# phone/keystore a wipe keeps or makes anew (data.salt), the keystore's
# record of a device key made anew, the Shell's mark that it told it
# (identity-told), slots/ and slot-init's note of it lost (slots.lost)
# copied into <dir>, the user's file and network where they are still
# there (marker, network), the file system's UUID (uuid), the names in
# lost+found (lost+found, one a line).
pull() {
	rm -rf "$2" && mkdir -p "$2/keystore"
	extract "$1" userdata "$w/data.img"
	{
		echo "rdump phone/factory $2"
		echo "rdump slots $2"
		echo "dump slots.lost $2/slots.lost"
		for k in device.key device-sm2.key device-tee.json seed.key ever-unlocked data.salt device-remade.json; do
			echo "dump phone/keystore/$k $2/keystore/$k"
		done
		echo "dump phone/shell/identity-told $2/identity-told"
		echo "dump $marker $2/marker"
		echo "dump $network $2/network"
	} > "$w/pull.req"
	"$debugfs" -f "$w/pull.req" "$w/data.img" > /dev/null 2>&1
	"$dumpe2fs" -h "$w/data.img" 2> /dev/null | sed -n 's/^Filesystem UUID: *//p' > "$2/uuid"
	# ls -p: /<inode>/<mode>/<uid>/<gid>/<name>/<size>/, one entry a line,
	# the empty ones of the directory's blocks too (no name).
	"$debugfs" -R "ls -p lost+found" "$w/data.img" 2> /dev/null | awk -F/ 'NF > 6 && $6 != "" && $6 != "." && $6 != ".." { print $6 }' > "$2/lost+found"
	rm -f "$w/data.img" "$w/pull.req"
}

# ids <dir>: the SHA-256 of each file of the identity pull copied (all but
# the data salt and the record of a key made anew), by path. Not
# factory/stores/: the development image's simulated store backend keeps
# its own data on the data partition and writes its store root there as it
# starts (qemu-wiperepair.sh's ids).
ids() { (cd "$1" && find factory keystore -type f ! -name data.salt ! -name device-remade.json ! -path 'factory/stores/*' 2> /dev/null | sort | xargs -r sha256sum); }

# remade <dir>: the device ID in the keystore's record of a key made anew
# pull copied, nothing without one.
remade() { sed -n 's/^ *"device_id": *"\([^"]*\)".*/\1/p' "$1/keystore/device-remade.json" 2> /dev/null; }

# slotsum <dir>: the SHA-256 of each file of the persistent area pull
# copied but a wipe's (wipe/), by path.
slotsum() { (cd "$1/slots" 2> /dev/null && find . -type f ! -path './wipe/*' | sort | xargs -r sha256sum); }

# pub <dir>: the device key's public half and device ID (qemu-wiperepair.py).
pub() { python3 "$here"/qemu-wiperepair.py pub "$1/keystore/device.key" 2> /dev/null; }

# boot <disk> <name> <qemu-rescue.py step>...: one boot of the disk with its
# pflash (<disk>.flash) to its end, QEMU's arguments qemu-uboot.py's with a
# QMP socket and a USB keyboard; its console in $w/<name>/console.log and
# as the host reads it (qemu-console.py) in $w/<name>/text, QEMU's exit
# code in $w/<name>/code; one whose steps fail, or that still runs 60 s
# after them, is ended there ($w/<name>/ended): the minute lets the
# services started last write (the keystore its keys, synced as it writes
# them). The run lasts as long as the machine works; a cut-off is said as a
# failure, <name>-run (qemu-boot.sh).
boot() {
	disk=$1 name=$2 d=$w/$2
	shift 2
	mkdir -p "$d"
	sed -e "s|file=$src/uboot.img,|file=$disk,|" -e "s|file=$src/pflash1.img\$|file=$disk.flash|" "$src/qemu.args" > "$d/qemu.args"
	start=$(date +%s)
	set -f
	# shellcheck disable=SC2046 # QEMU's arguments, one a line, none with a space
	qemu_start -c "$name" "$d/console.log" "$disk" $(cat "$d/qemu.args") -qmp "unix:$d/qmp.sock,server,nowait" \
		-device qemu-xhci,id=xhci -device usb-kbd,bus=xhci.0,id=kbd
	# shellcheck disable=SC2154 # set by qemu_start (qemu-boot.sh)
	qemu=$qemu_pid
	set +f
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
		grep -a -E -e '^kario_boot: (slot [ab] |command line)' -e 'phone-initramfs: ' -e 'phone-wipe: ' -e 'phone-rescue: screen' \
			-e "EXT4-fs \\(${dev#/dev/}\\)" -e 'reboot: ' -e "$up" -e "$multi" "$d/text"
	} >> "$log"
	[ -z "$qemu_cut" ] || { result "$name-run" FAIL "$qemu_cut"; rc=1; }
	return $rc
}

# said <boot> <regex>: the lines of that boot's console matching it.
said() { grep -a -E "$2" "$w/$1/text"; }

# screens <boot>: rescue mode's screens in that boot, in order, as
# "<screen>: chose <item>", "busy <what>" and "message <what>", each
# followed by ";".
screens() {
	said "$1" 'phone-rescue: screen ([a-z]+: chose [a-z]+|busy [a-z]+: |message [a-z-]+, selected)' |
		sed 's/^.*phone-rescue: screen //; s/, selected.*$//; s/^\(busy [a-z]*\): .*$/\1/' | tr '\n' ';'
}

# user <disk>: a file of the user's in phone/ and a Wi-Fi network in iwd/
# on the data partition; their inodes in mino and nino.
user() {
	fs "$1" userdata "write $w/marker $marker
mkdir iwd
write $w/network $network" w
	mino=$(fs "$1" userdata "stat $marker" | sed -n 's/^Inode: *\([0-9]*\).*/\1/p')
	nino=$(fs "$1" userdata "stat $network" | sed -n 's/^Inode: *\([0-9]*\).*/\1/p')
	[ -n "$mino" ] && [ -n "$nino" ]
}

# found <disk> <inode> <file>: the path on the data partition that names
# the inode, where it holds the file's bytes (a repair that clears a
# directory moves what was in it into lost+found, under its inode number);
# nothing where no name has it, or where it holds something else (the
# number taken again). Not read where the primary superblock is not
# ext4's: extract's e2fsck would repair the copy from a backup first.
found() {
	if [ "$(at "$1" userdata 1080 2)" != 53ef ]; then
		echo "(not read: no ext4 superblock)"
		return
	fi
	extract "$1" userdata "$w/found.img"
	p=$("$debugfs" -R "ncheck $2" "$w/found.img" 2> /dev/null | awk -v i="$2" '$1 == i { print $2; exit }')
	if [ -n "$p" ] && "$debugfs" -R "cat $p" "$w/found.img" 2> /dev/null | cmp -s - "$3"; then
		echo "$p"
	fi
	rm -f "$w/found.img"
}

# note <case> <text>: what a case saw that its checks do not judge.
note() { echo "PHONE-RESCUEERASE-NOTE: $1: $2" | tee -a "$log"; }

# unsuper <disk> <name>: the data partition's primary superblock zeroed,
# its first backup checked intact.
unsuper() {
	extract "$1" userdata "$w/data.img"
	bs=$("$dumpe2fs" -h "$w/data.img" 2> /dev/null | sed -n 's/^Block size: *//p')
	backup=$("$dumpe2fs" "$w/data.img" 2> /dev/null | sed -n 's/^ *Backup superblock at \([0-9]*\).*/\1/p' | head -n 1)
	rm -f "$w/data.img"
	put "$1" userdata 1024 "$w/zero"
	primary=$(at "$1" userdata 1080 2)
	second=$(at "$1" userdata $((${backup:-0} * ${bs:-0} + 56)) 2)
	if [ -n "$backup" ] && [ "$primary" = 0000 ] && [ "$second" = 53ef ]; then
		echo "$2: the data partition's primary superblock zeroed; its first backup at block $backup ($bs-byte blocks)" >> "$log"
		return 0
	fi
	result "$2-damage" FAIL "no backup superblock (block '$backup', $bs-byte blocks: $second), or the primary not zeroed ($primary)"
	return 1
}

# asked <disk>: misc's bootloader message says boot-recovery, as the
# system's phone-bootctl next-boot recovery leaves it.
asked() {
	put "$1" misc 0 "$w/recovery"
	[ "$(at "$1" misc 0 32)" = "$(od -An -tx1 < "$w/recovery" | tr -d ' \n')" ]
}

# rescued <case> <boot> <disk>: U-Boot asked for rescue mode for misc's
# boot-recovery and cleared it, and the initramfs started rescue mode
# without a state partition, not the system.
rescued() {
	if said "$2" '^kario_boot: command line:.* kario\.rescue=1( |$)' > /dev/null &&
		said "$2" 'phone-initramfs: rescue mode: asked' > /dev/null && [ "$(at "$3" misc 0 32)" = "$zero32" ] &&
		! said "$2" 'phone-initramfs: (slot a \(|.*state partition)' > /dev/null; then
		result "$1-asked" PASS "kario.rescue=1 for misc's boot-recovery, cleared; rescue mode: asked, no state partition"
	else
		result "$1-asked" FAIL "U-Boot: $(said "$2" '^kario_boot: command line:' | grep -o 'kario\.[a-z]*=[0-9]*' | tr '\n' ' '); misc's command after: $(at "$3" misc 0 32); the initramfs: $(said "$2" 'phone-initramfs: (rescue mode|slot a|.*state partition)' | sed 's/^.*phone-initramfs: //' | tr '\n' ';')"
	fi
}

# tworepairs <disk> [mark]: the stand-in record in slots/, then slots/
# named only as lost+found/#301 and another directory holding a boot state
# there (#300), as two repairs leave them, and the user's files (user);
# mark: the Shell's mark that the phone is bound on the data partition,
# else checked not there.
tworepairs() {
	req="write $w/record slots/antitheft.json
mkdir lost+found/#300
write $w/oldboot lost+found/#300/boot
ln slots lost+found/#301
unlink slots"
	[ -z "${2:-}" ] || req="$req
mkdir phone/shell
write $w/mark phone/shell/antitheft.json"
	fs "$1" userdata "$req" w && user "$1" && fs "$1" userdata "cat lost+found/#301/antitheft.json" | cmp -s - "$w/record" &&
		fs "$1" userdata "cat lost+found/#300/boot" | cmp -s - "$w/oldboot" && ! fs "$1" userdata "stat slots" | grep -q '^Inode:' || return 1
	if [ -n "${2:-}" ]; then
		fs "$1" userdata "cat phone/shell/antitheft.json" | cmp -s - "$w/mark"
	else
		! fs "$1" userdata "stat phone/shell/antitheft.json" | grep -q '^Inode:'
	fi
}

# came <case> <boot> [<regex>]: that boot's system up (the health check,
# else the regex given).
came() {
	if said "$2" "${3:-$up}" > /dev/null; then
		result "$1-up" PASS "$(said "$2" "${3:-$up}" | tail -n 1 | sed 's/^.*\(Finished\|Failed\|Reached\)/\1/')"
	else
		result "$1-up" FAIL "the system did not come up: $(tail -n 1 "$w/$2/steps.log")"
	fi
}

head -c 1024 /dev/zero > "$w/zero"
zero32=$(head -c 32 /dev/zero | od -An -tx1 | tr -d ' \n')
{
	printf 'boot-recovery'
	head -c 19 /dev/zero
} > "$w/recovery"
echo "the user's notes" > "$w/marker"
printf '[Security]\nPassphrase=rescueerase\n' > "$w/network"
printf '{"account": "acct-rescueerase", "email": "o***r@kario.test", "device": "dev-1", "token": "tok-1", "since": 1}\n' > "$w/record"
printf '{"token": "tok-1"}\n' > "$w/mark"
printf 'slot=b\ngood=b\ntries=0\nbooted=b\n' > "$w/oldboot"
anyup="$up|$multi"
first=$w/up.img
cp --sparse=always "$src/uboot.img" "$first" && cp "$src/pflash1.img" "$first.flash" || exit 2
dev=/dev/vda$(part "$first" userdata | cut -d ' ' -f 3)
if [ -n "$(part "$first" state)" ] || [ "$dev" = /dev/vda ]; then
	echo "PHONE-RESCUEERASE-TEST-RESULT: FAIL (the disk has a state partition, or no userdata)" | tee -a "$log"
	exit 1
fi
echo "the disk: no state partition, userdata $dev" >> "$log"
boot "$first" up "$slotup" "expect:$up"
# The power cut left the data partition's journal to replay: replayed here,
# as a clean power-off leaves it, so that no boot below checks it for that.
extract "$first" userdata "$w/data.img" && put "$first" userdata 0 "$w/data.img"
rm -f "$w/data.img"
pull "$first" "$w/before"
if pub "$w/before" > /dev/null && [ -s "$w/before/factory/root.pub" ] && [ -s "$w/before/slots/boot" ] && [ -s "$w/before/uuid" ]; then
	result up PASS "the device key $(pub "$w/before"), $(ids "$w/before" | grep -c .) files of the identity, slots/ $(slotsum "$w/before" | awk '{print $2}' | tr '\n' ' ')the data partition's UUID $(cat "$w/before/uuid")"
else
	result up FAIL "after the first boot no device key, factory/root.pub or slots/boot on the data partition ($(cd "$w/before" && find . -type f | tr '\n' ' ')); the system $(said up "$up" > /dev/null && echo came || echo did not come) up"
fi

# repair
disk=$w/repair.img
cp --sparse=always "$first" "$disk" && cp "$first.flash" "$disk.flash"
if user "$disk" && unsuper "$disk" repair && asked "$disk"; then
	boot "$disk" repair 'expect:phone-initramfs: rescue mode: asked' choose:wipe choose:wipe \
		'expect:phone-initramfs: rescue mode: factory reset done' choose:ok
	rescued repair repair "$disk"
	seen=$(screens repair)
	if [ "$seen" = 'main: chose wipe;wipe: chose wipe;busy wiping;busy checking;message wiped;busy reboot;' ] &&
		[ ! -e "$w/repair/ended" ] && [ "$(cat "$w/repair/code")" = 0 ]; then
		result repair-screens PASS "$seen then the restart ended QEMU"
	else
		result repair-screens FAIL "the screens: $seen; the steps: $(tail -n 1 "$w/repair/steps.log"); qemu exited with $(cat "$w/repair/code") $(cat "$w/repair/ended" 2> /dev/null)"
	fi
	lines=$(said repair 'phone-initramfs: userdata: e2fsck -y: ' | wc -l)
	if said repair "phone-initramfs: userdata: $dev does not mount: repairing it" > /dev/null &&
		said repair 'phone-initramfs: userdata: checked and repaired' > /dev/null && [ "$lines" -gt 0 ] &&
		said repair 'phone-initramfs: rescue mode: factory reset done' > /dev/null && ! said repair "$lost" > /dev/null; then
		result repair-repair PASS "repaired before the erase, e2fsck -f -y's $lines lines in the kernel log, then factory reset done"
	else
		result repair-repair FAIL "the initramfs: $(said repair 'phone-(initramfs: (rescue mode: [^O]|userdata: [^e])|wipe: )' | sed 's/^.*phone-/phone-/' | tr '\n' ';')"
	fi
	# What is gone counts only with the primary superblock back and the
	# identity read: a partition left with it zeroed does not read back here
	# as it is (on 85673c8's rescue the user's file and slots/ looked gone).
	pull "$disk" "$w/repair/erased"
	magic=$(at "$disk" userdata 1080 2)
	left_m=$(found "$disk" "$mino" "$w/marker") left_n=$(found "$disk" "$nino" "$w/network")
	if [ "$magic" = 53ef ] && [ -n "$(pub "$w/before")" ] && [ "$(pub "$w/repair/erased")" = "$(pub "$w/before")" ] &&
		[ -s "$w/repair/erased/uuid" ] && [ "$(cat "$w/repair/erased/uuid")" = "$(cat "$w/before/uuid")" ] &&
		[ ! -e "$w/repair/erased/marker" ] && [ ! -e "$w/repair/erased/network" ] && [ -z "$left_m$left_n" ]; then
		result repair-inplace PASS "repaired (the primary superblock written back) and emptied in place (UUID $(cat "$w/before/uuid") kept, the device key there), the user's file and the Wi-Fi network gone (inodes $mino and $nino named nowhere)"
	else
		result repair-inplace FAIL "the primary superblock's magic: $magic; UUID before $(cat "$w/before/uuid"), after '$(cat "$w/repair/erased/uuid")'; the device key after: '$(pub "$w/repair/erased")'; the user's file ${left_m:-gone}, the network ${left_n:-gone}"
	fi
	if [ -n "$(slotsum "$w/before")" ] && [ "$(slotsum "$w/repair/erased")" = "$(slotsum "$w/before")" ] && [ ! -e "$w/repair/erased/slots/wipe" ]; then
		result repair-persist PASS "slots/ byte for byte ($(slotsum "$w/before" | awk '{print $2}' | tr '\n' ' ')), the request (slots/wipe/) gone"
	else
		result repair-persist FAIL "slots/ before: $(slotsum "$w/before" | awk '{print $2}' | tr '\n' ' '); after: $(slotsum "$w/repair/erased" | awk '{print $2}' | tr '\n' ' ')$([ -e "$w/repair/erased/slots/wipe" ] && echo "; slots/wipe/ still there: $(cd "$w/repair/erased/slots/wipe" && find . | tr '\n' ' ')")"
	fi
	boot "$disk" repair-after "$slotup" "expect:$up"
	pull "$disk" "$w/repair/after"
	before_pub=$(pub "$w/before") after_pub=$(pub "$w/repair/after")
	if [ -n "$before_pub" ] && [ "$after_pub" = "$before_pub" ] && [ "$(ids "$w/repair/after")" = "$(ids "$w/before")" ] &&
		[ -s "$w/repair/after/keystore/data.salt" ] && ! cmp -s "$w/repair/after/keystore/data.salt" "$w/before/keystore/data.salt" &&
		[ -z "$(remade "$w/repair/after")" ] && [ ! -e "$w/repair/after/identity-told" ]; then
		result repair-identity PASS "the device key's public half and ID $after_pub as before, its $(ids "$w/before" | grep -c .) files byte for byte ($(ids "$w/before" | awk '{print $2}' | tr '\n' ' ')), a new data salt, no record of a key made anew$(said repair-after 'Started (phone-keystored|Phone keystore)' > /dev/null && echo '; the keystore started on them')"
	else
		result repair-identity FAIL "the public half and ID before '$before_pub', after '$after_pub'; differing or missing after: $(ids "$w/before" | while read -r s f; do [ "$(sha256sum < "$w/repair/after/$f" 2> /dev/null | cut -d ' ' -f 1)" = "$s" ] || printf '%s ' "$f"; done)$(cmp -s "$w/repair/after/keystore/data.salt" "$w/before/keystore/data.salt" && echo 'the old data salt')$([ -n "$(remade "$w/repair/after")" ] && echo "; a record of a key made anew: $(remade "$w/repair/after")")$([ -e "$w/repair/after/identity-told" ] && echo "; the Shell's mark: $(cat "$w/repair/after/identity-told")")"
	fi
	came repair repair-after
else
	result repair-setup FAIL "the user's files, the damage or misc's boot-recovery did not read back"
fi
rm -f "$disk" "$disk.flash"

# lost
disk=$w/lost.img
cp --sparse=always "$first" "$disk" && cp "$first.flash" "$disk.flash"
python3 -c 'import random, sys; random.seed(6490); sys.stdout.buffer.write(random.randbytes(1 << 20))' > "$w/garbage"
if user "$disk" && put "$disk" userdata 0 "$w/garbage" && [ "$(at "$disk" userdata 1080 2)" != 53ef ] && asked "$disk"; then
	echo "lost: the data partition's first MiB overwritten (random.seed(6490))" >> "$log"
	boot "$disk" lost 'expect:phone-initramfs: rescue mode: asked' choose:wipe choose:wipe \
		'expect:phone-initramfs: rescue mode: factory reset (done|failed|refused)' choose:ok
	rescued lost lost "$disk"
	seen=$(screens lost)
	repairs=$(said lost 'phone-initramfs: userdata: (checked(,| and) .*|not repaired.*)$' | sed 's/^.*phone-initramfs: userdata: //' | tr '\n' ';')
	refused=$(said lost "EXT4-fs error \\(device ${dev#/dev/}\\)" | sed 's/^.*EXT4-fs error ([^)]*): //' | head -n 1)
	if said lost "phone-initramfs: userdata: $dev does not mount: repairing it" > /dev/null &&
		said lost 'phone-initramfs: userdata: e2fsck left the orphan file unusable: made anew' > /dev/null &&
		! said lost 'still does not mount after the repair' > /dev/null && [ -z "$refused" ] &&
		[ "$(said lost 'phone-initramfs: userdata: (checked(,| and) |not repaired)' | wc -l)" = 1 ] &&
		said lost 'phone-initramfs: rescue mode: factory reset done' > /dev/null && ! said lost 'phone-initramfs: rescue mode: factory reset failed' > /dev/null &&
		[ "$seen" = 'main: chose wipe;wipe: chose wipe;busy wiping;busy checking;message wiped;busy reboot;' ] &&
		[ ! -e "$w/lost/ended" ] && [ "$(cat "$w/lost/code")" = 0 ]; then
		result lost-log PASS "repaired from a backup ($repairs e2fsck -y's $(said lost 'phone-initramfs: userdata: e2fsck -y: ' | wc -l) lines), the orphan file e2fsck left unusable made anew, the kernel took it (no EXT4-fs error, no second pass), then factory reset done; the screens $seen then the restart ended QEMU"
	else
		result lost-log FAIL "the repairs: '$repairs'; the kernel: '${refused:-no EXT4-fs error}'; the screens $seen; qemu exited with $(cat "$w/lost/code") $(cat "$w/lost/ended" 2> /dev/null); the initramfs: $(said lost 'phone-(initramfs: (rescue mode: [^O]|userdata: [^e])|wipe: )' | sed 's/^.*phone-/phone-/' | tr '\n' ';')"
	fi
	pull "$disk" "$w/lost/erased"
	magic=$(at "$disk" userdata 1080 2)
	left_m=$(found "$disk" "$mino" "$w/marker") left_n=$(found "$disk" "$nino" "$w/network")
	if [ "$magic" = 53ef ] && [ -s "$w/lost/erased/uuid" ] && [ "$(cat "$w/lost/erased/uuid")" = "$(cat "$w/before/uuid")" ] &&
		[ ! -e "$w/lost/erased/marker" ] && [ ! -e "$w/lost/erased/network" ] && [ -z "$left_m$left_n" ] &&
		[ ! -s "$w/lost/erased/lost+found" ] && [ ! -e "$w/lost/erased/slots/wipe" ]; then
		result lost-inplace PASS "emptied in place, never made anew (UUID $(cat "$w/before/uuid") kept), the user's file and the Wi-Fi network gone (inodes $mino and $nino named nowhere), lost+found empty, the request (slots/wipe/) gone"
	else
		result lost-inplace FAIL "the primary superblock's magic: $magic; UUID before $(cat "$w/before/uuid"), after '$(cat "$w/lost/erased/uuid")'; the user's file ${left_m:-gone}, the network ${left_n:-gone}; lost+found: $(tr '\n' ' ' < "$w/lost/erased/lost+found"); slots/wipe/ $([ -e "$w/lost/erased/slots/wipe" ] && echo 'still there' || echo gone)"
	fi
	back=$(said lost 'phone-initramfs: rescue mode: the persistent area the repair moved into lost\+found \(#[0-9]+\) is back as slots/' |
		sed 's/^.*lost+found (\(#[0-9]*\)).*$/\1/' | head -n 1)
	how="the repair left it where it was"
	[ -n "$back" ] && how="the repair had moved it into lost+found as $back, moved back before the erase"
	if [ -n "$(slotsum "$w/before")" ] && [ "$(slotsum "$w/lost/erased")" = "$(slotsum "$w/before")" ]; then
		result lost-persist PASS "slots/ byte for byte ($(slotsum "$w/before" | awk '{print $2}' | tr '\n' ' ')): $how"
	else
		result lost-persist FAIL "slots/ before: $(slotsum "$w/before" | awk '{print $2}' | tr '\n' ' '); after: $(slotsum "$w/lost/erased" | awk '{print $2}' | tr '\n' ' '); the initramfs: $(said lost 'phone-initramfs: rescue mode: ' | sed 's/^.*phone-initramfs: rescue mode: //' | tr '\n' ';')"
	fi
	note lost "the rescue boot's log $(said lost "$lost" > /dev/null && echo says || echo 'does not say') the device's keys and certificates are lost; after the erase the device key is $(pub "$w/lost/erased" || echo none), slots/ holds $(slotsum "$w/lost/erased" | awk '{print $2}' | tr '\n' ' ')(before: $(slotsum "$w/before" | awk '{print $2}' | tr '\n' ' '))"
	boot "$disk" lost-after "$slotup" "expect:$up"
	pull "$disk" "$w/lost/after"
	came lost lost-after
	before_pub=$(pub "$w/before") after_pub=$(pub "$w/lost/after")
	id=${after_pub#* } told=$(cat "$w/lost/after/identity-told" 2> /dev/null)
	remade_line=$(said lost-after "device key: made anew where there had been one \\(.*\\): the device's ID is now $id," | head -n 1)
	if [ -z "$after_pub" ]; then
		result lost-identity FAIL "no device key after the next boot"
	elif [ "$after_pub" = "$before_pub" ]; then
		if [ -z "$(remade "$w/lost/after")" ] && [ -z "$told" ]; then
			result lost-identity PASS "the repair kept the device key ($after_pub): no record of a key made anew, nothing told"
		else
			result lost-identity FAIL "the device key kept ($after_pub), yet a record of a key made anew '$(remade "$w/lost/after")', the Shell's mark '$told'"
		fi
	elif [ "$(remade "$w/lost/after")" = "$id" ]; then
		result lost-identity PASS "the device key the repair lost made anew ($after_pub, before $before_pub): recorded in keystore/device-remade.json with the new key's ID"
	else
		result lost-identity FAIL "the device key made anew ($after_pub, before $before_pub): the record '$(remade "$w/lost/after")'"
	fi
	# The keystore says it into the journal, which is neither on the console
	# nor kept; the Shell runs only with phone.gui=1, which these boots lack.
	note lost "the keystore's line on the console: ${remade_line:-none}; the Shell's mark (shell/identity-told): ${told:-none}"
	same=$(ids "$w/before" | grep ' factory/' | while read -r s f; do [ "$(sha256sum < "$w/lost/after/$f" 2> /dev/null | cut -d ' ' -f 1)" = "$s" ] && echo "$f"; done | grep -c .)
	note lost "after the next boot: $same of factory/'s $(ids "$w/before" | grep -c ' factory/') files as before; the next boot's data check: $(said lost-after 'phone-initramfs: userdata: (not unmounted cleanly|checked)' | sed 's/^.*userdata: //' | tr '\n' ';' | grep . || echo none); its record: $(tr '\n' ' ' < "$w/lost/after/slots/data-check" 2> /dev/null)"
else
	result lost-setup FAIL "the user's files did not read back, the overwritten first MiB still holds an ext4 magic, or misc's boot-recovery did not"
fi
rm -f "$disk" "$disk.flash"

# lostboot
disk=$w/lostboot.img
cp --sparse=always "$first" "$disk" && cp "$first.flash" "$disk.flash"
if fs "$disk" userdata "write $w/record slots/antitheft.json" w && user "$disk" && pull "$disk" "$w/lostboot/before" &&
	cmp -s "$w/lostboot/before/slots/antitheft.json" "$w/record" && put "$disk" userdata 0 "$w/garbage" && [ "$(at "$disk" userdata 1080 2)" != 53ef ]; then
	echo "lostboot: a stand-in anti-theft record in slots/, the data partition's first MiB overwritten (random.seed(6490))" >> "$log"
	boot "$disk" lostboot "$slotup" "expect:$up"
	pull "$disk" "$w/lostboot/after"
	back=$(said lostboot 'phone-initramfs: userdata: the persistent area a repair moved into lost\+found \(#[0-9]+\) is back as slots/' |
		sed 's/^.*lost+found (\(#[0-9]*\)).*$/\1/' | head -n 1)
	how="the repair left slots/ where it was: the move back not exercised"
	[ -n "$back" ] && how="the repair moved slots/ into lost+found as $back, slot-init moved it back"
	if said lostboot "phone-initramfs: userdata: its superblock is damaged: repairing $dev from its backup" > /dev/null &&
		said lostboot 'phone-initramfs: userdata: checked and repaired' > /dev/null && ! said lostboot 'phone-initramfs: userdata: no slots/' > /dev/null &&
		! said lostboot 'phone-initramfs: (cannot write the boot state|cannot mount the data partition)' > /dev/null; then
		result lostboot-log PASS "repaired from a backup at the start, $how"
	else
		result lostboot-log FAIL "the initramfs: $(said lostboot 'phone-initramfs: (userdata|cannot)' | sed 's/^.*phone-initramfs: //' | tr '\n' ';')"
	fi
	missing=$(cd "$w/lostboot/before/slots" && find . -type f ! -name data-check | sort | while read -r f; do [ -e "$w/lostboot/after/slots/$f" ] || printf '%s ' "$f"; done)
	if cmp -s "$w/lostboot/after/slots/antitheft.json" "$w/record" && [ -s "$w/lostboot/after/slots/boot" ] && [ -z "$missing" ] &&
		[ ! -e "$w/lostboot/after/slots.lost" ]; then
		result lostboot-persist PASS "the record byte for byte in slots/, with every file slots/ had ($(cd "$w/lostboot/after/slots" && find . -type f | sort | tr '\n' ' ')), no slots.lost"
	else
		result lostboot-persist FAIL "slots/ after: $(cd "$w/lostboot/after/slots" 2> /dev/null && find . -type f | sort | tr '\n' ' '); the record $(cmp -s "$w/lostboot/after/slots/antitheft.json" "$w/record" && echo 'as it was' || echo 'not there or changed'); missing: ${missing:-none}; slots.lost: $(tr '\n' ' ' < "$w/lostboot/after/slots.lost" 2> /dev/null)"
	fi
	note lostboot "lost+found after the boot: $(tr '\n' ' ' < "$w/lostboot/after/lost+found"); slots/ as before, byte for byte: $(cd "$w/lostboot/before/slots" && find . -type f | sort | while read -r f; do cmp -s "$f" "$w/lostboot/after/slots/$f" && printf '%s ' "$f"; done)"
	came lostboot lostboot
else
	result lostboot-setup FAIL "the record or the user's files did not read back, or the overwritten first MiB still holds an ext4 magic"
fi
rm -f "$disk" "$disk.flash"

# twice
disk=$w/twice.img
cp --sparse=always "$first" "$disk" && cp "$first.flash" "$disk.flash"
if tworepairs "$disk" mark; then
	echo "twice: slots/ (the record in it) named only as lost+found/#301, a boot state in lost+found/#300, the Shell's mark in phone/shell/" >> "$log"
	boot "$disk" twice "$slotup" "expect:$anyup"
	pull "$disk" "$w/twice/after"
	if said twice 'phone-initramfs: userdata: no slots/, and 2 directories in lost\+found hold a boot state \(#300 #301\): which one is the persistent area is not known' > /dev/null &&
		! said twice 'is back as slots/' > /dev/null && [ "$(sed -n 's/^\(why\|found\)=//p' "$w/twice/after/slots.lost" 2> /dev/null | tr '\n' ';')" = 'several;#300 #301;' ] &&
		fs "$disk" userdata "cat lost+found/#301/antitheft.json" | cmp -s - "$w/record"; then
		result twice-log PASS "none moved back or made, said; slots.lost: $(tr '\n' ' ' < "$w/twice/after/slots.lost"); the record in lost+found/#301 as it was"
	else
		result twice-log FAIL "the initramfs: $(said twice 'phone-initramfs: (userdata|cannot)' | sed 's/^.*phone-initramfs: //' | tr '\n' ';'); slots.lost: $(tr '\n' ' ' < "$w/twice/after/slots.lost" 2> /dev/null)"
	fi
	note twice "after the boot slots/ is $([ -d "$w/twice/after/slots" ] && echo "there, made during the boot, holding: $(cd "$w/twice/after/slots" && find . -type f | sort | tr '\n' ' ')" || echo 'not there'); the boot's health check: $(said twice "$up" | tail -n 1 | sed 's/^.*\(Finished\|Failed\)/\1/' | grep . || echo 'not run')"
	came twice twice "$anyup"
	if asked "$disk"; then
		boot "$disk" twice-rescue 'expect:phone-initramfs: rescue mode: asked' choose:wipe choose:wipe \
			'expect:phone-initramfs: rescue mode: factory reset (done|failed|refused)' choose:ok
		pull "$disk" "$w/twice/rescued"
		seen=$(screens twice-rescue)
		if said twice-rescue 'phone-initramfs: rescue mode: factory reset refused, nothing erased: .*lost its persistent area after a repair \(slots\.lost\), and the phone was bound to an account' > /dev/null &&
			[ "${seen#main: chose wipe;wipe: chose wipe;busy wiping;message no-persist;}" != "$seen" ] &&
			cmp -s "$w/twice/rescued/marker" "$w/marker" && cmp -s "$w/twice/rescued/slots.lost" "$w/twice/after/slots.lost" &&
			fs "$disk" userdata "cat lost+found/#301/antitheft.json" | cmp -s - "$w/record" &&
			fs "$disk" userdata "cat phone/shell/antitheft.json" | cmp -s - "$w/mark"; then
			result twice-refused PASS "the erase refused, nothing erased: the screens $seen the user's file, slots.lost, the mark and the record in lost+found/#301 as they were"
		else
			result twice-refused FAIL "the screens: $seen; the initramfs: $(said twice-rescue 'phone-initramfs: rescue mode: ' | sed 's/^.*rescue mode: //' | tr '\n' ';'); the user's file $(cmp -s "$w/twice/rescued/marker" "$w/marker" && echo there || echo gone)"
		fi
	else
		result twice-refused FAIL "misc's boot-recovery did not read back"
	fi
else
	result twice-setup FAIL "the record, lost+found/#300 and #301, the mark or the user's files did not read back, or slots/ is still named"
fi
rm -f "$disk" "$disk.flash"

# unbound
disk=$w/unbound.img
cp --sparse=always "$first" "$disk" && cp "$first.flash" "$disk.flash"
if tworepairs "$disk"; then
	echo "unbound: as twice, no mark in phone/shell/" >> "$log"
	boot "$disk" unbound "$slotup" "expect:$anyup"
	pull "$disk" "$w/unbound/after"
	if [ "$(sed -n 's/^\(why\|found\)=//p' "$w/unbound/after/slots.lost" 2> /dev/null | tr '\n' ';')" = 'several;#300 #301;' ]; then
		result unbound-log PASS "slots.lost: $(tr '\n' ' ' < "$w/unbound/after/slots.lost")"
	else
		result unbound-log FAIL "the initramfs: $(said unbound 'phone-initramfs: (userdata|cannot)' | sed 's/^.*phone-initramfs: //' | tr '\n' ';'); slots.lost: $(tr '\n' ' ' < "$w/unbound/after/slots.lost" 2> /dev/null)"
	fi
	came unbound unbound "$anyup"
	if asked "$disk"; then
		boot "$disk" unbound-rescue 'expect:phone-initramfs: rescue mode: asked' choose:wipe choose:wipe \
			'expect:phone-initramfs: rescue mode: factory reset (done|failed|refused)' choose:ok
		pull "$disk" "$w/unbound/rescued"
		seen=$(screens unbound-rescue)
		if said unbound-rescue 'phone-initramfs: rescue mode: .*lost its persistent area after a repair \(slots\.lost\), and no binding is known on it' > /dev/null &&
			said unbound-rescue 'phone-initramfs: rescue mode: factory reset done' > /dev/null &&
			[ "$seen" = 'main: chose wipe;wipe: chose wipe;busy wiping;message wiped;busy reboot;' ] &&
			[ ! -e "$w/unbound-rescue/ended" ] && [ "$(cat "$w/unbound-rescue/code")" = 0 ] &&
			[ ! -e "$w/unbound/rescued/marker" ] && [ ! -s "$w/unbound/rescued/lost+found" ] &&
			[ -n "$(pub "$w/before")" ] && [ "$(pub "$w/unbound/rescued")" = "$(pub "$w/before")" ] &&
			[ -d "$w/unbound/rescued/slots" ] && [ ! -e "$w/unbound/rescued/slots/wipe" ] &&
			cmp -s "$w/unbound/rescued/slots.lost" "$w/unbound/after/slots.lost"; then
			result unbound-erased PASS "no binding known, erased: the screens $seen then the restart ended QEMU; the user's file gone, lost+found empty, the device key $(pub "$w/before") as before, slots/ there without the request, slots.lost as it was"
		else
			result unbound-erased FAIL "the screens: $seen; qemu exited with $(cat "$w/unbound-rescue/code") $(cat "$w/unbound-rescue/ended" 2> /dev/null); the initramfs: $(said unbound-rescue 'phone-(initramfs: rescue mode: |wipe: )' | sed 's/^.*phone-/phone-/' | tr '\n' ';'); the user's file $([ -e "$w/unbound/rescued/marker" ] && echo there || echo gone); lost+found: $(tr '\n' ' ' < "$w/unbound/rescued/lost+found" 2> /dev/null); the device key '$(pub "$w/unbound/rescued")'; slots/ $([ -d "$w/unbound/rescued/slots" ] && echo there || echo 'not there')$([ -e "$w/unbound/rescued/slots/wipe" ] && echo ', the request still in it'); slots.lost: $(tr '\n' ' ' < "$w/unbound/rescued/slots.lost" 2> /dev/null)"
		fi
		boot "$disk" unbound-after "$slotup" "expect:$anyup"
		came unbound-after unbound-after "$anyup"
	else
		result unbound-erased FAIL "misc's boot-recovery did not read back"
	fi
else
	result unbound-setup FAIL "the record, lost+found/#300 and #301 or the user's files did not read back, slots/ is still named, or a mark is there"
fi
rm -f "$disk" "$disk.flash" "$first" "$first.flash" "$src/uboot.img" "$src/pflash1.img" "$w/garbage" "$w/zero"

if [ $failed = 0 ]; then
	echo "PHONE-RESCUEERASE-TEST-RESULT: PASS" | tee -a "$log"
else
	echo "PHONE-RESCUEERASE-TEST-RESULT: FAIL" | tee -a "$log"
fi
exit $failed
