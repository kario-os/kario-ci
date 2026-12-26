#!/bin/sh
# Run inside `kas-container shell`: the OnePlus 6T's userdata layout on QEMU
# (39-oneplus-6t.md §1). The image's root file system, with the 6T's /init
# link and fstab "/" line added, fills a GPT partition named userdata on a
# SCSI disk with 4096-byte sectors and the phone's partition names
# (qemu-userdata.py); the command line ends with what the phone's
# bootloader appends (39-oneplus-6t.md §1): a root= naming Android's
# system partition by PARTUUID among its androidboot.* words, and, to a
# command line without root=, skip_initramfs, rootwait, ro, init=/init and
# the slot suffix too. Through phone-initramfs with the 6T's ramdisk
# (partitions by role, the layout from the boot image) every boot must
# start the system and pass the first selftest case. Without an
# initramfs, as the 6T's boot image was until 2026-11-24, the kernel
# mounts userdata itself only while nothing is appended: the appended
# root= wins, as on the phone. A boot that gets stuck is cut off
# (qemu-boot.sh).
# USERDATA_ONLY: the selftest's cases (a regular expression of their names);
# by default the first one, the standby screen after the boot animation.
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/userdata-test
log=/work/build/qemu-userdata.log
rm -rf "$w" && mkdir -p "$w"
: > "$log"
sysroot=tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
debugfs=$(command -v debugfs || ls $sysroot/sbin/debugfs)
zstd=$(command -v zstd || ls $sysroot/usr/bin/zstd)

"$zstd" -q -d -f "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" -o "$w/rootfs.ext4" || exit 1
# The 6T's image has these (base-files' bbappend, PHONE_ROOT_FSTAB), the
# emulator's not.
"$debugfs" -R "dump /etc/fstab $w/fstab" "$w/rootfs.ext4" 2> /dev/null
echo "/dev/root / auto defaults,x-systemd.growfs 1 1" >> "$w/fstab"
printf 'rm /etc/fstab\nwrite %s /etc/fstab\nsif /etc/fstab uid 0\nsif /etc/fstab gid 0\nsif /etc/fstab mode 0100644\nsymlink /init /sbin/init\n' \
	"$w/fstab" > "$w/debugfs.cmds"
"$debugfs" -w -f "$w/debugfs.cmds" "$w/rootfs.ext4" > /dev/null 2>&1 || exit 1
disk=$w/disk.rootfs.wic
python3 "$here/qemu-userdata.py" disk "$disk" "$w/rootfs.ext4" 256 > "$w/disk.txt" || exit 1
cat "$w/disk.txt" >> "$log"
system_a=$(sed -n 's/^system_a: .*, partuuid //p' "$w/disk.txt")
rm -f "$w/rootfs.ext4"
python3 "$here/qemu-userdata.py" ramdisk "$w/ramdisk" "$(readlink -f $deploy/phone-initramfs-qemuarm64.cpio.gz)" >> "$log" || exit 1
conf=$w/disk.rootfs.qemuboot.conf
python3 "$here/qemu-userdata.py" conf "$conf" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)" || exit 1
kernel=$(readlink -f $deploy/Image-qemuarm64.bin)

only=5ee5be85e69cba
if [ -n "${USERDATA_ONLY:-}" ]; then
	only=$(printf %s "$USERDATA_ONLY" | od -An -tx1 | tr -d ' \n')
fi
# What a 6T's ABL appended to Kario's boot image on 2026-11-24, shortened
# (its system partition is this disk's system_a, with no file system), and
# what it appends to a command line without root= (Nura's).
abl="androidboot.verifiedbootstate=orange androidboot.keymaster=1 root=PARTUUID=$system_a androidboot.bootdevice=1d84000.ufshc androidboot.serialno=0123456789abcdef androidboot.mode=normal androidboot.platform_name=SDM845"
abl_noroot="$abl androidboot.slot_suffix=_a skip_initramfs rootwait ro init=/init"
failed=0 stop_at=
snapshot=snapshot

