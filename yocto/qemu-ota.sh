#!/bin/sh
# Run inside `kas-container shell`: the system update test (R37) on a copy
# of the A/B disk image, kept across boots. Every boot does one step
# (phone.ota-test=<step>, phone-ota's ota-test) and powers off; the
# bundles are served from here, which QEMU's user network shows as
# 10.0.2.2. Between boots the disk is tampered with, as an attacker with
# the powered-off phone could: a slot's data, a slot's verity descriptor,
# a slot's vbmeta image; and a slot rolled back below the rollback index a
# later release's vbmeta raised. Storage damage too: both copies of the
# boot state with the good slot's hash tree, which the other slot, marked
# good before, starts instead of. And once RAUC's data directory as a build
# before 2026-12-14 left it on the state partition, which goes as RAUC
# starts, its status kept.
# Bundles are adaptive: each install reports how much of the bundle it
# downloaded. Health: a slot counts as up once the shell came up with its
# renderer and started an app, and telephonyd runs. A slot on trial that
# fails the check restarts into its next try: its first boot has the
# display but telephonyd masked, so the shell comes up, takes the restart
# and restarts once its screen went off by itself (QEMU ends there); on
# that boot rauc install must stop before it writes the slot to go back
# to. Its next tries boot without a display (novga), where the shell never
# comes up: each failed check restarts it by itself into the next, within
# the one run, until its tries are spent and the good slot starts. Last,
# automatic updates with the real RAUC: on Wi-Fi the user marked metered
# nothing downloads, marked not metered the shell installs in the
# background, and the slot comes up. And at the end, on a copy of the disk
# as that left it, the shell killed while RAUC installs, the phone not
# (ota-test install-left): from the server, RAUC's download ends with the
# shell's proxy and the restarted shell says the install failed;
# sideloaded, the restarted shell takes the install over to its end, and
# the slot comes up.
#   qemu-ota.sh [--timeout-scale <n>]
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh

# timeout_scale <n>: the run's limits n times as long, for a host busier
# than usual (--timeout-scale): the screen timeout of A's first try, which
# must outlast its step, and how long a run may go quiet or last.
timeout_scale() {
	case $1 in
	'' | *[!0-9]* | 0*)
		echo "qemu-ota.sh: --timeout-scale takes a whole number from 1, not '$1'" >&2
		exit 2
		;;
	esac
	scale=$1 screen_off=$((300 * $1)) qemu_quiet=$((qemu_quiet * $1)) qemu_cap=$((qemu_cap * $1))
}
scale=1
[ "${1:-}" = --timeout-scale ] && scale=${2:-}
timeout_scale "$scale"
cd /work/build
deploy=tmp/deploy/images/qemuarm64
log=/work/build/qemu-ota.log
www=/work/build/ota-www
: > "$log"
# runqemu takes a disk image only by a name with ".rootfs." in it; the
# qemuboot.conf (kernel, machine) comes from the deploy directory.
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
disk=/work/build/ota-disk.rootfs.wic
cp "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.wic)" "$disk"
rm -rf "$www" && mkdir -p "$www"
cp "$(readlink -f $deploy/phone-bundle-qemuarm64.raucb)" "$www/phone.raucb"
cp "$(readlink -f $deploy/phone-bundle-untrusted-qemuarm64.raucb)" "$www/untrusted.raucb"
size=$(stat -c %s "$www/phone.raucb")
printf '{"version": "0.6", "notes": "Update test", "size": %d, "url": "phone.raucb"}\n' "$size" > "$www/latest.json"
# A staged rollout at 0 % and a paused one: offered to no phone.
mkdir -p "$www/staged" "$www/paused"
printf '{"version": "0.6", "size": %d, "url": "../phone.raucb", "rollout": 0}\n' "$size" > "$www/staged/latest.json"
printf '{"version": "0.6", "size": %d, "url": "../phone.raucb", "rollout": 100, "paused": true}\n' "$size" > "$www/paused/latest.json"
# Bundles that must not install, each offered by a server of its own: one
# damaged in transit or on the server (a byte of its first block, signature
# intact: dm-verity refuses the block), one signed with the update key for
# another machine.
cp "$www/phone.raucb" "$www/corrupt.raucb"
python3 - "$www/corrupt.raucb" <<'EOF'
import sys
with open(sys.argv[1], "r+b") as f:
    f.seek(64)
    b = f.read(1)
    f.seek(64)
    f.write(bytes([b[0] ^ 0xFF]))
