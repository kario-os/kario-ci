# The open-source licences of the software on the phone, on the phone
# (24-sku-framework.md §8.5): /usr/share/phone/licenses.zip in the images
# of PHONE_LICENSES_IMAGES, which Settings › About phone › Open-source
# licences shows (the Shell's system.licenses). files/phone-licenses.py
# writes it: an index of every package the image and the images of
# PHONE_LICENSES_WITH (the initramfs of every machine's boot image:
# QEMU's INITRAMFS_IMAGE, a board's PHONE_BOOTIMG_INITRAMFS) install, its
# version, recipe and licence, and the texts the package takes from its
# recipe's licence directory (license_image.bbclass' rule), each text
# once, compressed. A package under a licence of PHONE_LICENSES_WITHHELD,
# or of a recipe that sets PHONE_LICENSE_TEXTS = "0" (a vendor's firmware
# whose terms may not be handed on), is listed with its licence's name
# alone.
# Per recipe (a target's), after do_populate_lic has collected the texts
# LIC_FILES_CHKSUM names: each NOTICE file of the fetched source (Apache
# 2.0 §4(d): a work that has one is redistributed with it), which
# LIC_FILES_CHKSUM need not name, is copied beside them, and
# phone-licenses.json names every file by its path in the source and says
# which are NOTICE files. tools/sourcepkg.py (make product) fails when an
# Apache-2.0 package's NOTICE is not in its image's file.
#
#   INHERIT += "phone-licenses"

PHONE_LICENSES_PACK = "${@bb.utils.which(d.getVar('BBPATH'), 'files/phone-licenses.py')}"
PHONE_LICENSES_IMAGES ?= "phone-image"
PHONE_LICENSES_WITH ?= "phone-initramfs"
PHONE_LICENSES_WITHHELD ?= "CLOSED Proprietary"
PHONE_LICENSES_FILE = "${datadir}/phone/licenses.zip"
PHONE_LICENSES_META = "phone-licenses.json"
PHONE_LICENSE_TEXTS ??= "1"
# A NOTICE file's name; larger ones are left out with a warning.
PHONE_LICENSES_NOTICE = "(?i)notices?([.](txt|md|rst))?"
PHONE_LICENSES_NOTICE_MAX = "1048576"

python __anonymous() {
    if not any(bb.data.inherits_class(c, d) for c in ('native', 'nativesdk', 'cross', 'crosssdk', 'cross-canadian')):
        d.appendVarFlag('do_populate_lic', 'postfuncs', ' phone_licenses_notices')
        d.appendVarFlag('do_populate_lic', 'vardeps', ' phone_licenses_notices phone_licenses_stored PHONE_LICENSES_META '
                        'PHONE_LICENSE_TEXTS PHONE_LICENSES_NOTICE PHONE_LICENSES_NOTICE_MAX')
    if d.getVar('PN') in (d.getVar('PHONE_LICENSES_IMAGES') or '').split():
        d.appendVar('ROOTFS_POSTPROCESS_COMMAND', ' phone_licenses_pack')
        d.appendVarFlag('do_rootfs', 'vardeps', ' phone_licenses_pack phone_licenses_packages PHONE_LICENSES_WITH '
                        'PHONE_LICENSES_WITHHELD PHONE_LICENSES_FILE PHONE_LICENSES_META')
        d.appendVarFlag('do_rootfs', 'file-checksums', ' ${PHONE_LICENSES_PACK}:True')
        for img in (d.getVar('PHONE_LICENSES_WITH') or '').split():
            d.appendVarFlag('do_rootfs', 'depends', ' %s:do_image_complete' % img)
}

def phone_licenses_stored(lic_files):
    """(name, path, beginline, endline) of each file LIC_FILES_CHKSUM
    names, by the name do_populate_lic copies it under
    (license.bbclass' find_license_files): its base name, or
    <name>.<n> where the files of that base name differ."""
    import collections
    sums = {}
    for url in lic_files.split():
        (_, _, path, _, _, parm) = bb.fetch.decodeurl(url)
        sums[path] = (parm.get('md5'), parm.get('beginline'), parm.get('endline'))
    groups = collections.defaultdict(collections.OrderedDict)
    for path, data in sorted(sums.items()):
        groups[os.path.basename(path)].setdefault(data, []).append(path)
    out = []
    for base, files in groups.items():
        for i, (data, paths) in enumerate(files.items()):
            name = base if len(files) == 1 else '%s.%d' % (base, i)
            out += [(name, p, data[1], data[2]) for p in paths]
    return out

