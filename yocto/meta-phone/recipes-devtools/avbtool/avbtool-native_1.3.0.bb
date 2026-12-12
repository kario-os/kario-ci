SUMMARY = "AOSP's avbtool, for Android Verified Boot 2.0 images"
DESCRIPTION = "avbtool (Python 3 and the openssl program only) makes the hash footer of a boot \
image, the hashtree descriptor of a root slot and the vbmeta image signed with Kario's AVB key \
(phone-avb.bbclass, 43-phone-partitions.md §7.1). It runs on the build host only, never on a phone."
HOMEPAGE = "https://android.googlesource.com/platform/external/avb"
# avbtool.py is MIT (its header); external/avb's LICENSE, beside it, lists
# the licences of the repository's other files too.
LICENSE = "MIT"
LIC_FILES_CHKSUM = "file://avbtool.py;beginline=3;endline=23;md5=f0d1ce65ad7ad26b1cdc5049b4074477"

# external/avb at 761178607206f4cb2af79ed9eec52d8cbd814adb (2025-03-13),
# avbtool.py and LICENSE unchanged: in the layer, the release build fetches
# nothing for it, and the host tests (yocto/avb-test.py) run the same file.
SRC_URI = "file://avbtool.py file://LICENSE"
S = "${UNPACKDIR}"

inherit native

do_configure[noexec] = "1"
do_compile[noexec] = "1"

do_install() {
    install -d ${D}${bindir} ${D}${datadir}/avbtool
    install -m 0755 ${S}/avbtool.py ${D}${bindir}/avbtool
    install -m 0644 ${S}/LICENSE ${D}${datadir}/avbtool/
}
