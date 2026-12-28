#!/bin/sh
# Run inside `kas-container shell`: the state partition on QEMU
# (43-phone-partitions.md §8.7 "The state partition", §8.4), on copies of
# the A/B disk image with a USB keyboard. qemu-rescue.py follows each
# boot's console and works rescue mode's screens through QMP; each boot
# ends with the guest (-no-reboot) or with QMP's quit, which leaves the disk
# as a power cut does:
#   up       the first boot, up to the health check, then cut off: the state
#            partition left with its journal to replay
#   repair   a copy of it, the journal replayed and an anti-theft record put
#            on the state partition, then its primary superblock zeroed (its
#            first backup intact): the initramfs repairs it from the backup
#            (e2fsck -f -y), the same slot comes up, the boot state and the
#            record are what they were
#   rescue   a fresh copy whose state partition's first MiB is zeroed but
#            for F2FS's magic (another file system: Android's data, say):
#            rescue mode with reason state, its log naming the device; erase
#            and install both show no-state and change neither the data
#            partition (a file put there) nor the state partition's bytes;
#            powered off from it
#   once     the copy as the cut left it: the next boot checks the state
#            partition once, though it mounts it twice
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/statepart-test
log=/work/build/qemu-statepart.log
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
# The A/B disk is the only virtio disk, the state partition its first.
dev=/dev/vda1
# The system up: phone-ota-good.service done, healthy or not. PID 1 logs it
# to the kernel's log (kmsg below): its status lines stop on a serial
# console once the login prompt is there.
up='(Finished|Failed to start) .*(phone-ota-good|Mark the running)'

