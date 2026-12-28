#!/bin/sh
# The GPU test guest's kernel and initramfs into $1 (gpu.Containerfile):
# Debian's kernel; busybox; the modules the guest needs for its root (9p
# over virtio, an overlay), its GPU (virtio-gpu) and a network that goes
# nowhere (dummy), uncompressed for busybox's insmod, in the order modprobe
# gives; gpu-init.sh as /init, gpu-guest.sh and the image's WPEBackend-fdo
# (gpu.Containerfile) beside it.
set -eu
out=$1
lib=$(dirname "$0")
kver=$(ls /lib/modules | sort -V | tail -1)
cp "/boot/vmlinuz-$kver" "$out/vmlinuz"
d=$(mktemp -d)
mkdir -p "$d/bin" "$d/mod" "$d/proc" "$d/sys" "$d/dev" "$d/lower" "$d/rw" "$d/newroot"
cp /bin/busybox "$d/bin/busybox"
for m in virtio_pci 9pnet_virtio 9p overlay virtio_gpu dummy; do
    modprobe -S "$kver" --show-depends "$m"
done | awk '$1 == "insmod" && !seen[$2]++ { print $2 }' > "$d/list"
: > "$d/mod/order"
while read -r ko; do
    name=$(basename "$ko")
    name=${name%.xz}
    name=${name%.zst}
    case $ko in
    *.xz) xz -dc "$ko" > "$d/mod/$name" ;;
    *.zst) zstd -qdc "$ko" > "$d/mod/$name" ;;
    *) cp "$ko" "$d/mod/$name" ;;
    esac
    echo "$name" >> "$d/mod/order"
done < "$d/list"
rm "$d/list"
cp "$lib/gpu-init.sh" "$d/init"
cp "$lib/gpu-guest.sh" "$d/guest.sh"
cp "$lib/fdo/libWPEBackend-fdo-1.0.so.1" "$d/"
chmod 755 "$d/init"
echo "gpu-initramfs: kernel $kver, modules $(tr '\n' ' ' < "$d/mod/order")"
(cd "$d" && find . | cpio -o -H newc --quiet | gzip -1) > "$out/initrd.img"
rm -rf "$d"