# start <name> <initramfs|initramfs-noroot|kernel|ab> <appended>: one boot
# started ($q), its console in $w/<name>.log, the boot image's own command
# line first (initramfs-noroot: without root=; ab: the A/B boot image's, on
# the A/B disk, a reboot ending the emulator); its console's input from
# $input; with $selftest empty, the system starts without the selftest and
# stays up. The run lasts as long as the machine works (qemu-boot.sh).
selftest=yes
start() {
	case $2 in
	initramfs) own="root=PARTLABEL=userdata" ;;
	initramfs-noroot) own="" ;;
	kernel) own="root=PARTLABEL=userdata rootfstype=ext4 rootwait rw" ;;
	ab) own="root=/dev/dm-0 phone.layout=ab" ;;
	esac
	d=$disk
	if [ "$2" = kernel ]; then
		set -- "$1" "$3"
	elif [ "$2" = ab ]; then
		d=$abdisk
		set -- "$1" "$3" "qemuparams=-initrd $w/abramdisk -no-reboot"
	else
		set -- "$1" "$3" "qemuparams=-initrd $w/ramdisk"
	fi
	name=$1 appended=$2
	shift 2
	st=
	[ -n "$selftest" ] && st="phone.selftest=1 phone.selftest-only=$only"
	echo "=== $name: $own ${st%% *} ... $appended" >> "$log"
	written=$d
	[ -z "$snapshot" ] || written=
	qemu_start -i "$input" "$name" "$w/$name.log" "$written" "$conf" "$kernel" "$d" nographic slirp $snapshot "$@" \
		bootparams="$own $st $appended"
	# shellcheck disable=SC2154 # set by qemu_start (qemu-boot.sh)
	q=$qemu_pid
}

# finish: the boot started waited for (its exit code in rc), its console in
# $w/<name>.txt and the log; a cut-off is said as a failure, <name>-run
# (qemu-boot.sh).
finish() {
	qemu_end
	rc=$?
	sed 's/\x1b\[[0-9;]*m//g' "$w/$name.log" | tr -d '\r' > "$w/$name.txt"
	cat "$w/$name.txt" >> "$log"
	python3 "$here/qemu-console.py" files "$w/$name.log" "$w/$name" | tee -a "$log"
	[ -z "$qemu_cut" ] || result "$name-run" FAIL "$qemu_cut"
}

# boot <name> <kind> <appended>: one boot (start) to its end;
# with $stop_at set, ended once its console says that (a kernel panic,
# after which nothing more comes); with $snapshot empty, what it writes
# to the disk is kept.
input=/dev/null
boot() {
	start "$@"
	while [ -n "$stop_at" ] && kill -0 $q 2>/dev/null; do
		if grep -aq "$stop_at" "$w/$name.log"; then
			sleep 2
			kill $q
			break
		fi
		sleep 1
	done
	finish
}

# seen <pattern> <seconds>: whether the running boot's console says that
# within <seconds>, read without its colour codes (systemd colours a unit's
# name: "Listening on ESC[0;1;39mdropbear.socket").
seen() {
	n=0
	until sed 's/\x1b\[[0-9;]*m//g' "$w/$name.log" | grep -aq "$1"; do
		[ $n -lt "$2" ] && kill -0 $q 2> /dev/null || return 1
		sleep 1
		n=$((n + 1))
	done
}

# selftest_result <name>: the selftest's result line, from the results its
# console handed over (selftest-boot.sh, qemu-console.py), or why none.
selftest_result() {
	r=$(grep -a '^PHONE-SELFTEST-RESULT: ' "$w/$1/results.txt" 2>/dev/null | tail -n 1)
	echo "${r:-no PHONE-SELFTEST-RESULT in a results.txt its console handed over}"
}

# result <name> <PASS|FAIL> <what>
result() {
	echo "PHONE-USERDATA: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}

# started <name>: the initramfs found userdata by its name and mounted it,
# and the selftest passed on it.
started() {
	t=$w/$1.txt
	how=$(grep -a -o 'phone-initramfs: the root file system: [^ ]*, the partition userdata' "$t" | head -n 1)
	r=$(selftest_result "$1")
	case $how/$r in
	?*/"PHONE-SELFTEST-RESULT: PASS"*) result "$1" PASS "${how#phone-initramfs: }; selftest passed" ;;
	*) result "$1" FAIL "${how:-the initramfs did not find userdata}; $r" ;;
	esac
}

