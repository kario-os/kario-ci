# The sources of a user image's GPL and LGPL recipes (make product,
# 24-sku-framework.md §8.5): yocto/kas/product.yml inherits this beside
# archiver.bbclass in its "original" mode, which copies each SRC_URI entry
# a recipe fetched into deploy/sources/<arch>/<PF>/ (a clone packed as
# <PF>-<name>.tar.xz), and its "recipe" mode. On top of it:
# - a git source DL_DIR holds only as its shallow tarball (BB_GIT_SHALLOW,
#   no clone beside it) is neither a file nor a directory to
#   do_ar_original, which leaves it out without a word: it is unpacked
#   here as do_unpack does and packed under the name the archiver gives a
#   clone, without .git;
# - a clone or directory whose tree has a path with a component named in
#   PHONE_SOURCES_DROPPED, which the archiver's tarball leaves out
#   wherever it is (create_tarball's --exclude), is packed again the same
#   way;
# - phone-sources.json beside the files: the recipe, its version and
#   licence, the files, and each SRC_URI entry with the file holding it
#   (null where none does), which tools/sourcepkg.py indexes and checks;
# - do_ar_recipe in place of the archiver's, which takes the .bb, the
#   .bbappends named after PN and what the .bb itself requires or includes,
#   side by side, and nothing of a recipe without SRC_URI: every file of
#   the recipe's parse (BBINCLUDED) in a public layer (PHONE_SOURCES_LAYERS)
#   but the layers' configuration (conf/), so the .bb, its .bbappends, each
#   include and class, under its layer's directory name, packed as
#   <PF>-recipe.tar.<compression>, which phone-sources.json names
#   (recipe_archive) with the public layers of the build (recipe_layers);
#   the files of the other layers (a private layer's) are left out and
#   named in PHONE_SOURCES_LEFT beside it, which no list of files names,
#   so tools/sourcepkg.py shows them and never packs them;
# - a target recipe whose LICENSE names a licence its sources are owed
#   under (PHONE_SOURCES_OWED) and a vendor's (the archiver's
#   COPYLEFT_LICENSE_EXCLUDE, which leaves it out) is skipped, so a build
#   that needs it fails naming it: a human must decide.
# do_ar_original appends to its series files, so each run starts empty,
# and do_ar_recipe comes after it.

inherit archiver

PHONE_SOURCES_INDEX = "phone-sources.json"
PHONE_SOURCES_LEFT = "phone-sources-left.json"
PHONE_SOURCES_DROPPED = "temp patches .pc"
# fnmatch patterns, matched as the archiver matches its own.
PHONE_SOURCES_OWED = "GPL* LGPL* AGPL* MPL*"
# The layers whose files the recipes' archives may hold, by their names
# there: every layer of kario's own kas files, all public. A product's kas
# file adds a public layer of its own with PHONE_SOURCES_LAYERS:append (a
# += in local.conf comes before this default and replaces it).
PHONE_SOURCES_LAYERS ?= "meta meta-poky meta-oe meta-rauc meta-qcom meta-lts-mixins meta-arm meta-arm-toolchain \
                         meta-webkit meta-phone meta-phone-gkitest meta-phone-modtest meta-phone-webtest \
                         meta-kario-qcom meta-kario-sdm845 meta-kario-qcm6490"

do_ar_original[cleandirs] = "${ARCHIVER_OUTDIR} ${ARCHIVER_WORKDIR}"
do_ar_original[postfuncs] += "phone_sources_fill"
do_ar_original[vardeps] += "phone_sources_fill phone_sources_pack phone_sources_tar phone_sources_tree \
                            phone_sources_dropped PHONE_SOURCES_INDEX PHONE_SOURCES_DROPPED"

addtask do_ar_recipe after do_ar_original
do_ar_recipe[vardeps] += "phone_sources_layer_names phone_sources_recipe_files phone_sources_tar PHONE_SOURCES_INDEX \
                          PHONE_SOURCES_LEFT PHONE_SOURCES_LAYERS"
# The layers' paths are the build host's, as BBINCLUDED's (archiver.bbclass).
do_ar_recipe[vardepsexclude] += "BBLAYERS"

def phone_sources_undecided(d):
    """The names of the LICENSE of a recipe of COPYLEFT_RECIPE_TYPES its
    sources are owed under and those of a vendor's, where it names both;
    None otherwise."""
    import fnmatch, re
    if d.getVar('COPYLEFT_RECIPE_TYPE') not in (d.getVar('COPYLEFT_RECIPE_TYPES') or '').split():
        return None
    names = re.findall(r'[A-Za-z0-9][A-Za-z0-9.+_-]*', d.getVar('LICENSE') or '')

    def matching(patterns):
        return [n for n in names if any(fnmatch.fnmatchcase(n, p) for p in patterns.split())]
    owed = matching(d.getVar('PHONE_SOURCES_OWED') or '')
    vendor = matching(d.getVar('COPYLEFT_LICENSE_EXCLUDE') or '')
    return (owed, vendor) if owed and vendor else None

