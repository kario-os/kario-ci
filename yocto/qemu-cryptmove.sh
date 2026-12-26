#!/bin/sh
# Run inside `kas-container shell`: the move into encryption of a data
# partition made before its board encrypted the user data, on QEMU
# (43-phone-partitions.md §11.9, §11.10), each run one step of phone-ota's
# cryptmove-test (phone.cryptmove-test=<step>) on a copy of the A/B disk.
#   fill  the plain image's disk booted once: an owner's data put on it
#         (cryptmove-test fill); the disk is kept for move.
#   move  with yocto/kas/crypt-olddisk-qemu.yml's image built in the same
#         WORK: its disk with the kept data partition in place of its own,
#         booted with ask: Settings asks for the move and restarts the
#         phone from its page, QEMU boots the guest again (no -no-reboot)
#         and that boot moves the directories and checks what it moved.
#         Then a copy of the same disk whose persistent area this script
#         gave the request (debugfs) boots with screen and phone.gui=1:
#         the move at its first boot, on the move's screen. After both,
#         e2fsck -fn finds each data partition clean, with the features.
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/cryptmove-test
log=/work/build/qemu-cryptmove.log
step=${1:-}
# runqemu takes a disk image only by a name with ".rootfs." in it.
plain=$w/plain-disk.rootfs.wic
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
wic=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.wic)
export QB_SLIRP_OPT="-netdev user,id=net0"
sysroot=tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
# tool <name>: the build's e2fsprogs first (the image's version).
tool() {
	ls $sysroot/sbin/"$1" 2> /dev/null || command -v "$1"
}
e2fsck=$(tool e2fsck)
debugfs=$(tool debugfs)
dumpe2fs=$(tool dumpe2fs)

# boot <disk> <name> <kernel parameters>: one QEMU run, its console in
# $w/<name>.log, the text the host reads of it (qemu-console.py) in
# $w/<name>.txt, what could not be mended in $w/<name>.wrong. The run
# lasts as long as the machine works; a cut-off is said as a failure,
# <name>-run (qemu-boot.sh).
boot() {
	echo "booting qemuarm64: $3; console: $w/$2.log"
	start=$(date +%s)
	qemu_boot "$2" "$w/$2.log" "$1" "$conf" "$1" nographic slirp bootparams="$3"
	code=$?
	took=$(($(date +%s) - start))
	python3 "$here"/qemu-console.py text "$w/$2.log" > "$w/$2.txt" 2> "$w/$2.wrong"
	{
		echo "== $2: qemu exited with $code after $took s"
		grep -a -e 'PHONE-CRYPTMOVE' -e 'phone-initramfs: data' -e 'reboot: ' -e 'into its class: ' -e 'data moving into encryption: ' "$w/$2.txt"
	} >> "$log"
	[ ! -s "$w/$2.wrong" ] || result "console of $2" FAIL "$(tr '\n' ';' < "$w/$2.wrong")"
	[ -z "$qemu_cut" ] || result "$2-run" FAIL "$qemu_cut"
}

