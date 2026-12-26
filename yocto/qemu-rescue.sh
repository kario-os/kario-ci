#!/bin/sh
# Run inside `kas-container shell`: rescue mode's test (43-phone-partitions.md
# §8.4) on a copy of the A/B disk image, kept across boots, with a USB
# keyboard (the phone's keys: volume down and power) and a USB stick (FAT)
# holding the build's bundle. qemu-rescue.py works the screens from the
# console through QMP. Each boot ends with the guest (-no-reboot):
#   count    three boots of the good slot that never come up healthy (no
#            display), stopped once the slot is open; the state partition
#            counts them
#   boots    the fourth comes to rescue mode by itself; powered off from it
#   keys     the keys held: the boot logs shown, saved to the stick; the
#            bundle installed from it; restarted
#   trial    the installed slot (b) boots on trial
#   wipe     the keys again: the factory reset asked and cancelled, then
#            done; the data partition is made anew, the device's key kept;
#            a second disk's frp (qemu-frp.py), "Allow OEM unlocking" on
#            before, is off after it
#   zh       the keys again, the Shell's copy of the language zh-Hans on the
#            state partition: the Chinese glyphs loaded, the main screen's
#            title Chinese, the display dumped (rescue-test/zh/main.ppm)
# and on the flip (QEMU's second display, id=outer, in its qemuboot.conf):
#   outer-zh the keys again, the copy still there: the outer display says
#            rescue mode is on and to open the lid in Chinese, its dump the
#            picture phone-rescue logged (rescue-test/outer-zh/outer.ppm)
#   outer    the copy taken away: the same in English and Chinese
#            (rescue-test/outer/outer.ppm)
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/rescue-test
log=/work/build/qemu-rescue.log
rm -rf "$w" && mkdir -p "$w"
: > "$log"
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
disk=$w/rescue-disk.rootfs.wic
cp "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.wic)" "$disk"
native=tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
tool() { command -v "$1" || ls "$native/usr/sbin/$1" "$native/usr/bin/$1" "$native/sbin/$1" 2> /dev/null | head -n 1; }
debugfs=$(tool debugfs)
e2fsck=$(tool e2fsck)
mkfsvfat=$(tool mkfs.vfat)
mcopy=$(tool mcopy)
mdir=$(tool mdir)
export MTOOLS_SKIP_CHECK=1
stick=$w/stick.img
bundle=$(readlink -f $deploy/phone-bundle-qemuarm64.raucb)
dd if=/dev/zero of="$stick" bs=1M count=0 seek=$(($(stat -c %s "$bundle") / 1048576 + 64)) 2> /dev/null
"$mkfsvfat" -n KARIO "$stick" > /dev/null
"$mcopy" -i "$stick" "$bundle" ::/phone.raucb

