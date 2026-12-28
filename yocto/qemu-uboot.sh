#!/bin/sh
# Run inside `kas-container shell` with yocto/kas/uboot-qemu.yml, after
# bitbake u-boot phone-image: Kario's verified A/B boot on QEMU
# (43-phone-partitions.md §8.8.4). U-Boot with kario_boot is QEMU's
# firmware, on a disk laid out like the reference phones' that
# qemu-uboot.py makes from this build's images; each case a boot or a few
# (qemu-uboot.py's list), each boot's console in $w/<case>-<n>.log, the
# update bundle of its install case in $w/www. UBOOT_ONLY: some of the
# cases, by name.
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/uboot-test
log=/work/build/qemu-uboot.log
rm -rf "$w" && mkdir -p "$w"
sysroot=$(pwd)/tmp/work/qemuarm64-poky-linux/phone-image/1.0/recipe-sysroot-native
# shellcheck disable=SC2086 # the case names, split
python3 "$here/qemu-uboot.py" test "$(pwd)/$deploy" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.verity)" \
	"$sysroot" /work/ota-keys "$w" ${UBOOT_ONLY:-} 2>&1 | tee "$log"
status=0
grep -q '^PHONE-UBOOT-RESULT: PASS' "$log" || status=1
rm -rf "$w/uboot.img" "$w/pflash1.img" "$w/other.pem" "$w/system.pem" "$w/www"
exit $status
