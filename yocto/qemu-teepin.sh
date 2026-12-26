#!/bin/sh
# Run inside `kas-container shell`, on a build with yocto/kas/tee-qemu.yml:
# Kario's TA's count of a PIN's wrong tries across a real restart, and each
# way of erasing the data ending the TA's records of the lock screen,
# payment and parental PINs (43-phone-partitions.md §11.5). Each disk is
# one copy of the image's,
# kept across its boots, each a QEMU of its own, so the TEE's time starts
# again at each, with the selftest's one case of that boot
# (shell/selftest.script's four tee-pin-reboot cases, PHONE_TEE_PIN_REBOOT
# set; the selftest powers the machine off after it). The RPMB
# tee-supplicant emulates is a file in the persistent area
# (/var/lib/slots/tee-rpmb), which no erase reaches.
#   qemu-teepin.sh [root] [ab] [rescue]     (all three without arguments)
# root: the root file system alone, the data on it; phone-wipe.service
# empties the data in place (data-wipe empty), as rescue mode without a
# state partition does (the 6T's):
#   wrong   five wrong PINs of the step's own class, the first wait after
#           them
#   wait    the count and the whole wait again, the right PIN refused,
#           then opening; the phone's lock screen PIN set and removed (its
#           record gone from the TA), set again and tried wrong twice; the
#           payment PIN set and tried wrong twice; the parental PIN set,
#           tried wrong twice and reset into a domain of its own; a
#           factory reset asked for
#   reset   phone-wipe.service's wipe at the boot ("phone-wipe: factory
#           reset: done"); the TA keeping no record of those PINs, its
#           device key the one recorded before, phone-keystored's start
#           naming the domains it ended
# ab: the A/B disk (state, rootfs_a, rootfs_b, data), the persistent area
# on the state partition; slot-init makes the data partition anew
# (data-wipe's wipe_format):
#   wrong, wait  as root's
#   reset   slot-init's wipe at the boot ("phone-initramfs: factory reset:
#           making the data partition anew"), then as root's
# rescue: another copy of the A/B disk; rescue mode makes the data
# partition anew. Its own disk: a selftest boot powers off before the slot
# is marked healthy, and the fourth boot of a disk after three such comes
# to rescue mode by itself (RESCUE_BOOTS), before the lock phase could run:
#   lock    the three PINs as wait leaves them; no factory reset asked for
#   erase   rescue mode (volume down and power held, qemu-rescue.py through
#           QMP and a USB keyboard; a boot that does not count) and "Erase
#           all data", confirmed: its screens, "rescue mode: factory reset
#           done", the restart ending QEMU
#   rescued no wipe at the boot (rescue mode's is done), then as root's
#           reset
# Rescue mode without a state partition is U-Boot's disk's
# (qemu-rescueerase.sh, uboot-qemu.yml), not this machine's (TF-A, OP-TEE
# and its own U-Boot); its erase is wipe_empty, root's phone-wipe.service's
# (and shell's TestTeePINRebootRescue). A boot that fails ends its disk's
# run. The selftest's own boots cannot do this: they run on a snapshot, and
# its reboot is a restart in place.
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
machine=$(sed -n 's/^MACHINE ??= "\(.*\)"$/\1/p' conf/local.conf 2>/dev/null | tail -n 1)
machine=${machine:-qemuarm64}
deploy=tmp/deploy/images/$machine
w=/work/build/teepin-test
log=/work/build/qemu-teepin.log
rm -rf "$w" && mkdir -p "$w"
: > "$log"
conf=$(readlink -f "$deploy/phone-image-$machine.rootfs.qemuboot.conf")
export QB_SLIRP_OPT="-netdev user,id=net0"
hex() { printf '%s' "$1" | od -An -v -tx1 | tr -d ' \n'; }
# The start of the four cases' names, up to the opening parenthesis before
# the case's number, in UTF-8; then the numbers one to four and the
# closing parenthesis.
cases=5e54454520e79c9fe9878de590afe5908ee79a84e7ad89e5be85efbc88
one=${cases}e4b880efbc89 two=${cases}e4ba8cefbc89 three=${cases}e4b889efbc89 four=${cases}e59b9befbc89
anew='phone-initramfs: factory reset: making the data partition anew'

