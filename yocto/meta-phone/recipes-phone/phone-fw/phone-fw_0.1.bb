SUMMARY = "Phone platform prototype: TUI shell, media, keystore, audio and push services, apps"
DESCRIPTION = "phone-shell (phone.Ui renderer, broker, trusted UI), phone-mediad, \
phone-keystored, phone-audiod, phone-pushd (+ the simulated gateway phone-pushgw) and the apps (phone, messages, clock, calculator, music, \
settings, and the chat and pay samples with video calls and trusted payments)."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://src/${GO_IMPORT}/LICENSE;md5=${PHONE_FW_LICENSE_MD5}"
PHONE_FW_LICENSE_MD5 = "89aea4e17d99a7cacdbeed46a0096b10"
# The input method's data the Shell embeds (ime/data) is third parties':
# each notice its licence wants with the binaries, on the phone's
# licences beside Kario's (phone-licenses.bbclass). scripts/license-check.py
# fails on a NOTICE.* of ime/data this does not name with its md5.
PHONE_LICENSE_NOTICES = "\
    file://src/${GO_IMPORT}/ime/data/NOTICE.CLDR;md5=f0a6a05010537a987d18af5f9a5cd181 \
    file://src/${GO_IMPORT}/ime/data/NOTICE.LatinIME;md5=eb7d9d99af73648e321d3c4cc5200ba2 \
    file://src/${GO_IMPORT}/ime/data/NOTICE.PinyinIME;md5=506fbea94b9d051d6478776c50a4c66b \
    file://src/${GO_IMPORT}/ime/data/NOTICE.cnchar;md5=42f48df7ceb76ecba0f9437e83afee12 \
"

# The module at ${S}/src/${GO_IMPORT}: the tarball `make yocto-src` packs
# from the working tree (as kario/, without vendor/), or the commit
# (phone-src.bbclass). Its dependencies are in -go-mods.inc.
SRC_URI = "${@phone_src(d, 'file://phone-fw-src.tar.gz;subdir=${BP}/src/github.com/kario-os', dest='${BP}/src/${GO_IMPORT}')} \
           file://phone-mediad.service \
           file://phone-mediad.socket \
           file://60-phone-mediad.rules \
           file://phone-camerad.socket \
           file://phone-camerad@.service \
           file://phone-decoders.socket \
           file://phone-decoders@.service \
           file://phone-keystored.socket \
           file://phone-audiod.socket \
           file://phone-imed.socket \
           file://phone-imed.service \
           file://phone-fdstore-check.service \
           file://phone-keystored.service \
           file://phone-audiod.service \
           file://phone-pushd.service \
           file://phone-pushd.socket \
           file://phone-nfcd.service \
           file://phone-nfcd.socket \
           file://phone-nfcnetlink.socket \
           file://phone-nfcnetlink@.service \
           file://phone-applet-testhost.service \
           file://phone-applet-testhost.socket \
           file://kario-test.json \
           file://60-phone-nfcd.rules \
           file://60-phone-audiod.rules \
           file://phone-displayd.service \
           file://phone-displayd.socket \
           file://phone-smsd.service \
           file://phone-smsd.socket \
           file://phone-wipe.service \
           file://phone-clock.service \
           file://phone-zram.service \
           file://zram.sh \
           file://phone-datakeys.service \
           file://phone-datakeys.conf \
           file://phone-datalocked.service \
           file://phone-datamoving.service \
           file://phone-cryptbench-inline.service \
           file://phone-lastboot.service \
           file://phone-lastboot-test.service \
           file://lastboot-test.sh \
           file://phone-statecut-test.service \
           file://statecut-test.sh \
           file://phone-shellwatchdog-test.service \
           file://shellwatchdog-test.sh \
           file://phone-stoptimeout-test.service \
           file://stoptimeout-test.sh \
           file://phone-servicepaths-test.service \
           file://servicepaths-test.sh \
           file://phone-pushgw.service \
           file://phone-chatsrv.service \
           file://phone-storesrv.service \
           file://phone-display.service \
           file://phone-display.service.d/phone-chatsrv.conf \
           file://phone-gui-console-generator \
           file://phone-gui-console.service \
           file://gui-console \
           file://phone-selftest.service \
           file://selftest-boot.sh \
           file://selftest-heartbeat.sh \
           file://watchdog-check.sh \
           file://console-file \
           file://module-check.sh \
           file://phone-bench.service \
           file://bench-boot.sh \
           file://phone-stress.service \
           file://stress-boot.sh \
           file://stress.script \
           file://webswitch.script \
           file://phone-soak.service \
           file://soak-boot.sh \
           file://phone-tmpfiles.conf \
           file://phone-profile.sh \
           file://phone-charger-generator \
           file://phone-charger.target \
           file://phone-charger.service \
           file://phone-charger-radios.service \
           file://phone-charger-test.service \
           file://charger-test.sh \
           file://phone-factory-gate.service \
           file://phone-factory.service \
           file://phone-factory-qemu.service \
           file://factory-test.sh \
          "

