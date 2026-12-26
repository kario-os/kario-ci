# The open-source licences of the software on the phone, on the phone
# (24-sku-framework.md §8.5): /usr/share/phone/licenses.zip in the images
# of PHONE_LICENSES_IMAGES, which Settings › About phone › Open-source
# licences shows (the Shell's system.licenses). files/phone-licenses.py
# writes it: an index of every package the image and the images of
# PHONE_LICENSES_WITH (the initramfs of every machine's boot image:
# QEMU's INITRAMFS_IMAGE, a board's PHONE_BOOTIMG_INITRAMFS) install, its
# version, recipe and licence, and the texts the package takes from its
# recipe's licence directory (license_image.bbclass' rule), each text
# once, compressed. So that a vendor's terms never go onto the phone by
# accident, a package is listed with its licence's name alone where a
# licence of it is CLOSED, has "proprietary" in its name, matches
# PHONE_LICENSES_WITHHELD, or has no generic text Yocto ships (oe-core's
# common licences, the LICENSE_PATH directories of public layers) while a
# .bb, .bbappend or .inc of its recipe is in a layer outside
# PHONE_LICENSES_LAYERS (a private layer, whose LICENSE_PATH holds its
# vendors' texts); a recipe decides for itself with PHONE_LICENSE_TEXTS:
# "1", its texts go onto the phone (a vendor whose licence lets its notice
# go with the device), "0", they never do.
# Per recipe (a target's), after do_populate_lic has collected the texts
# LIC_FILES_CHKSUM names: each NOTICE file of the fetched source (Apache
# 2.0 §4(d): a work that has one is redistributed with it), which
# LIC_FILES_CHKSUM need not name, is copied beside them, and
# phone-licenses.json names every file by its path in the source (by each
# path, "also", where do_populate_lic keeps one copy of the same file of
# several crates), says which are NOTICE files, and holds the recipe's
# PHONE_LICENSE_TEXTS and the layers of its .bb, .bbappends and .inc files.
# A text another licence wants with the binaries, which LIC_FILES_CHKSUM
# does not name and no NOTICE name finds (the AOM patent licence: dav1d's
# doc/PATENTS), the recipe names in PHONE_LICENSE_NOTICES as
# LIC_FILES_CHKSUM names a file (file://<path in S>;md5=<its md5>): it
# goes as a NOTICE file does, and do_populate_lic stops where the source
# lacks it or its md5 is another (a new version of the licence).
# tools/sourcepkg.py (make product) fails when an Apache-2.0 package's
# NOTICE is not in its image's file, nor the AOM patent licence an AV1
# decoder's or LICENSE.qcom a Firmware-qcom package's, or when a CLOSED or
# proprietary licence's text is.
# What a recipe's programs link in whole has no package of its own: its
# licence and texts are the recipe's. A Go recipe's take Go's standard
# library's (go-runtime), a Rust recipe's Rust's (libstd-rs), and a
# recipe names the rest in PHONE_LICENSES_LINKED, each with its licence
# and its licence files in the licence directory that recipe's
# do_populate_lic writes (kario-jsrt: QuickJS-ng); do_populate_lic stops
# when that recipe's licence is no longer the one named. The crates of a
# Rust program are its recipe's <bpn>-licenses.inc (tools/cratelicenses.py).
# The files the image's machine boots from beside the root file system
# (the kernel, device trees, the bootloader) are entries of their own,
# "<recipe> (deployed)", which name them: those of the recipes of
# PHONE_LICENSES_DEPLOYED (by default the kernel, EXTRA_IMAGEDEPENDS and
# what the image's tasks wait for the do_deploy of; each must have a
# do_deploy), each by the files its do_deploy wrote. The release's
# image_license.manifest lists every recipe of the image's dependencies
# with a do_deploy, and sourcepkg.py's notices check fails on one with
# files and no entry: do_rootfs cannot wait for the whole graph's
# do_deploy as license_image.bbclass's own task does, which would put the
# graph's sysroots into do_rootfs's (libgcc's and libgcc-initial's clash).
#
#   INHERIT += "phone-licenses"