boot initramfs-6t initramfs "$abl"
started initramfs-6t
boot initramfs-noroot initramfs-noroot "$abl_noroot"
started initramfs-noroot

# The 6T's boot image until 2026-11-24 (no initramfs): the kernel's own
# PARTLABEL= lookup works while nothing is appended.
boot kernel-alone kernel ""
case $(selftest_result kernel-alone) in
"PHONE-SELFTEST-RESULT: PASS"*)
	result kernel-alone PASS "the kernel mounted userdata by its name; selftest passed"
	;;
*)
	result kernel-alone FAIL "$(grep -a -m 1 -e 'VFS:' -e 'Waiting for root' "$w/kernel-alone.txt"; selftest_result kernel-alone)"
	;;
esac
stop_at="Kernel panic"
boot kernel-6t kernel "$abl"
if grep -aq 'unknown-block(8,3)' "$w/kernel-6t.txt" && ! grep -aq 'systemd\[1\]' "$w/kernel-6t.txt"; then
	result kernel-6t PASS "as on the phone the kernel goes for system_a: $(grep -a -m 1 -o 'VFS: [^.]*' "$w/kernel-6t.txt")"
else
	result kernel-6t FAIL "the kernel was expected to mount system_a (sda3), the appended root="
fi
grep -a -h -e 'phone-initramfs:' -e 'EXT4-fs (sda5)' "$w/initramfs-6t.txt" | sed 's/^/  /' | tee -a "$log"

# The A/B layout (43-phone-partitions.md §3.3), as the 6T's A/B boot image
# has it (phone-abboot): the root slot system_a, the image's, checked
# against the descriptor in the ramdisk; no state partition, and no
# phone-abslot here: slot a. Its slot opens; with a byte of it flipped (a
# write over an unreliable cable, 39-oneplus-6t.md §16.20) the start fails
# and the phone reboots for the bootloader to count the try, which ends
# the emulator; with phone.debug=hold (yocto/kas/ab-debug.yml) it stays up
# instead (slot-init's debug_hold), a shell answering on the console and
# on the USB serial console, which the emulator's own host side drives
# through dummy_hcd as the computer on the cable would (ttyACM0); that
# shell runs only what is typed to it.
snapshot=snapshot stop_at=
abdisk=$w/abdisk.rootfs.wic
python3 "$here/qemu-userdata.py" abdisk "$abdisk" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.verity)" > "$w/abdisk.txt" || exit 1
cat "$w/abdisk.txt" >> "$log"
python3 "$here/qemu-userdata.py" ramdisk "$w/abramdisk" "$(readlink -f $deploy/phone-initramfs-qemuarm64.cpio.gz)" \
	"$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.verity.desc)" >> "$log" || exit 1
ab_abl=$(echo "$abl" | sed "s/$system_a/$(sed -n 's/^system_a: .*, partuuid //p' "$w/abdisk.txt")/")
stop_at="phone-initramfs: slot a ("
boot ab-verified ab "$ab_abl"
how=$(grep -a -o 'phone-initramfs: slot a ([^)]*, verified)' "$w/ab-verified.txt" | head -n 1)
if [ -n "$how" ]; then
	result ab-verified PASS "${how#phone-initramfs: }"
else
	result ab-verified FAIL "$(grep -a 'phone-initramfs: slot a' "$w/ab-verified.txt" | head -n 3 | tr '\n' ' ')"
fi
stop_at=

