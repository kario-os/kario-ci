#
# Tune Settings for Qualcomm's Kryo 385 (Snapdragon 845: OnePlus 6 and 6T)
#
# Cortex-A75 and Cortex-A55 derived cores, Armv8.2-A with half precision
# and RCpc but without the Arm cores' dot product instructions: the 6T's
# /proc/cpuinfo lists fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics
# fphp asimdhp cpuid asimdrdm lrcpc dcpop, no asimddp. oe-core's
# cortexa75-cortexa55 tune lets GCC use them, and the 6T's browser died of
# SIGILL on libfontconfig's udot. The packages have an architecture of
# their own, so no package built with that tune is taken for this one.
# Rust (LLVM's generic CPU) and Go (GOARM64 v8.0) pick no features from
# a tune. meta-kario-sdm845's oneplus-fajita and meta-phone-webtest (the
# 6T's packages on QEMU) require this file.
#
DEFAULTTUNE ?= "kryo385"

TUNEVALID[kryo385] = "Enable Qualcomm Kryo 385 specific processor optimizations"
MACHINEOVERRIDES =. "${@bb.utils.contains("TUNE_FEATURES", "kryo385", "kryo385:", "", d)}"

KRYO385_MCPU = "cortex-a75.cortex-a55+nodotprod"
# clang doesn't support big.LITTLE tunes, select the LITTLE tune
KRYO385_MCPU:toolchain-clang = "cortex-a55+nodotprod"
TUNE_CCARGS .= "${@bb.utils.contains("TUNE_FEATURES", "kryo385", " -mcpu=${KRYO385_MCPU}", "", d)}"

require conf/machine/include/arm/arch-armv8-2a.inc

AVAILTUNES                       += "kryo385"
ARMPKGARCH:tune-kryo385           = "kryo385"
TUNE_FEATURES:tune-kryo385        = "aarch64 kryo385"
PACKAGE_EXTRA_ARCHS:tune-kryo385  = "${PACKAGE_EXTRA_ARCHS:tune-armv8-2a} kryo385"
BASE_LIB:tune-kryo385             = "lib64"
