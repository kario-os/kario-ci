#!/bin/sh
# Run inside `kas-container shell`: a system update's download going
# silent half-way (25-system-update.md §3.1) on a copy of the A/B disk
# image. Each boot installs from slot a into slot b through Settings, and
# the download goes silent part way (ota-test install-stall), in the block
# hash index RAUC reads before it writes: first, once 2 MiB came, the
# server stops sending and keeps its connections; then, once 1 MiB came
# (an adaptive install downloads little more than 3), the phone's address
# changes while the server holds a range, as when a mobile network's NAT
# drops its flows. The Shell's install proxy ends a download that has had
# no byte for a minute, and RAUC's streaming helper asks again on a new
# connection: each time the proxy must end it within 75 s of the silence,
# and the install end installed within 240 s, with neither the kernel's NBD
# timeout (300 s) nor a retry or failure of the Shell's. The bundle is
# served from here, which QEMU's user network shows as 10.0.2.2.
set -u
here=$(cd "$(dirname "$0")" && pwd)
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
log=/work/build/qemu-ota-stall.log
www=/work/build/ota-stall-www
wwwlog=/work/build/ota-stall-www.log
: > "$log"
# What it boots, copied: a build in this work directory meanwhile changes
# nothing here.
own=/work/build/ota-stall
rm -rf "$own" && mkdir -p "$own"
src=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
kernel=$(sed -n 's/^qb_default_kernel = //p' "$src")
cp "$(readlink -f "$deploy/$kernel")" "$own/$kernel"
conf=$own/$(basename "$src")
sed "s|= \.\./\.\./\.\./|= $PWD/tmp/|" "$src" > "$conf"
# runqemu takes a disk image only by a name with ".rootfs." in it.
disk=$own/ota-stall-disk.rootfs.wic
cp "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.wic)" "$disk"
image=$(stat -c %s "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.verity)")
rm -rf "$www" && mkdir -p "$www"
cp "$(readlink -f $deploy/phone-bundle-qemuarm64.raucb)" "$www/phone.raucb"
size=$(stat -c %s "$www/phone.raucb")
printf '{"version": "0.6", "notes": "Stall test", "size": %d, "url": "phone.raucb"}\n' "$size" > "$www/latest.json"
# The bundle at 256 KiB/s: an adaptive install's 3 MB would otherwise come
# between two of ota-test's looks, a second apart.
OTA_RATE=262144 python3 "$here"/ota-www.py 8789 "$www" > "$wwwlog" 2>&1 &
server=$!

# boot <kernel parameters>: one step.
boot() {
	echo "=== boot: $*" >> "$log"
	from=$(wc -l < "$wwwlog")
	timeout 1800 runqemu "$conf" "$disk" nographic slirp bootparams="$*" </dev/null >> "$log" 2>&1
	got=$(tail -n +$((from + 1)) "$wwwlog" | awk '$2 == "/phone.raucb" { n += $3 } END { print n + 0 }')
	echo "PHONE-OTA: downloaded $got of $size bytes of the bundle" >> "$log"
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
# every block of it.
wipe_b() {
	# shellcheck disable=SC2046 # two numbers
	set -- $(part rootfs_b)
	dd if=/dev/zero of="$disk" bs=1M count=$(((image + 1048575) / 1048576)) oflag=seek_bytes seek="$1" conv=notrunc 2>/dev/null
	echo "=== wiped: slot b's first $image bytes" >> "$log"
}

started=$(date +%s)
wipe_b
boot phone.ota-test=install-stall phone.ota-stall=server
wipe_b
boot phone.ota-test=install-stall phone.ota-stall=drop phone.ota-stall-at=1024
kill $server
echo "=== $(($(date +%s) - started)) s" >> "$log"

python3 "$here"/qemu-console.py text "$log" > /work/build/qemu-ota-stall.text 2> /work/build/qemu-ota-stall.damaged
mended=$?
clean=$(cat /work/build/qemu-ota-stall.text)
out=$(echo "$clean" | grep -a -o 'PHONE-OTA: .*')
echo "$out"
cat /work/build/qemu-ota-stall.damaged
grep -a -e STALL -e HOLD -e '/\.stall/' -e '/\.hold/' "$wwwlog"
tail -n 1 "$log"
ok=1
[ $mended = 0 ] || ok=0
for how in server drop; do
	line=$(echo "$out" | grep "stall $how: ")
	echo "$out" | grep -q "silent ($how) after [0-9]* KB of the bundle" || ok=0
	ended=$(echo "$line" | sed -n 's/.*the proxy ended a download \([0-9]*\) s after.*/\1/p')
	[ -n "$ended" ] && [ "$ended" -le 75 ] || ok=0
	took=$(echo "$line" | sed -n 's/.*; installed \([0-9]*\) s after the silence.*/\1/p')
	[ -n "$took" ] && [ "$took" -le 240 ] || ok=0
	echo "$line" | grep -q "the kernel's NBD timeout: none;" || ok=0
	echo "$line" | grep -q "the shell's retry: none;" || ok=0
	echo "$line" | grep -q "the shell's failure: none;" || ok=0
done
# The drop took: the old address stayed gone.
echo "$out" | grep 'addresses: ' | grep -q '10\.0\.2\.16/' || ok=0
echo "$out" | grep 'addresses: ' | grep -q '10\.0\.2\.15/' && ok=0
[ "$(echo "$out" | grep -c 'slot a kept for the next start')" = 2 ] || ok=0
[ "$(echo "$out" | grep 'booted=' | grep -cv 'booted=a primary=a .* state=whole')" = 0 ] || ok=0
echo "$out" | grep -q FAIL && ok=0
[ $ok = 1 ] && echo "PHONE-OTA-STALL-RESULT: PASS" || echo "PHONE-OTA-STALL-RESULT: FAIL"
[ $ok = 1 ]
