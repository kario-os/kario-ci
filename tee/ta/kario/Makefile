# Kario's TA, with OP-TEE's TA dev kit: make TA_DEV_KIT_DIR=<export-ta_arm64>
# CROSS_COMPILE=<prefix> O=<dir> writes <dir>/$(BINARY).ta, signed with
# the dev kit's key. BINARY is kario_ta.h's KARIO_TA_UUID_STR.
BINARY = e2b73337-c3da-4c34-b5f6-e09ee4b620b5
# The signed header's version (31-lock-and-biometrics.md §12.7): raised
# with every release of the TA, never lowered.
CFG_TA_VERSION = 3

include $(TA_DEV_KIT_DIR)/mk/ta_dev_kit.mk