EOF
cp "$(readlink -f $deploy/phone-bundle-otherdevice-qemuarm64.raucb)" "$www/otherdevice.raucb"
for b in corrupt otherdevice; do
	mkdir -p "$www/$b"
	printf '{"version": "0.6", "size": %d, "url": "../%s.raucb"}\n' "$size" "$b" > "$www/$b/latest.json"
done
# The bundle by other names for install-left, which the boots' download
# counts leave out: from a server of its own, sideloaded.
ln -s phone.raucb "$www/left.raucb"
ln -s phone.raucb "$www/sideload.raucb"
mkdir -p "$www/left"
printf '{"version": "0.6", "notes": "Update test", "size": %d, "url": "../left.raucb"}\n' "$size" > "$www/left/latest.json"
# OTA_SERVER (an update server binary) takes the phones' reports, checking
# their signatures; without it ota-www.py keeps them as sent and
# phone-ota-verify checks them at the end. OTA_ROLLOUT (a staged-rollout
# tool taking the directory) runs over the reports kept.
if [ -n "${OTA_SERVER:-}" ]; then
	OTA_REPORT_TO=http://127.0.0.1:8795 python3 "$here"/ota-www.py 8789 "$www" > /work/build/ota-www.log 2>&1 &
else
	python3 "$here"/ota-www.py 8789 "$www" > /work/build/ota-www.log 2>&1 &
fi
server=$!
# install-left's server: each range at 256 KiB/s, so that an adaptive
# install's few MB do not come between two of the step's looks, a second
# apart.
OTA_RATE=262144 OTA_REPORT_TO=${OTA_SERVER:+http://127.0.0.1:8795} python3 "$here"/ota-www.py 8788 "$www" > /work/build/ota-www-left.log 2>&1 &
leftsrv=$!
otasrv=
debugfs=$(command -v debugfs || ls tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native/sbin/debugfs)

# boot [novga] [<n>x] [noreboot] <kernel parameters>: one step; novga: no
# display device; <n>x: n boots in the run (the system restarts by itself);
# noreboot: the run ends at the system's restart. The run lasts as long as
# the machine works and a cut-off is said in the log as a failure
# (qemu-boot.sh).
boot() {
	vga= n=1 qp=
	[ "$1" = novga ] && vga=novga && shift
	case $1 in [1-9]x) n=${1%x} && shift ;; esac
	[ "$1" = noreboot ] && qp=-no-reboot && shift
	echo "=== boot: $vga $*" >> "$log"
	from=$(wc -l < /work/build/ota-www.log)
	qemu_boot -n $n "${vga:+$vga }$*" "$log" "$disk" "$conf" "$disk" nographic $vga slirp ${qp:+qemuparams=$qp} bootparams="$*"
	[ -z "$qemu_cut" ] || printf '\nPHONE-OTA: FAIL: %s\n' "$qemu_cut" >> "$log"
	got=$(tail -n +$((from + 1)) /work/build/ota-www.log | awk '$2 == "/phone.raucb" { n += $3 } END { print n + 0 }')
	[ "$got" -gt 0 ] && echo "PHONE-OTA: downloaded $got of $size bytes of the bundle" >> "$log"
}

