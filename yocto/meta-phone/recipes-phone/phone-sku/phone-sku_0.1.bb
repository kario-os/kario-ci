SUMMARY = "phone-sku: the hardware variant the image is built for"
DESCRIPTION = "The SKU's description for phone-shell (share/phone/sku.json) and its product's \
composition layer; on a real board also the board's device tree with the SKU's display and \
keypad applied; source.txt, the commit the image is built from, and image-date.txt, its date. \
The files come from tools/sku.py \
(make sku SKU=...), 24-sku-framework.md."
LICENSE = "Apache-2.0"
LIC_FILES_CHKSUM = "file://${COMMON_LICENSE_DIR}/Apache-2.0;md5=89aea4e17d99a7cacdbeed46a0096b10"

# Generated into files/ by tools/sku.py before the build. partitions.conf
# is the board's partitions by role for phone-initramfs
# (43-phone-partitions.md), empty for a board without them; watchdog.conf
# the board's [watchdog] for systemd (a system.conf drop-in, systemd's own
# where the board gives none); source.txt the commit the build is from
# (kit.txt names it), image-date.txt its date, before which phone-clock
# and the Shell set no clock (hal/rtc). nfcd-netlink.conf, written only
# for a board whose NFC is the kernel's subsystem (PHONE_SKU_NFC_NETLINK),
# lifts phone-nfcd's private network namespace for it (30-nfc.md §8.4).
# audiod-hal.conf, written only for a board whose cellular calls go
# through the audio HAL with no card to set up (PHONE_SKU_AUDIOD_HAL),
# gives phone-audiod --hal-call and the bridge's group (20-audio.md §10).
# boardprobe.json is what phone-boardprobe checks the board against
# (46-qcm6490-checklist.md §1.5). firmware.conf, where the board keeps its
# coprocessors' firmware ([partitions] firmware), goes into the image only
# when it is built without that firmware (PHONE_FIRMWARE_PARTS = "1"):
# phone-initramfs then links the phone's own at boot (fw-parts,
# 39-oneplus-6t.md §10).
SRC_URI = "file://sku.json file://profile.json file://partitions.conf file://firmware.conf file://watchdog.conf file://source.txt file://image-date.txt \
           file://boardprobe.json \
           ${@'file://overlay.dts' if d.getVar('PHONE_SKU_DTB') else ''} \
           ${@'file://nfcd-netlink.conf' if d.getVar('PHONE_SKU_NFC_NETLINK') == '1' else ''} \
           ${@'file://audiod-hal.conf' if d.getVar('PHONE_SKU_AUDIOD_HAL') == '1' else ''}"
S = "${UNPACKDIR}"

PHONE_SKU ??= ""
PHONE_SKU_DTB ??= ""
PHONE_FIRMWARE_PARTS ??= "0"
PHONE_SKU_NFC_NETLINK ??= ""
PHONE_SKU_AUDIOD_HAL ??= ""
# The bridge and its group (phone-halhost's) for that drop-in.
RDEPENDS:${PN} += "${@'phone-halhost' if d.getVar('PHONE_SKU_AUDIOD_HAL') == '1' else ''}"
# phone-paint's GPU path by default in this image, over the SKU's paint_gpu
# (42-gpu-rendering.md §3): off, compose or raster; empty keeps the SKU's.
# yocto/kas/paint-gpu.yml sets compose. Only where the SKU's kas overlay
# says the board has a GPU (PHONE_SKU_GPU).
PHONE_PAINT_GPU_DEFAULT ??= ""
PHONE_SKU_GPU ??= ""
# telephonyd's backend in this image, over the SKU's modem (tools/sku.py
# MODEMS): sim, modemmanager or android-radio; empty keeps the SKU's.
# yocto/kas/radio-qemu.yml sets android-radio: the emulator's image has the
# HAL host's radio relay with a fake radio HAL behind it (phone-halhost).
PHONE_MODEM_DEFAULT ??= ""
# phone-camerad's backend in this image, over the board's camera
# (tools/sku.py's CAMERA_BACKENDS): libcamera or hal; empty keeps the
# board's. yocto/kas/camerahal-qemu.yml sets hal, for the fake camera
# provider on the emulator's HAL host (24-sku-framework.md §8.10.4).
PHONE_CAMERA_BACKEND ??= ""

B = "${WORKDIR}/build"

inherit deploy

PACKAGE_ARCH = "${MACHINE_ARCH}"

python () {
    if d.getVar('PHONE_SKU_DTB'):
        d.appendVar('DEPENDS', ' dtc-native')
        d.appendVarFlag('do_deploy', 'depends', ' virtual/kernel:do_deploy')
    paint = d.getVar('PHONE_PAINT_GPU_DEFAULT')
    if paint not in ('', 'off', 'compose', 'raster'):
        bb.fatal(f"PHONE_PAINT_GPU_DEFAULT = {paint!r} is not off, compose or raster")
    if paint not in ('', 'off') and d.getVar('PHONE_SKU_GPU') != '1':
        bb.fatal(f"PHONE_PAINT_GPU_DEFAULT = {paint!r}: the board of SKU {d.getVar('PHONE_SKU')} has no GPU (gpu = false)")
    modem = d.getVar('PHONE_MODEM_DEFAULT')
    if modem not in ('', 'sim', 'modemmanager', 'android-radio'):
        bb.fatal(f"PHONE_MODEM_DEFAULT = {modem!r} is not sim, modemmanager or android-radio")
    camera = d.getVar('PHONE_CAMERA_BACKEND')
    if camera not in ('', 'libcamera', 'hal'):
        bb.fatal(f"PHONE_CAMERA_BACKEND = {camera!r} is not libcamera or hal")
}

