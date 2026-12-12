# Development machines only (make web-sandbox-test): the web view's
# container with the OnePlus 6T's Mesa in place of Debian's. Mesa 26 as
# oe-core builds it for the phone (yocto/kas/phone-qemuarm64.yml's gpu
# section plus webview.yml's additions): softpipe, virgl and zink, EGL,
# GLES and GBM on the Wayland platform, no LLVM (so no llvmpipe), no
# EGL_WL_bind_wayland_display (Mesa 26's default) and no Vulkan loader in
# the image. freedreno is left out: nothing in the sandbox can open the GPU
# it drives. GStreamer's base and good plugins, as the phone has them for
# WebKit's video (no bad, ugly or libav ones).
FROM localhost/phone-webview-dev
ARG MESA=26.0.5
ARG MESA_SHA256=d229c9937d9a25ca0a8958c59f425174563d300ec42acbea2dbe84a055023368
RUN apt-get update && apt-get install -y --no-install-recommends \
        curl xz-utils g++ meson ninja-build bison flex python3-mako python3-yaml python3-packaging \
        libdrm-dev libexpat1-dev zlib1g-dev wayland-protocols libwayland-egl-backend-dev \
        gstreamer1.0-plugins-base gstreamer1.0-plugins-good gstreamer1.0-alsa \
    && rm -rf /var/lib/apt/lists/*
RUN curl -sfLo /tmp/mesa.tar.xz https://archive.mesa3d.org/mesa-$MESA.tar.xz \
    && echo "$MESA_SHA256  /tmp/mesa.tar.xz" | sha256sum -c - \
    && tar -C /tmp -xJf /tmp/mesa.tar.xz \
    && cd /tmp/mesa-$MESA \
    && meson setup build --prefix=/usr --libdir=lib/x86_64-linux-gnu --buildtype=release -Doptimization=2 -Db_ndebug=true \
        -Dplatforms=wayland -Dgallium-drivers=softpipe,virgl,zink -Dvulkan-drivers= -Dllvm=disabled \
        -Dopengl=true -Degl=enabled -Dgles1=enabled -Dgles2=enabled -Dgbm=enabled -Dglx=disabled \
        -Dglvnd=disabled -Dexpat=enabled -Dxmlconfig=enabled -Dzlib=enabled -Dvideo-codecs= \
    && ninja --quiet -C build \
    && cd /usr/lib/x86_64-linux-gnu && rm -rf dri libvulkan.so* libEGL* libGLESv2* libgbm* libgallium-* \
        /usr/share/glvnd/egl_vendor.d/50_mesa.json \
    && ninja --quiet -C /tmp/mesa-$MESA/build install \
    && rm -rf /tmp/mesa-$MESA /tmp/mesa.tar.xz && ldconfig