# SSH into the A/B system as the computer on the 6T's cable logs in (report
# 017 §6: "Connection reset" while the serial shell answered): dropbear
# makes its host key at the first connection, and the read-only root cannot
# hold it. Two boots of one copy of the disk, kept between them, without the
# selftest; each logs in as root over the emulator's forwarded port 22 with
# OpenSSH (the development image's empty password), and the second must be
# offered the key the first one made.
# ab_ssh <name> <StrictHostKeyChecking>: the login, tried every 5 s for 180 s
# ($tries); what it printed in $w/<name>.ssh, the last try's errors in
# $w/<name>.ssh-err. The system powers itself off 3 s after it.
ab_ssh() {
	port=$(grep -a -o 'Port forward: hostfwd=tcp:127.0.0.1:[0-9]*-:22' "$w/$1.log" | tail -n 1 | sed 's/.*:\([0-9]*\)-:22$/\1/')
	while [ $tries -lt 36 ] && kill -0 $q 2> /dev/null; do
		tries=$((tries + 1))
		SSH_ASKPASS=/bin/true SSH_ASKPASS_REQUIRE=force timeout 120 ssh -F /dev/null -n -p "${port:-2222}" \
			-o UserKnownHostsFile="$w/ab-ssh.known_hosts" -o HostKeyAlias=kario-ab -o StrictHostKeyChecking="$2" \
			-o ConnectTimeout=60 -o NumberOfPasswordPrompts=1 -o LogLevel=ERROR root@127.0.0.1 \
			'echo ssh-$((6 * 7)); grep " / " /proc/mounts; ls /var/lib/dropbear; systemd-run -q --on-active=3 systemctl poweroff || :' \
			> "$w/$1.ssh" 2> "$w/$1.ssh-err" && return 0
		sleep 5
	done
	return 1
}

# ab_login <name> <StrictHostKeyChecking> <what a pass shows>: one boot with
# its login: the command ran on the phone, whose root is the verity slot,
# read-only, and the key is on the data partition. The boot is ended 120 s
# after if it did not power off.
ab_login() {
	start "$1" ab "$ab_abl"
	tries=0
	if ! seen 'Listening on dropbear.socket' 300; then
		result "$1" FAIL "dropbear's socket not up within 300 s"
	elif ! ab_ssh "$1" "$2"; then
		result "$1" FAIL "no login in $tries tries: $(tail -n 1 "$w/$1.ssh-err"); $(grep -a -m 1 -o -e 'Failed to start SSH Key Generation' -e 'Finished SSH Key Generation' "$w/$1.log")"
	elif ! grep -aqx ssh-42 "$w/$1.ssh" || ! grep -aq '^/dev/mapper/root_a / ext4 ro,' "$w/$1.ssh" || ! grep -aqx dropbear_rsa_host_key "$w/$1.ssh"; then
		result "$1" FAIL "logged in, but: $(tr '\n' ' ' < "$w/$1.ssh")"
	else
		result "$1" PASS "$3 (try $tries); $(grep -a ' / ' "$w/$1.ssh" | cut -d ' ' -f 1-4), the key in /var/lib/dropbear"
	fi
	n=0
	while kill -0 $q 2> /dev/null && [ $n -lt 120 ]; do
		sleep 1
		n=$((n + 1))
	done
	kill $q 2> /dev/null
	finish
}
ab=$abdisk abdisk=$w/ab-ssh.rootfs.wic
cp --sparse=always "$ab" "$abdisk"
snapshot='' selftest=
ab_login ab-ssh accept-new "logged in over SSH"
ab_login ab-ssh-again yes "after a reboot, logged in with the same host key"
rm -f "$abdisk"
abdisk=$ab snapshot=snapshot selftest=yes
slot_at=$(sed -n 's/^system_a: partition [0-9]*, sector \([0-9]*\),.*/\1/p' "$w/abdisk.txt")
python3 "$here/qemu-userdata.py" flip "$abdisk" $((slot_at * 4096 + 1024 + 120)) | sed 's/^/system_a, its superblock: /' >> "$log"
boot ab-reboot ab "$ab_abl"
t=$w/ab-reboot.txt
if [ -z "$qemu_cut" ] && grep -aq 'phone-initramfs: slot a does not start: rebooting in 10 s' "$t" && ! grep -aq 'DEBUG HOLD' "$t"; then
	result ab-reboot PASS "$(grep -a -m 1 -o 'phone-initramfs: slot a: [^;]*' "$t"); rebooted"
else
	result ab-reboot FAIL "exit code $rc; $(grep -a -e 'phone-initramfs: slot a' -e 'DEBUG HOLD' "$t" | head -n 4 | tr '\n' ' ')"
fi
input=$w/ab-hold.in
mkfifo "$input"
exec 3<> "$input"
start ab-hold ab "$ab_abl phone.debug=hold"
if ! seen 'phone-initramfs: DEBUG HOLD' 300; then
	result ab-hold FAIL "no DEBUG HOLD; $(grep -a -e 'phone-initramfs: slot a' -e 'rebooting' "$w/ab-hold.log" | head -n 3 | tr '\n' ' ')"
