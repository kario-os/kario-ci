#!/bin/busybox sh
# The GPU test guest's /init (gpu-initramfs.sh): its modules, then the web
# view's container image (9p "root", read-only) under an overlay in memory
# as its root, with WPEBackend-fdo as the image has it in place of Debian's
# (gpu.Containerfile), and gpu-guest.sh there as its init.
/bin/busybox --install -s /bin
export PATH=/bin
mount -t proc proc /proc
mount -t sysfs sys /sys
mount -t devtmpfs dev /dev
for m in $(cat /mod/order); do
    insmod "/mod/$m" 2>/dev/null || echo "gpu-init: insmod $m failed"
done
opts=trans=virtio,version=9p2000.L,msize=1048576
if ! mount -t 9p -o "$opts,ro,cache=loose" root /lower; then
    echo "gpu-init: no root over 9p"
    poweroff -f
fi
mount -t tmpfs -o mode=755 rw /rw
mkdir -p /rw/upper /rw/work
if ! mount -t overlay -o lowerdir=/lower,upperdir=/rw/upper,workdir=/rw/work overlay /newroot; then
    echo "gpu-init: no overlay on the root"
    poweroff -f
fi
lib=/newroot/usr/lib/x86_64-linux-gnu/libWPEBackend-fdo-1.0.so.1
if ! rm -f "$lib" || ! cp /libWPEBackend-fdo-1.0.so.1 "$lib"; then
    echo "gpu-init: no WPEBackend-fdo with the image's patches"
    poweroff -f
fi
mkdir -p /newroot/run/kario
cp /bin/busybox /guest.sh /newroot/run/kario/
umount /proc /sys
mount --move /dev /newroot/dev
exec switch_root /newroot /bin/sh /run/kario/guest.sh