# part <disk> <name>: "<first byte> <size in bytes>" of a GPT partition of
# the disk (qemu-ota.sh's).
part() {
	python3 - "$1" "$2" <<'EOF'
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
# extract <disk> <name> <file>: that partition of the disk copied into
# <file>; put <disk> <name> <file>: <file>, of the partition's size,
# written over it.
extract() {
	# shellcheck disable=SC2046 # the first byte and the size
	set -- $(part "$1" "$2") "$1" "$3"
	[ $# = 4 ] && dd if="$3" of="$4" bs=1M iflag=skip_bytes,count_bytes skip="$1" count="$2" 2> /dev/null
}
put() {
	# shellcheck disable=SC2046 # the first byte and the size
	set -- $(part "$1" "$2") "$1" "$3"
	[ $# = 4 ] && [ "$(stat -c %s "$4")" = "$2" ] && dd if="$4" of="$3" bs=1M oflag=seek_bytes conv=notrunc seek="$1" 2> /dev/null
}
# features <file>: the features of the ext4 in it.
features() {
	"$dumpe2fs" -h "$1" 2> /dev/null | sed -n 's/^Filesystem features:[[:space:]]*//p'
}

failed=0
result() {
	echo "PHONE-CRYPTMOVE-TEST: $1: $2 ($3)" >> "$log"
	[ "$2" = PASS ] || failed=1
}
# passed <console text> <name>...: each of those checks of cryptmove-test
# passed once in that run.
passed() {
	said=$(grep -a 'PHONE-CRYPTMOVE: ' "$1")
	shift
	for name in "$@"; do
		n=$(echo "$said" | grep -a -c "PHONE-CRYPTMOVE: $name: PASS")
		if [ "$n" = 1 ]; then
			result "$name" PASS "$(echo "$said" | grep -a -m1 "PHONE-CRYPTMOVE: $name: PASS" | sed 's/^.*: PASS (//; s/)$//')"
		else
			result "$name" FAIL "passed $n times of 1$(echo "$said" | grep -a -m1 "PHONE-CRYPTMOVE: $name: FAIL" | sed 's/^.*: FAIL/:/')"
		fi
	done
}
# moved <name>: that run's data partition clean after it (e2fsck -fn reads
# it whole and changes nothing), with the features.
moved() {
	if extract "$w/$1-disk.rootfs.wic" data "$w/data.img" && "$e2fsck" -fn "$w/data.img" > "$w/$1.fsck" 2>&1; then
		f=$(features "$w/data.img")
		case " $f " in
		*" encrypt "*" stable_inodes "* | *" stable_inodes "*" encrypt "*) result "$1-e2fsck" PASS "clean after the move, with encrypt and stable_inodes: $f" ;;
		*) result "$1-e2fsck" FAIL "clean, but its features: $f" ;;
		esac
	else
		result "$1-e2fsck" FAIL "e2fsck -fn of the data partition: $(tail -n 3 "$w/$1.fsck" 2> /dev/null | tr '\n' ' ')"
	fi
	rm -f "$w/data.img"
}
# off <name>: the run ended with the guest's power-off.
off() {
	if grep -aq 'reboot: Power down' "$w/$1.txt"; then
		result "$1-poweroff" PASS "$2"
	else
		result "$1-poweroff" FAIL "no power-off"
	fi
}

case "$step" in
fill)
	rm -rf "$w" && mkdir -p "$w"
	: > "$log"
	cp "$wic" "$plain" || exit 2
	if extract "$plain" data "$w/data.img"; then
		f=$(features "$w/data.img")
		case " $f " in
		*" encrypt "* | *" stable_inodes "*) result made-before FAIL "the plain image's data partition has $f" ;;
		*) result made-before PASS "the plain image's data partition without encrypt and stable_inodes: $f" ;;
		esac
	else
		result made-before FAIL "no data partition on $plain"
	fi
	rm -f "$w/data.img"
	boot "$plain" fill "phone.cryptmove-test=fill"
	passed "$w/fill.txt" fill big marks
	off fill "after the fill"
	;;