PHONE_LICENSES_PACK = "${@bb.utils.which(d.getVar('BBPATH'), 'files/phone-licenses.py')}"
PHONE_LICENSES_IMAGES ?= "phone-image"
PHONE_LICENSES_WITH ?= "phone-initramfs"
# Licences withheld beyond the rule above: fnmatch patterns of their names
# a product's kas file adds.
PHONE_LICENSES_WITHHELD ?= ""
# The public layers by their directories' names, as
# phone-sources.bbclass' PHONE_SOURCES_LAYERS: every layer of kario's own
# kas files, never a private one. A product's kas file adds a public layer
# of its own with PHONE_LICENSES_LAYERS:append.
PHONE_LICENSES_LAYERS ?= "meta meta-poky meta-oe meta-rauc meta-qcom meta-lts-mixins meta-arm meta-arm-toolchain \
                          meta-webkit meta-phone meta-phone-gkitest meta-phone-modtest meta-phone-webtest \
                          meta-kario-qcom meta-kario-sdm845 meta-kario-qcm6490"
PHONE_LICENSES_FILE = "${datadir}/phone/licenses.zip"
PHONE_LICENSES_META = "phone-licenses.json"
PHONE_LICENSE_TEXTS ??= ""
PHONE_LICENSE_NOTICES ??= ""
# A NOTICE file's name; larger ones are left out with a warning.
PHONE_LICENSES_NOTICE = "(?i)notices?([.](txt|md|rst))?"
PHONE_LICENSES_NOTICE_MAX = "1048576"
PHONE_LICENSES_LINKED ??= ""
PHONE_LICENSES_LINKED_LICENSE[go-runtime] = "BSD-3-Clause"
PHONE_LICENSES_LINKED_FILES[go-runtime] = "LICENSE;md5=7998cb338f82d15c0eff93b7004d272a"
PHONE_LICENSES_LINKED_LICENSE[libstd-rs] = "(MIT | Apache-2.0) & Unicode-3.0"
PHONE_LICENSES_LINKED_FILES[libstd-rs] = "COPYRIGHT;md5=11a3899825f4376896e438c8c753f8dc"
PHONE_LICENSES_DEPLOYED ??= "virtual/kernel ${EXTRA_IMAGEDEPENDS} ${@phone_licenses_deploy_waits(d)}"
# The end of a deployed line's name, which no package's has.
PHONE_LICENSES_DEPLOYED_NAME = " (deployed)"

python __anonymous() {
    if not any(bb.data.inherits_class(c, d) for c in ('native', 'nativesdk', 'cross', 'crosssdk', 'cross-canadian')):
        d.setVar('PHONE_LICENSES_RECIPE_LAYERS', ' '.join(phone_licenses_recipe_layers(d)))
        d.appendVarFlag('do_populate_lic', 'postfuncs', ' phone_licenses_notices')
        d.appendVarFlag('do_populate_lic', 'vardeps', ' phone_licenses_notices phone_licenses_stored '
                        'PHONE_LICENSES_RECIPE_LAYERS PHONE_LICENSES_META PHONE_LICENSE_TEXTS PHONE_LICENSES_NOTICE '
                        'PHONE_LICENSES_NOTICE_MAX PHONE_LICENSE_NOTICES')
        phone_licenses_link(d)
    if d.getVar('PN') in (d.getVar('PHONE_LICENSES_IMAGES') or '').split():
        d.appendVar('ROOTFS_POSTPROCESS_COMMAND', ' phone_licenses_pack')
        d.appendVarFlag('do_rootfs', 'vardeps', ' phone_licenses_pack phone_licenses_packages phone_licenses_common '
                        'phone_licenses_layer_names phone_licenses_layer_of phone_licenses_files '
                        'phone_licenses_deployed PHONE_LICENSES_WITH PHONE_LICENSES_WITHHELD PHONE_LICENSES_LAYERS '
                        'PHONE_LICENSES_FILE PHONE_LICENSES_META PHONE_LICENSES_DEPLOYED_RECIPES '
                        'PHONE_LICENSES_DEPLOYED_NAME')
        d.appendVarFlag('do_rootfs', 'file-checksums', ' ${PHONE_LICENSES_PACK}:True')
        for img in (d.getVar('PHONE_LICENSES_WITH') or '').split():
            d.appendVarFlag('do_rootfs', 'depends', ' %s:do_image_complete' % img)
        deployed = phone_licenses_deployed_recipes(d)
        d.setVar('PHONE_LICENSES_DEPLOYED_RECIPES', ' '.join(deployed))
        # Not their do_build: base.bbclass makes it wait for every
        # dependency's do_deploy, and do_rootfs's sysroot would take them all.
        for r in deployed:
            d.appendVarFlag('do_rootfs', 'depends', ' %s:do_deploy %s:do_populate_lic' % (r, r))
}

