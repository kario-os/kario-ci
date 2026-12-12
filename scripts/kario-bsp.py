#!/usr/bin/env python3
"""kario-bsp, the public BSP layers (24-sku-framework.md §8.7.6), at the
commit yocto/kas/phone-fajita.yml pins, for what reads its files outside a
Yocto build: tools/sku.py's checks against its machines, the tests of
make test that read its recipes.

kario-bsp is published as one root commit each time, so main loses every
commit before; each publish tags its new commit pin-<first 7 digits>, and
the tag stays. The kas file pins kario-bsp by that tag and the commit (kas
refuses a tag on another commit, as fetch does).

  kario-bsp.py pin             the URL, tag (or branch), commit and layers
                               pinned
  kario-bsp.py fetch <dir>     fetch kario-bsp into <dir> (made the first
                               time) and check the pinned commit out; fails
                               when it cannot, when the tag is on another
                               commit, or when neither the branch (a pin of
                               a branch, as kario's older trees have) nor
                               the commit's tag pin-<sha7> has the commit
  kario-bsp.py layers <dir>    the pinned layers in <dir>, ':'-separated
                               (KARIO_BSP_LAYERS)
  kario-bsp.py repin <commit> [<kas file>...]
                               pin kario-bsp at <commit> by its tag
                               pin-<sha7> in the kas files (phone-fajita.yml
                               when none are given); refused unless kario-bsp
                               has that tag on that commit

The Makefile's KARIO_BSP=<checkout> takes a checkout of one's own as it
is instead of fetching (yocto/kas/local-bsp.yml for builds).
"""
import os
import re
import subprocess
import sys

FW = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
KAS = os.path.join(FW, "yocto", "kas", "phone-fajita.yml")
NAME = "kario-bsp"
PLACEHOLDER = "0" * 40
BLOCK = re.compile(rf"^  {NAME}:\n((?:    .*\n|\s*\n)+)", re.M)


class Bad(Exception):
    pass


def tag_of(commit):
    """The tag kario-bsp's publish puts on its commit."""
    return f"pin-{commit[:7]}"


def pin(kas=KAS):
    """{url, branch, tag, commit, layers} of the kas file's repos.kario-bsp."""
    with open(kas, encoding="utf-8") as f:
        text = f.read()
    m = BLOCK.search(text)
    if not m:
        raise Bad(f"{os.path.relpath(kas, FW)}: no repos.{NAME}")
    block = m.group(1)
    out = {k: (re.search(rf'^    {k}: "?([^\s"]+)"?$', block, re.M) or [None, None])[1] for k in ("url", "branch", "tag", "commit")}
    out["layers"] = re.findall(r"^      ([\w.-]+):", block, re.M)
    if not out["url"] or not out["layers"]:
        raise Bad(f"{os.path.relpath(kas, FW)}: repos.{NAME} has no url or no layers")
    if not re.fullmatch(r"[0-9a-f]{40}", out["commit"] or ""):
        raise Bad(f"{os.path.relpath(kas, FW)}: repos.{NAME}.commit is {out['commit']!r}, not a full commit")
    if out["branch"] and out["tag"]:
        raise Bad(f"{os.path.relpath(kas, FW)}: repos.{NAME} has both a branch and a tag (kas refuses them together)")
    return out


def git(d, *args, check=True):
    r = subprocess.run(["git", "-C", d, *args], capture_output=True, text=True)
    if check and r.returncode:
        raise Bad(f"git {' '.join(args)} in {d}: {r.stderr.strip() or r.stdout.strip()}")
    return r


def remote_tag(d, remote, tag):
    """The commit remote's tag is on, None when it has no such tag."""
    refs = {}
    for line in git(d, "ls-remote", remote, f"refs/tags/{tag}", f"refs/tags/{tag}^{{}}").stdout.splitlines():
        sha, ref = line.split("\t")
        refs[ref] = sha
    return refs.get(f"refs/tags/{tag}^{{}}") or refs.get(f"refs/tags/{tag}")


def fetch_tag(d, p, tag):
    """origin's tag fetched into d, refused when it is on another commit
    than the pinned one; False when origin has no such tag."""
    if remote_tag(d, "origin", tag) is None:
        return False
    git(d, "fetch", "-q", "origin", f"+refs/tags/{tag}:refs/tags/{tag}")
    got = git(d, "rev-parse", "--verify", f"refs/tags/{tag}^{{commit}}").stdout.strip()
    if got != p["commit"]:
        raise Bad(f"{p['url']}: tag {tag} is commit {got}, not the pinned {p['commit']} (moved since?)")
    return True