# part <name>: "<first byte> <size in bytes>" of a GPT partition of the disk.
part() {
	python3 - "$disk" "$1" <<'EOF'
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

# wipe_slot <slot>: the slot's first 256 MiB zeroed, as one half written:
# the next install into it has blocks to write.
wipe_slot() {
	set -- $(part rootfs_$1) "$1"
	dd if=/dev/zero of="$disk" bs=1M count=256 oflag=seek_bytes seek=$1 conv=notrunc 2>/dev/null
	echo "=== wiped: slot $3's first 256 MiB" >> "$log"
}

# The ext4 superblock of slot A's file system, overwritten.
corrupt_data() {
	set -- $(part rootfs_a)
	dd if=/dev/urandom of="$disk" bs=1024 seek=$(($1 / 1024 + 1)) count=1 conv=notrunc 2>/dev/null
	echo "=== tampered: slot a's file system" >> "$log"
}

# Slot A's verity descriptor in the state partition, with another root hash
# (the signature stays the old one).
tamper_descriptor() {
	set -- $(part state)
	dd if="$disk" of=/work/build/ota-state.img bs=1M iflag=skip_bytes,count_bytes skip=$1 count=$2 2>/dev/null
	"$debugfs" -R "cat rootfs_a.verity" /work/build/ota-state.img 2>/dev/null |
		sed 's/^root_hash=0/root_hash=1/; t; s/^root_hash=./root_hash=0/' > /work/build/ota-bad.verity
	"$debugfs" -w -R "rm rootfs_a.verity" /work/build/ota-state.img >/dev/null 2>&1
	"$debugfs" -w -R "write /work/build/ota-bad.verity rootfs_a.verity" /work/build/ota-state.img >/dev/null 2>&1
	dd if=/work/build/ota-state.img of="$disk" bs=1M oflag=seek_bytes seek=$1 conv=notrunc 2>/dev/null
	echo "=== tampered: slot a's verity descriptor" >> "$log"
}

# state_file <name> <file>: <file> as <name> in the state partition.
state_file() {
	set -- $(part state) "$1" "$2"
	dd if="$disk" of=/work/build/ota-state.img bs=1M iflag=skip_bytes,count_bytes skip=$1 count=$2 2>/dev/null
	"$debugfs" -w -R "rm $3" /work/build/ota-state.img >/dev/null 2>&1
	"$debugfs" -w -R "write $4 $3" /work/build/ota-state.img >/dev/null 2>&1
	dd if=/work/build/ota-state.img of="$disk" bs=1M oflag=seek_bytes seek=$1 conv=notrunc 2>/dev/null
}

# Both copies of the boot state damaged (zeros: nothing says which slot
# booted), and one byte of slot A's hash tree flipped: the first byte of
# its top block, which every read checks against the root hash.
damage_state_and_tree() {
	head -c 64 /dev/zero > /work/build/ota-zeros
	state_file boot /work/build/ota-zeros
	state_file boot.bak /work/build/ota-zeros
	set -- $(part rootfs_a) "$(sed -n 's/^hash_offset=//p' "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.verity.desc)")"
	python3 - "$disk" $(($1 + $3)) <<'EOF'
import sys
with open(sys.argv[1], "r+b") as f:
    f.seek(int(sys.argv[2]))
    b = f.read(1)
    f.seek(int(sys.argv[2]))
    f.write(bytes([b[0] ^ 0xFF]))
EOF
	echo "=== damaged: both copies of the boot state, and slot a's hash tree at byte $3" >> "$log"
}

# Slot A's vbmeta image in the state partition, with another root digest
# in its hashtree descriptor (the signature stays the old one).
tamper_vbmeta() {
	set -- $(part state)
	dd if="$disk" of=/work/build/ota-state.img bs=1M iflag=skip_bytes,count_bytes skip=$1 count=$2 2>/dev/null
	"$debugfs" -R "dump vbmeta_a.img /work/build/ota-bad.vbmeta" /work/build/ota-state.img >/dev/null 2>&1
	python3 - /work/build/ota-bad.vbmeta <<'EOF'
import struct, sys
with open(sys.argv[1], "r+b") as f:
    v = bytearray(f.read())
    auth, = struct.unpack_from(">Q", v, 12)
    desc, = struct.unpack_from(">Q", v, 96)
    d = 256 + auth + desc
    name, salt, digest = struct.unpack_from(">III", v, d + 104)
    v[d + 180 + name + salt + digest - 1] ^= 0xFF
    f.seek(0)
    f.write(v)
EOF
	state_file vbmeta_a.img /work/build/ota-bad.vbmeta
	echo "=== tampered: slot a's vbmeta image" >> "$log"
}

# resign_vbmeta <slot> <rollback index>: the slot's vbmeta image made anew
# for this build's slot image, with the build's AVB key and another
# rollback index, as a later release's.
resign_vbmeta() {
	python3 "$here"/meta-phone/files/phone-avb.py vbmeta --avbtool "$here"/meta-phone/recipes-devtools/avbtool/files/avbtool.py \
		--key /work/ota-keys/avb.key.pem --rollback-index "$2" \
		--slot "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.verity)" \
		--work /work/build/ota-avb --out /work/build/ota-resigned.vbmeta >> "$log" 2>&1
	state_file "vbmeta_$1.img" /work/build/ota-resigned.vbmeta
	echo "=== signed anew: slot $1's vbmeta image, rollback index $2" >> "$log"
}