python () {
    undecided = phone_sources_undecided(d)
    if undecided:
        raise bb.parse.SkipRecipe("its licence names %s, under which its sources are owed, and a vendor's, %s: "
                                  "a human must decide, for its sources would carry the vendor's terms "
                                  "(24-sku-framework.md 8.5)" % tuple(', '.join(n) for n in undecided))
}

def phone_sources_tar(d, cwd, tops, out):
    """Packs tops (of cwd), .git left out, into out, compressed as
    ARCHIVER_MODE[compression] says."""
    import shlex, subprocess
    method = d.getVarFlag('ARCHIVER_MODE', 'compression')
    compress = {'xz': 'xz %s' % d.getVar('XZ_DEFAULTS'), 'gz': 'gzip -n', 'bz2': 'bzip2'}.get(method)
    if not compress:
        bb.fatal('Unsupported compression_method: %s' % method)
    subprocess.check_call('tar --exclude=.git --sort=name -cf - %s | %s > %s'
                          % (' '.join(shlex.quote(t) for t in tops), compress, shlex.quote(out)), cwd=cwd, shell=True)

def phone_sources_pack(d, fetch, url, name, why):
    """Unpacks url as do_unpack does and packs it, .git left out, into
    ARCHIVER_OUTDIR/name; whether it could."""
    import tempfile
    tmpdir = tempfile.mkdtemp(dir=d.getVar('ARCHIVER_WORKDIR'))
    try:
        fetch.unpack(tmpdir, (url,))
    except bb.fetch2.BBFetchException as e:
        bb.warn('%s: cannot unpack %s for its sources: %s' % (d.getVar('PN'), url, e))
        return False
    phone_sources_tar(d, tmpdir, sorted(os.listdir(tmpdir)), os.path.join(d.getVar('ARCHIVER_OUTDIR'), name))
    bb.note('%s: packed %s, %s' % (name, url, why))
    return True

def phone_sources_layer_names(layers):
    """{layer: its name in the archives}: its directory's name, its
    parent's too where two layers share it."""
    import collections
    layers = {os.path.realpath(l) for l in layers}
    count = collections.Counter(os.path.basename(l) for l in layers)
    return {l: os.path.basename(l) if count[os.path.basename(l)] == 1
            else os.path.join(os.path.basename(os.path.dirname(l)), os.path.basename(l)) for l in layers}

def phone_sources_recipe_files(included, names, public):
    """(file, its path in the archive) of each recipe, include and class of
    included (BBINCLUDED: every path bitbake looked at for the recipe, the
    configuration's too) in one of the layers of names but under its
    conf/, under the layer's name: those of the layers public names, and
    those of the others, left out."""
    layers = sorted(names, key=len, reverse=True)
    taken, left = {}, {}
    for path in included:
        real = os.path.realpath(path)
        if not real.endswith(('.bb', '.bbappend', '.inc', '.bbclass')) or not os.path.isfile(real):
            continue
        layer = next((l for l in layers if real.startswith(l + os.sep)), None)
        if layer and os.path.relpath(real, layer).split(os.sep)[0] != 'conf':
            (taken if names[layer] in public else left)[real] = os.path.join(names[layer], os.path.relpath(real, layer))
    return tuple(sorted(files.items(), key=lambda item: item[1]) for files in (taken, left))

python do_ar_recipe () {
    import json, shutil
    pf = d.getVar('PF')
    top = pf + '-recipe'
    workdir = os.path.join(d.getVar('WORKDIR'), top + '-work')
    bb.utils.remove(workdir, recurse=True)
    public = set((d.getVar('PHONE_SOURCES_LAYERS') or '').split())
    names = phone_sources_layer_names(d.getVar('BBLAYERS').split())
    files, left = phone_sources_recipe_files(d.getVar('BBINCLUDED').split(), names, public)
    for path, name in files:
        dest = os.path.join(workdir, top, name)
        bb.utils.mkdirhier(os.path.dirname(dest))
        shutil.copyfile(path, dest)
    outdir = d.getVar('ARCHIVER_OUTDIR')
    archive = '%s.tar.%s' % (top, d.getVarFlag('ARCHIVER_MODE', 'compression'))
    phone_sources_tar(d, workdir, [top], os.path.join(outdir, archive))
    bb.utils.remove(workdir, recurse=True)
    bb.note('%s: the %d files of the recipe in a public layer, %d of other layers left out'
            % (archive, len(files), len(left)))
    with open(os.path.join(outdir, d.getVar('PHONE_SOURCES_LEFT')), 'w') as f:
        json.dump({'left': [name for _, name in left]}, f, indent=1)
        f.write('\n')
    index = os.path.join(outdir, d.getVar('PHONE_SOURCES_INDEX'))
    if os.path.isfile(index):
        with open(index) as f:
            info = json.load(f)
        info['files'] = sorted(set(info['files']) | {archive})
        info['recipe_archive'] = archive
        info['recipe_layers'] = sorted(n for n in names.values() if n in public)
        with open(index, 'w') as f:
            json.dump(info, f, indent=1, sort_keys=True)
            f.write('\n')
}

