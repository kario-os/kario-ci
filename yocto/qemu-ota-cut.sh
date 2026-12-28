#!/bin/sh
# Run inside `kas-container shell`: power cuts during a system update
# (25-system-update.md §3.2) on a copy of the A/B disk image, kept across
# boots. A cut is a boot that installs from slot a into slot b through
# Settings and stops the machine hard (sysrq, no sync) at its point
# (ota-test install-cut): during the bundle's download, half-way through
# the slot's write, with the slot written before RAUC makes it primary,
# and while the boot state is written. The boot after each must start
# slot a, Settings must say the install did not finish and offer it again
# without a new check, and that install must succeed (ota-test retry);
# slot a is then kept for the next cut. Last, the update retried after the
# boot state's cut comes up healthy on b, and a cut between the boot
# state's two renames, from b into a, starts a on trial, told and
# reported once marked good. The bundle is served from here, which QEMU's
# user network shows as 10.0.2.2.
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
log=/work/build/qemu-ota-cut.log
www=/work/build/ota-cut-www
: > "$log"
# What it boots, copied: a build in this work directory meanwhile changes
# nothing here. The qemuboot.conf names the kernel beside it and the rest
# relative to the deploy directory.
own=/work/build/ota-cut
rm -rf "$own" && mkdir -p "$own"
src=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
kernel=$(sed -n 's/^qb_default_kernel = //p' "$src")
cp "$(readlink -f "$deploy/$kernel")" "$own/$kernel"
conf=$own/$(basename "$src")
sed "s|= \.\./\.\./\.\./|= $PWD/tmp/|" "$src" > "$conf"
# runqemu takes a disk image only by a name with ".rootfs." in it.
disk=$own/ota-cut-disk.rootfs.wic
cp "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.wic)" "$disk"
image=$(stat -c %s "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.verity)")
rm -rf "$www" && mkdir -p "$www"
cp "$(readlink -f $deploy/phone-bundle-qemuarm64.raucb)" "$www/phone.raucb"
size=$(stat -c %s "$www/phone.raucb")
printf '{"version": "0.6", "notes": "Power cut test", "size": %d, "url": "phone.raucb"}\n' "$size" > "$www/latest.json"
python3 "$here"/ota-www.py 8789 "$www" > /work/build/ota-cut-www.log 2>&1 &
server=$!