GO_IMPORT = "github.com/kario-os/kario"
GO_INSTALL = "${GO_IMPORT}/cmd/... ${GO_IMPORT}/apps/... ${GO_IMPORT}/cts/... ${GO_IMPORT}/examples/..."

inherit go-mod systemd phone-src useradd

# The developer account (27-usb-typec.md §4.2, devctl.User and devctl.UID):
# no password, no group but its own, its home the developer directory
# (phone-tmpfiles.conf makes it its own). SSH logs in to it with a key the
# person holding the phone allowed; the Shell answers it on dev.sock.
USERADD_PACKAGES = "${PN}"
GROUPADD_PARAM:${PN} = "--system --gid 2000 dev"
USERADD_PARAM:${PN} = "--system --uid 2000 --gid 2000 --home-dir /var/lib/phone/dev --no-create-home --shell /bin/sh dev"
# The services' users (docs/17 §5.8), each with a group of its own name and
# number: fixed numbers from 9800, below the camera's helper (9900) and the
# apps (10000 on), as the files they own outlive the image.
GROUPADD_PARAM:${PN} += "; --system --gid 9800 phone-smsd; --system --gid 9801 phone-imed; --system --gid 9803 phone-nfcd"
GROUPADD_PARAM:${PN} += "; --system --gid 9804 phone-audiod"
GROUPADD_PARAM:${PN} += "; --system --gid 9805 phone-displayd"
# phone-pushd's group before its user: phone-keystored.socket lets it in,
# and keystored gives it the push identity's attestation alone (push.Group).
GROUPADD_PARAM:${PN} += "; --system --gid 9806 phone-pushd"
GROUPADD_PARAM:${PN} += "; --system --gid 9807 phone-mediad"
# A group alone: phone-decoders.socket lets it in, phone-audiod's and
# phone-mediad's (SupplementaryGroups=), for a decoder each connection.
GROUPADD_PARAM:${PN} += "; --system --gid 9812 phone-decoders"
USERADD_PARAM:${PN} += "; --system --uid 9800 --gid 9800 --home-dir / --no-create-home --shell /bin/false phone-smsd"
USERADD_PARAM:${PN} += "; --system --uid 9801 --gid 9801 --home-dir / --no-create-home --shell /bin/false phone-imed"
USERADD_PARAM:${PN} += "; --system --uid 9803 --gid 9803 --home-dir / --no-create-home --shell /bin/false phone-nfcd"
USERADD_PARAM:${PN} += "; --system --uid 9804 --gid 9804 --home-dir / --no-create-home --shell /bin/false phone-audiod"
USERADD_PARAM:${PN} += "; --system --uid 9805 --gid 9805 --home-dir / --no-create-home --shell /bin/false phone-displayd"
USERADD_PARAM:${PN} += "; --system --uid 9806 --gid 9806 --home-dir / --no-create-home --shell /bin/false phone-pushd"
USERADD_PARAM:${PN} += "; --system --uid 9807 --gid 9807 --home-dir / --no-create-home --shell /bin/false phone-mediad"
# keystored's group reads factory/'s development CA keys, which are root's
# (its unit's step as root); 9820 is taken by a step not merged yet. Its
# number is the layer's (conf/layer.conf): Kario's TA answers that user.
GROUPADD_PARAM:${PN} += "; --system --gid ${PHONE_KEYSTORED_ID} phone-keystored"
USERADD_PARAM:${PN} += "; --system --uid ${PHONE_KEYSTORED_ID} --gid ${PHONE_KEYSTORED_ID} --home-dir / --no-create-home --shell /bin/false phone-keystored"
# phone-nfcnetlink's, which holds CAP_NET_ADMIN for phone-nfcd's commands
# to the kernel's NFC subsystem (its instances, on the 6T): not root, whose
# files stay out of its reach.
GROUPADD_PARAM:${PN} += "; --system --gid 9823 phone-nfcnetlink"
USERADD_PARAM:${PN} += "; --system --uid 9823 --gid 9823 --home-dir / --no-create-home --shell /bin/false phone-nfcnetlink"