# text <boot>: that boot's console without colours or carriage returns.
text() { sed 's/\x1b\[[0-9;]*m//g' "$w/$1/console.log" | tr -d '\r'; }

# boot <disk> <name> <case>: one boot of the disk with only that case (a
# regular expression in hex), to its power-off; its console in
# $w/<name>/console.log; whether the case ran and passed. The run lasts
# as long as the machine works; a cut-off is said as a failure, <name>-run
# (qemu-boot.sh).
boot() {
	d=$w/$2
	mkdir -p "$d"
	echo "=== boot $2 ($machine)" | tee -a "$log"
	start=$(date +%s)
	qemu_boot "$2" "$d/console.log" "$1" "$conf" "$1" nographic slirp \
		bootparams="phone.selftest=1 printk.devkmsg=on phone.selftest-parts=btbridge phone.selftest-only=$3 phone.selftest-env=$(hex PHONE_TEE_PIN_REBOOT=1)" \
		qemuparams="-no-reboot"
	echo "qemu exited with $? after $(($(date +%s) - start)) s" | tee -a "$log"
	text "$2" | grep -a -e 'PHONE-TEE-PIN-REBOOT' -e 'tee-pin-reboot' -e 'phone-wipe' -e 'phone-keystored' -e 'phone-initramfs: \(factory reset\|rescue\)' \
		-e 'selftest-boot\.sh\[[0-9]*\]: \(PASS\|FAIL\|SKIP\)' | tee -a "$log"
	[ -z "$qemu_cut" ] || { result "$2-run" FAIL "$qemu_cut"; return 1; }
	python3 "$here"/qemu-console.py files "$d/console.log" "$d/console" >> "$log" 2>&1 || return 1
	tee -a "$log" < "$d/console/results.txt" 2> /dev/null
	grep -aq '^PHONE-SELFTEST-RESULT: PASS (1/1 cases)' "$d/console/results.txt" 2> /dev/null
}

# says <boot> <regex>: whether that boot's console has a line matching the
# (extended) regular expression; the log tells which.
says() {
	if text "$1" | grep -aEq -- "$2"; then
		echo "boot $1: the console says /$2/" | tee -a "$log"
		return 0
	fi
	echo "boot $1: the console does not say /$2/" | tee -a "$log"
	return 1
}

