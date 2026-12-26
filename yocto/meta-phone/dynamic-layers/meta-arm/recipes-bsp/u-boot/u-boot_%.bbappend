# yocto/kas/tee-qemu.yml's machine (31-lock-and-biometrics.md §12.7): U-Boot
# loads the kernel runqemu hands it through fw_cfg at kernel_addr_r,
# 0x40400000 by default, and OP-TEE reserves 0x42000000-0x421fffff for the
# memory it shares with Linux; Kario's kernel, its initramfs bundled in, is
# longer than the 28 MiB between them. kario-tee-qemu.cfg loads it at
# 0x50000000 (any 2 MiB boundary will do: its header allows it).
FILESEXTRAPATHS:prepend:qemuarm64-secureboot := "${THISDIR}/files:"
SRC_URI:append:qemuarm64-secureboot = " file://kario-tee-qemu.cfg"

# Kconfig drops an option whose dependencies are not met without a word.
do_configure:append:qemuarm64-secureboot() {
	while IFS= read -r line; do
		case $line in
		CONFIG_*)
			grep -qxF "$line" ${B}/.config ||
				bbfatal "u-boot: $line of kario-tee-qemu.cfg is not in the configuration (an unmet dependency?)"
			;;
		esac
	done < ${UNPACKDIR}/kario-tee-qemu.cfg
	! grep -q '^CONFIG_BOOTSTD_BOOTCOMMAND=' ${B}/.config ||
		bbfatal "u-boot: CONFIG_BOOTSTD_BOOTCOMMAND is set, which kario-tee-qemu.cfg leaves unset"
}
