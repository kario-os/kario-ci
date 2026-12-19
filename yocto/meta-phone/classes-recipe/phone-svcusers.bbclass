# Every service the image starts must run as a user it can run as and the
# system bus takes: its User=, Group= and SupplementaryGroups= in the
# image's passwd and group, and no DynamicUser= while the bus is
# dbus-daemon, which closes the connection of a user it cannot look up
# (q6voiced's upstream unit on the OnePlus 6T, 47-6t-checklist-part1.md §14.20).
# files/phone-svcusers-check.py reads the units (those udev rules start
# with a device too), their drop-ins and the bus's.
#
# And each service running as a user of its own must be let into what it
# opens (tools/svcaccess.py's table, 17-app-sandbox.md §5.8): only a
# warning, as one that is not comes from a layer pinned at an older commit
# (kario-bsp's uicc socket), fixed by repinning it; make product's
# tools/productcheck.py refuses the image.
#
#   inherit phone-svcusers

PHONE_SVCUSERS_CHECK = "${@bb.utils.which(d.getVar('BBPATH'), 'files/phone-svcusers-check.py')}"
PHONE_SVCACCESS = "${@os.path.normpath(os.path.join(os.path.dirname(d.getVar('PHONE_SVCUSERS_CHECK')), '..', '..', '..', 'tools', 'svcaccess.py'))}"

ERROR_QA:append = " service-users"
WARN_QA:append = " service-access"
do_image_qa[file-checksums] += "${PHONE_SVCUSERS_CHECK}:True ${PHONE_SVCACCESS}:True"
IMAGE_QA_COMMANDS += "phone_svcusers_check phone_svcaccess_check"

python phone_svcusers_check() {
    import subprocess
    r = subprocess.run(['python3', d.getVar('PHONE_SVCUSERS_CHECK'), d.getVar('IMAGE_ROOTFS')],
                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    bb.note(r.stdout)
    if r.returncode != 0:
        oe.qa.handle_error("service-users", "services of this image cannot run as their users:\n" + r.stdout, d)
}

python phone_svcaccess_check() {
    import subprocess
    r = subprocess.run(['python3', d.getVar('PHONE_SVCACCESS'), d.getVar('IMAGE_ROOTFS')],
                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    bb.note(r.stdout)
    if r.returncode != 0:
        oe.qa.handle_error("service-access", "services of this image cannot open what they must:\n" + r.stdout, d)
}
