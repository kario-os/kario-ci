# The AV1 decoder (11-platform-architecture.md §18.1): FFmpeg's libdav1d,
# phone-mediad's (video, AVIF photos) and the web view's (gst-libav's
# avdec_libdav1d, yocto/kas/webview.yml).
# meta-openembedded's meta-multimedia recipe at the kas pin (c734c2cb),
# copied: that layer needs meta-python, which no image has. No program and
# no tests; both bit depths (AV1's Main profile is 8 and 10 bits).
SUMMARY = "dav1d AV1 decoder"
DESCRIPTION = "Targeted to be small, portable and fast."
HOMEPAGE = "https://code.videolan.org/videolan/dav1d"
SECTION = "multimedia"
LICENSE = "BSD-2-Clause"

LIC_FILES_CHKSUM = "file://COPYING;md5=48d9210a87a24f62609b5a4f777d8dfe"
# The AOM patent licence, which its README points to: its 1.2.1(b) wants
# it with the binaries of an AV1 implementation (24-sku-framework.md §8.5).
PHONE_LICENSE_NOTICES = "file://doc/PATENTS;md5=b7b0ce7ee756451fd64b93c360af7730"

SRC_URI = "git://code.videolan.org/videolan/dav1d.git;protocol=https;nobranch=1"
SRCREV = "b546257f770768b2c88258c533da38b91a06f737"

DEPENDS:append:x86 = " nasm-native"
DEPENDS:append:x86-64 = " nasm-native"

inherit meson pkgconfig

EXTRA_OEMESON += "-Denable_tools=false -Denable_tests=false"
# RVV assembler routines are not yet available for RISCV32
EXTRA_OEMESON:append:riscv32 = " -Denable_asm=false"
