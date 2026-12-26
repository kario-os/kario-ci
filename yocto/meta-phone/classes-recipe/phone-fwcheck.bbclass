# The files the image's device tree names in its firmware-name properties
# (a remoteproc's, the GPU's zap shader, IPA's, Venus') must be in the
# image, else that coprocessor stays off and no build step would notice
# (24-sku-framework.md §8.1). files/phone-fw-check.py lists each name of
# the tree boot.img carries (PHONE_FIRMWARE_DTB: the SKU's merged tree
# where its overlay goes onto the machine's, else the machine's first)
# and where the image has it. A missing file is a warning in an open
# build, which has none of the signed files; an error in a product's
# (PHONE_FIRMWARE_STRICT = "1"), whose private layer installs them.
# Only the images of PHONE_FIRMWARE_IMAGES (IMAGE_CLASSES gives the class
# to every image, the initramfs too).
#
#   IMAGE_CLASSES += "phone-fwcheck"

PHONE_FW_CHECK = "${@bb.utils.which(d.getVar('BBPATH'), 'files/phone-fw-check.py')}"
PHONE_FIRMWARE_STRICT ??= "0"
PHONE_FIRMWARE_IMAGES ??= "phone-image"
PHONE_SKU_DTB ??= ""
PHONE_FIRMWARE_DTB ??= "${@('phone-sku-%s.dtb' % d.getVar('PHONE_SKU')) if d.getVar('PHONE_SKU_DTB') else (d.getVar('KERNEL_DEVICETREE') or '').split()[0] if d.getVar('KERNEL_DEVICETREE') else ''}"

ERROR_QA:append = " firmware-files"
do_image_qa[file-checksums] += "${PHONE_FW_CHECK}:True"
do_image_qa[vardeps] += "PHONE_FIRMWARE_STRICT PHONE_FIRMWARE_DTB PHONE_FIRMWARE_IMAGES"

python __anonymous() {
    if d.getVar('PN') in (d.getVar('PHONE_FIRMWARE_IMAGES') or '').split():
        d.appendVar('IMAGE_QA_COMMANDS', ' phone_fw_check')
        d.appendVarFlag('do_image_qa', 'depends', ' virtual/kernel:do_deploy' + (' phone-sku:do_deploy' if d.getVar('PHONE_SKU_DTB') else ''))
}

python phone_fw_check() {
    import subprocess
    dtb = d.getVar('PHONE_FIRMWARE_DTB')
    if not dtb:
        oe.qa.handle_error("firmware-files", "no device tree to check the image's firmware against: "
                           "neither the SKU's (PHONE_SKU_DTB) nor the machine's (KERNEL_DEVICETREE)", d)
        return
    tree = os.path.join(d.getVar('DEPLOY_DIR_IMAGE'), os.path.basename(dtb))
    r = subprocess.run(['python3', d.getVar('PHONE_FW_CHECK'), d.getVar('IMAGE_ROOTFS'), tree],
                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    bb.note("phone-fwcheck: the firmware %s names, and where the image has it:\n%s" % (os.path.basename(dtb), r.stdout))
    if r.returncode == 1:
        msg = "the image lacks firmware that %s names:\n%s" % (os.path.basename(dtb), r.stdout)
        if d.getVar('PHONE_FIRMWARE_STRICT') == '1':
            oe.qa.handle_error("firmware-files", msg, d)
        else:
            bb.warn(msg + "An open build: a product's private layer installs the signed files "
                    "(PHONE_FIRMWARE_STRICT = \"1\" makes this an error).")
    elif r.returncode != 0:
        oe.qa.handle_error("firmware-files", "cannot read %s:\n%s" % (tree, r.stdout), d)
}
