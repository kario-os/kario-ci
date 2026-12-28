# Bluetooth headsets (20-audio.md §12.5): bluez-alsa's daemon, bluealsa,
# is the phone's A2DP source, and its ALSA plugin the PCM phone-audiod's
# aplay writes a headset's sound to (bluealsa:DEV=<address>,PROFILE=a2dp,
# a plug: the mixer's 48 kHz is resampled to the link's rate). Until
# Kario's audio moves to PipeWire (20-audio.md §12.8). The recipe of
# meta-openembedded's meta-multimedia (MIT, as bluez-alsa), which Kario's
# builds do not have, here with SBC alone: AAC needs fdk-aac (meta-
# multimedia, and AAC's patents, 11 §18.1), aptX and LDAC are not free,
# and mSBC belongs to calls over HFP, which are not built (20-audio.md
# §12.8). No bluealsa-aplay (a phone that plays what another sends), no
# hcitop, no manual pages. bluealsa-cli stays: what bluealsa has, as root
# (the 6T's check, docs/45).
SUMMARY = "BlueALSA: Bluetooth headsets (A2DP, SBC) as ALSA PCMs"
HOMEPAGE = "https://github.com/arkq/bluez-alsa"
SECTION = "multimedia"
LICENSE = "MIT"
LIC_FILES_CHKSUM = "file://LICENSE;md5=143bc4e73f39cc5e89d6e096ac0315ba"

# v4.3.1, as meta-multimedia pins it.
SRC_URI = "git://github.com/arkq/bluez-alsa.git;protocol=https;nobranch=1 \
           file://bluealsa.service \
           file://bluealsa.conf"
SRCREV = "f11569451b98a765adf9abc081632bb013f89f57"

DEPENDS = "alsa-lib bluez5 dbus glib-2.0 glib-2.0-native python3-packaging-native sbc"

inherit autotools pkgconfig python3native systemd useradd

EXTRA_OECONF = "\
    --disable-aac --disable-aptx --disable-faststream --disable-lc3plus --disable-ldac --disable-midi \
    --disable-mp3lame --disable-mpg123 --disable-msbc --disable-opus --disable-ofono --disable-upower \
    --disable-aplay --enable-cli --disable-rfcomm --disable-a2dpconf --disable-hcitop --disable-manpages \
    --disable-test --disable-systemd \
    --with-alsaplugindir=${libdir}/alsa-lib --with-alsaconfdir=${datadir}/alsa/alsa.conf.d \
    --with-dbusconfdir=${datadir}/dbus-1/system.d --with-bluealsauser=bluealsa \
"

# A user of its own (docs/17 §5.8): it reaches BlueZ for A2DP alone
# (files/bluealsa.conf) and nothing of the phone's state.
USERADD_PACKAGES = "${PN}"
GROUPADD_PARAM:${PN} = "--system --gid 9830 bluealsa"
USERADD_PARAM:${PN} = "--system --uid 9830 --gid 9830 --home-dir / --no-create-home --shell /bin/false bluealsa"

# Kario's unit and bus policy in place of bluez-alsa's: bluez-alsa's
# unit runs it as root by default, and its policy lets the audio group
# call it.
do_install:append() {
	install -m 0644 ${UNPACKDIR}/bluealsa.conf ${D}${datadir}/dbus-1/system.d/bluealsa.conf
	install -d ${D}${systemd_system_unitdir}
	install -m 0644 ${UNPACKDIR}/bluealsa.service ${D}${systemd_system_unitdir}/bluealsa.service
}

SYSTEMD_SERVICE:${PN} = "bluealsa.service"

FILES:${PN} += "${libdir}/alsa-lib/*.so ${datadir}/alsa/alsa.conf.d ${datadir}/dbus-1/system.d"
FILES:${PN}-staticdev += "${libdir}/alsa-lib/*.a"
FILES:${PN}-dev += "${libdir}/alsa-lib/*.la"