# Generated by tools/gomodinc.py (`make gomods`) from go.mod and go.sum.
require ${BPN}-go-mods.inc
require ${BPN}-licenses.inc

# Every binary carries the part of the standard library it uses. With
# aarch64's default (GO_DYNLINK: all link libstd.so) each process relocates
# libstd.so's 6 MB of pointer tables into private pages, about 6-7 MB per
# process; a static PIE relocates only its own 0.25 MB. No cgo either: none
# of the code needs it, and the internal linker makes the static PIE.
GO_DYNLINK:aarch64 = ""
GO_DYNLINK:arm = ""
GO_DYNLINK:x86-64 = ""
export CGO_ENABLED = "0"

# A release's version (PHONE_VERSION: make product VERSION=, kario-internal's
# make release) in Settings › About, the compatibility report and the health record.
PHONE_VERSION ??= ""
GO_EXTRA_LDFLAGS:append = "${@' -X ${GO_IMPORT}/shell.SystemVersion=' + d.getVar('PHONE_VERSION') if d.getVar('PHONE_VERSION') else ''}"

# Offline, reproducible: dependencies come from the module cache bitbake
# filled (gomod://, checked against go.sum as well); go.mod is not touched.
export GOFLAGS = "-mod=readonly"
export GOPROXY = "off"
export GOTOOLCHAIN = "local"

# The input method's dictionary is compiled at build time: phone-imedict is
# built a second time for the build host and run there; so is kario, which
# compiles the TypeScript sample (kario-jsrt, its runtime, has its own
# recipe). ${GO} is a wrapper that pins GOARCH to the target, so this calls
# the toolchain's go itself.
do_compile:append() {
    cd ${S}/src/${GO_IMPORT}
    GOOS=${BUILD_GOOS} GOARCH=${BUILD_GOARCH} CGO_ENABLED=0 ${STAGING_LIBDIR_NATIVE}/${TARGET_SYS}/go/bin/go build -trimpath -o ${B}/host/phone-imedict ./cmd/phone-imedict
    GOOS=${BUILD_GOOS} GOARCH=${BUILD_GOARCH} CGO_ENABLED=0 ${STAGING_LIBDIR_NATIVE}/${TARGET_SYS}/go/bin/go build -trimpath -o ${B}/host/kario ./cmd/kario
    ${B}/host/phone-imedict -o ${B}/ime.dict
    # The native module of the sample examples/imgproc, for the target,
    # with the target's compiler; stage.sh puts it in the sample's package
    # source (NATIVE_DIR), which the selftest installs.
    if [ -n "${KARIO_NATIVE_ARCH}" ]; then
        mkdir -p ${B}/native/${KARIO_NATIVE_ARCH}
        ${CC} ${CFLAGS} ${LDFLAGS} -shared -fPIC -I${S}/src/${GO_IMPORT}/sdk/c/include \
            -o ${B}/native/${KARIO_NATIVE_ARCH}/imgproc.so ${S}/src/${GO_IMPORT}/examples/imgproc/native/imgproc.c
    fi
}

# Native modules' architecture names (jsrt.Arches): lib/<arch>/ in a package.
KARIO_NATIVE_ARCH = "${@ {'aarch64': 'arm64', 'x86_64': 'x86_64'}.get(d.getVar('TARGET_ARCH'), '')}"

DEPENDS += "kario-jsrt-native"