# old_rauc: RAUC's data directory in the state partition as a build before
# 2026-12-14 left it, /var/lib/slots/rauc: its status central.raucs (RAUC's
# status file as it is, which goes) and a block hash index of this image's
# size (4437 KiB) for each slot.
old_rauc() {
	set -- $(part state)
	dd if="$disk" of=/work/build/ota-state.img bs=1M iflag=skip_bytes,count_bytes skip=$1 count=$2 2>/dev/null
	rm -f /work/build/ota-central.raucs
	"$debugfs" -R "dump rauc.raucs /work/build/ota-central.raucs" /work/build/ota-state.img >/dev/null 2>&1
	head -c $((4437 * 1024)) /dev/urandom > /work/build/ota-index
	{
		echo "mkdir rauc"
		echo "write /work/build/ota-central.raucs rauc/central.raucs"
		for s in rootfs.0 rootfs.1; do
			h=rauc/slot.$s/hash-$(printf %s "$s" | sha256sum | cut -d ' ' -f 1)
			printf 'mkdir rauc/slot.%s\nmkdir %s\nwrite /work/build/ota-index %s/block-hash-index\n' "$s" "$h" "$h"
		done
		echo "rm rauc.raucs"
	} > /work/build/ota-old-rauc.cmds
	"$debugfs" -w -f /work/build/ota-old-rauc.cmds /work/build/ota-state.img >/dev/null 2>&1
	dd if=/work/build/ota-state.img of="$disk" bs=1M oflag=seek_bytes seek=$1 conv=notrunc 2>/dev/null
	echo "=== planted: RAUC's directory of an earlier build, its status of $(stat -c %s /work/build/ota-central.raucs 2>/dev/null || echo no) bytes" >> "$log"
}

boot phone.ota-test=install phone.ota-held    # slot A: held back while staged or paused; the untrusted bundle is refused; the update goes to B
# Each phone's reports are checked against the root it printed (its own,
# not provisioned).
# (Each PHONE-OTA line is a line of ota-test's console file: qemu-console.py
# takes a kernel line printed inside one out.)
python3 "$here"/qemu-console.py text "$log" 2>/dev/null | sed -n 's/.*PHONE-OTA: device root: //p' | tail -n 1 | tr ' ' '\n' > "$www/device-root.pub"
if [ -n "${OTA_SERVER:-}" ]; then
	"$OTA_SERVER" --listen 127.0.0.1:8795 --dir "$www" --device-root "$www/device-root.pub" > /work/build/ota-otasrv.log 2>&1 &
	otasrv=$!
fi
boot phone.ota-test=status phone.gui=1        # B comes up healthy, the shell with its renderer and an app: marked good
damage_state_and_tree
boot phone.ota-test=status phone.gui=1        # A, chosen without a state, does not verify: B, marked good, in the same boot; the shell says so
boot phone.ota-test=install                   # from B the update goes to A
# A on trial, its first try with the display but telephonyd masked: the
# shell comes up, the check fails for telephonyd, and rauc install stops
# before writing B. The shell takes the restart with the screen on, so
# phone-ota-unhealthy (after the step) leaves it to the shell; the screen
# goes off by itself, $screen_off s from the shell's start (past the
# check's 120 s and the step, which a busy host makes longer), and the
# shell restarts the phone.
boot noreboot phone.ota-test=install-trial phone.gui=1 systemd.mask=phone-telephonyd.service systemd.setenv=PHONE_SCREEN_OFF=$screen_off
# A's next tries without a display: the renderer cannot start, never
# healthy; the failed check restarts A by itself into its next try, the
# same step, then (spent) into B, the good slot, not healthy without a
# display either: nothing restarts, and the step powers off. B's shell
# says the rollback as it starts, before its renderer fails.
boot novga 3x phone.ota-test=install-trial phone.gui=1
boot phone.ota-test=status phone.gui=1        # B comes up healthy: marked good
old_rauc
boot phone.ota-test=install phone.ota-oldrauc # from B to A again, an earlier build's RAUC directory moved out of the way first
corrupt_data
boot phone.ota-test=status                    # A's data does not match its root hash: B, in the same boot
boot phone.ota-test=install                   # A rewritten
tamper_descriptor
boot phone.ota-test=status                    # A's descriptor does not verify: B, in the same boot
boot phone.ota-test=install                   # A rewritten, its vbmeta image with it
tamper_vbmeta
boot phone.ota-test=status                    # A's vbmeta image does not verify: B, in the same boot
boot phone.ota-test=install-auto              # B on the simulated Wi-Fi: metered, nothing; not metered, the automatic install into A
boot phone.ota-test=status phone.gui=1        # A, installed automatically, comes up healthy
# The disk as it is now, for install-left at the end; runqemu takes it
# only by a name with ".rootfs." in it.
leftdisk=/work/build/ota-left-disk.rootfs.wic
cp "$disk" "$leftdisk"
wipe_slot b
boot phone.ota-test=install-cut phone.ota-cut=32  # A into B through Settings; the power goes after 32 MiB written
boot phone.ota-test=status phone.gui=1        # A as before (B neither primary nor openable); the shell says the install did not finish
boot phone.ota-test=install-full              # the data partition full: A into B as ever
boot phone.ota-test=status phone.gui=1        # B comes up healthy on the full data partition
# Last: from here on the stored minimum refuses every slot of this build.
resign_vbmeta b 1
boot phone.ota-test=status                    # B, good, with rollback index 1: the stored minimum rises to 1
boot phone.ota-test=install                   # from B into A: A's vbmeta image as built, rollback index 0
boot phone.ota-test=status                    # A rolled back below the stored minimum: B, in the same boot
disk=$leftdisk
wipe_slot b
boot phone.ota-test=install-left              # A into B, the shell killed mid-install: from the server, failed; sideloaded, installed
boot phone.ota-test=status phone.gui=1        # B comes up healthy: marked good, reported good
kill $server $leftsrv $otasrv
if [ -n "${OTA_ROLLOUT:-}" ]; then
	python3 "$OTA_ROLLOUT" "$www" >> "$log" 2>&1
