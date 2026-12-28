# Kario's verified A/B boot on the emulator (43-phone-partitions.md §8.8.4),
# with PHONE_UBOOT_KARIO = "1" (yocto/kas/uboot-qemu.yml): the kario_boot
# command (files/kario_boot.c and Kario's bootloader rules, boot/policy in
# this repository, both MIT, which GPL-2.0 U-Boot can take) built into
# U-Boot, which boots nothing else
# (kario-boot.cfg: its bootcmd, no delay to stop it, no environment from
# flash), and its fastboot over UDP under the same rules
# (files/kario_fastboot.c, the hook of the 0002 patch). Its AVB key is the
# build's (PHONE_OTA_KEYS/avb.pub.pem, the key phone-avb signs vbmeta
# with), in avbtool's public key format. PHONE_UBOOT_POLICY_STUB = "1"
# (yocto/kas/uboot-qemu-stub.yml) builds boot/policy's all-permissive stub
# in place of the rules, only to show that make yocto-uboot-test's cases
# fail without them.
#
# A machine names its own fragment (PHONE_UBOOT_CFG) and the files it puts
# into U-Boot's tree (PHONE_UBOOT_TREE, source:destination). On the OnePlus
# 6T (yocto/kas/fajita-uboot.yml, 39-oneplus-6t.md §5.1) OnePlus's ABL
# starts U-Boot as an Android boot image, u-boot-${MACHINE}.img in
# DEPLOYDIR: gzip of u-boot-nodtb.bin with u-boot.dtb appended as the
# kernel (ABL takes the appended device tree whose ids match the board's),
# an empty cpio archive as the ramdisk, no command line (ABL's words reach
# U-Boot in /chosen/bootargs), the board name kario-u-boot by which
# kario_boot refuses to boot it again, the machine's page size and
# offsets. yocto/fajita-uboot.py checks the image.
PHONE_UBOOT_KARIO ??= ""
PHONE_UBOOT_POLICY_STUB ??= ""
PHONE_OTA_KEYS ??= "${TOPDIR}/../ota-keys"
PHONE_UBOOT_CFG ??= "kario-boot.cfg"
PHONE_UBOOT_CFG:oneplus-fajita = "kario-boot-fajita.cfg"
PHONE_UBOOT_TREE ??= ""
PHONE_UBOOT_TREE:oneplus-fajita = "kario-fajita.env:board/qualcomm/kario-fajita.env \
    sdm845-oneplus-fajita-u-boot.dtsi:arch/arm/dts/sdm845-oneplus-fajita-u-boot.dtsi"
PHONE_BOOTIMG_PAGESIZE ??= "4096"
PHONE_BOOTIMG_BASE ??= "0x00000000"
PHONE_BOOTIMG_KERNEL_OFFSET ??= "0x00008000"
PHONE_BOOTIMG_RAMDISK_OFFSET ??= "0x01000000"
PHONE_BOOTIMG_SECOND_OFFSET ??= "0x00f00000"
PHONE_BOOTIMG_TAGS_OFFSET ??= "0x00000100"

FILESEXTRAPATHS:prepend := "${THISDIR}/files:${THISDIR}/../../../../boot/policy:"
SRC_URI:append = "${@' file://0001-cmd-kario_boot-Kario-s-verified-A-B-boot.patch file://${PHONE_UBOOT_CFG} \
    file://0002-fastboot-a-board-s-own-commands-and-rules.patch \
    file://kario_boot.c file://kario_boot.h file://kario_fastboot.c file://kario_bootimg.c file://kario_bootimg.h \
    file://kario_bootpolicy.c file://kario_bootpolicy.h file://permissive_test.c' if d.getVar('PHONE_UBOOT_KARIO') == '1' else ''}"
SRC_URI:append = "${@''.join(' file://' + t.split(':')[0] for t in d.getVar('PHONE_UBOOT_TREE').split()) if d.getVar('PHONE_UBOOT_KARIO') == '1' else ''}"
DEPENDS:append = "${@' avbtool-native openssl-native' if d.getVar('PHONE_UBOOT_KARIO') == '1' else ''}"
DEPENDS:append:oneplus-fajita = "${@' xxd-native mkbootimg-native' if d.getVar('PHONE_UBOOT_KARIO') == '1' else ''}"
# bitbake hashes only the entries marked True: with False the key would be
# left out of the signature, and the shared sstate would hand one build
# directory U-Boot with another's key.
do_configure[file-checksums] += "${@d.getVar('PHONE_OTA_KEYS') + '/avb.pub.pem:True' if d.getVar('PHONE_UBOOT_KARIO') == '1' else ''}"
do_configure[vardeps] += "PHONE_UBOOT_KARIO PHONE_UBOOT_POLICY_STUB PHONE_UBOOT_CFG PHONE_UBOOT_TREE"