do_install() {
    IME_DICT=${B}/ime.dict KARIO_CLI=${B}/host/kario KARIO_JSRT_HOST=${STAGING_LIBDIR_NATIVE}/phone/bin/kario-jsrt NATIVE_DIR=${B}/native sh ${S}/src/${GO_IMPORT}/scripts/stage.sh ${B}/${GO_BUILD_BINDIR} ${D}${prefix}
    # kario is a static Go program: pseudo cannot see the files it writes,
    # which keep the build user as owner unless chown (under pseudo) says.
    chown -R root:root ${D}${datadir}/phone/apps/hello-ts ${D}${datadir}/phone/apps/calc ${D}${datadir}/phone/apps/calendar
    if [ -d ${D}${datadir}/phone/examples/imgproc ]; then chown -R root:root ${D}${datadir}/phone/examples/imgproc; fi
    if [ -d ${D}${datadir}/phone/examples/karioui-notes ]; then chown -R root:root ${D}${datadir}/phone/examples/karioui-notes; fi
    if [ -d ${D}${datadir}/phone/examples/netcheck ]; then chown -R root:root ${D}${datadir}/phone/examples/netcheck; fi
    if [ -d ${D}${datadir}/phone/examples/keepalive-ts ]; then chown -R root:root ${D}${datadir}/phone/examples/keepalive-ts; fi
    if [ -d ${D}${datadir}/phone/examples/gems ]; then chown -R root:root ${D}${datadir}/phone/examples/gems; fi

    install -d ${D}${systemd_system_unitdir} ${D}${libexecdir}/phone ${D}${nonarch_libdir}/tmpfiles.d ${D}${sysconfdir}/profile.d
    install -m 0644 ${UNPACKDIR}/phone-mediad.service ${UNPACKDIR}/phone-keystored.service ${UNPACKDIR}/phone-audiod.service \
        ${UNPACKDIR}/phone-pushd.service ${UNPACKDIR}/phone-pushgw.service ${UNPACKDIR}/phone-chatsrv.service ${UNPACKDIR}/phone-storesrv.service ${UNPACKDIR}/phone-display.service \
        ${UNPACKDIR}/phone-selftest.service ${UNPACKDIR}/phone-bench.service ${UNPACKDIR}/phone-stress.service ${UNPACKDIR}/phone-soak.service \
        ${UNPACKDIR}/phone-mediad.socket ${UNPACKDIR}/phone-keystored.socket ${UNPACKDIR}/phone-audiod.socket \
        ${UNPACKDIR}/phone-imed.socket ${UNPACKDIR}/phone-imed.service ${UNPACKDIR}/phone-fdstore-check.service ${D}${systemd_system_unitdir}/
    install -d ${D}${systemd_system_unitdir}/phone-display.service.d
    install -m 0644 ${UNPACKDIR}/phone-display.service.d/phone-chatsrv.conf ${D}${systemd_system_unitdir}/phone-display.service.d/phone-chatsrv.conf
    install -m 0644 ${UNPACKDIR}/phone-nfcd.service ${UNPACKDIR}/phone-nfcd.socket ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-nfcnetlink.socket ${UNPACKDIR}/phone-nfcnetlink@.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-applet-testhost.service ${UNPACKDIR}/phone-applet-testhost.socket ${D}${systemd_system_unitdir}/
    install -D -m 0644 ${UNPACKDIR}/kario-test.json ${D}${datadir}/phone/applet-hosts/kario-test.json
    install -D -m 0644 ${UNPACKDIR}/60-phone-nfcd.rules ${D}${nonarch_base_libdir}/udev/rules.d/60-phone-nfcd.rules
    install -m 0644 ${UNPACKDIR}/60-phone-audiod.rules ${D}${nonarch_base_libdir}/udev/rules.d/
    install -m 0644 ${UNPACKDIR}/60-phone-mediad.rules ${D}${nonarch_base_libdir}/udev/rules.d/
    install -m 0644 ${UNPACKDIR}/phone-camerad.socket ${UNPACKDIR}/phone-camerad@.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-decoders.socket ${UNPACKDIR}/phone-decoders@.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-displayd.service ${UNPACKDIR}/phone-displayd.socket ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-smsd.service ${UNPACKDIR}/phone-smsd.socket ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-pushd.socket ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-wipe.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-clock.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-zram.service ${D}${systemd_system_unitdir}/
    install -m 0755 ${UNPACKDIR}/zram.sh ${D}${libexecdir}/phone/
    install -m 0644 ${UNPACKDIR}/phone-datakeys.service ${D}${systemd_system_unitdir}/
    sed -i 's/@CRYPT@/${PHONE_CRYPT}/' ${D}${systemd_system_unitdir}/phone-datakeys.service
    for u in ${PHONE_DATAKEYS_UNITS}; do
        install -D -m 0644 ${UNPACKDIR}/phone-datakeys.conf ${D}${systemd_system_unitdir}/$u.d/phone-datakeys.conf
    done
    install -m 0644 ${UNPACKDIR}/phone-datalocked.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-datamoving.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-cryptbench-inline.service ${D}${systemd_system_unitdir}/
    install -m 0644 ${UNPACKDIR}/phone-lastboot.service ${UNPACKDIR}/phone-lastboot-test.service ${D}${systemd_system_unitdir}/
    install -m 0755 ${UNPACKDIR}/lastboot-test.sh ${D}${libexecdir}/phone/
    install -m 0644 ${UNPACKDIR}/phone-statecut-test.service ${D}${systemd_system_unitdir}/
    install -m 0755 ${UNPACKDIR}/statecut-test.sh ${D}${libexecdir}/phone/
    install -m 0644 ${UNPACKDIR}/phone-shellwatchdog-test.service ${D}${systemd_system_unitdir}/
    install -m 0755 ${UNPACKDIR}/shellwatchdog-test.sh ${D}${libexecdir}/phone/
    install -m 0644 ${UNPACKDIR}/phone-stoptimeout-test.service ${D}${systemd_system_unitdir}/
    install -m 0755 ${UNPACKDIR}/stoptimeout-test.sh ${D}${libexecdir}/phone/
    install -m 0644 ${UNPACKDIR}/phone-servicepaths-test.service ${D}${systemd_system_unitdir}/
    install -m 0755 ${UNPACKDIR}/servicepaths-test.sh ${D}${libexecdir}/phone/
    install -m 0644 ${UNPACKDIR}/phone-factory-gate.service ${UNPACKDIR}/phone-factory.service ${UNPACKDIR}/phone-factory-qemu.service \
        ${D}${systemd_system_unitdir}/
    install -m 0755 ${UNPACKDIR}/factory-test.sh ${D}${libexecdir}/phone/
    install -m 0644 ${UNPACKDIR}/phone-charger.target ${UNPACKDIR}/phone-charger.service ${UNPACKDIR}/phone-charger-radios.service \
        ${UNPACKDIR}/phone-charger-test.service ${D}${systemd_system_unitdir}/
    install -D -m 0755 ${UNPACKDIR}/phone-charger-generator ${D}${systemd_unitdir}/system-generators/phone-charger-generator
    install -m 0644 ${UNPACKDIR}/phone-gui-console.service ${D}${systemd_system_unitdir}/
    install -m 0755 ${UNPACKDIR}/phone-gui-console-generator ${D}${systemd_unitdir}/system-generators/
    install -m 0755 ${UNPACKDIR}/selftest-boot.sh ${UNPACKDIR}/selftest-heartbeat.sh ${UNPACKDIR}/watchdog-check.sh ${UNPACKDIR}/bench-boot.sh ${UNPACKDIR}/stress-boot.sh ${UNPACKDIR}/soak-boot.sh \
        ${UNPACKDIR}/module-check.sh ${UNPACKDIR}/charger-test.sh ${UNPACKDIR}/console-file ${UNPACKDIR}/gui-console ${D}${libexecdir}/phone/
    install -d ${D}${datadir}/phone
    install -m 0644 ${UNPACKDIR}/stress.script ${UNPACKDIR}/webswitch.script ${D}${datadir}/phone/
    install -m 0644 ${UNPACKDIR}/phone-tmpfiles.conf ${D}${nonarch_libdir}/tmpfiles.d/phone.conf
    install -m 0644 ${UNPACKDIR}/phone-profile.sh ${D}${sysconfdir}/profile.d/phone.sh
    install -D -m 0644 /dev/null ${D}${libdir}/phone/sandbox-test-ca
}

