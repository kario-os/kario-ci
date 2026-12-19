# Development machines only (make web-sandbox-test, make web-smooth): the
# web view's container with GStreamer's base (GL included) and good plugins
# for WebKit's video (no bad, ugly or libav ones). Its first stage keeps
# Debian's Mesa (llvmpipe too, make web-smooth's localhost/phone-webview-llvmpipe).
FROM localhost/phone-webview-dev AS llvmpipe
RUN apt-get update && apt-get install -y --no-install-recommends \
        gstreamer1.0-plugins-base gstreamer1.0-gl gstreamer1.0-plugins-good gstreamer1.0-alsa \
    && rm -rf /var/lib/apt/lists/*
# The plugins the phone image has (yocto/kas/webview.yml; its manifest of
# 2026-12-16): the base set as oe-core builds it (with opus, which
# webview.yml adds; not the X11 sinks or pango, which a web view never
# uses), of the good set those wpewebkit depends on and WebM's demuxer and
# VP8/VP9 decoders (matroska, vpx), so no MP4 demuxer and no H.264, HEVC or
# AV1 decoder. GST_PLUGIN_SYSTEM_PATH_1_0=/usr/lib/kario-gst-phone gives a
# web view these alone. kariosink is not among them: as on the phone it is
# in gstreamer-1.0 beside phone-webview (here /w, make webview-dev's
# build), which puts it on its web processes' GST_PLUGIN_PATH.
RUN d=/usr/lib/kario-gst-phone && mkdir $d \
    && for f in $(dpkg -L libgstreamer1.0-0 | grep '/gstreamer-1.0/libgst[^/]*\.so$'); do ln -s $f $d/; done \
    && g=$(dirname $(dpkg -L gstreamer1.0-plugins-base | grep '/libgstplayback\.so$')) \
    && for p in adder alsa app audioconvert audiomixer audiorate audioresample audiotestsrc basedebug compositor dsd \
                encoding gio ogg opengl opus overlaycomposition pbtypes playback rawparse subparse tcp theora \
                typefindfunctions videoconvertscale videorate videotestsrc volume vorbis \
                audiofx audioparsers autodetect avi deinterlace interleave matroska vpx; do \
           test -e $g/libgst$p.so && ln -s $g/libgst$p.so $d/ || { echo "no $p plugin in $g"; exit 1; }; done
# A handset to WebKit, as the image says (yocto base-files).
RUN echo CHASSIS=handset > /etc/machine-info

# The phones' Mesa in place of Debian's. Mesa 26 as oe-core builds it for
# the images with the web view (yocto/kas/phone-qemuarm64.yml's gpu section
# plus webview.yml's additions): llvmpipe on a shared libLLVM, softpipe,
# virgl and zink, EGL, GLES and GBM on the Wayland platform, no
# EGL_WL_bind_wayland_display (Mesa 26's default), no Vulkan driver and no
# Vulkan loader in the image. LLVM is Debian's 19, the phones' oe-core's 22.
# freedreno is left out: nothing in the sandbox can open the GPU it drives.
FROM llvmpipe
ARG MESA=26.0.5
ARG MESA_SHA256=d229c9937d9a25ca0a8958c59f425174563d300ec42acbea2dbe84a055023368
RUN apt-get update && apt-get install -y --no-install-recommends \
        curl xz-utils g++ meson ninja-build bison flex python3-mako python3-yaml python3-packaging \
        libdrm-dev libexpat1-dev zlib1g-dev wayland-protocols libwayland-egl-backend-dev llvm-dev \
    && rm -rf /var/lib/apt/lists/*
RUN curl -sfLo /tmp/mesa.tar.xz https://archive.mesa3d.org/mesa-$MESA.tar.xz \
    && echo "$MESA_SHA256  /tmp/mesa.tar.xz" | sha256sum -c - \
    && tar -C /tmp -xJf /tmp/mesa.tar.xz \
    && cd /tmp/mesa-$MESA \
    && meson setup build --prefix=/usr --libdir=lib/x86_64-linux-gnu --buildtype=release -Doptimization=2 -Db_ndebug=true \
        -Dplatforms=wayland -Dgallium-drivers=llvmpipe,softpipe,virgl,zink -Dvulkan-drivers= -Dllvm=enabled -Dshared-llvm=enabled \
        -Dopengl=true -Degl=enabled -Dgles1=enabled -Dgles2=enabled -Dgbm=enabled -Dglx=disabled \
        -Dglvnd=disabled -Dexpat=enabled -Dxmlconfig=enabled -Dzlib=enabled -Dvideo-codecs= \
    && ninja --quiet -C build \
    && cd /usr/lib/x86_64-linux-gnu && rm -rf dri libvulkan.so* libEGL* libGLESv2* libgbm* libgallium-* \
        /usr/share/glvnd/egl_vendor.d/50_mesa.json \
    && ninja --quiet -C /tmp/mesa-$MESA/build install \
    && rm -rf /tmp/mesa-$MESA /tmp/mesa.tar.xz && ldconfig