failed=0
result() {
	echo "PHONE-STATEPART-TEST: $1: $2 ($3)" | tee -a "$log"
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

# extract <disk> <partition> <file>: the partition copied into <file>, as it is.
extract() {
	# shellcheck disable=SC2046 # the offset and the size
	set -- $(part "$1" "$2") "$1" "$3"
	dd if="$3" of="$4" bs=1M iflag=skip_bytes,count_bytes skip="$1" count="$2" 2> /dev/null
}

# fs <disk> <partition> <debugfs request> [w]: debugfs on a copy of the
# partition, its journal replayed first as the next mount would replay it
# (a boot cut off leaves one); w: the copy written back.
fs() {
	extract "$1" "$2" "$w/$2.img"
	"$e2fsck" -y -E journal_only "$w/$2.img" > /dev/null 2>&1 || [ $? -lt 4 ] || echo "qemu-statepart: the $2 partition's journal was not replayed" >&2
	if [ "${4:-}" = w ]; then
		"$debugfs" -w -R "$3" "$w/$2.img" > /dev/null 2>&1
		put "$1" "$2" 0 "$w/$2.img"
	else
		"$debugfs" -R "$3" "$w/$2.img" 2> /dev/null
	fi
	rm -f "$w/$2.img"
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

# sum <disk> <partition>: the SHA-256 of the partition's bytes.
sum() {
	# shellcheck disable=SC2046 # the offset and the size
	set -- $(part "$1" "$2") "$1"
	dd if="$3" bs=1M iflag=skip_bytes,count_bytes skip="$1" count="$2" 2> /dev/null | sha256sum | cut -d ' ' -f 1
}

# boot <disk> <name> <qemu-rescue.py step>...: one boot of the disk to its
# end, its console in $w/<name>/console.log and as the host reads it
# (qemu-console.py) in $w/<name>/text, QEMU's exit code in $w/<name>/code;
# one whose steps fail, or that still runs 60 s after them, is ended there
# ($w/<name>/ended). With reboot empty a reset boots again rather than
# ending QEMU. The run lasts as long as the machine works; a cut-off is said
# as a failure, <name>-run (qemu-boot.sh).
reboot=-no-reboot
boot() {
	disk=$1 name=$2 d=$w/$2
	shift 2
	mkdir -p "$d"
	start=$(date +%s)
	qemu_start "$name" "$d/console.log" "$disk" "$conf" "$disk" nographic novga slirp \
		bootparams="printk.devkmsg=on systemd.log_target=kmsg systemd.log_ratelimit_kmsg=0" \
		qemuparams="$reboot -qmp unix:$d/qmp.sock,server,nowait -device qemu-xhci,id=xhci -device usb-kbd,bus=xhci.0,id=kbd"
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
		grep -a -E -e 'phone-initramfs: ' -e 'phone-rescue: screen' -e 'EXT4-fs \(vda1\)' -e 'reboot: ' -e "$up" "$d/text"
	} >> "$log"
	[ -z "$qemu_cut" ] || { result "$name-run" FAIL "$qemu_cut"; rc=1; }
	return $rc
}

# said <boot> <regex>: the lines of that boot's console matching it.
said() { grep -a -E "$2" "$w/$1/text"; }

# slot <boot>: the slot the initramfs opened.
slot() { said "$1" 'phone-initramfs: slot [ab] \(.*verified' | sed -n 's/^.*phone-initramfs: slot \([ab]\) (.*$/\1/p' | tail -n 1; }

disk=$w/statepart.rootfs.wic
cp --sparse=always "$image" "$disk" || exit 2
boot "$disk" up 'expect:phone-initramfs: slot a \(.*verified' "expect:$up" quit
if [ "$(slot up)" = a ] && said up "$up" > /dev/null; then
	result up PASS "slot a came up, then the power was cut"
else
	result up FAIL "the first boot did not come up: $(tail -n 1 "$w/up/steps.log")"
fi
cut=$w/once.rootfs.wic
cp --sparse=always "$disk" "$cut"

# repair
printf '{\n  "account": "statepart-test",\n  "email": "o***@example.com",\n  "device": "qemu-statepart",\n  "token": "statepart-token",\n  "since": 1797000000,\n  "locked": "data"\n}\n' > "$w/antitheft.json"
chmod 600 "$w/antitheft.json"
fs "$disk" state "write $w/antitheft.json antitheft.json" w
theft=$(sha256sum < "$w/antitheft.json" | cut -d ' ' -f 1)
theft_before=$(fs "$disk" state "cat antitheft.json" | sha256sum | cut -d ' ' -f 1)
boot_before=$(fs "$disk" state "cat boot")
extract "$disk" state "$w/state.img"
bs=$("$dumpe2fs" -h "$w/state.img" 2> /dev/null | sed -n 's/^Block size: *//p')
backup=$("$dumpe2fs" "$w/state.img" 2> /dev/null | sed -n 's/^ *Backup superblock at \([0-9]*\).*/\1/p' | head -n 1)
rm -f "$w/state.img"
head -c 1024 /dev/zero > "$w/zero"
put "$disk" state 1024 "$w/zero"
primary=$(at "$disk" state 1080 2)
second=$(at "$disk" state $((${backup:-0} * ${bs:-0} + 56)) 2)
if [ -n "$backup" ] && [ "$primary" = 0000 ] && [ "$second" = 53ef ]; then
	echo "the state partition's primary superblock zeroed; its first backup at block $backup ($bs-byte blocks)" >> "$log"
	boot "$disk" repair 'expect:phone-initramfs: (slot [ab] \(.*verified|rescue mode: )' "expect:$up|phone-rescue: screen main" quit
	lines=$(said repair 'phone-initramfs: state: e2fsck -y: ' | wc -l)
	if said repair "phone-initramfs: state: the superblock of the ext4 on $dev is damaged, its backup is not: not made anew" > /dev/null &&
		said repair "phone-initramfs: state: its superblock is damaged: repairing $dev from its backup" > /dev/null &&
		[ "$lines" -gt 0 ] && said repair 'phone-initramfs: state: checked and repaired' > /dev/null &&
		[ "$(at "$disk" state 1080 2)" = 53ef ]; then
		result repair PASS "repaired from the backup at block $backup, e2fsck -f -y's $lines lines in the kernel log, the primary superblock back"
	else
		result repair FAIL "the initramfs: $(said repair 'phone-initramfs: (state: [^e]|rescue mode: )' | sed 's/^.*phone-initramfs: //' | tr '\n' ';'); the primary superblock's magic: $(at "$disk" state 1080 2)"
	fi
	if [ "$(slot repair)" = "$(slot up)" ] && said repair "$up" > /dev/null; then
		result slot PASS "slot $(slot repair) came up, as before"
	else
		result slot FAIL "slot '$(slot repair)' opened, '$(slot up)' before; the system $(said repair "$up" > /dev/null && echo came || echo did not come) up"
	fi
	boot_after=$(fs "$disk" state "cat boot")
	if [ -n "$boot_before" ] && [ "$boot_after" = "$boot_before" ]; then
		result boot-state PASS "$(echo "$boot_after" | head -n 4 | tr '\n' ' ')"
	else
		result boot-state FAIL "before: $(echo "$boot_before" | tr '\n' ' '); after: $(echo "$boot_after" | tr '\n' ' ')"
	fi
	theft_after=$(fs "$disk" state "cat antitheft.json" | sha256sum | cut -d ' ' -f 1)
	if [ "$theft_before" = "$theft" ] && [ "$theft_after" = "$theft" ]; then
		result antitheft PASS "the anti-theft record byte for byte"
	else
		result antitheft FAIL "the record's SHA-256: written $theft, before $theft_before, after $theft_after"
	fi
else
	result repair FAIL "no backup superblock to repair from (block '$backup', $bs-byte blocks: $second), or the primary not zeroed ($primary)"
fi
rm -f "$disk" "$w/zero"

# rescue
disk=$w/rescue.rootfs.wic
cp --sparse=always "$image" "$disk" || exit 2
echo "the user's notes" > "$w/marker"
fs "$disk" data "write $w/marker statepart-marker" w
head -c 1048576 /dev/zero > "$w/other"
printf '\020\040\365\362' | dd of="$w/other" bs=1 seek=1024 conv=notrunc 2> /dev/null
put "$disk" state 0 "$w/other"
state_sum=$(sum "$disk" state)
data_sum=$(sum "$disk" data)
steps=0
reboot=
boot "$disk" rescue 'expect:phone-rescue: screen main' choose:wipe choose:ok choose:install choose:ok choose:poweroff || steps=1
reboot=-no-reboot
if said rescue "phone-initramfs: state: $dev holds another file system" > /dev/null &&
	said rescue 'phone-initramfs: no system slot can be verified without the state partition' > /dev/null &&
	said rescue 'phone-initramfs: rescue mode: state$' > /dev/null && [ -z "$(slot rescue)" ]; then
	result reason PASS "rescue mode: state, no slot opened"
else
	result reason FAIL "$(said rescue 'phone-initramfs: (state: |rescue mode|no system slot|slot [ab])' | sed 's/^.*phone-initramfs: //' | tr '\n' ';')"
fi
if said rescue "phone-initramfs: rescue mode: the state partition $dev does not mount: no factory reset or install here" > /dev/null &&
	said rescue "phone-initramfs: state: $dev does not mount" > /dev/null; then
	result device PASS "the log names $dev"
else
	result device FAIL "no line naming $dev"
fi
seen=$(said rescue 'phone-rescue: screen (main: chose [a-z]+|message [a-z-]+, selected)' | sed 's/^.*phone-rescue: screen //; s/, selected.*$//' | tr '\n' ';')
if [ "$seen" = 'main: chose wipe;message no-state;main: chose install;message no-state;main: chose poweroff;' ]; then
	result no-state PASS "erase and install each answered with the no-state screen"
else
	result no-state FAIL "the screens: $seen"
fi
if [ "$(sum "$disk" state)" = "$state_sum" ] && [ "$(sum "$disk" data)" = "$data_sum" ] &&
	fs "$disk" data "stat statepart-marker" | grep -q Inode; then
	result unchanged PASS "the state partition's bytes and the data partition with its file as they were"
else
	result unchanged FAIL "the state partition $([ "$(sum "$disk" state)" = "$state_sum" ] && echo as it was || echo changed), the data partition $([ "$(sum "$disk" data)" = "$data_sum" ] && echo as it was || echo changed)"
fi
# Without -no-reboot a restart (sysrq's b) boots again: QEMU ending by
# itself after one boot is the power-off.
boots=$(said rescue 'phone-initramfs: command line: ' | wc -l)
if [ $steps = 0 ] && [ ! -e "$w/rescue/ended" ] && [ "$(cat "$w/rescue/code")" = 0 ] && [ "$boots" = 1 ] &&
	said rescue 'phone-rescue: screen busy poweroff' > /dev/null && said rescue 'reboot: Power down' > /dev/null; then
	result poweroff PASS "powered off from rescue mode: the kernel's power-down, QEMU ended by itself after one boot"
else
	result poweroff FAIL "the steps: $(tail -n 1 "$w/rescue/steps.log"); qemu exited with $(cat "$w/rescue/code") $(cat "$w/rescue/ended" 2> /dev/null), $boots boots"
fi
rm -f "$disk" "$w/other"

# once
extract "$cut" state "$w/state.img"
sb=$("$dumpe2fs" -h "$w/state.img" 2> /dev/null | grep -a -o -e ' needs_recovery' -e '^Filesystem state: *not clean' | tr -s ' ' | tr '\n' ',')
rm -f "$w/state.img"
if [ -n "$sb" ]; then
	boot "$cut" once 'expect:phone-initramfs: (slot [ab] \(.*verified|rescue mode: )' "expect:$up|phone-rescue: screen main" quit
	checks=$(said once "phone-initramfs: state: not unmounted cleanly \(the phone switched off or crashed\): checking $dev" | wc -l)
	ends=$(said once 'phone-initramfs: state: (checked, nothing to repair|checked and repaired|not repaired)')
	mounts=$(said once 'EXT4-fs \(vda1\): mounted filesystem' | wc -l)
	if [ "$checks" = 1 ] && [ "$(echo "$ends" | grep -c .)" = 1 ] && [ "$mounts" -ge 2 ] &&
		[ "$(slot once)" = a ] && said once "$up" > /dev/null; then
		result once PASS "left unclean (${sb%,}), checked once over $mounts mounts: $(echo "$ends" | sed 's/^.*phone-initramfs: //'); slot a came up"
	else
		result once FAIL "$checks checks and $mounts mounts of the state partition; $(said once 'phone-initramfs: state: ' | sed 's/^.*phone-initramfs: //' | tr '\n' ';'); slot '$(slot once)'"
	fi
else
	result once FAIL "the cut left the state partition clean, nothing to check"
fi
rm -f "$cut"

if [ $failed = 0 ]; then
	echo "PHONE-STATEPART-TEST-RESULT: PASS" | tee -a "$log"
else
	echo "PHONE-STATEPART-TEST-RESULT: FAIL" | tee -a "$log"
fi
exit $failed