# keystored, mediad, audiod and imed start on their sockets' first connection.
SYSTEMD_SERVICE:${PN} = "phone-mediad.socket phone-keystored.socket phone-audiod.socket phone-imed.socket phone-pushd.service phone-pushgw.service phone-storesrv.service phone-selftest.service phone-bench.service phone-stress.service phone-display.service"
SYSTEMD_SERVICE:${PN} += "phone-nfcd.service"
# The camera's helper for phone-mediad, which is not root: an instance of
# phone-camerad@ for each connection, where the image has the helper.
SYSTEMD_SERVICE:${PN} += "phone-camerad.socket"
# The decoders, ffprobe and ffmpeg, for phone-audiod and phone-mediad,
# which are not root: an instance of phone-decoders@ for each connection
# starts one as root starts it, as a user of its own without groups.
SYSTEMD_SERVICE:${PN} += "phone-decoders.socket"
# phone-displayd starts at boot; its socket is systemd's only because
# /run/phone is root's and phone-displayd is not.
SYSTEMD_SERVICE:${PN} += "phone-displayd.socket phone-displayd.service"
SYSTEMD_SERVICE:${PN} += "phone-soak.service"
# phone-smsd starts at boot; its socket is systemd's only because /run/phone
# is root's and phone-smsd is not.
SYSTEMD_SERVICE:${PN} += "phone-smsd.socket phone-smsd.service"
# phone-pushd starts at boot (phone-pushd.service above); its socket is
# systemd's only because /run/phone is root's and phone-pushd is not.
SYSTEMD_SERVICE:${PN} += "phone-pushd.socket"
# A factory reset's wipe where the data shares the root file system
# (docs/31 §11); the script is phone-wipe's, which the initramfs uses too.
SYSTEMD_SERVICE:${PN} += "phone-wipe.service"
# The clock from a read-only RTC and the offset the Shell keeps, early at
# boot (hal/rtc); a settable RTC it only writes at shutdown, while NTP
# keeps the clock.
SYSTEMD_SERVICE:${PN} += "phone-clock.service"
# Compressed swap in memory on the SKUs of 2 GB and less (zram.sh), early
# at boot; util-linux's swapon takes its priority on any image.
SYSTEMD_SERVICE:${PN} += "phone-zram.service"
RDEPENDS:${PN} += "util-linux-mkswap util-linux-swaponoff"
# How the boot before ended and what the kernel's pstore kept of it, into
# the Shell's crash store (hal/lastboot); its test on the emulator runs on
# phone.lastboot-test only.
SYSTEMD_SERVICE:${PN} += "phone-lastboot.service phone-lastboot-test.service"
# Power cuts in the middle of state writes, on phone.statecut-test only
# (yocto/qemu-statecut.sh).
SYSTEMD_SERVICE:${PN} += "phone-statecut-test.service"
# The Shell's watchdog and the stops kept, on phone.shellwatchdog-test only
# (yocto/qemu-shellwatchdog.sh).
SYSTEMD_SERVICE:${PN} += "phone-shellwatchdog-test.service"
# How long a power-off takes, a service that ignores SIGTERM beside the
# others, on phone.stoptimeout-test only (yocto/qemu-stoptimeout.sh).
SYSTEMD_SERVICE:${PN} += "phone-stoptimeout-test.service"
# What the long-running services reach of /var/lib/phone, the device key
# and the factory identity above all, on phone.servicepaths-test only
# (yocto/qemu-servicepaths.sh).
SYSTEMD_SERVICE:${PN} += "phone-servicepaths-test.service"
# Factory mode (docs/31 §13, docs/40 §10): the gate on kario.factory=1,
# the runner while its mark is there; the emulator's test on
# kario.factory-test only.
SYSTEMD_SERVICE:${PN} += "phone-factory-gate.service phone-factory.service phone-factory-qemu.service"
RDEPENDS:${PN} += "phone-wipe"

