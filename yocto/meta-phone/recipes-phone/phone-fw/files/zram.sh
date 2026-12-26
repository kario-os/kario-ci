#!/bin/sh
# Compressed swap in memory (zram) for the phones of 2 GB and less
# (phone-zram.service, 17-app-sandbox.md §5.1). The SKU's memory tier
# (sku.json's memory_mb) decides whether: 2048 MB and less. The device
# holds half the memory, the tier's or the phone's own where that is less
# (QEMU's 1 GB run of a 2 GB image: 484 MB of its 968), compressed with
# zstd, at the priority over any other swap. swappiness 150: a page of
# anonymous memory compressed and read back costs about a third of what a
# file page dropped and read back from eMMC does (45 against 150 µs on a
# Cortex-A53/A55, estimated), and 200 x 150 / (150 + 45) is about 150.
# page-cluster 0: each page read ahead from zram is one more decompression,
# with no seek to save. phone.zram=0 on the kernel command line leaves it
# off (the measurements' runs without it). PHONE_ZRAM_ROOT: a tree standing
# in for / (yocto/zram-test.py).
set -u
root=${PHONE_ZRAM_ROOT:-}
say() {
	echo "phone-zram: $*"
}
case " $(cat "$root/proc/cmdline" 2>/dev/null) " in
*" phone.zram=0 "*)
	say "off (phone.zram=0)"
	exit 0
	;;
esac
tier=$(sed -n 's/.*"memory_mb": *\([0-9][0-9]*\).*/\1/p' "$root/usr/share/phone/sku.json" 2>/dev/null | head -n 1)
if [ -z "$tier" ] || [ "$tier" -gt 2048 ]; then
	say "none for the ${tier:-unknown} MB memory tier (zram is for 2048 MB and less)"
	exit 0
fi
zram=$root/sys/block/zram0
if [ ! -e "$zram/disksize" ]; then
	say "the kernel has no zram (CONFIG_ZRAM): none for the $tier MB memory tier"
	exit 0
fi
total=$(awk '/^MemTotal:/ { print int($2 / 1024) }' "$root/proc/meminfo")
size=$tier
[ "$total" -ge "$size" ] || size=$total
size=$((size / 2))
# The algorithm before the size: zram takes it only while it has none.
alg=zstd
if ! { echo zstd > "$zram/comp_algorithm"; } 2> /dev/null; then
	alg=$(sed -n 's/.*\[\([^]]*\)\].*/\1/p' "$zram/comp_algorithm" 2> /dev/null)
	alg=${alg:-its default}
	say "the kernel's zram has no zstd; $alg"
fi
if ! echo "${size}M" > "$zram/disksize"; then
	say "could not size it ($size MB)"
	exit 1
fi
mkswap "$root/dev/zram0" > /dev/null || exit 1
swapon -p 100 "$root/dev/zram0" || exit 1
echo 150 > "$root/proc/sys/vm/swappiness"
echo 0 > "$root/proc/sys/vm/page-cluster"
say "$size MB ($alg) for the $tier MB memory tier in $total MB; swappiness 150, page-cluster 0"