# The image's sku.json: the SKU's as tools/sku.py wrote it, byte for byte
# unless PHONE_PAINT_GPU_DEFAULT sets its paint_gpu (absent for off, as
# tools/sku.py writes it), PHONE_MODEM_DEFAULT its modem, or
# PHONE_CAMERA_BACKEND its camera (absent for libcamera, likewise).
python do_compile() {
    import json
    paint = d.getVar('PHONE_PAINT_GPU_DEFAULT')
    modem = d.getVar('PHONE_MODEM_DEFAULT')
    camera = d.getVar('PHONE_CAMERA_BACKEND')
    with open(os.path.join(d.getVar('S'), 'sku.json'), encoding='utf-8') as f:
        text = f.read()
    if paint or modem or camera:
        sku = json.loads(text)
        if paint:
            sku.pop('paint_gpu', None)
            if paint != 'off':
                sku['paint_gpu'] = paint
        if modem:
            sku['modem'] = modem
        if camera:
            sku.pop('camera', None)
            if camera != 'libcamera':
                sku['camera'] = camera
        text = json.dumps(sku, ensure_ascii=False, indent=2) + '\n'
    with open(os.path.join(d.getVar('B'), 'sku.json'), 'w', encoding='utf-8') as f:
        f.write(text)
    # Whether phone-nfcd.socket (phone-fw's) listens: only where the board
    # names an NFC controller. On a board without one phone-nfcd exits at
    # once, and the Shell takes no socket for no NFC (shell/nfc.go).
    with open(os.path.join(d.getVar('B'), 'nfc'), 'w', encoding='utf-8') as f:
        f.write('yes\n' if json.loads(text).get('nfc') else '')
}

do_install() {
    install -d ${D}${datadir}/phone/profile.d
    install -m 0644 ${B}/sku.json ${D}${datadir}/phone/sku.json
    install -m 0644 ${S}/profile.json ${D}${datadir}/phone/profile.d/20-product.json
    install -d ${D}${sysconfdir}/phone
    install -m 0644 ${S}/partitions.conf ${D}${sysconfdir}/phone/partitions.conf
    if [ "${PHONE_FIRMWARE_PARTS}" = 1 ]; then
        if [ ! -s ${S}/firmware.conf ]; then
            bbfatal "PHONE_FIRMWARE_PARTS = \"1\": the board of SKU ${PHONE_SKU} names no partition its firmware is in ([partitions] firmware)"
        fi
        install -m 0644 ${S}/firmware.conf ${D}${sysconfdir}/phone/firmware.conf
    fi
    install -m 0644 ${S}/source.txt ${D}${datadir}/phone/source.txt
    install -m 0644 ${S}/image-date.txt ${D}${datadir}/phone/image-date.txt
    install -m 0644 ${S}/boardprobe.json ${D}${datadir}/phone/boardprobe.json
    install -D -m 0644 ${S}/watchdog.conf ${D}${systemd_unitdir}/system.conf.d/50-phone-watchdog.conf
    if [ "${PHONE_SKU_NFC_NETLINK}" = 1 ]; then
        install -D -m 0644 ${S}/nfcd-netlink.conf ${D}${systemd_system_unitdir}/phone-nfcd.service.d/netlink.conf
    fi
    if [ "${PHONE_SKU_AUDIOD_HAL}" = 1 ]; then
        install -D -m 0644 ${S}/audiod-hal.conf ${D}${systemd_system_unitdir}/phone-audiod.service.d/hal-call.conf
    fi
    if [ -s ${B}/nfc ]; then
        install -d ${D}${systemd_system_unitdir}/sockets.target.wants
        ln -s ../phone-nfcd.socket ${D}${systemd_system_unitdir}/sockets.target.wants/phone-nfcd.socket
    fi
}

# The board's tree (built with symbols, KERNEL_DTC_FLAGS = "-@") with the
# SKU's overlay applied: what the bootloader hands the kernel.
do_deploy() {
    if [ -n "${PHONE_SKU_DTB}" ]; then
        dtc -@ -I dts -O dtb -o ${B}/overlay.dtbo ${S}/overlay.dts
        fdtoverlay -i ${DEPLOY_DIR_IMAGE}/${PHONE_SKU_DTB} -o ${DEPLOYDIR}/phone-sku-${PHONE_SKU}.dtb ${B}/overlay.dtbo
        install -m 0644 ${B}/overlay.dtbo ${DEPLOYDIR}/phone-sku-${PHONE_SKU}.dtbo
    fi
}
addtask deploy after do_install before do_build

PACKAGES =+ "${PN}-partitions"
FILES:${PN}-partitions = "${sysconfdir}/phone/partitions.conf ${sysconfdir}/phone/firmware.conf"
# Development images only, as phone-fw-boardprobe (yocto/kas/product.yml's
# BAD_RECOMMENDATIONS).
PACKAGES =+ "${PN}-boardprobe"
FILES:${PN}-boardprobe = "${datadir}/phone/boardprobe.json"
RRECOMMENDS:${PN} += "${PN}-boardprobe"
FILES:${PN} = "${datadir}/phone/sku.json ${datadir}/phone/profile.d/20-product.json ${datadir}/phone/source.txt ${datadir}/phone/image-date.txt \
               ${systemd_unitdir}/system.conf.d/50-phone-watchdog.conf ${systemd_system_unitdir}/phone-nfcd.service.d \
               ${systemd_system_unitdir}/phone-audiod.service.d \
               ${systemd_system_unitdir}/sockets.target.wants/phone-nfcd.socket"
