SUMMARY = "libcamera: the Linux camera stack, for phone-camerad"
DESCRIPTION = "libcamera with the simple pipeline handler and the software ISP \
(debayering on the GPU through EGL and GLES, statistics, exposure and white \
balance on the CPU), for sensors whose ISP Linux does not drive: the OnePlus \
6T's (39-oneplus-6t.md). phone-camerad, the camera helper phone-mediad runs \
(24-sku-framework.md §8.4), is its user; no GStreamer, Qt, Python or V4L2 \
compatibility layer."
HOMEPAGE = "https://libcamera.org/"
SECTION = "libs"
LICENSE = "LGPL-2.1-or-later & GPL-2.0-or-later"
LIC_FILES_CHKSUM = "file://LICENSES/GPL-2.0-or-later.txt;md5=fed54355545ffd980b814dab4a3b312c \
                    file://LICENSES/LGPL-2.1-or-later.txt;md5=2a4f4fd2128ea2f65047ee63fbca9f68"

# meta-multimedia's libcamera is older (0.6.0) and its layer is not in the
# build; the epoch is its, so neither replaces the other unnoticed.
PE = "1"
SRC_URI = "git://gitlab.freedesktop.org/camera/libcamera.git;protocol=https;branch=master;tag=v${PV}"
SRCREV = "df8e348d64b4932a0676256ed24f0da3ee9438bc"

# openssl-native: the build signs the IPA modules with the openssl program.
DEPENDS = "python3-pyyaml-native python3-jinja2-native python3-ply-native chrpath-native openssl-native libyaml openssl virtual/egl virtual/libgles2"

inherit meson pkgconfig python3native

# The pipelines and IPA modules of the boards that use it: a machine's
# layer adds its own (the simple one is the 6T's, CAMSS).
LIBCAMERA_PIPELINES ??= "simple"
LIBCAMERA_IPAS ??= "softisp"

# cam (libcamera-tools): lists the cameras and captures frames to files, for
# a board's bring-up (45-6t-checklist.md §14).
PACKAGECONFIG ??= "cam"
PACKAGECONFIG[cam] = "-Dcam=enabled,-Dcam=disabled,libevent"

# udev: libcamera enumerates sysfs instead (the helper's sandbox has no
# network, so no udev events either). The IPA signature comes from
# OpenSSL's libcrypto (no GnuTLS in DEPENDS).
EXTRA_OEMESON = " \
    -Dpipelines=${@','.join(d.getVar('LIBCAMERA_PIPELINES').split())} \
    -Dipas=${@','.join(d.getVar('LIBCAMERA_IPAS').split())} \
    -Dsoftisp-gpu=enabled \
    -Dudev=disabled \
    -Dv4l2=disabled \
    -Dgstreamer=disabled \
    -Dqcam=disabled \
    -Dpycamera=disabled \
    -Dlc-compliance=disabled \
    -Dandroid=disabled \
    -Dcam-output-kms=disabled \
    -Dcam-output-sdl2=disabled \
    -Dcam-jpeg=disabled \
    -Dapps-output-dng=disabled \
    -Drpi-awb-nn=disabled \
    -Dlibdw=disabled \
    -Dlibunwind=disabled \
    -Dtracing=disabled \
    -Ddocumentation=disabled \
    -Dtest=false \
"

do_install:append() {
    chrpath -d ${D}${libdir}/libcamera.so
}

# Stripping changes the IPA modules after the build signed them; one whose
# signature does not match runs isolated in a process of its own, which the
# helper's seccomp filter does not let libcamera start (clone3).
do_package:append() {
    bb.build.exec_func("do_package_recalculate_ipa_signatures", d)
}

do_package_recalculate_ipa_signatures() {
    local modules
    for module in $(find ${PKGD}${libdir}/libcamera -name "*.so.sign"); do
        module="${module%.sign}"
        if [ -f "${module}" ] ; then
            modules="${modules} ${module}"
        fi
    done
    ${S}/src/ipa/ipa-sign-install.sh ${B}/src/ipa-priv-key.pem "${modules}"
}

PACKAGES =+ "${PN}-tools"
FILES:${PN}-tools = "${bindir}/cam"
