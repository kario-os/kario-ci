#!/usr/bin/env python3
"""The kernel tree tools/sku.py checks the boards against (24-sku-framework.md
§2: device tree labels, wake GPIOs, part drivers): linux-yocto at the
commit QEMU's image builds, and of it only what the checks read
(sku.kernel_paths()), for make sku-check and CI; with the device trees the
boards' machines' kernel patches add (kario-bsp's carriers').

  kernel-src.py pin             the URL, the commit, and the recipe and
                                openembedded-core commit it is read from
  kernel-src.py paths           the files and directories fetched, one a line
  kernel-src.py fetch <dir> [<downloads>...]
                                those at the pinned commit into <dir>, made
                                anew whole (a fetch cut short leaves the old
                                <dir> or none); nothing to do when <dir> has
                                them. The objects come from the mirror of
                                linux-yocto in a Yocto download directory
                                (DL_DIR) that has the commit, else from a
                                shallow fetch of the commit (about 270 MB:
                                git.yoctoproject.org takes no partial clone)
  kernel-src.py mirror <downloads>...
                                the mirror fetch would take, the first
                                download directory's that has the pinned
                                commit; none: nothing printed, exit 1 (no
                                network either way)
  kernel-src.py patch <dir> <tree>
                                <tree> (a fetch's) into <dir>, made anew
                                whole, with the hunks under DTS of every
                                patch the layers' appends of linux-yocto add
                                for the machine of a board that builds it
                                (KARIO_BSP_LAYERS: kario-bsp's kario-qcm6490),
                                in the order bitbake applies them; nothing
                                to do when <dir> has them (its stamp: <tree>'s
                                and each patch's commit and digest). Fails
                                when one does not apply, and when a board's
                                tree is in neither

The Makefile's PHONE_KERNEL_SRC=<tree> takes a kernel tree as it is instead.
"""
import hashlib
import os
import shutil
import subprocess
import sys
import tarfile
import tempfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import sku  # noqa: E402

# QEMU's kernel: openembedded-core's RECIPE at the commit
# yocto/kas/phone-qemuarm64.yml pins (OE_CORE) builds qemuarm64 from COMMIT
# (its SRCREV_machine:qemuarm64; meta-poky prefers linux-yocto 6.18).
# kernel_src_test.py fails when the kas file moves openembedded-core, until
# OE_CORE and COMMIT are read again from the recipe at the new commit.
URL = "https://git.yoctoproject.org/linux-yocto"
OE_CORE = "2285da08068a6d1b4a64c9a52d85a58be50e4679"
RECIPE = "meta/recipes-kernel/linux/linux-yocto_6.18.bb"
COMMIT = "8372c22a7d24c8fa15b62e13c1b5524a94caf9dc"
# Where bitbake keeps its mirror of the recipe's git://git.yoctoproject.org/linux-yocto.git.
MIRROR = os.path.join("git2", "git.yoctoproject.org.linux-yocto.git")
# In the fetched tree: the commit and the paths it holds.
STAMP = "kernel-src.stamp"
# What patch takes of a kernel patch: the hunks in the device tree sources.
# The checks read no other (a driver they name is upstream's), and a hunk
# in a file not fetched would not apply.
DTS = "arch/arm64/boot/dts"
# A patch in a kernel append's SRC_URI (sku.appended_fragments), with its
# parameters, which patch does not follow.
PATCH = r"file://([\w.+/-]+\.(?:patch|diff)(?:;\S*)?)"


class Bad(Exception):
    pass


def git(d, *args):
    r = subprocess.run(["git", "-C", d, *args], capture_output=True, text=True)
    if r.returncode:
        raise Bad(f"git {' '.join(args)} in {d}: {r.stderr.strip() or r.stdout.strip()}")
    return r


def paths():
    return sku.kernel_paths()


def stamp(want):
    return COMMIT + "\n" + "".join(p + "\n" for p in want)


