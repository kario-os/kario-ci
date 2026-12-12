# Every program and shared library in the image must run on the board's
# processor. A tune for a newer core than the board's lets the compiler
# use instructions the board lacks anywhere: the OnePlus 6T's browser died
# of SIGILL on libfontconfig's udot (DOTPROD), which nothing noticed before
# the phone, QEMU's CPUs having it. files/phone-cpu-check.py disassembles
# the image with the cross objdump and fails on instructions of extensions
# the board's /proc/cpuinfo does not list: PHONE_CPU_FEATURES, the board
# file's [cpu] features (24-sku-framework.md §2), which the SKU's kas
# overlay sets with this class (tools/sku.py). It takes about a minute
# for the 6T's image (1700 files, 240 MB of code, BB_NUMBER_THREADS
# objdumps at once); the time is in do_image_qa's log.
#
#   IMAGE_CLASSES += "phone-cpucheck"

PHONE_CPU_FEATURES ??= ""
PHONE_CPU_CHECK = "${@bb.utils.which(d.getVar('BBPATH'), 'files/phone-cpu-check.py')}"

ERROR_QA:append = " cpu-features"
do_image_qa[depends] += "binutils-cross-${TARGET_ARCH}:do_populate_sysroot"
do_image_qa[file-checksums] += "${PHONE_CPU_CHECK}:True"
do_image_qa[vardeps] += "phone_cpu_check PHONE_CPU_FEATURES"
IMAGE_QA_COMMANDS += "phone_cpu_check"

python phone_cpu_check() {
    import os, subprocess, time
    features = d.getVar('PHONE_CPU_FEATURES').split()
    if not features:
        bb.note("phone-cpucheck: no PHONE_CPU_FEATURES (the board file has no [cpu] features): not checked")
        return
    objdump = os.path.join(d.getVar('STAGING_BINDIR_TOOLCHAIN'), d.getVar('TARGET_PREFIX') + 'objdump')
    start = time.monotonic()
    r = subprocess.run(['python3', d.getVar('PHONE_CPU_CHECK'), '--objdump', objdump,
                        '--jobs', d.getVar('BB_NUMBER_THREADS') or '1', d.getVar('IMAGE_ROOTFS')] + features,
                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    bb.note("%s\nphone-cpucheck: %.0f s" % (r.stdout, time.monotonic() - start))
    if r.returncode != 0:
        oe.qa.handle_error("cpu-features", "programs or libraries of this image use instructions the board's "
                           "processor does not have (or the check could not run):\n" + r.stdout, d)
}