# phone-audiod plays through aplay when the kernel has a sound card.
RDEPENDS:${PN} += "alsa-utils-aplay"

# The calculator and the calendar are TypeScript apps, and the mini-program host starts a
# process of kario-jsrt (beside it in lib/phone/bin) for each mini-program.
RDEPENDS:${PN} += "kario-jsrt"

# phone-mediad decodes videos with ffmpeg and ffprobe (royalty-free formats,
# kas/phone-qemuarm64.yml); without them the gallery shows videos it cannot
# play.
RDEPENDS:${PN} += "ffmpeg"

# Per-app traffic and Wi-Fi only: the rules set and match conntrack marks;
# the kernel loads nft_ct (and conntrack with it) when they are added.
RDEPENDS:${PN} += "kernel-module-nft-ct"
# The personal hotspot's NAT: the kernel loads these when the Shell adds
# its masquerading chain.
RDEPENDS:${PN} += "kernel-module-nft-masq kernel-module-nft-chain-nat kernel-module-nf-nat"

FILES:${PN} += "${libdir}/phone ${datadir}/phone ${libexecdir}/phone ${nonarch_libdir}/tmpfiles.d"
# Not enabled: the boot selftest starts it.
FILES:${PN} += "${systemd_system_unitdir}/phone-fdstore-check.service"
# Not enabled here: phone-sku enables it where the board names an NFC
# controller.
FILES:${PN} += "${systemd_system_unitdir}/phone-nfcd.socket ${nonarch_base_libdir}/udev/rules.d/60-phone-nfcd.rules"
# Not enabled here either: phone-sku enables it where that controller is
# the kernel's NFC subsystem (nfc = "netlink").
FILES:${PN} += "${systemd_system_unitdir}/phone-nfcnetlink.socket ${systemd_system_unitdir}/phone-nfcnetlink@.service"
FILES:${PN} += "${nonarch_base_libdir}/udev/rules.d/60-phone-audiod.rules"
FILES:${PN} += "${nonarch_base_libdir}/udev/rules.d/60-phone-mediad.rules ${systemd_system_unitdir}/phone-camerad@.service"
FILES:${PN} += "${systemd_system_unitdir}/phone-decoders@.service"
# Charger mode (28-battery.md §10): the generator makes phone-charger.target
# the default target when the bootloader says androidboot.mode=charger;
# the target pulls the rest.
FILES:${PN} += "${systemd_unitdir}/system-generators/phone-charger-generator ${systemd_system_unitdir}/phone-charger.target \
                ${systemd_system_unitdir}/phone-charger.service ${systemd_system_unitdir}/phone-charger-radios.service \
                ${systemd_system_unitdir}/phone-charger-test.service"