do_configure:prepend() {
	if [ "${PHONE_UBOOT_KARIO}" = 1 ]; then
		install -m 0644 ${UNPACKDIR}/kario_boot.c ${UNPACKDIR}/kario_boot.h ${UNPACKDIR}/kario_fastboot.c \
			${UNPACKDIR}/kario_bootimg.c ${UNPACKDIR}/kario_bootimg.h \
			${UNPACKDIR}/kario_bootpolicy.c ${UNPACKDIR}/kario_bootpolicy.h ${S}/cmd/
		if [ "${PHONE_UBOOT_POLICY_STUB}" = 1 ]; then
			install -m 0644 ${UNPACKDIR}/permissive_test.c ${S}/cmd/kario_bootpolicy.c
		fi
		for t in ${PHONE_UBOOT_TREE}; do
			install -D -m 0644 ${UNPACKDIR}/${t%%:*} ${S}/${t#*:}
		done
		avbtool extract_public_key --key ${PHONE_OTA_KEYS}/avb.pub.pem --output ${WORKDIR}/kario_avb_key.bin
		{
			echo "/* Kario's AVB public key, avbtool extract_public_key of ${PHONE_OTA_KEYS}/avb.pub.pem */"
			echo "static const u8 kario_avb_key[] = {"
			od -An -v -tx1 ${WORKDIR}/kario_avb_key.bin | sed 's/ \([0-9a-f][0-9a-f]\)/0x\1,/g'
			echo "};"
		} > ${S}/cmd/kario_avb_key.h
	fi
}

# Kconfig drops an option whose dependencies are not met without a word:
# every line of the fragment must be in the configuration as written (an
# option it leaves unset must not be set).
do_configure:append() {
	if [ "${PHONE_UBOOT_KARIO}" = 1 ]; then
		while IFS= read -r line; do
			case $line in
			"# CONFIG_"*" is not set")
				opt=${line#\# }
				opt=${opt%% *}
				! grep -q "^$opt=" ${B}/.config ||
					bbfatal "u-boot: $opt is set, which ${PHONE_UBOOT_CFG} leaves unset"
				;;
			CONFIG_*)
				grep -qxF "$line" ${B}/.config ||
					bbfatal "u-boot: $line of ${PHONE_UBOOT_CFG} is not in the configuration (an unmet dependency?)"
				;;
			esac
		done < ${UNPACKDIR}/${PHONE_UBOOT_CFG}
	fi
}

do_deploy:append:oneplus-fajita() {
	if [ "${PHONE_UBOOT_KARIO}" = 1 ]; then
		work=${WORKDIR}/kario-uboot-img
		rm -rf $work && mkdir -p $work/ramdisk
		gzip -n -9 -c ${B}/u-boot-nodtb.bin > $work/kernel
		cat ${B}/u-boot.dtb >> $work/kernel
		(cd $work/ramdisk && find . | sort | cpio --quiet -o -H newc -R 0:0) > $work/ramdisk.cpio
		mkbootimg --header_version 0 --kernel $work/kernel --ramdisk $work/ramdisk.cpio \
			--cmdline "" --board kario-u-boot \
			--base ${PHONE_BOOTIMG_BASE} --pagesize ${PHONE_BOOTIMG_PAGESIZE} \
			--kernel_offset ${PHONE_BOOTIMG_KERNEL_OFFSET} --ramdisk_offset ${PHONE_BOOTIMG_RAMDISK_OFFSET} \
			--second_offset ${PHONE_BOOTIMG_SECOND_OFFSET} --tags_offset ${PHONE_BOOTIMG_TAGS_OFFSET} \
			-o ${DEPLOYDIR}/u-boot-${MACHINE}.img
	fi
}
do_deploy[vardeps] += "PHONE_UBOOT_KARIO PHONE_BOOTIMG_PAGESIZE PHONE_BOOTIMG_BASE PHONE_BOOTIMG_KERNEL_OFFSET \
                       PHONE_BOOTIMG_RAMDISK_OFFSET PHONE_BOOTIMG_SECOND_OFFSET PHONE_BOOTIMG_TAGS_OFFSET"
