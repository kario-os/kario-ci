SUMMARY = "phone-webview: the web view process behind web nodes (WPE WebKit)"
DESCRIPTION = "Renders an app's pages into shared memory media surfaces for the pixel \
renderer, with spatial navigation, form editing through the system input method, system \
dialogs and the phone.call bridge to the shell's broker (14-tui-route-and-app-framework.md §5). phone-shell \
starts one per host app, sandboxed under the app's web uid. Links WPE WebKit's legacy API \
(libwpe + WPEBackend-fdo: shared memory buffers, or on the GPU path its DMA-BUF pool), so \
wpewebkit needs no extra PACKAGECONFIG. \
kariosink, its web processes' GStreamer audio sink, writes a page's sound into a ring of \
phone-audiod's (20-audio.md §3.1)."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${PHONE_KARIO_LICENSE};md5=89aea4e17d99a7cacdbeed46a0096b10"

# webview/: read from the working tree kas mounts, or the commit
# (phone-src.bbclass).
FILESEXTRAPATHS:prepend := "${THISDIR}/../../../../webview:${THISDIR}/../../../..:"
SRC_URI = "${@phone_src(d, 'file://phone-webview.c file://view.c file://view.h file://gpu.c file://gpu.h file://bounds.h file://framestats.h file://sound.c file://soundring.h file://kariosink.c file://nav.js file://bridge.js file://call.js file://mediaoff.js file://touch.js file://scripts.sh file://Makefile file://locale/zh-Hans.json file://locale/zh-Hant.json file://locale/es.json file://LICENSE')} \
           file://60-phone-videodec.rules"
S = "${@phone_dir(d, '', 'webview')}"

# GStreamer: whether WebKit's media player has what it cannot do without
# (view.c's media_off); wpewebkit's video brings it in anyway. Its base
# set's audio library: kariosink. EGL, GLES, GBM and libdrm: the GPU path
# (gpu.c), Mesa's on the image.
DEPENDS = "wpewebkit libwpe wpebackend-fdo wayland glib-2.0 gstreamer1.0 gstreamer1.0-plugins-base \
           virtual/egl virtual/libgles2 virtual/libgbm libdrm"

inherit pkgconfig phone-src useradd

do_compile() {
    oe_runmake -C ${S} O=${B}
}

do_install() {
    install -d ${D}${libdir}/phone/bin/gstreamer-1.0 ${D}${nonarch_base_libdir}/udev/rules.d
    install -m 0755 ${B}/phone-webview ${D}${libdir}/phone/bin/phone-webview
    install -m 0755 ${B}/gstreamer-1.0/libgstkariosink.so ${D}${libdir}/phone/bin/gstreamer-1.0/
    install -m 0644 ${UNPACKDIR}/60-phone-videodec.rules ${D}${nonarch_base_libdir}/udev/rules.d/
}

# WebKit picks fonts through fontconfig: the same CJK face as the renderer.
# https needs libsoup's TLS backend (glib-networking) and the roots it reads
# (ca-certificates), which come only as recommendations otherwise.
RDEPENDS:${PN} += "wpebackend-fdo fonts-noto-cjk glib-networking ca-certificates ${PN}-kariosink"
# GBM's backend (dri_gbm.so), which the GPU path's buffers need: without it
# frames go through shared memory.
RRECOMMENDS:${PN} += "mesa-megadriver"

# Beside phone-webview, which puts it on the GStreamer plugin path of its
# web processes alone (sound.c): no other process loads it.
PACKAGES =+ "${PN}-kariosink ${PN}-videodec"
FILES:${PN} = "${libdir}/phone/bin/phone-webview"
FILES:${PN}-kariosink = "${libdir}/phone/bin/gstreamer-1.0/libgstkariosink.so"

# The SoC's video decoder nodes to the phone-videodec group, which the
# Shell gives an app's web process with those nodes (shell/webdecode.go):
# an image with the patented formats alone installs it (yocto/kas/
# webview.yml's zz-web-video-patented). A group without a user, its number fixed as the
# services' (17-app-sandbox.md §5.8).
FILES:${PN}-videodec = "${nonarch_base_libdir}/udev/rules.d/60-phone-videodec.rules"
USERADD_PACKAGES = "${PN}-videodec"
GROUPADD_PARAM:${PN}-videodec = "--system --gid 9820 phone-videodec"
