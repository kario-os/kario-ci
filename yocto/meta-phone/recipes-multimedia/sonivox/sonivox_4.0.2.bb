# The MIDI synthesizer (11-platform-architecture.md §18.1): Sonivox EAS,
# Android's (external/sonivox), from its maintained upstream, which builds
# it for other systems with CMake. phone-midi links it. The sound bank is
# the General MIDI wave table compiled into the library (wt_200k_G.c,
# Sonic Network's, Apache-2.0 as the rest of the source); no DLS or
# SoundFont file is loaded or installed.
SUMMARY = "Sonivox EAS: a small General MIDI synthesizer with its wave table"
HOMEPAGE = "https://github.com/EmbeddedSynth/sonivox"
SECTION = "libs"
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://LICENSE;md5=3b83ef96387f14655fc854ddc3c6bd57 \
                    file://NOTICE;md5=322c286e61fd68ae58fde1b3a97639a9"

# v4.0.2, 2026-09-07. The patches are Kario's (Apache-2.0, as Sonivox);
# make midi applies the same files. ringtone-parsers.patch: upstream's
# CMake builds without the RTTTL (and RTX), iMelody and OTA parsers that
# Android's build of the same tree has; it turns the three on, compiles
# their sources (Sonic Network's, Apache-2.0) and gives them the parser
# interface's 64-bit types, which upstream's port to 64-bit left them
# without. file-pos.patch: a file EAS opens starts at its first byte
# (upstream leaves the position unset, and a packed Mobile XMF's
# unpacked data was read from wherever the heap put it).
SRC_URI = "git://github.com/EmbeddedSynth/sonivox.git;protocol=https;nobranch=1 \
           file://ringtone-parsers.patch \
           file://file-pos.patch"
SRCREV = "bb8668b91118318b0e6017aca59ce34e7bc93bf8"

DEPENDS = "zlib"

inherit cmake pkgconfig

# The library alone: no tests (GoogleTest, fetched while configuring) and
# no sonivoxrender (phone-midi reads fd 3, not a path). Without the FM
# synthesizer (the wave table is the GM set) and without MP3-coded DLS
# samples (minimp3, CC0-1.0), so the library is Apache-2.0 alone; zlib for
# Mobile XMF files packed with it.
EXTRA_OECMAKE += "-DBUILD_TESTING=OFF -DBUILD_APPLICATION=OFF -DMP3_SUPPORT=OFF -DEAS_FM_SYNTH=OFF -DZLIB_SUPPORT=ON"