move)
	if [ ! -f "$plain" ]; then
		echo "qemu-cryptmove: no disk of the fill step ($plain): yocto-cryptmove-step CRYPTMOVE_STEP=fill first" >&2
		exit 2
	fi
	ask=$w/ask-disk.rootfs.wic
	screen=$w/screen-disk.rootfs.wic
	cp "$wic" "$ask" || exit 2
	if [ "$(part "$plain" data)" = "$(part "$ask" data)" ] && extract "$plain" data "$w/data.img" && put "$ask" data "$w/data.img"; then
		result disk PASS "the crypt image's A/B disk, the fill's data partition in place of its own ($(part "$ask" data)): $(features "$w/data.img")"
	else
		result disk FAIL "the data partitions differ: the fill's $(part "$plain" data), the crypt image's $(part "$ask" data)"
	fi
	rm -f "$w/data.img"
	cp "$ask" "$screen" || exit 2
	# The request as Settings leaves it (datacrypt.RequestMove) in the
	# persistent area, the state partition's top, of the screen's disk.
	printf 'kario-datacrypt/1 %s\n' "$(date +%s)" > "$w/request"
	printf '%s\n' 'mkdir datacrypt' 'sif datacrypt mode 040700' 'sif datacrypt uid 0' 'sif datacrypt gid 0' \
		"write $w/request datacrypt/request" 'sif datacrypt/request mode 0100600' 'sif datacrypt/request uid 0' 'sif datacrypt/request gid 0' \
		> "$w/request.debugfs"
	if extract "$screen" state "$w/state.img" && "$debugfs" -w -f "$w/request.debugfs" "$w/state.img" > "$w/request.txt" 2>&1 &&
		[ "$("$debugfs" -R 'cat datacrypt/request' "$w/state.img" 2> /dev/null)" = "$(cat "$w/request")" ] && put "$screen" state "$w/state.img"; then
		result screen-request PASS "$(cat "$w/request") in the screen disk's datacrypt/request, root's, 0600"
	else
		result screen-request FAIL "debugfs: $(tr '\n' ' ' < "$w/request.txt")"
	fi
	rm -f "$w/state.img"
	boot "$ask" ask "phone.cryptmove-test=ask"
	passed "$w/ask.txt" plain asked request policies notes progress marks big kept 'done'
	# Settings' Restart now: after the request the guest restarted by
	# itself, and the boot after it took the request: the initramfs gave
	# the data partition the features (slot-abl's crypt_tune), and the test
	# went on as the move's boot.
	a=$(grep -a -n "PHONE-CRYPTMOVE: restart: Settings' Restart now, confirmed" "$w/ask.txt" | head -n 1 | cut -d: -f1)
	b=$(awk -v a="${a:-0}" 'NR > a && /reboot: Restarting system/ { print NR; exit }' "$w/ask.txt")
	t=$(awk -v b="${b:-0}" 'NR > b && /phone-initramfs: data: adding encrypt,stable_inodes to the ext4 on / { print NR; exit }' "$w/ask.txt")
	c=$(awk -v t="${t:-0}" 'NR > t && /PHONE-CRYPTMOVE: restart: the boot after/ { print NR; exit }' "$w/ask.txt")
	tunes=$(grep -a -c 'phone-initramfs: data: adding encrypt,stable_inodes to the ext4 on ' "$w/ask.txt")
	if [ -n "$a" ] && [ -n "$b" ] && [ -n "$t" ] && [ -n "$c" ] && [ "$tunes" = 1 ] && ! grep -aq 'PHONE-CRYPTMOVE: restart: FAIL' "$w/ask.txt"; then
		result restart PASS "Restart now confirmed (console line $a), the guest restarted (line $b), the next start added the features at the owner's request (line $t) and moved (line $c)"
	else
		result restart FAIL "Restart now ${a:+at line $a}, restart ${b:-none}, features added ${t:-never} ($tunes times), the move's boot ${c:-none}"
	fi
	off ask "after the move's boot, Settings' restart in between"
	moved ask
	boot "$screen" screen "phone.cryptmove-test=screen phone.gui=1"
	passed "$w/screen.txt" screen-policies screen-notes screen-progress screen
	if [ "$(grep -a -c 'phone-initramfs: data: adding encrypt,stable_inodes to the ext4 on ' "$w/screen.txt")" = 1 ]; then
		result screen-features PASS "the first boot of the disk with the request added the features: $(grep -a -m1 'phone-initramfs: data: adding' "$w/screen.txt" | sed 's/^.*phone-initramfs: //')"
	else
		result screen-features FAIL "$(grep -a 'phone-initramfs: data' "$w/screen.txt" | sed 's/^.*phone-initramfs: //' | tr '\n' ';')"
	fi
	off screen "after the move with its screen"
	moved screen
	rm -f "$plain" "$ask" "$screen"
	;;
*)
	echo "usage: qemu-cryptmove.sh fill|move" >&2
	exit 2
	;;
esac
if [ "$failed" = 0 ]; then
	echo "PHONE-CRYPTMOVE-RESULT: PASS ($step)" >> "$log"
else
	echo "PHONE-CRYPTMOVE-RESULT: FAIL ($step)" >> "$log"
fi
cat "$log"
exit $failed