def phone_licenses_link(d):
    """LICENSE and LIC_FILES_CHKSUM take those of what the recipe links
    in whole, and do_populate_lic waits for their licence directories."""
    linked = (d.getVar('PHONE_LICENSES_LINKED') or '').split()
    if bb.data.inherits_class('go', d):
        linked.append('go-runtime')
    if bb.data.inherits_class('cargo_common', d):
        linked.append('libstd-rs')
    linked = [r for i, r in enumerate(linked) if r not in linked[:i] and r != d.getVar('PN')]
    for r in linked:
        lic, files = d.getVarFlag('PHONE_LICENSES_LINKED_LICENSE', r), d.getVarFlag('PHONE_LICENSES_LINKED_FILES', r)
        if not lic or not files:
            bb.fatal("phone-licenses: %s links %s in: PHONE_LICENSES_LINKED_LICENSE[%s] and PHONE_LICENSES_LINKED_FILES[%s] "
                     "name its licence and its licence files" % (d.getVar('PN'), r, r, r))
        d.appendVar('LICENSE', ' & ' + ('(%s)' % lic if '|' in lic else lic))
        arch = d.getVarFlag('PHONE_LICENSES_LINKED_ARCH', r) or '${TUNE_PKGARCH}'
        for f in files.split():
            d.appendVar('LIC_FILES_CHKSUM', ' file://${LICENSE_DIRECTORY}/%s/%s/%s' % (arch, r, f))
        d.appendVarFlag('do_populate_lic', 'depends', ' %s:do_populate_lic' % r)
    if linked:
        d.setVar('PHONE_LICENSES_LINKED_RECIPES', ' '.join(linked))
        d.appendVarFlag('do_populate_lic', 'prefuncs', ' phone_licenses_linked_check')
        d.appendVarFlag('do_populate_lic', 'vardeps', ' phone_licenses_linked_check PHONE_LICENSES_LINKED_RECIPES')

python phone_licenses_linked_check() {
    import re
    for r in d.getVar('PHONE_LICENSES_LINKED_RECIPES').split():
        want = d.getVarFlag('PHONE_LICENSES_LINKED_LICENSE', r)
        arch = d.getVarFlag('PHONE_LICENSES_LINKED_ARCH', r) or d.getVar('TUNE_PKGARCH')
        info = os.path.join(d.getVar('LICENSE_DIRECTORY'), arch, r, 'recipeinfo')
        with open(info) as f:
            have = next((l.split(': ', 1)[1].strip() for l in f if l.startswith('LICENSE: ')), '')
        if re.sub(r'\s+', '', have) != re.sub(r'\s+', '', want):
            bb.fatal("phone-licenses: %s links %s in, whose licence is %s, not %s: PHONE_LICENSES_LINKED_LICENSE[%s] "
                     "and PHONE_LICENSES_LINKED_FILES[%s] say what is linked in" % (d.getVar('PN'), r, have, want, r, r))
}

def phone_licenses_deploy_waits(d):
    """The recipes whose do_deploy a task of the image waits for (a
    task's flags are there before image.bbclass adds the image types'
    tasks)."""
    out = []
    for task in [k for k in d.keys() if k.startswith('do_')]:
        for dep in (d.getVarFlag(task, 'depends') or '').split():
            r, _, t = dep.partition(':')
            if t == 'do_deploy':
                out.append(r)
    return ' '.join(out)

