# What every Kario kernel carries (phone-kernel.inc, shared with the phones'
# own kernels such as linux-sdm845).
require phone-kernel.inc

# The kernel's hardening baseline, the emulator's alone until the owner
# chooses how the phones get it (24-sku-framework.md §8.10.8), and the
# kernel contract's "hardening" items asked for, so a value that does not
# hold stops the build. Here, not in phone-kernel.inc: the GKI test layer's
# linux-ack on the same machine is built with GCC, and 5.10's shadow call
# stack takes clang only. Not in files/ either: kernel-yocto puts every
# FILESEXTRAPATHS directory's checksum into do_kernel_metadata's signature,
# so a file there changes every kernel requiring phone-kernel.inc.
FILESEXTRAPATHS:prepend:qemuarm64 := "${THISDIR}/files-emulator:"
SRC_URI:append:qemuarm64 = " file://phone-hardening.cfg"
PHONE_KERNEL_KCONFIG:append:qemuarm64 = " hardening"

# The Qualcomm boards (machine kario-qcom): qemuarm64's kernel source and
# metadata, configured from arm64's defconfig, which carries the SoCs'
# drivers, plus what the platform and the SKUs' modules need.
COMPATIBLE_MACHINE:kario-qcom = "kario-qcom"
KMACHINE:kario-qcom = "qemuarm64"
KBRANCH:kario-qcom = "${KBRANCH:qemuarm64}"
SRCREV_machine:kario-qcom = "${SRCREV_machine:qemuarm64}"
KBUILD_DEFCONFIG:kario-qcom = "defconfig"
KCONFIG_MODE:kario-qcom = "alldefconfig"
SRC_URI:append:kario-qcom = " file://phone-qcom.cfg"