# The GUI drive's console (yocto/qemu-gui.sh): the generator pulls the
# service in with phone.gui-console on the kernel command line.
FILES:${PN} += "${systemd_unitdir}/system-generators/phone-gui-console-generator ${systemd_system_unitdir}/phone-gui-console.service"
FILES:${PN}-dev = ""
RDEPENDS:${PN}-dev = ""
# The user data's classes (docs/43 §11.3): phone-datakeys' unit, and its
# drop-in for each unit of datacrypt's list (datacrypt/classes.txt), apart:
# only the image of a board whose data is encrypted has them (PHONE_CRYPT,
# the board's crypt from tools/sku.py; phone-image.bb). A template's
# (phone-devssh@.service, the user image's) goes into its name@.service.d/,
# which systemd reads for each instance. phone-datalocked.service, which
# says the data is locked where phone-datakeys held the Shell back
# (docs/43 §11.6), goes with them, and phone-datamoving.service, which
# phone-datakeys starts while it moves the data into encryption (§11.9).
PHONE_CRYPT ??= ""
PHONE_DATAKEYS_UNITS = "phone-keystored.socket phone-keystored.service phone-display.service phone-lastboot.service phone-smsd.socket phone-smsd.service phone-nfcd.socket phone-nfcd.service phone-pushd.socket phone-pushd.service phone-pushgw.service phone-chatsrv.service phone-devssh@.service phone-imed.socket phone-imed.service iwd.service bluetooth.service"
PACKAGES =+ "${PN}-datakeys"
FILES:${PN}-datakeys = "${systemd_system_unitdir}/phone-datakeys.service ${systemd_system_unitdir}/phone-datalocked.service \
                        ${systemd_system_unitdir}/phone-datamoving.service \
                        ${@' '.join('${systemd_system_unitdir}/%s.d/phone-datakeys.conf' % u for u in d.getVar('PHONE_DATAKEYS_UNITS').split())}"
RDEPENDS:${PN}-datakeys = "${PN}"
SYSTEMD_PACKAGES += "${PN}-datakeys"
SYSTEMD_SERVICE:${PN}-datakeys = "phone-datakeys.service phone-datalocked.service"
# The slots' vbmeta verifier and rescue mode's screen and keys alone:
# phone-initramfs carries them (phone-ota-init) and none of the rest.
PACKAGES =+ "${PN}-avb ${PN}-rescue"
FILES:${PN}-avb = "${bindir}/phone-avb"
FILES:${PN}-rescue = "${bindir}/phone-rescue"
# What grows an update's root slot in super: only a board with super has it
# (rauc-conf, PHONE_SUPER).
PACKAGES =+ "${PN}-super"
FILES:${PN}-super = "${bindir}/phone-super"
# Its screens in zh-Hans and zh-Hant: the glyphs it loads into the VT.
RDEPENDS:${PN}-rescue = "phone-rescue-font"
# The chat sample's server, an example's (27-usb-typec.md §4.2): what is
# only recommended, which development images take and a user image leaves
# out (yocto/kas/product.yml's BAD_RECOMMENDATIONS); the Shell's drop-in
# that wants it goes with it.
PACKAGES =+ "${PN}-chatsrv"
FILES:${PN}-chatsrv = "${bindir}/phone-chatsrv ${systemd_system_unitdir}/phone-chatsrv.service \
                       ${systemd_system_unitdir}/phone-display.service.d/phone-chatsrv.conf"