def phone_licenses_deployed_recipes(d):
    """PHONE_LICENSES_DEPLOYED's recipes: the provider of a virtual name,
    without tasks, native recipes and the images of the licence file."""
    images = [d.getVar('PN')] + (d.getVar('PHONE_LICENSES_WITH') or '').split()
    out = []
    for r in (d.getVar('PHONE_LICENSES_DEPLOYED') or '').split():
        r = r.split(':')[0]
        if r.startswith('virtual/'):
            r = d.getVar('PREFERRED_PROVIDER_' + r) or ''
        if r and r not in out and r not in images and not r.endswith('-native') and not r.startswith('nativesdk-') \
                and '-cross-' not in r:
            out.append(r)
    return out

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

def phone_licenses_layer_names(layers):
    """{layer: its name}: its directory's name, its parent's too where two
    layers share it (phone-sources.bbclass' names)."""
    import collections
    layers = {os.path.realpath(l) for l in layers}
    count = collections.Counter(os.path.basename(l) for l in layers)
    return {l: os.path.basename(l) if count[os.path.basename(l)] == 1
            else os.path.join(os.path.basename(os.path.dirname(l)), os.path.basename(l)) for l in layers}

def phone_licenses_layer_of(path, names):
    """The name of the layer of names path is in, and its path there;
    (None, None) where it is in none."""
    real = os.path.realpath(path)
    top = next((l for l in sorted(names, key=len, reverse=True) if real.startswith(l + os.sep)), None)
    return (names[top], os.path.relpath(real, top)) if top else (None, None)

def phone_licenses_common(d):
    """The names of the licences Yocto ships a generic text for: the texts
    of COMMON_LICENSE_DIR and of LICENSE_PATH's directories in a public
    layer. A private layer's directory there holds its vendors' texts,
    which do_populate_lic copies as generic ones all the same."""
    public = set((d.getVar('PHONE_LICENSES_LAYERS') or '').split())
    names = phone_licenses_layer_names((d.getVar('BBLAYERS') or '').split())
    dirs = [d.getVar('COMMON_LICENSE_DIR')] + [p for p in (d.getVar('LICENSE_PATH') or '').split()
                                               if phone_licenses_layer_of(p, names)[0] in public]
    return {n for p in dirs if p and os.path.isdir(p) for n in os.listdir(p)}

def phone_licenses_recipe_layers(d):
    """The names of the layers of the recipe, its appends and includes,
    any of which may set its licences; its classes and the layers'
    configuration left out, and the paths the parse only looked for (a
    require searched along BBPATH). Called as the recipe is parsed (its
    appends are, BBINCLUDED is not yet), so that the names are in its
    tasks' hashes and a private layer's append changes them."""
    names = phone_licenses_layer_names((d.getVar('BBLAYERS') or '').split())
    layers = set()
    for path in filter(None, [d.getVar('FILE')] + bb.parse.get_file_depends(d).split()):
        layer, rel = phone_licenses_layer_of(path, names)
        if (layer and path.endswith(('.bb', '.bbappend', '.inc')) and rel.split(os.sep)[0] != 'conf'
                and os.path.isfile(path)):
            layers.add(layer)
    return sorted(layers)

# The layers' paths are the build host's.
phone_licenses_common[vardepsexclude] = "BBLAYERS"