def fetch(d, kas=KAS):
    """kario-bsp checked out in d at the pinned commit; what it did."""
    p = pin(kas)
    where = os.path.relpath(kas, FW)
    if p["commit"] == PLACEHOLDER:
        raise Bad(f"{where} pins no {NAME} commit yet (repos.{NAME}.commit is the placeholder): "
                  f"fill it in, or give KARIO_BSP=<a checkout of {NAME}>")
    if not os.path.isdir(os.path.join(d, ".git")):
        os.makedirs(d, exist_ok=True)
        git(d, "init", "-q")
        git(d, "remote", "add", "origin", p["url"])
    elif git(d, "remote", "get-url", "origin").stdout.strip() != p["url"]:
        git(d, "remote", "set-url", "origin", p["url"])
    how = ""
    if p["tag"]:
        if not fetch_tag(d, p, p["tag"]):
            raise Bad(f"{p['url']} has no tag {p['tag']} (each publish of {NAME} tags its new commit pin-<sha7> "
                      f"at once): tag {p['commit']} so there, or pin another commit in {where}")
    elif p["branch"]:
        ref = f"refs/remotes/origin/{p['branch']}"
        git(d, "fetch", "-q", "origin", f"+{p['branch']}:{ref}")
        if git(d, "merge-base", "--is-ancestor", p["commit"], ref, check=False).returncode:
            tag = tag_of(p["commit"])
            if not fetch_tag(d, p, tag):
                raise Bad(f"{p['url']}: {p['branch']} has no commit {p['commit']} (published again since?) "
                          f"nor a tag {tag}: pin another commit in {where}")
            how = f" (tag {tag}: {p['branch']} no longer has it)"
    else:
        git(d, "fetch", "-q", "origin", p["commit"])
    git(d, "checkout", "-q", "-f", "--detach", p["commit"])
    git(d, "clean", "-q", "-fdx")
    return f"{NAME} fetched at {p['commit'][:12]} into {d}{how}"


def layers(d, kas=KAS):
    """The pinned layers' directories in d."""
    out = [os.path.join(os.path.abspath(d), l) for l in pin(kas)["layers"]]
    for l in out:
        if not os.path.isfile(os.path.join(l, "conf", "layer.conf")):
            raise Bad(f"{l}: no Yocto layer (make bsp-fetch, or KARIO_BSP=<a checkout of {NAME}>)")
    return out


def repin(commit, kas_files=(KAS,)):
    """repos.kario-bsp of each kas file pinned at commit by its tag; what it
    did. Nothing is written unless every file's URL has the tag on commit."""
    if not re.fullmatch(r"[0-9a-f]{40}", commit):
        raise Bad(f"{commit!r} is not a full commit")
    tag = tag_of(commit)
    texts = []
    for kas in kas_files:
        url = pin(kas)["url"]
        got = remote_tag(FW, url, tag)
        if got is None:
            raise Bad(f"{url} has no tag {tag}: tag {commit} so there first (each publish of {NAME} does, at once)")
        if got != commit:
            raise Bad(f"{url}: tag {tag} is commit {got}, not {commit}")
        with open(kas, encoding="utf-8") as f:
            text = f.read()
        m = BLOCK.search(text)
        block = re.sub(r"^    (branch|tag): .*\n", "", m.group(1), flags=re.M)
        block = re.sub(r"^    commit: .*\n", f'    tag: {tag}\n    commit: "{commit}"\n', block, flags=re.M)
        texts.append((kas, text[:m.start(1)] + block + text[m.end(1):]))
    out = []
    for kas, text in texts:
        with open(kas, "w", encoding="utf-8") as f:
            f.write(text)
        out.append(f"{kas}: {NAME} pinned at {tag} {commit}")
    return "\n".join(out)


def main(argv):
    try:
        if argv == ["pin"]:
            p = pin()
            print(f"{p['url']} {p['tag'] or p['branch']} {p['commit']} {' '.join(p['layers'])}")
        elif len(argv) == 2 and argv[0] == "fetch":
            print(fetch(argv[1]))
        elif len(argv) == 2 and argv[0] == "layers":
            print(":".join(layers(argv[1])))
        elif len(argv) >= 2 and argv[0] == "repin":
            print(repin(argv[1], argv[2:] or [KAS]))
        else:
            print(__doc__.strip(), file=sys.stderr)
            return 2
    except Bad as e:
        print(f"kario-bsp: {e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