def mirror(downloads):
    """The first download directory's linux-yocto mirror with COMMIT, or None."""
    for dl in downloads:
        repo = os.path.join(dl, MIRROR)
        if os.path.isdir(repo) and subprocess.run(["git", "-C", repo, "cat-file", "-e", COMMIT + "^{commit}"],
                                                  capture_output=True).returncode == 0:
            return repo
    return None


def fetch(d, downloads=()):
    """paths() at COMMIT in d; what it did."""
    want = paths()
    d = os.path.abspath(d)
    try:
        with open(os.path.join(d, STAMP)) as f:
            if f.read() == stamp(want):
                return f"kernel tree: linux-yocto {COMMIT[:12]} in {d} (fetched before)"
    except FileNotFoundError:
        pass
    os.makedirs(os.path.dirname(d), exist_ok=True)
    with tempfile.TemporaryDirectory(dir=os.path.dirname(d), prefix=".kernel-src.") as tmp:
        repo = mirror(downloads)
        source = repo
        if repo is None:
            repo, source = os.path.join(tmp, "git"), URL
            os.makedirs(repo)
            git(repo, "init", "-q", "--bare")
            print(f"kernel-src: fetching linux-yocto {COMMIT[:12]} from {URL}", file=sys.stderr, flush=True)
            git(repo, "fetch", "-q", "--depth=1", URL, COMMIT)
        # A part's driver the commit lacks is left out: sku.py check names it.
        have = git(repo, "ls-tree", "-z", "--name-only", COMMIT, "--", *want).stdout.split("\0")[:-1]
        missing = [k for k in sku.KERNEL_DIRS if k not in have]
        if missing:
            raise Bad(f"linux-yocto {COMMIT} in {source} has no {', '.join(missing)}: no kernel tree")
        tar, tree = os.path.join(tmp, "tree.tar"), os.path.join(tmp, "tree")
        git(repo, "archive", "--format=tar", "-o", tar, COMMIT, "--", *have)
        os.makedirs(tree)
        with tarfile.open(tar) as t:
            t.extractall(tree, filter="data")
        with open(os.path.join(tree, STAMP), "w") as f:
            f.write(stamp(want))
        if os.path.lexists(d):
            shutil.rmtree(d)
        os.replace(tree, d)
    return f"kernel tree: linux-yocto {COMMIT[:12]} from {source} into {d} ({len(have)} of {len(want)} paths)"


def boards():
    return [sku.load("boards", b) for b in sku.names("boards")]


def bsp_patches():
    """The patches the layers' appends of linux-yocto add for the machine
    of each board with a tree whose machine builds it, each once, in the
    order bitbake applies them: [(path, the append)]; and those boards."""
    if not sku.bsp_layers():
        raise Bad(f"no BSP layers ({sku.BSP_LAYERS}; make bsp-fetch fetches kario-bsp's)")
    appends = sku.kernel_files("linux-yocto")[1]
    out, built = [], []
    for board in boards():
        conf = sku.machine_conf(board)
        if "dtb" not in board or conf is None or sku.kernel_provider(conf[1]) != "linux-yocto":
            continue
        built.append(board)
        overrides = sku.machine_overrides(board["machine"], conf[0])
        for entry, where in sku.appended_fragments(appends, overrides, PATCH, "patches"):
            name, _, params = entry.partition(";")
            path = os.path.join(os.path.dirname(where), "files", name)
            if params:
                raise Bad(f"{sku.shown(where)}: file://{entry}: kernel-src.py applies no patch with parameters")
            if not os.path.isfile(path):
                raise Bad(f"{sku.shown(where)}: {name} is not beside it (in files/)")
            if path not in [p for p, _ in out]:
                out.append((path, where))
    return out, built


def apply(tree, path, *args):
    """git apply of the patch's hunks under DTS in tree."""
    # Outside any repository: in one's work tree (kario's build/) git apply
    # would take the paths from its top and leave every one out.
    env = dict(os.environ, GIT_CEILING_DIRECTORIES=os.path.dirname(tree))
    return subprocess.run(["git", "apply", f"--include={DTS}/*", *args, path], cwd=tree, env=env,
                          capture_output=True, text=True)