fi
[ -n "${OTA_SERVER:-}" ] || "$here"/../build/bin/phone-ota-verify --root "$www/device-root.pub" "$www/reports.jsonl" >> "$log" 2>&1

python3 "$here"/qemu-console.py text "$log" > /work/build/qemu-ota.text 2> /work/build/qemu-ota.damaged
mended=$?
clean=$(cat /work/build/qemu-ota.text)
out=$(echo "$clean" | grep -a -o 'PHONE-OTA: .*')
echo "$out"
cat /work/build/qemu-ota.damaged
booted=$(echo "$out" | sed -n 's/.*booted=\([ab]\) .*/\1/p' | tr '\n' ' ')
echo "slots booted: $booted"
refused=$(echo "$clean" | grep -a -o 'phone-initramfs: slot a: .*')
echo "$refused"
# Each boot reports once on arrival; the installing ones once more after.
ok=1
[ $mended = 0 ] || ok=0
[ "$booted" = "a a b b b b a a a b b b b b b b b b b b b b a a a a a b b b b b a a b " ] || ok=0
[ "$(echo "$out" | grep -c 'untrusted bundle refused')" = 6 ] || ok=0
[ "$(echo "$out" | grep -c ': installed$')" = 7 ] || ok=0
# Through Settings, the damaged bundle and the one for another device
# fail at once (not taken for a download to try again), the latter for
# its compatible.
echo "$out" | grep -q 'refused (corrupt): system update failed (.*; rauc: damaged)' || ok=0
echo "$out" | grep -q 'refused (otherdevice): system update failed (.*; rauc: compatible)' || ok=0
# Both copies of the boot state damaged and A's hash tree with them: the
# initramfs chose A, which did not verify, and started B, marked good
# before, in the same boot; B is the good slot and primary, the state whole
# again, and the shell said the phone started from the backup copy.
echo "$clean" | grep -a -q 'boot and its copy are damaged: slot a, no slot is known to have booted' || ok=0
echo "$clean" | grep -a -q 'phone-initramfs: slot a, the good one, failed verification: trying slot b, marked good before' || ok=0
[ "$(echo "$out" | grep -c 'fell back this boot: from=a to=b')" = 1 ] || ok=0
echo "$out" | grep 'booted=' | sed -n 4p | grep -q 'booted=b primary=b good=b tries=0 .*health=shell=.* state=whole' || ok=0
echo "$out" | grep -q 'shell: .*system update: started from the backup copy: slot a failed verification, slot b started instead' || ok=0
# On trial (A's first boot, not healthy), rauc install of the same
# bundle stopped before writing B, the slot to go back to: rauc-boot did
# not mark it bad, and said why in rauc.service's journal; the boot state
# and B's files and blocks as they were. The install-on-trial made then
# changed nothing: A's two other boots found it, and B too, not healthy
# without a display; B, marked good at the next boot, removed it.
echo "$out" | grep -q 'install on trial refused: Failed marking slot [^ ]* non-bootable (bad): .*; backend: slot a is on trial and slot b is the one to go back to; slot b as it was: primary=a good=b ' || ok=0
[ "$(echo "$out" | grep -c 'install-on-trial still there')" = 3 ] || ok=0
[ "$(echo "$out" | grep -B1 'install-on-trial still there' | grep -c 'booted=a primary=a good=b ')" = 2 ] || ok=0
# A's first try: the shell came up and the check failed for telephonyd;
# the shell took the restart with the screen on, phone-ota-unhealthy left
# it to the shell and restarted nothing, the screen went off by itself,
# and the shell restarted the phone (said in the journal too: its log in
# /run goes with the restart). What does not hold is said.
first_try() {
	claim=$(echo "$clean" | sed -n '/^=== boot: .*systemd.mask=phone-telephonyd.service/,/^=== boot: /p')
	slots=$(echo "$claim" | sed -n 's/.*PHONE-OTA: booted=\([ab]\) .*/\1/p' | tr '\n' ' ')
	[ "$slots" = "a " ] || { echo "A's first try: slots booted: ${slots:-none }(a alone expected)"; ok=0; }
	echo "$claim" | grep -a 'PHONE-OTA: booted=' | grep -q 'booted=a primary=a good=b tries=2 .*health=shell=' ||
		{ echo "A's first try: not slot a on trial with the shell up (booted=a primary=a good=b tries=2 expected): $(echo "$claim" | grep -a -o 'PHONE-OTA: booted=.*' | cut -c 12- | tr '\n' ';' | grep . || echo 'no boot reported')"; ok=0; }
	echo "$claim" | grep -a -q 'PHONE-OTA: trial failed: telephonyd is not running; the phone restarts by itself' ||
		{ echo "A's first try: no failed check for telephonyd: $(echo "$claim" | grep -a -o 'PHONE-OTA: trial failed: .*' | cut -c 12- | tr '\n' ';' | grep . || echo 'no "trial failed" line')"; ok=0; }
	echo "$claim" | grep -a -q 'no shell took the restart' &&
		{ echo "A's first try: $(echo "$claim" | grep -a -m1 -o 'ota-unhealthy: .*no shell took the restart.*')"; ok=0; }
	late=$(echo "$claim" | awk '
		!c && /phone-shell: screen off \(timeout\)/ { c = NR }
		!f && /PHONE-OTA: trial failed: / { f = NR }
		END { if (c && (!f || c < f)) print c }')
	[ -z "$late" ] ||
		echo "A's first try: the screen went off by its timeout (line $late, $screen_off s after the shell started) before the step ended, so the order says nothing; on a busy host run again with --timeout-scale $((scale * 2))"
	order=$(echo "$claim" | awk '
		!a && /PHONE-OTA: the shell took the restart \((the screen on since it started|screen on [^:]*)\): system update: slot a on trial did not pass its health check \(telephonyd is not running\)/ { a = NR }
		!b && /ota-unhealthy: telephonyd is not running; the shell restarts the phone into the next try once it is not in use/ { b = NR }
		!c && /phone-shell: screen off \(timeout\)/ { c = NR }
		!d && /phone-shell: system update: restarting into the next try of the slot on trial: the phone is not in use/ { d = NR }
		END { r = a && a < b && b < c && c < d ? "in order" : sprintf("not in order: lines %d %d %d %d", a, b, c, d); print r }')
	echo "the shell's restart of A's first try: $order"
	[ "$order" = "in order" ] || ok=0
}
first_try
# The harness started the next run once, at A's next try: each of A's
# tries failed its check and restarted by itself (phone-ota-unhealthy: no
# shell came up to take the restart) into the next; B, the good slot,
# failed it too and restarted nothing.
trial=$(echo "$clean" | sed -n '/^=== boot: novga phone.ota-test=install-trial/,/^=== boot: /p')
[ "$(echo "$trial" | sed -n 's/.*PHONE-OTA: booted=\([ab]\) .*/\1/p' | tr '\n' ' ')" = "a a b " ] || ok=0
echo "$trial" | grep -a 'PHONE-OTA: booted=' | head -n 1 | grep -q 'booted=a primary=a good=b tries=1 ' || ok=0
[ "$(echo "$trial" | grep -a -c 'PHONE-OTA: trial failed: the shell did not come up with its renderer and an app; the phone restarts by itself')" = 2 ] || ok=0
# Back on B after A's tries were spent, the shell has Settings say so.
echo "$out" | grep -q 'shell: .*system update: 0.6 did not come up on slot a; the phone went back' || ok=0
# The power cut while RAUC wrote B: A started as before, and the shell
# says the install did not finish.
echo "$out" | grep -q 'power cut after [0-9]* MB written to slot b' || ok=0
echo "$out" | grep -q 'shell: .*installing 0.6 did not finish: the phone restarted meanwhile; still on slot a' || ok=0
# The data partition full: the shell's record of the install went into
# the room it kept (a power cut there would be told), RAUC read the
# bundle's block hash index into memory, its copy in the data directory
# not written (rauc-patches.inc; the install still adaptive, below), B
# installed, and came up healthy on it (the boot before the rollback
# lane's four reports and install-left's three).
echo "$out" | grep -q 'data partition full: ' || ok=0
echo "$out" | grep -q 'shell: .*the data partition is full: update-installing.json goes into the room kept for it' || ok=0
echo "$out" | grep -q 'data partition full: rauc: .*Reading hash index .* into memory' || ok=0
echo "$out" | grep 'booted=' | tail -n 8 | head -n 1 | grep -q 'booted=b primary=b good=b .*health=shell=' || ok=0
# Automatic updates: held back on the metered network, installed once it
# was not, and the slot installed so came up healthy.
echo "$out" | grep -q 'automatic: .*not now: on a metered network (Kario-Test).*installing ' || ok=0
echo "$out" | grep -q ': installed (automatic)' || ok=0
echo "$out" | grep 'booted=a primary=a good=a ' | grep -q 'health=shell=' || ok=0
[ "$(echo "$out" | grep -c 'held (staged): ')" = 1 ] || ok=0
[ "$(echo "$out" | grep -c 'held (paused): ')" = 1 ] || ok=0
# The healthy B ran the shell with its renderer and an app (the A without
# a display never did: the slots booted show it rolled back).
echo "$out" | grep 'booted=b ' | grep -q 'health=shell=' || ok=0
# B, marked good, told the update server so (the server's side: the shell
# may send it before the step's script looks, so the phone may not say),
# signed by the phone: the update server took it (it refuses unsigned
# ones), or every report kept verifies.
grep -q '"outcome":"good"' "$www/reports.jsonl" || ok=0
# Back on B after A's tries were spent, the shell reported the rollback.
# The update server keeps one report per phone and version, and B's good
# came first: the real one answers it but keeps nothing, so the phone's
# side tells.
if [ -n "${OTA_SERVER:-}" ]; then
	echo "$out" | grep -q 'system update: reported [^ ]* rollback' || ok=0
else
	grep -q '"outcome":"rollback"' "$www/reports.jsonl" || ok=0
fi
if [ -n "${OTA_SERVER:-}" ]; then
	grep '"outcome":"good"' "$www/reports.jsonl" | grep -q '"attested":true' || ok=0
	cat /work/build/ota-www.log /work/build/ota-www-left.log | grep -q 'REPORT 403' && ok=0
else
	grep -a -q 'OTA-VERIFY: PASS' "$log" || ok=0
fi
[ -z "${OTA_ROLLOUT:-}" ] || grep -a -q '0.6: rollout' "$log" || ok=0
# Adaptive: every install downloaded under a quarter of the bundle (the
# slots hold most blocks already); the one refused on trial read only
# what RAUC checks before it marks the slot bad.
[ "$(echo "$out" | grep -c 'downloaded ')" = 10 ] || ok=0
for n in $(echo "$out" | sed -n 's/.*downloaded \([0-9]*\) of.*/\1/p'); do
	[ $((n * 4)) -lt "$size" ] || ok=0
done
# Every system ran from its slot through dm-verity, read-only.
[ "$(echo "$out" | grep 'booted=' | grep -cv 'root=/dev/mapper/root_[ab]:ro health=')" = 0 ] || ok=0
# Every boot state the initramfs and RAUC's backend wrote has its md5= line
# (the image's busybox md5sum) and a copy the same.
[ "$(echo "$out" | grep 'booted=' | grep -cv ' state=whole')" = 0 ] || ok=0
# RAUC keeps its block hash indexes on the data partition: however many
# installs went before, the state partition holds its own few files.
files=$(echo "$out" | sed -n 's/^PHONE-OTA: room: .*, its files \([0-9]*\);.*/\1/p' | sort -n | tail -n 1)
echo "the state partition's files: at most ${files:-no} KiB"
[ "$(echo "$out" | grep -c '^PHONE-OTA: room: ')" = "$(echo "$out" | grep -c '^PHONE-OTA: booted=')" ] || ok=0
[ "${files:-1024}" -lt 1024 ] || ok=0
# RAUC's directory of an earlier build, left before an install (old_rauc):
# as rauc.service started, its status became RAUC's and the rest went,
# before that boot reported its room; RAUC's status named both slots'
# versions before the install and after.
echo "$out" | grep -q "old RAUC directory: RAUC's status from an earlier build moved: /var/lib/slots/rauc/central.raucs to /var/lib/slots/rauc.raucs RAUC's directory from an earlier build removed: /var/lib/slots/rauc, [0-9]* KiB *; /var/lib/slots/rauc gone; versions before the install a=[^ ][^ ]* b=[^ ][^ ]* *, after a=[^ ][^ ]* b=[^ ][^ ]* *$" || ok=0
# A's damaged hash tree, then its damaged file system.
[ "$(echo "$refused" | grep -c 'data does not match the root hash')" = 2 ] || ok=0
[ "$(echo "$refused" | grep -c 'signature does not check out')" = 1 ] || ok=0
# Every slot opened was checked against its vbmeta image (the disk and the
# bundles carry one): A refused for its changed one, and for its rollback
# index once B, good, raised the stored minimum to its own.
echo "$clean" | grep -a -q 'phone-initramfs: slot [ab]: no vbmeta image' && ok=0
[ "$(echo "$refused" | grep -c 'vbmeta: its hash does not match its header and auxiliary block')" = 1 ] || ok=0
[ "$(echo "$refused" | grep -c 'vbmeta: rollback index 0, below the stored minimum 1')" = 1 ] || ok=0
echo "$clean" | grep -a -q "phone-initramfs: slot b: vbmeta signed with Kario's AVB key, rollback index 1 (stored minimum 0), .*; the stored minimum is now 1" || ok=0
# install-left, the shell killed while RAUC installed. From the server,
# the download under way: the restarted shell took the install over, and
# RAUC failed it with the proxy gone, the download's failure: RAUC idle
# with its error (LastError) once the restarted shell's script ended, its
# service not killed by a signal (RAUC 1.15.2 died of SIGBUS there and
# named no reason: rauc-patches.inc); Settings said so and offered the
# update again. Sideloaded, B being written: the restarted shell showed
# the install under way, then installed, with the notification, the record
# the report goes from, the bundle gone; B came up, marked good, the shell
# said so, and the server has its report.
left=$(echo "$clean" | sed -n '/^=== boot: .*phone.ota-test=install-left/,$p')
echo "$left" | grep -a -q 'PHONE-OTA: install-left: server: after [0-9]* KB of the bundle downloaded: the shell killed' || ok=0
echo "$left" | grep -a -q "PHONE-OTA: install-left: server: the restarted shell's ota-left-failed.script passed" || ok=0
echo "$left" | grep -a -q 'PHONE-OTA: install-left: server: RAUC over D-Bus after: {"type":"s","data":"idle"} {"type":"s","data":"[^"]' || ok=0
echo "$left" | grep -a 'PHONE-OTA: install-left: server: rauc.service: ' | grep -q -e 'code=killed' -e 'code=dumped' && ok=0
echo "$left" | grep -a -q -E 'PHONE-OTA: install-left: server: system update: the shell restarted while .*;system update failed after the shell restarted \(.*; rauc: (download|[a-z]+, a stream through the proxy that ended with the shell)\)' || ok=0
echo "$left" | grep -a -q 'PHONE-OTA: install-left: sideload: after [0-9]* MB written to slot b: the shell killed' || ok=0
echo "$left" | grep -a -q "PHONE-OTA: install-left: sideload: the restarted shell's ota-left-installed.script passed" || ok=0
echo "$left" | grep -a 'PHONE-OTA: install-left: sideload: system update installed: RAUC finished [^ ]* into slot b after the shell restarted; record: ' |
	grep -q '"slot":"b".*; the bundle on the data partition: gone;' || ok=0
echo "$left" | grep -a 'PHONE-OTA: booted=' | tail -n 1 | grep -q 'booted=b primary=b good=b .*health=shell=' || ok=0
echo "$left" | grep -a -q 'PHONE-OTA: shell: .*system update: [^ ]* came up on slot b and was marked good;.*system update: reported [^ ]* good' || ok=0
grep -q '"POST /left/report HTTP/1.1" 2' /work/build/ota-www-left.log || ok=0
echo "$out" | grep -q FAIL && ok=0
[ $ok = 1 ] && echo "PHONE-OTA-RESULT: PASS" || echo "PHONE-OTA-RESULT: FAIL"
[ $ok = 1 ]