# rescue <disk> <name>: rescue mode on the disk and "Erase all data",
# confirmed (qemu-rescue.py), to the restart that ends QEMU (-no-reboot);
# QMP's quit where it still runs a minute after the steps. Its console as
# the host reads it in $w/<name>/text; whether the steps were done, the
# screens ended with "message wiped" and "busy reboot", rescue mode said
# the reset done and QEMU ended by itself. The run lasts as long as the
# machine works; a cut-off is said as a failure, <name>-run (qemu-boot.sh).
rescue() {
	d=$w/$2
	mkdir -p "$d"
	echo "=== boot $2 ($machine): rescue mode" | tee -a "$log"
	start=$(date +%s)
	qemu_start "$2" "$d/console.log" "$1" "$conf" "$1" nographic novga slirp bootparams="printk.devkmsg=on" \
		qemuparams="-no-reboot -qmp unix:$d/qmp.sock,server,nowait -device qemu-xhci,id=xhci -device usb-kbd,bus=xhci.0,id=kbd"
	# shellcheck disable=SC2154 # set by qemu_start (qemu-boot.sh)
	qemu=$qemu_pid
	python3 "$here"/qemu-rescue.py "$d/console.log" "$d/qmp.sock" "$qemu" hold choose:wipe choose:wipe \
		'expect:phone-initramfs: rescue mode: factory reset done' choose:ok > "$d/steps.log" 2>&1
	rc=$?
	n=0
	while [ $rc = 0 ] && [ $n -lt 60 ] && kill -0 $qemu 2> /dev/null; do
		sleep 1
		n=$((n + 1))
	done
	ended=
	if kill -0 $qemu 2> /dev/null; then
		ended="ended by QMP's quit"
		python3 "$here"/qemu-rescue.py "$d/console.log" "$d/qmp.sock" "$qemu" quit > /dev/null 2>&1
	fi
	qemu_end
	code=$?
	python3 "$here"/qemu-console.py text "$d/console.log" > "$d/text" 2> /dev/null
	seen=$(grep -a -E 'phone-rescue: screen ([a-z]+: chose [a-z]+|busy [a-z]+: |message [a-z-]+, selected)' "$d/text" |
		sed 's/^.*phone-rescue: screen //; s/, selected.*$//; s/^\(busy [a-z]*\): .*$/\1/' | tr '\n' ';')
	{
		echo "qemu exited with $code after $(($(date +%s) - start)) s $ended"
		cat "$d/steps.log"
		grep -a -E -e 'phone-initramfs: ' -e 'phone-wipe: ' "$d/text"
		echo "the screens: $seen"
	} | tee -a "$log"
	[ -z "$qemu_cut" ] || { result "$2-run" FAIL "$qemu_cut"; return 1; }
	case $seen in
	"main: chose wipe;wipe: chose wipe;busy wiping;"*"message wiped;busy reboot;") ;;
	*) return 1 ;;
	esac
	[ $rc = 0 ] && [ -z "$ended" ] && [ $code = 0 ] && grep -aq 'phone-initramfs: rescue mode: factory reset done' "$d/text"
}

# result <disk> <PASS|FAIL> <text>
failed=0
result() {
	echo "PHONE-TEEPIN-TEST: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

[ $# -gt 0 ] || set -- root ab rescue
for disk in "$@"; do
	case $disk in
	root)
		# runqemu takes a disk image only by a name with ".rootfs." in it.
		rootfs=$w/phone-image.rootfs.ext4
		zstd -q -d -f -o "$rootfs" "$(readlink -f "$deploy/phone-image-$machine.rootfs.ext4.zst")" || exit 2
		if boot "$rootfs" root-wrong "$one" && boot "$rootfs" root-wait "$two" && boot "$rootfs" root-reset "$three" &&
			says root-reset 'phone-wipe: factory reset: done'; then
			result root PASS "wrong, wait, reset: phone-wipe.service's wipe ended the three PINs' records in the TA"
		else
			result root FAIL "the last boot above"
		fi
		rm -f "$rootfs"
		;;
	ab | rescue)
		wic=$(readlink -f "$deploy/phone-image-$machine.rootfs.wic")
		if [ ! -f "$wic" ]; then
			result "$disk" FAIL "no A/B disk $deploy/phone-image-$machine.rootfs.wic"
			continue
		fi
		ab=$w/phone-image-$disk.rootfs.wic
		cp --sparse=always "$wic" "$ab" || exit 2
		if [ "$disk" = ab ]; then
			if boot "$ab" ab-wrong "$one" && boot "$ab" ab-wait "$two" && boot "$ab" ab-reset "$three" && says ab-reset "$anew"; then
				result ab PASS "wrong, wait, reset: slot-init's wipe ended the three PINs' records in the TA"
			else
				result ab FAIL "the last boot above"
			fi
		elif boot "$ab" rescue-lock "$four" && rescue "$ab" rescue-erase && boot "$ab" rescue-rescued "$three" && ! says rescue-rescued "$anew"; then
			result rescue PASS "lock, erase, rescued: rescue mode's erase ended the three PINs' records in the TA"
		else
			result rescue FAIL "the last boot above"
		fi
		rm -f "$ab"
		;;
	*)
		result "$disk" FAIL "not root, ab or rescue"
		;;
	esac
done
if [ $failed = 0 ]; then
	echo "PHONE-TEEPIN-TEST-RESULT: PASS" | tee -a "$log"
else
	echo "PHONE-TEEPIN-TEST-RESULT: FAIL" | tee -a "$log"
fi
exit $failed