SYSTEMD_PACKAGES += "${PN}-chatsrv"
SYSTEMD_SERVICE:${PN}-chatsrv = "phone-chatsrv.service"
RRECOMMENDS:${PN} += "${PN}-chatsrv"
# A board's bring-up probe (46-qcm6490-checklist.md §1.5), likewise only
# recommended: a development image has it, a user image does not
# (BAD_RECOMMENDATIONS, tools/productcheck.py); the SKU's plan it reads is
# phone-sku-boardprobe's.
PACKAGES =+ "${PN}-boardprobe"
FILES:${PN}-boardprobe = "${bindir}/phone-boardprobe"
RRECOMMENDS:${PN}-boardprobe = "phone-sku-boardprobe"
RRECOMMENDS:${PN} += "${PN}-boardprobe"
# The data encryption's checks and measurements (phone-cryptbench,
# 43-phone-partitions.md §11.7, §11.8), likewise only recommended; its
# unit remounts the data file system with inlinecrypt at boot while the
# tester's mark is there (45-6t-checklist.md §14.137), mke2fs makes its
# scratch file system.
PACKAGES =+ "${PN}-cryptbench"
FILES:${PN}-cryptbench = "${bindir}/phone-cryptbench ${systemd_system_unitdir}/phone-cryptbench-inline.service"
RDEPENDS:${PN}-cryptbench = "e2fsprogs-mke2fs"
SYSTEMD_PACKAGES += "${PN}-cryptbench"
SYSTEMD_SERVICE:${PN}-cryptbench = "phone-cryptbench-inline.service"
RRECOMMENDS:${PN} += "${PN}-cryptbench"
# The mark without which phone-sandbox binds no test CA over an app's
# system CA bundle (the selftest's fetch-trust, sandbox.Policy.TestCA),
# likewise only recommended: a user image has no way to add a CA to an app.
PACKAGES =+ "${PN}-testca"
FILES:${PN}-testca = "${libdir}/phone/sandbox-test-ca"
RRECOMMENDS:${PN} += "${PN}-testca"
# The test applet host (30-nfc.md §6.3.1): a kind phone-nfcd's simulated
# eSE1 runs outside it, its drop-in naming it. Not even recommended: QEMU's
# images alone install it (kas/phone-qemuarm64.yml), and
# tools/productcheck.py refuses a user image with it. Its user, as each
# service's (docs/17 §5.8), with its package.
PACKAGES =+ "${PN}-applettest"
FILES:${PN}-applettest = "${bindir}/phone-applet-testhost ${systemd_system_unitdir}/phone-applet-testhost.socket \
                          ${systemd_system_unitdir}/phone-applet-testhost.service ${datadir}/phone/applet-hosts"
RDEPENDS:${PN}-applettest = "${PN}"
SYSTEMD_PACKAGES += "${PN}-applettest"
SYSTEMD_SERVICE:${PN}-applettest = "phone-applet-testhost.socket"
USERADD_PACKAGES += "${PN}-applettest"
GROUPADD_PARAM:${PN}-applettest = "--system --gid 9822 phone-applet-testhost"
USERADD_PARAM:${PN}-applettest = "--system --uid 9822 --gid 9822 --home-dir / --no-create-home --shell /bin/false phone-applet-testhost"
# go.bbclass skips this check for ${PN} only; the Go linker sets its own flags.
INSANE_SKIP:${PN}-avb += "ldflags"
INSANE_SKIP:${PN}-rescue += "ldflags"
INSANE_SKIP:${PN}-chatsrv += "ldflags"
INSANE_SKIP:${PN}-boardprobe += "ldflags"
INSANE_SKIP:${PN}-cryptbench += "ldflags"
INSANE_SKIP:${PN}-applettest += "ldflags"
INSANE_SKIP:${PN}-super += "ldflags"

# The hello-py sample is skipped at runtime when python3 is absent.
INSANE_SKIP:${PN} += "file-rdeps"
# The native sample's library is package data under share/phone/examples
# (signed into a package at run time), not a library of the image.
INSANE_SKIP:${PN} += "libdir"