# boot [novga] <kernel parameters>: one step; novga: no display device. The
# run lasts as long as the machine works; a cut-off is said in the log as a
# failure (qemu-boot.sh).
boot() {
	vga=
	[ "$1" = novga ] && vga=novga && shift
	echo "=== boot: $vga $*" >> "$log"
	from=$(wc -l < /work/build/ota-cut-www.log)
	qemu_boot "${vga:+$vga }$*" "$log" "$disk" "$conf" "$disk" nographic $vga slirp bootparams="$*"
	[ -z "$qemu_cut" ] || printf '\nPHONE-OTA: FAIL: %s\n' "$qemu_cut" >> "$log"
	got=$(tail -n +$((from + 1)) /work/build/ota-cut-www.log | awk '$2 == "/phone.raucb" { n += $3 } END { print n + 0 }')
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

# wipe_b: as much of slot b zeroed as the slot image is long: RAUC writes
# only the blocks that differ, every one now.
wipe_b() {
	# shellcheck disable=SC2046 # two numbers
	set -- $(part rootfs_b)
	dd if=/dev/zero of="$disk" bs=1M count=$(((image + 1048575) / 1048576)) oflag=seek_bytes seek="$1" conv=notrunc 2>/dev/null
	echo "=== wiped: slot b's first $image bytes" >> "$log"
}

started=$(date +%s)
# During the download: the server holds the bundle back after its first
# 3 MB (inside the block hash index RAUC reads before it writes).
echo "/phone.raucb 3000000 900" > "$www/.outage"
boot phone.ota-test=install-cut phone.ota-cut-at=download
rm -f "$www/.outage"
boot phone.ota-test=retry phone.ota-keep
wipe_b
boot phone.ota-test=install-cut phone.ota-cut-at=write phone.ota-cut=$((image / 2097152))
boot phone.ota-test=retry phone.ota-keep
boot phone.ota-test=install-cut phone.ota-cut-at=marked
boot phone.ota-test=retry phone.ota-keep
boot phone.ota-test=install-cut phone.ota-cut-at=state
boot phone.ota-test=retry                      # b primary: the retried update starts next
boot phone.ota-test=status phone.gui=1         # b healthy, marked good, told
boot phone.ota-test=install-cut phone.ota-cut-at=renamed
boot phone.ota-test=status phone.gui=1         # a on trial from the boot state renamed, healthy, told
kill $server
echo "=== $(($(date +%s) - started)) s" >> "$log"

python3 "$here"/qemu-console.py text "$log" > /work/build/qemu-ota-cut.text 2> /work/build/qemu-ota-cut.damaged
mended=$?
clean=$(cat /work/build/qemu-ota-cut.text)
out=$(echo "$clean" | grep -a -o 'PHONE-OTA: .*')
echo "$out"
cat /work/build/qemu-ota-cut.damaged
booted=$(echo "$out" | sed -n 's/.*booted=\([ab]\) primary=\([ab]\) .*/\1\2/p' | tr '\n' ' ')
echo "slots booted and primary: $booted"
ok=1
[ $mended = 0 ] || ok=0
# Each boot reports once on arrival, the retries once more after: the
# four cuts from a leave a running and primary, each retry makes b primary
# and keeps a (the fourth leaves b); b's cut from b into a leaves a primary.
[ "$booted" = "aa aa aa aa aa aa aa aa aa aa aa ab bb bb aa " ] || ok=0
echo "$out" | grep -q 'power cut after [0-9]* KB of the bundle downloaded, nothing written to slot b' || ok=0
echo "$out" | grep -q 'power cut after [0-9]* MB written to slot b' || ok=0
echo "$out" | grep -q 'power cut with slot b written, before RAUC makes it primary' || ok=0
echo "$out" | grep -q 'power cut while the boot state is written: boot.new and boot.bak.new synced, before boot.new becomes boot' || ok=0
echo "$out" | grep -q 'power cut while the boot state is written: boot renamed and synced, before boot.bak.new becomes boot.bak' || ok=0
# Half-way: the cut came in the middle of the slot image, not at its end.
for n in $(echo "$out" | sed -n 's/.*power cut after \([0-9]*\) MB written.*/\1/p'); do
	[ $((n * 1048576 * 4)) -lt $((image * 3)) ] || ok=0
done
# After each cut from a: Settings said the install did not finish (and
# offered it again: the retry's script installs without a check), and the
# install from there succeeded.
[ "$(echo "$out" | grep -c 'shell: .*installing 0.6 did not finish: the phone restarted meanwhile; still on slot a')" = 4 ] || ok=0
[ "$(echo "$out" | grep -c ': installed again$')" = 4 ] || ok=0
[ "$(echo "$out" | grep -c 'slot a kept for the next start')" = 3 ] || ok=0
# The retried update came up healthy on b and was told; the cut between
# the boot state's renames started a on trial, the install taken as one
# that ended: healthy, told and reported.
echo "$out" | grep 'booted=b primary=b good=b ' | grep -q 'health=shell=' || ok=0
echo "$out" | grep -q 'shell: .*system update: 0.6 came up on slot b and was marked good' || ok=0
echo "$out" | grep 'booted=a primary=a good=a ' | grep -q 'health=shell=' || ok=0
echo "$out" | grep -q 'shell: .*0.6 was made primary on slot a before the phone restarted' || ok=0
echo "$out" | grep -q 'shell: .*system update: 0.6 came up on slot a and was marked good' || ok=0
[ "$(grep -c '"outcome":"good"' "$www/reports.jsonl" 2>/dev/null)" = 2 ] || ok=0
# Every boot state the initramfs and RAUC's backend wrote, cut or not, is
# whole with its copy; every system ran through dm-verity.
[ "$(echo "$out" | grep 'booted=' | grep -cv ' state=whole')" = 0 ] || ok=0
[ "$(echo "$out" | grep 'booted=' | grep -cv 'root=/dev/mapper/root_[ab]:ro health=')" = 0 ] || ok=0
echo "$clean" | grep -a -q 'phone-initramfs: .*rescue mode' && ok=0
echo "$out" | grep -q FAIL && ok=0
[ $ok = 1 ] && echo "PHONE-OTA-CUT-RESULT: PASS" || echo "PHONE-OTA-CUT-RESULT: FAIL"
[ $ok = 1 ]
