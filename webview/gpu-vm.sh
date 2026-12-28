#!/bin/sh
# make web-gpu-test's guest (gpu.Containerfile), in its container with the
# web view's image at /guest, build/webview at /w and the results' directory
# at /out: Xvfb for SDL's GL, QEMU with virtio-gpu and virgl on it (TCG,
# the host has no KVM), the guest's console to standard output; then the
# guest's test output, and its exit code as ours (125 when it gave none).
# The run's settings go to the guest in /out/env: PHONE_WEB_GPU_RUN (the
# tests, a -test.run expression) and every other PHONE_WEB_* variable.
set -u
out=/out
lib=/usr/lib/kario-gpu
rm -f "$out/rc" "$out/test.log" "$out/guest.txt"
env | grep '^PHONE_WEB_' | while IFS='=' read -r k v; do
    printf "%s='%s'\n" "$k" "$(printf %s "$v" | sed "s/'/'\\\\''/g")"
done > "$out/env"
Xvfb :99 -screen 0 1024x768x24 -nolisten tcp > "$out/xvfb.log" 2>&1 &
xvfb=$!
for _ in 1 2 3 4 5 6 7 8 9 10; do
    [ -e /tmp/.X11-unix/X99 ] && break
    sleep 0.5
done
fs() { printf -- '-fsdev local,id=%s,path=%s,security_model=none%s -device virtio-9p-pci,fsdev=%s,mount_tag=%s' "$1" "$2" "$3" "$1" "$1"; }
# shellcheck disable=SC2046
DISPLAY=:99 LP_NUM_THREADS=${PHONE_WEB_GPU_GL_THREADS:-4} timeout "${PHONE_WEB_GPU_VM_TIMEOUT:-6000}" \
    qemu-system-x86_64 -machine q35 -accel tcg,thread=multi,tb-size=1024 -cpu max \
    -smp "${PHONE_WEB_GPU_CPUS:-6}" -m "${PHONE_WEB_GPU_MEM:-6144}" \
    -kernel "$lib/vmlinuz" -initrd "$lib/initrd.img" -append "console=ttyS0 panic=-1 quiet" -no-reboot \
    -device virtio-vga-gl -display sdl,gl=on \
    $(fs root /guest ,readonly=on) $(fs w /w ,readonly=on) $(fs out "$out" "") \
    -serial stdio -monitor none -nic none
qemu=$?
kill "$xvfb" 2>/dev/null
echo "gpu-vm: QEMU ended with $qemu"
cat "$out/guest.txt" 2>/dev/null
cat "$out/test.log" 2>/dev/null
rc=$(cat "$out/rc" 2>/dev/null) || rc=125
exit "$rc"
