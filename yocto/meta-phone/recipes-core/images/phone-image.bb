SUMMARY = "Phone platform prototype image: TUI shell, system services, sample apps"
LICENSE = "Apache-2.0"

inherit core-image phone-modsig phone-svcusers phone-gpu

IMAGE_FEATURES += "ssh-server-dropbear"

IMAGE_INSTALL = "packagegroup-core-boot ${CORE_IMAGE_EXTRA_INSTALL} ${PHONE_IMAGE_PACKAGES}"
PHONE_IMAGE_PACKAGES ?= ""

IMAGE_LINGUAS = ""
IMAGE_ROOTFS_EXTRA_SPACE = "65536"

# wic's options for the A/B disk's data partition (phone-ab.wks.in): those
# of a board whose data is encrypted (tools/sku.py), else none.
PHONE_DATA_WKS ??= ""

# phone-datakeys (docs/43 §11.3) on a board whose data is encrypted only:
# PHONE_CRYPT is its crypt (tools/sku.py).
PHONE_CRYPT ??= ""
IMAGE_INSTALL:append = "${@' phone-fw-datakeys' if d.getVar('PHONE_CRYPT') else ''}"