def commit_of(path):
    """The commit checked out where path is, "-" outside a repository."""
    r = subprocess.run(["git", "-C", os.path.dirname(path), "rev-parse", "HEAD"], capture_output=True, text=True)
    return r.stdout.strip() if r.returncode == 0 else "-"


def patch(d, tree):
    """tree, which fetch made, in d with the hunks under DTS of
    bsp_patches(); what it did."""
    d, tree = os.path.abspath(d), os.path.abspath(tree)
    if d == tree:
        raise Bad(f"{d}: patch makes a copy of the fetched tree, never patches it where it is")
    try:
        with open(os.path.join(tree, STAMP)) as f:
            base = f.read()
    except FileNotFoundError:
        raise Bad(f"{tree} is no tree kernel-src.py fetched (no {STAMP})") from None
    commit = base.split("\n", 1)[0][:12]
    patches, built = bsp_patches()
    want = base
    for path, where in patches:
        with open(path, "rb") as f:
            want += f"{commit_of(where)} {hashlib.sha256(f.read()).hexdigest()} {sku.shown(path)}\n"
    try:
        with open(os.path.join(d, STAMP)) as f:
            if f.read() == want:
                return f"kernel tree: linux-yocto {commit} and its boards' device tree patches in {d} (patched before)"
    except FileNotFoundError:
        pass
    os.makedirs(os.path.dirname(d), exist_ok=True)
    with tempfile.TemporaryDirectory(dir=os.path.dirname(d), prefix=".kernel-src.") as tmp:
        work = os.path.join(tmp, "tree")
        shutil.copytree(tree, work, symlinks=True)
        applied = []
        for path, where in patches:
            r = apply(work, path, "--numstat")
            if r.returncode:
                raise Bad(f"{sku.shown(path)} ({sku.shown(where)}): {r.stderr.strip()}")
            if not r.stdout.strip():
                continue
            r = apply(work, path)
            if r.returncode:
                after = f" after {', '.join(applied)}" if applied else ""
                raise Bad(f"{sku.shown(path)} ({sku.shown(where)}) does not apply on linux-yocto {commit}{after}: "
                          f"{r.stderr.strip()}: no kernel tree")
            applied.append(os.path.basename(path))
        for board in built:
            if sku.dt_files(work, board["dtb"], missing_ok=True) is None:
                raise Bad(f"board {board['id']}: {board['dtb']} is neither in linux-yocto {commit} nor added by the "
                          f"patches of machine {board['machine']}'s linux-yocto appends "
                          f"({', '.join(applied) or 'none with a device tree'}): no kernel tree")
        with open(os.path.join(work, STAMP), "w") as f:
            f.write(want)
        if os.path.lexists(d):
            shutil.rmtree(d)
        os.replace(work, d)
    return (f"kernel tree: linux-yocto {commit} from {tree} with the device tree hunks of "
            f"{', '.join(applied) or 'no patch'} into {d}")


def main(argv):
    try:
        if argv == ["pin"]:
            print(f"{URL} {COMMIT} ({RECIPE} at openembedded-core {OE_CORE})")
        elif argv == ["paths"]:
            print("\n".join(paths()))
        elif len(argv) >= 2 and argv[0] == "fetch":
            print(fetch(argv[1], argv[2:]))
        elif len(argv) >= 2 and argv[0] == "mirror":
            repo = mirror(argv[1:])
            if repo is None:
                raise Bad(f"no mirror of linux-yocto with {COMMIT[:12]} in {', '.join(argv[1:])}")
            print(repo)
        elif len(argv) == 3 and argv[0] == "patch":
            print(patch(argv[1], argv[2]))
        else:
            print(__doc__.strip(), file=sys.stderr)
            return 2
    except (Bad, sku.Bad, OSError) as e:
        print(f"kernel-src: {e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