python phone_licenses_notices() {
    import json, re, shutil
    dest = os.path.join(d.getVar('LICSSTATEDIR'), d.getVar('PN'))
    s = os.path.normpath(d.getVar('S'))
    unpack = os.path.normpath(d.getVar('UNPACKDIR'))

    # A file's path in the source, as the phone shows it: LIC_FILES_CHKSUM's
    # paths are relative to S or absolute (a checkout's LICENSE above S).
    def source_path(path):
        path = os.path.normpath(os.path.join(s, path))
        for top in (s, unpack, os.path.normpath(d.getVar('WORKDIR'))):
            rel = os.path.relpath(path, top)
            if not rel.startswith('..'):
                return rel
        return os.path.basename(path)

    files, whole = {}, {}
    for name, path, begin, end in phone_licenses_stored(d.getVar('LIC_FILES_CHKSUM') or ''):
        shown = source_path(path)
        files.setdefault(name, shown if not (begin or end) else '%s (lines %s-%s)' % (shown, begin or '1', end or ''))
        if not (begin or end):
            whole[shown] = name
    notice, limit = re.compile(d.getVar('PHONE_LICENSES_NOTICE')), int(d.getVar('PHONE_LICENSES_NOTICE_MAX'))
    notices = []
    roots = [unpack] + ([s] if not (s + os.sep).startswith(unpack + os.sep) else [])
    for root in roots:
        for top, dirs, names in os.walk(root):
            dirs[:] = sorted(x for x in dirs if x not in ('.git', '.pc', '.svn', '.hg'))
            for f in sorted(names):
                p = os.path.join(top, f)
                if not notice.fullmatch(f) or os.path.islink(p) or not os.path.isfile(p):
                    continue
                shown = source_path(p)
                if shown in whole and os.path.exists(os.path.join(dest, whole[shown])):
                    notices.append(whole[shown])
                    continue
                if os.path.getsize(p) > limit:
                    bb.warn("%s: the NOTICE file %s is larger than %d bytes, left out of the phone's licences" % (d.getVar('PN'), shown, limit))
                    continue
                name = 'notice_' + re.sub(r'[^A-Za-z0-9._+-]', '_', shown)
                shutil.copyfile(p, os.path.join(dest, name))
                files[name] = shown
                notices.append(name)
    with open(os.path.join(dest, d.getVar('PHONE_LICENSES_META')), 'w') as f:
        json.dump({'files': files, 'notices': sorted(set(notices)), 'texts': d.getVar('PHONE_LICENSE_TEXTS') != '0'},
                  f, indent=1, sort_keys=True)
}

def phone_licenses_packages(d, pkgs):
    """phone-licenses.py's line of each of the packages pkgs: its
    version, recipe and licence as license_create_manifest reads them
    from pkgdata, its recipe's licence directory, and the files of it
    write_license_files would copy for it (license_image.bbclass)."""
    import re
    import oe.license, oe.packagedata
    bad = oe.license.expand_wildcard_licenses(d, (d.getVar('INCOMPATIBLE_LICENSE') or '').split())
    exceptions = (d.getVar('INCOMPATIBLE_LICENSE_EXCEPTIONS') or '').split()
    archs = d.getVar('SSTATE_ARCHS').split()
    archs.reverse()
    skip = ('recipeinfo', d.getVar('PHONE_LICENSES_META'))
    listed, out = {}, []
    for pkg in sorted(set(pkgs)):
        info = os.path.join(d.getVar('PKGDATA_DIR'), 'runtime-reverse', pkg)
        name = os.path.basename(os.readlink(info))
        data = oe.packagedata.read_pkgdatafile(info)
        lic = data.get('LICENSE') or data['LICENSE:' + name]
        held = oe.license.apply_pkg_license_exception(name, bad, exceptions)
        lic, lics = oe.license.manifest_licenses(lic, held, oe.license.canonical_license, d)
        lic_dir = next((p for p in (os.path.join(d.getVar('LICENSE_DIRECTORY'), a, data['PN']) for a in archs)
                        if os.path.isdir(p)), None)
        if lic_dir is None:
            bb.fatal("phone-licenses: no licence directory of %s (recipe %s)" % (pkg, data['PN']))
        if lic_dir not in listed:
            listed[lic_dir] = sorted(os.listdir(lic_dir))
        canonical = [oe.license.canonical_license(d, l) for l in lics]
        want = [re.sub(r'\+', '', l) for l in canonical]
        files = []
        for f in listed[lic_dir]:
            m = re.match(r'^generic_(.*)$', f)
            if f in skip:
                continue
            if m:
                generic = oe.license.canonical_license(d, m.group(1))
                if re.sub(r'\+$', '', generic) not in want or not oe.license.license_ok(generic, held):
                    continue
            files.append(f)
        out.append({'name': pkg, 'version': data['PV'], 'recipe': data['PN'], 'license': lic,
                    'licenses': canonical, 'dir': lic_dir, 'files': files})
    return out

python phone_licenses_pack() {
    import json, subprocess
    from oe.rootfs import image_list_installed_packages
    pkgs = list(image_list_installed_packages(d))
    for img in (d.getVar('PHONE_LICENSES_WITH') or '').split():
        names = ['%s-%s%s.manifest' % (img, d.getVar('MACHINE'), x) for x in ('', '.rootfs')]
        found = [p for p in (os.path.join(d.getVar('DEPLOY_DIR_IMAGE'), n) for n in names) if os.path.exists(p)]
        if not found:
            bb.fatal("phone-licenses: no manifest of %s (%s) in %s" % (img, ' or '.join(names), d.getVar('DEPLOY_DIR_IMAGE')))
        with open(found[0]) as f:
            pkgs += [l.split()[0] for l in f if l.strip()]
    packages = os.path.join(d.getVar('WORKDIR'), 'phone-licenses-packages.json')
    with open(packages, 'w') as f:
        json.dump(phone_licenses_packages(d, pkgs), f, indent=1, sort_keys=True)
    out = d.getVar('IMAGE_ROOTFS') + d.getVar('PHONE_LICENSES_FILE')
    r = subprocess.run(['python3', d.getVar('PHONE_LICENSES_PACK'), 'image', packages, out,
                        '--withheld', d.getVar('PHONE_LICENSES_WITHHELD')],
                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if r.returncode != 0:
        bb.fatal("phone-licenses: %s" % r.stdout)
    os.chmod(out, 0o644)
    bb.note("phone-licenses: %s" % r.stdout)
}
