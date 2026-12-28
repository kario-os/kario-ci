# Development machines only (make web-gpu-test): the web view's GPU path
# (shell/webgpu_test.go) on a machine without a GPU. A QEMU guest gets a
# render node: virtio-gpu with virgl, whose GL QEMU draws with this image's
# Mesa (llvmpipe) through SDL on Xvfb, as no render node, vgem or vkms is
# open to a user here. The guest boots Debian's kernel from a small
# initramfs (gpu-initramfs.sh) onto the web view's container image
# (localhost/phone-webview-sandbox: the 6T's Mesa, virgl among its
# drivers), shared read-only over 9p under a writable overlay in its memory.
FROM localhost/phone-webview-llvmpipe
RUN apt-get update && apt-get install -y --no-install-recommends \
        qemu-system-x86 qemu-system-gui qemu-system-modules-opengl xvfb xauth \
        libgl1 libglx-mesa0 libgl1-mesa-dri \
        linux-image-amd64 busybox-static kmod cpio xz-utils zstd \
    && rm -rf /var/lib/apt/lists/*
# WPEBackend-fdo as the image has it: the version of Debian's and of the
# image's, with the image's patches (the build context fdo, from
# yocto/meta-phone/dynamic-layers/webkit/recipes-browser/wpebackend-fdo),
# which the guest takes in place of Debian's (gpu-init.sh).
ARG FDO=1.16.0
ARG FDO_SHA256=beddf321232d5bd08106c179dbc600f8ce88eb3620b4a59a6329063b78f64635
COPY --from=fdo *.patch /tmp/fdo/
RUN apt-get update && apt-get install -y --no-install-recommends \
        curl g++ meson ninja-build patch libepoxy-dev libwayland-dev libglib2.0-dev libwpe-1.0-dev libegl-dev \
    && rm -rf /var/lib/apt/lists/* \
    && curl -sfL --retry 5 --retry-all-errors --retry-delay 2 --connect-timeout 30 -o /tmp/fdo.tar.xz https://wpewebkit.org/releases/wpebackend-fdo-$FDO.tar.xz \
    && echo "$FDO_SHA256  /tmp/fdo.tar.xz" | sha256sum -c - \
    && mkdir /tmp/fdo/src && tar -C /tmp/fdo/src --strip-components=1 -xJf /tmp/fdo.tar.xz \
    && for p in /tmp/fdo/*.patch; do patch -d /tmp/fdo/src -p1 < "$p" || exit 1; done \
    && meson setup /tmp/fdo/build /tmp/fdo/src --prefix=/usr --buildtype=release \
    && ninja --quiet -C /tmp/fdo/build \
    && mkdir -p /usr/lib/kario-gpu/fdo && cp -L /tmp/fdo/build/libWPEBackend-fdo-1.0.so.1 /usr/lib/kario-gpu/fdo/ \
    && rm -rf /tmp/fdo /tmp/fdo.tar.xz
COPY gpu-initramfs.sh gpu-init.sh gpu-guest.sh gpu-vm.sh /usr/lib/kario-gpu/
RUN sh /usr/lib/kario-gpu/gpu-initramfs.sh /usr/lib/kario-gpu