def phone_sources_tree(ud, local):
    """The paths of the tree do_ar_original unpacks from local: a clone's
    files at the revision (under subpath), a directory's files and
    directories."""
    import subprocess
    if ud.type in ('git', 'gitsm') and getattr(ud, 'revision', None):
        spec = ud.revision + (':' + ud.parm['subpath'] if ud.parm.get('subpath') else '')
        out = subprocess.check_output(['git', 'ls-tree', '-r', '-z', '--name-only', spec], cwd=local)
        return [p for p in out.decode(errors='replace').split('\0') if p]
    paths = []
    for top, dirs, files in os.walk(local):
        rel = os.path.relpath(top, local)
        paths.extend(os.path.normpath(os.path.join(rel, n)) for n in dirs + files)
    return paths

def phone_sources_dropped(paths, names):
    """The paths with a component in names, which the archiver's tarball
    leaves out."""
    names = set(names)
    return [p for p in paths if names.intersection(p.strip('/').split('/'))]

python phone_sources_fill() {
    import json, re

    if d.getVarFlag('ARCHIVER_MODE', 'src') != 'original':
        return
    outdir = d.getVar('ARCHIVER_OUTDIR')
    pf = d.getVar('PF')
    method = d.getVarFlag('ARCHIVER_MODE', 'compression')
    dropped_names = d.getVar('PHONE_SOURCES_DROPPED').split()
    given = d.getVar('SRC_URI').split()
    # The URLs as do_ar_original fetches them.
    urls = []
    for url in given:
        decoded = bb.fetch2.decodeurl(url)
        for param in ('destsuffix', 'subdir'):
            decoded[5].pop(param, None)
        urls.append(bb.fetch2.encodeurl(decoded))
    ld = bb.data.createCopy(d)
    ld.setVar('SRC_URI', '')
    fetch = bb.fetch2.Fetch(urls, ld)
    sources = []
    for entry, url in zip(given, urls):
        local = fetch.localpath(url).rstrip('/')
        kind, _, location, _, _, params = bb.fetch2.decodeurl(url)
        if os.path.isfile(local):
            name = os.path.basename(local)
        else:
            suffix = os.path.basename(location.rstrip('*').rstrip('/')) if kind.lower() == 'file' else params.get('name', '')
            name = '%s-%s.tar.%s' % (pf, suffix, method) if suffix else '%s.tar.%s' % (pf, method)
            out = os.path.join(outdir, name)
            if not os.path.isdir(local):
                if not os.path.exists(out):
                    phone_sources_pack(d, fetch, url, name, 'which DL_DIR holds as a shallow tarball only')
            else:
                dropped = phone_sources_dropped(phone_sources_tree(fetch.ud[url], local), dropped_names)
                if dropped and not phone_sources_pack(d, fetch, url, name, 'whose %d paths such as %s the archiver left out'
                                                      % (len(dropped), dropped[0])):
                    bb.utils.remove(out)
        held = os.path.isfile(os.path.join(outdir, name))
        if not held:
            bb.warn('%s: no file of deploy/sources holds %s' % (d.getVar('PN'), entry))
        source = {'uri': re.sub(r'://[^/@;]*@', '://', entry), 'file': name if held else None}
        revision = getattr(fetch.ud[url], 'revision', None)
        if kind.lower() in ('git', 'gitsm') and revision:
            source['rev'] = revision
        sources.append(source)
    index = d.getVar('PHONE_SOURCES_INDEX')
    info = {
        'recipe': d.getVar('PN'),
        'version': d.getVar('PV'),
        'revision': d.getVar('PR'),
        'epoch': d.getVar('PE') or '',
        'license': ' '.join(d.getVar('LICENSE').split()),
        'files': sorted(f for f in os.listdir(outdir) if f != index),
        'sources': sources,
    }
    with open(os.path.join(outdir, index), 'w') as f:
        json.dump(info, f, indent=1, sort_keys=True)
        f.write('\n')
    # What do_ar_original and phone_sources_pack unpacked to pack: a tree of
    # each clone, the kernel's among them.
    bb.utils.prunedir(d.getVar('ARCHIVER_WORKDIR'))
}
