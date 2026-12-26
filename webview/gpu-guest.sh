#!/bin/sh
# The GPU test guest's init on its root (gpu-init.sh): the 9p shares w (make
# web-gpu-test's build/webview, /srv) and out (/mnt, with env, the run's
# settings from gpu-vm.sh), the device nodes' modes as the image's udev
# rules make them (render nodes for anyone, cards the video group's), a
# network that goes nowhere, as a phone online has an address and a
# default route; then shell.test as env says, its output and exit code to
# out, and the machine off.
bb=/run/kario/busybox
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
opts=trans=virtio,version=9p2000.L,msize=1048576
mount -t proc proc /proc
mount -t sysfs sys /sys
mount -t tmpfs -o mode=1777 tmp /tmp
mkdir -p /dev/shm /dev/pts
mount -t tmpfs -o mode=1777 shm /dev/shm
mount -t devpts devpts /dev/pts
mount -t cgroup2 cgroup2 /sys/fs/cgroup
mount -t securityfs securityfs /sys/kernel/security
mount -t 9p -o "$opts,ro,cache=loose" w /srv
mount -t 9p -o "$opts" out /mnt
for n in /dev/dri/renderD*; do chmod 666 "$n"; done
for n in /dev/dri/card*; do chgrp 44 "$n" && chmod 660 "$n"; done
$bb hostname kario-gpu
$bb ip link set lo up
$bb ip link show dummy0 > /dev/null 2>&1 || $bb ip link add dummy0 type dummy
$bb ip addr add 10.0.2.15/24 dev dummy0
$bb ip link set dummy0 up
$bb ip route add default via 10.0.2.2 dev dummy0
# webSandboxDir's mark of a machine made for the test, as a container's.
: > /run/.containerenv
mkdir -p /tmp/home
export HOME=/tmp/home TMPDIR=/tmp
set -a
. /mnt/env
set +a
{
    echo "guest: kernel $(uname -r), security modules $(cat /sys/kernel/security/lsm)"
    ls -l /dev/dri
} > /mnt/guest.txt 2>&1
# Not in TMPDIR: the tests' lock files are there, and what they leave in
# their working directory fails them (shell/pkgdir_test.go).
mkdir -p /tmp/run
cd /tmp/run
/srv/shell.test -test.run "$PHONE_WEB_GPU_RUN" -test.v -test.timeout "${PHONE_WEB_GPU_TIMEOUT:-80m}" > /mnt/test.log 2>&1
echo $? > /mnt/rc
sync
$bb poweroff -f