else
	sleep 30
	if kill -0 $q 2> /dev/null; then
		result ab-hold PASS "$(grep -a -m 1 -o 'DEBUG HOLD: [^)]*)' "$w/ab-hold.log"); up 30 s later"
	else
		result ab-hold FAIL "the emulator ended within 30 s of the hold"
	fi
	cat >&3 << 'EOF'
echo console-$((6 * 7))-$(tty)
EOF
	if seen 'console-42-/dev/console' 30; then
		result ab-hold-console PASS "the shell on the console answered"
	else
		result ab-hold-console FAIL "no answer on the console"
	fi
	cat >&3 << 'EOF'
mkdir -p /tmp; i=0; while [ ! -c /dev/ttyACM0 ] && [ $i -lt 20 ]; do sleep 1; i=$((i + 1)); done
{ stty raw -echo; cat; } < /dev/ttyACM0 > /tmp/acm &
sleep 2; echo > /dev/ttyACM0; sleep 2; echo 'echo usb-$((6 * 7))-$(tty)' > /dev/ttyACM0; sleep 5
echo acm-$((3 * 3))-begin; cat /tmp/acm; echo acm-$((3 * 3))-end
EOF
	seen 'acm-9-end' 60
	sed -n '/acm-9-begin/,/acm-9-end/p' "$w/ab-hold.log" | tr -d '\r' > "$w/ab-hold.acm"
	if ! grep -aq 'usb-42-/dev/ttyGS0' "$w/ab-hold.acm"; then
		result ab-hold-usb FAIL "$(grep -a -m 1 -o -e 'USB serial console up on [^ ]*' -e 'no USB device controller.*' -e 'no USB serial function.*' -e 'the USB serial console does not start.*' "$w/ab-hold.log" | tr -d '\r'); no answer from ttyGS0"
	elif grep -aq -e 'syntax error' -e 'not found' "$w/ab-hold.acm"; then
		result ab-hold-usb FAIL "the shell on ttyGS0 ran what ttyACM0 echoed back as it opened: $(grep -a -m 1 -e 'syntax error' -e 'not found' "$w/ab-hold.acm")"
	else
		result ab-hold-usb PASS "$(grep -a -m 1 -o 'USB serial console up on [^ ]*' "$w/ab-hold.log" | tr -d '\r'); the shell on ttyGS0 answered from ttyACM0, and ran nothing else"
	fi
fi
kill $q 2> /dev/null
finish
exec 3>&-
grep -a -h -e 'phone-initramfs:' -e 'verity' "$w/ab-verified.txt" "$w/ab-reboot.txt" "$w/ab-hold.txt" | sed 's/^/  /' | tee -a "$log"
rm -f "$abdisk" "$input"
input=/dev/null

# After an unclean shutdown (43-phone-partitions.md §8.7): userdata damaged
# with debugfs, its journal marked still to recover as a power cut leaves
# it: one file's directory entry gone (more than e2fsck's preen mends),
# another file freed in the inode bitmap. Booted for real (no snapshot):
# the initramfs checks and repairs it before mounting it, the system
# starts and the Shell tells that files were repaired (the selftest's
# case run with PHONE_SELFTEST_DATA_REPAIRED). Then, out of QEMU, the
# partition passes e2fsck -fn and the file without its entry is in
# lost+found; after a second power cut that damaged nothing, the check
# repairs nothing and records nothing.
stop_at=''
snapshot=''
e2fsck=$(command -v e2fsck || ls $sysroot/sbin/e2fsck)
ud=$w/userdata.ext4
sector=$(sed -n 's/^userdata: partition [0-9]*, sector \([0-9]*\),.*/\1/p' "$w/disk.txt")
# userdata <out|in>: the partition (to the disk's end) out of the disk into
# $ud, or back.
userdata() {
	if [ "$1" = out ]; then
		dd if="$disk" of="$ud" bs=4096 skip="$sector" status=none
	else
		dd if="$ud" of="$disk" bs=4096 seek="$sector" conv=notrunc status=none
	fi
}
userdata out
seq 1 400 > "$w/note"
printf 'mkdir /var/lib/fsck-test\ncd /var/lib/fsck-test\nwrite %s lost\nwrite %s freed\n' "$w/note" "$w/note" |
	"$debugfs" -w -f - "$ud" > /dev/null 2>&1
