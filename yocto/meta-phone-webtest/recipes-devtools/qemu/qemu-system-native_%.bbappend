# The OnePlus 6T's processor for yocto/kas/web-test.yml's QB_CPU: QEMU's
# Armv8.2-A models all have the dot product instructions its Kryo 385
# lacks, so the 6T's builds ran on QEMU where they died of SIGILL on the
# phone (40-testing.md §15).
FILESEXTRAPATHS:prepend := "${THISDIR}/files:"
SRC_URI += "file://0001-target-arm-the-kryo385-CPU-model.patch"
