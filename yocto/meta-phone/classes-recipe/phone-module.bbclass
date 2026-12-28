# A kernel module from outside the kernel's tree, built from source or a
# vendor's prebuilt .ko (24-sku-framework.md §8.7.2): oe-core's module
# class, and every .ko the recipe installs signed with the build
# directory's key before it is packaged, as the kernel signs its own
# (phone-kernel.inc). The kernel's modules_install cannot: the kernel build
# directory OE shares with module recipes has the certificate but never the
# key, and modules_install lets an external module's signing fail without a
# word, so under lockdown the kernel would refuse the module (phone-modsig's
# image check fails the image). files/phone-modsign.py checks that each is
# built for the kernel's release (a prebuilt one's vermagic), strips it and
# signs it with the kernel's scripts/sign-file. A recipe takes it by name,
# in place of module:
#
#   inherit phone-module
#
# A prebuilt module's recipe also sets do_compile[noexec] = "1" and installs
# its .ko under ${nonarch_base_libdir}/modules/${KERNEL_VERSION}/ itself.

inherit module

PHONE_OTA_KEYS ??= "${TOPDIR}/../ota-keys"
PHONE_MODULE_KEY ??= "${PHONE_OTA_KEYS}/kernel-modules.pem"
PHONE_MODSIGN = "${@bb.utils.which(d.getVar('BBPATH'), 'files/phone-modsign.py')}"

# sign-file's libcrypto: make-mod-scripts links it against that of its own
# sysroot, which rm_work takes away once make-mod-scripts is built.
DEPENDS += "openssl-native"

do_phone_modsign() {
	python3 ${PHONE_MODSIGN} --kernel-build ${STAGING_KERNEL_BUILDDIR} --key ${PHONE_MODULE_KEY} \
		--strip ${KERNEL_STRIP} --libdir ${STAGING_LIBDIR_NATIVE} ${D} \
		|| bbfatal "phone-module: ${PN}'s kernel modules are not signed (phone-modsign's lines above say why)"
}
do_phone_modsign[fakeroot] = "1"
do_phone_modsign[depends] += "make-mod-scripts:do_compile"
# The key's checksum in the task's signature, as in the kernel's
# (phone-kernel.inc): the shared sstate keeps the modules of each key apart.
# The signer's text too, not its path, which differs between workspaces.
do_phone_modsign[file-checksums] += "${PHONE_MODULE_KEY}:True ${PHONE_MODSIGN}:True"
do_phone_modsign[vardepsexclude] += "PHONE_MODSIGN"
addtask phone_modsign after do_install before do_package do_populate_sysroot