failed=0
result() {
	echo "PHONE-RESCUE-TEST: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

# part <name>: "<first byte> <size in bytes>" of a GPT partition of the disk.
part() {
	python3 - "$disk" "$1" << 'EOF'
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

# fs <partition> <debugfs request> [w]: debugfs on a copy of the partition
# (w: written back).
fs() {
	# shellcheck disable=SC2046 # the offset and the size
	set -- $(part "$1") "$1" "$2" "${3:-}"
	dd if="$disk" of="$w/$3.img" bs=1M iflag=skip_bytes,count_bytes skip="$1" count="$2" 2> /dev/null
	if [ "$5" = w ]; then
		# A boot that ended with the partition mounted left its journal to
		# replay; the kernel's replay at the next mount would put back what
		# the journal holds over what debugfs writes, so it is replayed first.
		"$e2fsck" -y -E journal_only "$w/$3.img" > /dev/null 2>&1 || [ $? -lt 4 ] || echo "qemu-rescue: the $3 partition's journal was not replayed" >&2
		"$debugfs" -w -R "$4" "$w/$3.img" > /dev/null 2>&1
		dd if="$w/$3.img" of="$disk" bs=1M oflag=seek_bytes seek="$1" conv=notrunc 2> /dev/null
	else
		"$debugfs" -R "$4" "$w/$3.img" 2> /dev/null
	fi
}

# boot <name> <vga|novga> <qemu-rescue.py step>...: one boot to its end,
# the steps worked from its console ($w/<name>/console.log); extra is more
# of QEMU's arguments. The run lasts as long as the machine works; a
# cut-off is said as a failure, <name>-run (qemu-boot.sh).
extra=
boot() {
	d=$w/$1 name=$1
	vga=
	[ "$2" = novga ] && vga=novga
	shift 2
	mkdir -p "$d"
	echo "=== boot $d" >> "$log"
	# shellcheck disable=SC2086 # no word for a display
	qemu_start "$name" "$d/console.log" "$disk" "$conf" "$disk" nographic $vga slirp bootparams="printk.devkmsg=on" \
		qemuparams="-no-reboot -qmp unix:$d/qmp.sock,server,nowait -device qemu-xhci,id=xhci -device usb-kbd,bus=xhci.0,id=kbd -drive if=none,id=stick,format=raw,file=$stick -device usb-storage,bus=xhci.0,drive=stick${extra:+ $extra}"
	# shellcheck disable=SC2154 # set by qemu_start (qemu-boot.sh)
	qemu=$qemu_pid
	python3 "$here"/qemu-rescue.py "$d/console.log" "$d/qmp.sock" "$qemu" "$@" > "$d/steps.log" 2>&1
	steps=$?
	qemu_end
	cat "$d/steps.log" >> "$log"
	grep -a -e 'phone-rescue' -e 'rescue mode' -e 'phone-initramfs: slot' "$d/console.log" >> "$log"
	[ -z "$qemu_cut" ] || { result "$name-run" FAIL "$qemu_cut"; steps=1; }
	return $steps
}

for n in 1 2 3; do
	if boot count$n novga 'expect:phone-initramfs: slot a \(.*verified' quit; then
		got=$(fs state "cat rescue")
		[ "$got" = "unhealthy=$n" ] && result count$n PASS "$got" || result count$n FAIL "the state partition's count is '$got'"
	else
		result count$n FAIL "slot a did not open"
	fi
done
if boot boots novga 'expect:rescue mode: boots \(3 boots\)' 'expect:phone-rescue: screen main' choose:poweroff; then
	got=$(fs state "cat rescue")
	[ -z "$got" ] && result boots PASS "rescue mode after 3 boots, the count gone" || result boots FAIL "the count is '$got'"
else
	result boots FAIL "no rescue mode after 3 unhealthy boots"
fi

if boot keys vga hold \
	choose:logs 'expect:phone-rescue: screen view, line 1 of' key:pgdn 'expect:phone-rescue: screen view, line' key:esc \
	choose:save 'expect:the boot logs saved in kario-rescue-' choose:ok \
	choose:install choose:phone.raucb choose:install 'expect:rescue mode: phone.raucb installed' choose:ok \
	choose:reboot; then
	saved=$("$mdir" -b -i "$stick" :: 2> /dev/null | grep kario-rescue- | head -n 1)
	if [ -n "$saved" ] && "$mdir" -b -i "$stick" "$saved" 2> /dev/null | grep -q kernel.txt; then
		result save PASS "${saved#::/} on the stick"
	else
		result save FAIL "no boot logs on the stick"
	fi
	got=$(fs state "cat boot")
	echo "$got" | grep -qx 'slot=b' && result install PASS "slot b primary" || result install FAIL "the boot state: $(echo "$got" | tr '\n' ' ')"
else
	result keys FAIL "rescue mode's steps ($(tail -n 1 $w/keys/steps.log))"
fi
if boot trial vga 'expect:phone-initramfs: slot b \(.*verified' quit; then
	result trial PASS "slot b opened"
else
	result trial FAIL "slot b did not open"
fi

echo "the user's notes" > "$w/marker"
fs data "write $w/marker rescue-marker" w
python3 "$here"/qemu-frp.py make "$w/frp.img" 1
extra="-drive if=virtio,format=raw,file=$w/frp.img"
if boot wipe vga hold choose:wipe choose:cancel 'expect:phone-rescue: screen main' choose:wipe choose:wipe \
	'expect:rescue mode: OEM unlocking off: phone-oemunlock: not allowed' 'expect:rescue mode: factory reset done' choose:ok; then
	if fs data "stat rescue-marker" | grep -q Inode; then
		result wipe FAIL "the data partition still has the user's file"
	elif [ "$(python3 "$here"/qemu-frp.py bit "$w/frp.img")" != 0 ]; then
		result wipe FAIL "frp's bit is still set"
	else
		result wipe PASS "the data partition made anew, OEM unlocking off"
	fi
else
	result wipe FAIL "rescue mode's steps ($(tail -n 1 $w/wipe/steps.log))"
fi
extra=

printf 'lang=zh-Hans\n' > "$w/locale"
fs state "rm locale" w
fs state "write $w/locale locale" w
# The title's first two characters (rescue) in UTF-8, as the console has them.
if boot zh vga hold 'expect:phone-rescue: font /usr/share/phone-rescue/zh\.psf: [0-9]+ glyphs, 32x32' \
	'expect:phone-rescue: screen main, selected wipe [^:]*: Kario \xe6\x95\x91\xe6\x8f\xb4' "shot:$w/zh/main.ppm" choose:poweroff; then
	result zh PASS "the main screen in Chinese, rescue-test/zh/main.ppm"
else
	result zh FAIL "rescue mode's steps ($(tail -n 1 $w/zh/steps.log))"
fi

if grep -q 'id=outer' "$conf"; then
	said='expect:phone-rescue: outer display /dev/dri/card[0-9]+ \([^)]*\): Kario \xe6\x95\x91\xe6\x8f\xb4'
	if boot outer-zh vga hold "outer:$w/outer-zh/outer.ppm" "$said" choose:poweroff; then
		result outer-zh PASS "the outer display in Chinese, rescue-test/outer-zh/outer.ppm"
	else
		result outer-zh FAIL "rescue mode's steps ($(tail -n 1 $w/outer-zh/steps.log))"
	fi
	fs state "rm locale" w
	said='expect:phone-rescue: outer display /dev/dri/card[0-9]+ \([^)]*\): Kario rescue mode / Open the lid \| Kario \xe6\x95\x91'
	if ! boot outer vga hold "outer:$w/outer/outer.ppm" "$said" choose:poweroff; then
		result outer FAIL "rescue mode's steps ($(tail -n 1 $w/outer/steps.log))"
	elif cmp -s "$w/outer-zh/outer.ppm" "$w/outer/outer.ppm"; then
		result outer FAIL "the outer display the same without the language"
	else
		result outer PASS "the outer display in English and Chinese, rescue-test/outer/outer.ppm"
	fi
fi

[ $failed = 0 ] && echo "PHONE-RESCUE-TEST-RESULT: PASS" | tee -a "$log" || echo "PHONE-RESCUE-TEST-RESULT: FAIL" | tee -a "$log"
exit $failed