python phone_licenses_notices() {
    import hashlib, json, re, shutil
    pn, texts = d.getVar('PN'), d.getVar('PHONE_LICENSE_TEXTS') or ''
    if texts not in ('', '0', '1'):
        bb.fatal('%s: PHONE_LICENSE_TEXTS is "1" (its licence texts go onto the phone), "0" (they never do) or unset, '
                 'not "%s"' % (pn, texts))
    dest = os.path.join(d.getVar('LICSSTATEDIR'), pn)
    s = os.path.normpath(d.getVar('S'))
    unpack = os.path.normpath(d.getVar('UNPACKDIR'))

    # A file's path in the source, as the phone shows it: LIC_FILES_CHKSUM's
    # paths are relative to S or absolute (a checkout's LICENSE above S, a
    # crate's, what the recipe links in: <recipe>/<file> of its licence
    # directory).
    tops = [s] + [os.path.normpath(v) for v in [d.getVar('CARGO_VENDORING_DIRECTORY')] if v]
    tops += [unpack, os.path.normpath(d.getVar('WORKDIR'))]
    lics = os.path.normpath(d.getVar('LICENSE_DIRECTORY') or '/nonexistent')
    def source_path(path):
        path = os.path.normpath(os.path.join(s, path))
        rel = os.path.relpath(path, lics)
        if not rel.startswith('..'):
            return rel.split(os.sep, 1)[-1]
        for top in tops:
            rel = os.path.relpath(path, top)
            if not rel.startswith('..'):
                return rel
        return os.path.basename(path)

    files, also, whole = {}, {}, {}
    for name, path, begin, end in phone_licenses_stored(d.getVar('LIC_FILES_CHKSUM') or ''):
        shown = source_path(path)
        label = shown if not (begin or end) else '%s (lines %s-%s)' % (shown, begin or '1', end or '')
        if name in files:
            also.setdefault(name, []).append(label)
        else:
            files[name] = label
        if not (begin or end):
            whole[shown] = name
    notice, limit = re.compile(d.getVar('PHONE_LICENSES_NOTICE')), int(d.getVar('PHONE_LICENSES_NOTICE_MAX'))
    notices = []
    for url in (d.getVar('PHONE_LICENSE_NOTICES') or '').split():
        (_, _, path, _, _, parm) = bb.fetch.decodeurl(url)
        p, shown = os.path.join(s, path), source_path(path)
        if not os.path.isfile(p):
            bb.fatal("%s: PHONE_LICENSE_NOTICES names %s, which is not in its source" % (pn, shown))
        with open(p, 'rb') as f:
            got = hashlib.md5(f.read()).hexdigest()
        if got != parm.get('md5'):
            bb.fatal("%s: %s's md5 is %s, not %s (PHONE_LICENSE_NOTICES): read its new text, then name its md5"
                     % (pn, shown, got, parm.get('md5') or 'none'))
        if shown in whole and os.path.exists(os.path.join(dest, whole[shown])):
            notices.append(whole[shown])
            continue
        name = 'notice_' + re.sub(r'[^A-Za-z0-9._+-]', '_', shown)
        shutil.copyfile(p, os.path.join(dest, name))
        files[name] = shown
        notices.append(name)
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
    layers = (d.getVar('PHONE_LICENSES_RECIPE_LAYERS') or '').split()
    with open(os.path.join(dest, d.getVar('PHONE_LICENSES_META')), 'w') as f:
        json.dump({'files': files, 'also': also, 'notices': sorted(set(notices)), 'texts': texts, 'layers': layers},
                  f, indent=1, sort_keys=True)
}

def phone_licenses_packages(d, pkgs):
    """phone-licenses.py's line of each of the packages pkgs: its
    version, recipe and licence as license_create_manifest reads them
    from pkgdata, those of its licences Yocto ships a generic text for
    (find_license_files' name: without + or *), its recipe's licence
    directory, and the files of it write_license_files would copy for it
    (license_image.bbclass)."""
    import re
    import oe.license, oe.packagedata
    common = phone_licenses_common(d)
    bad = oe.license.expand_wildcard_licenses(d, (d.getVar('INCOMPATIBLE_LICENSE') or '').split())
    exceptions = (d.getVar('INCOMPATIBLE_LICENSE_EXCEPTIONS') or '').split()
    archs = d.getVar('SSTATE_ARCHS').split()
    archs.reverse()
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
        out.append({'name': pkg, 'version': data['PV'], 'recipe': data['PN'], 'license': lic,
                    'licenses': canonical, 'generic': [l for l in canonical if re.sub(r'[+*]', '', l) in common],
                    'dir': lic_dir, 'files': phone_licenses_files(d, listed[lic_dir], canonical, held)})
    return out

def phone_licenses_files(d, names, canonical, held):
    """Of a licence directory's files names, those license_image.bbclass
    copies for licences canonical: all but the generic texts of other
    licences and of licences the build refuses (held)."""
    import re
    import oe.license
    want = [re.sub(r'\+', '', l) for l in canonical]
    files = []
    for f in names:
        m = re.match(r'^generic_(.*)$', f)
        if f in ('recipeinfo', d.getVar('PHONE_LICENSES_META')):
            continue
        if m:
            generic = oe.license.canonical_license(d, m.group(1))
            if re.sub(r'\+$', '', generic) not in want or not oe.license.license_ok(generic, held):
                continue
        files.append(f)
    return files