ino=$("$debugfs" -R "stat /var/lib/fsck-test/lost" "$ud" 2> /dev/null | sed -n 's/^Inode: \([0-9]*\) .*/\1/p')
printf 'unlink /var/lib/fsck-test/lost\nfreei /var/lib/fsck-test/freed\nfeature needs_recovery\n' | "$debugfs" -w -f - "$ud" > /dev/null 2>&1
"$e2fsck" -fn "$ud" > "$w/damaged.fsck" 2>&1
damaged=$?
userdata in
if [ -z "$ino" ] || [ $damaged = 0 ]; then
	result unclean FAIL "the damage did not take: inode '$ino', e2fsck -fn's exit code $damaged"
else
	# The standby case and the storage check's (selftest.script), and the
	# storage check's name, in UTF-8.
	only=5ee5be85e69cba7c5ee5ad98e582a8e6a380e69fa5
	check=$(printf '\345\255\230\345\202\250\346\243\200\346\237\245')
	env=$(printf %s PHONE_SELFTEST_DATA_REPAIRED=1 | od -An -tx1 | tr -d ' \n')
	boot unclean initramfs "$abl phone.selftest-env=$env"
	t=$w/unclean.txt
	userdata out
	"$e2fsck" -fn "$ud" > "$w/repaired.fsck" 2>&1
	whole=$?
	lost=$("$debugfs" -R "ls /lost+found" "$ud" 2> /dev/null | grep -c "#$ino\b")
	"$debugfs" -R "cat /var/lib/slots/data-check" "$ud" > "$w/data-check" 2> /dev/null
	r=$(selftest_result unclean)
	if ! grep -aq 'phone-initramfs: userdata: more than a preen can fix: repairing' "$t" ||
		! grep -aq 'phone-initramfs: userdata: checked and repaired' "$t"; then
		result unclean FAIL "the initramfs did not repair it: $(grep -a -m 3 'phone-initramfs: userdata:' "$t" | tr '\n' ' ')"
	elif [ $whole != 0 ] || [ "$lost" != 1 ] || ! grep -qx result=repaired "$w/data-check" || ! grep -qx lost=1 "$w/data-check"; then
		result unclean FAIL "after the boot: e2fsck -fn's exit code $whole, inode $ino in lost+found $lost time(s), record: $(tr '\n' ' ' < "$w/data-check")"
	elif ! grep -aq "PASS  $check" "$t" || [ "${r#PHONE-SELFTEST-RESULT: PASS}" = "$r" ]; then
		result unclean FAIL "the Shell's notice: $(grep -a -m 1 "$check" "$t"); $r"
	else
		result unclean PASS "repaired before the mount, inode $ino in lost+found, e2fsck -fn clean after; the notice shown; $r"
	fi
	"$debugfs" -w -R "feature needs_recovery" "$ud" > /dev/null 2>&1
	cp "$w/data-check" "$w/data-check.before"
	userdata in
	only=5ee5be85e69cba
	boot unclean-next initramfs "$abl"
	t=$w/unclean-next.txt
	userdata out
	"$debugfs" -R "cat /var/lib/slots/data-check" "$ud" > "$w/data-check" 2> /dev/null
	r=$(selftest_result unclean-next)
	if grep -aq 'phone-initramfs: userdata: checked, nothing to repair' "$t" && ! grep -aq 'phone-initramfs: userdata: checked and repaired' "$t" &&
		cmp -s "$w/data-check" "$w/data-check.before" && [ "${r#PHONE-SELFTEST-RESULT: PASS}" != "$r" ]; then
		result unclean-next PASS "checked after the power cut, nothing to repair, nothing recorded; $r"
	else
		result unclean-next FAIL "$(grep -a -m 3 'phone-initramfs: userdata:' "$t" | tr '\n' ' '); record $(tr '\n' ' ' < "$w/data-check"); $r"
	fi
	grep -a -h 'phone-initramfs: userdata' "$w/unclean.txt" "$w/unclean-next.txt" | sed 's/^/  /' | tee -a "$log"
	rm -f "$ud"
fi
rm -f "$disk"
exit $failed