def phone_licenses_deployed(d, recipes):
    """phone-licenses.py's line of what each of recipes deployed, by its
    do_deploy's sstate manifest as license_image.bbclass finds it (none:
    left out): its version and licence its licence directory's recipeinfo
    has, the files of that directory as for a package of the licence, and
    the deployed files, each by its shortest name in the deploy directory
    (a link's: the file's own carries the build's date), and those of its
    licences Yocto ships a generic text for, as a package's."""
    import re
    import oe.license
    common = phone_licenses_common(d)
    bad = oe.license.expand_wildcard_licenses(d, (d.getVar('INCOMPATIBLE_LICENSE') or '').split())
    exceptions = (d.getVar('INCOMPATIBLE_LICENSE_EXCEPTIONS') or '').split()
    archs = d.getVar('SSTATE_ARCHS').split()
    archs.reverse()
    deploy = os.path.normpath(d.getVar('DEPLOY_DIR_IMAGE'))
    out = []
    for r in recipes:
        man = next((p for p in (os.path.join(d.getVar('SSTATE_MANIFESTS'), 'manifest-%s-%s.deploy' % (a, r)) for a in archs)
                    if os.path.exists(p)), None)
        if man is None:
            continue
        with open(man) as f:
            paths = [os.path.normpath(l.strip()) for l in f if l.strip()]
        own = {p for p in paths if os.path.isfile(p) and not os.path.islink(p)}
        shown = {}
        for p in paths:
            real = os.path.realpath(p)
            if real not in own and p not in own:
                continue
            real = p if p in own else real
            rel = os.path.relpath(p, deploy)
            name = rel if not rel.startswith('..') else os.path.basename(p)
            if real not in shown or (len(name), name) < (len(shown[real]), shown[real]):
                shown[real] = name
        if not shown:
            continue
        lic_dir = next((p for p in (os.path.join(d.getVar('LICENSE_DIRECTORY'), a, r) for a in archs) if os.path.isdir(p)), None)
        if lic_dir is None:
            bb.fatal("phone-licenses: no licence directory of %s, which deploys %s" % (r, ', '.join(sorted(shown.values()))))
        info = {}
        with open(os.path.join(lic_dir, 'recipeinfo')) as f:
            for line in f:
                k, _, v = line.rstrip('\n').partition(': ')
                info[k] = v
        held = oe.license.apply_pkg_license_exception(r, bad, exceptions)
        lic, lics = oe.license.manifest_licenses(info.get('LICENSE', ''), held, oe.license.canonical_license, d)
        canonical = [oe.license.canonical_license(d, l) for l in lics]
        out.append({'name': r + d.getVar('PHONE_LICENSES_DEPLOYED_NAME'), 'version': info.get('PV', ''), 'recipe': r,
                    'license': lic, 'licenses': canonical,
                    'generic': [l for l in canonical if re.sub(r'[+*]', '', l) in common], 'dir': lic_dir,
                    'files': phone_licenses_files(d, sorted(os.listdir(lic_dir)), canonical, held),
                    'deployed': sorted(shown.values())})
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
    lines = phone_licenses_packages(d, pkgs)
    lines += phone_licenses_deployed(d, (d.getVar('PHONE_LICENSES_DEPLOYED_RECIPES') or '').split())
    packages = os.path.join(d.getVar('WORKDIR'), 'phone-licenses-packages.json')
    with open(packages, 'w') as f:
        json.dump(lines, f, indent=1, sort_keys=True)
    out = d.getVar('IMAGE_ROOTFS') + d.getVar('PHONE_LICENSES_FILE')
    r = subprocess.run(['python3', d.getVar('PHONE_LICENSES_PACK'), 'image', packages, out,
                        '--withheld', d.getVar('PHONE_LICENSES_WITHHELD') or '',
                        '--public', d.getVar('PHONE_LICENSES_LAYERS') or ''],
                       stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if r.returncode != 0:
        bb.fatal("phone-licenses: %s" % r.stdout)
    os.chmod(out, 0o644)
    bb.note("phone-licenses: %s" % r.stdout)
}
