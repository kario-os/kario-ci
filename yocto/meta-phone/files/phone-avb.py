#!/usr/bin/env python3
"""The slots' vbmeta image (Android Verified Boot 2.0, 43-phone-partitions.md
§7.1), for phone-avb.bbclass.

avbtool makes the root slot's hashtree descriptor from a copy of the slot's
data, with the salt of its verity descriptor (phone-verity.bbclass), and
the boot image's hash descriptor from a copy with a hash footer; the
vbmeta image includes both and is signed with Kario's AVB key. avbtool
verify_image then checks the image against the slot image itself (the
data and veritysetup's tree) and the boot image, and the root digest must
be the verity descriptor's root hash: phone-initramfs takes a slot only
when the two agree.

On a board whose bootloader verifies a vbmeta_system partition (§8.8.1,
--system-out) the root's hashtree descriptor goes into vbmeta_system
instead, signed with Kario's system AVB key, and vbmeta carries a chain
descriptor to it (that key's public half, rollback index location 1);
both carry the release's rollback index. verify_image checks each with
its own key, vbmeta's chain descriptor against the system key; neither
may need a libavb newer than 1.0.

The key is a file (--key) or a private key in a PKCS#11 token
(--pkcs11-uri, RFC 7512, its PIN through the URI's pin-source; the
token's library --pkcs11-module): then avbtool gets the token's public
key and signs through --signing_helper_with_files, a script in the work
directory that runs `phone-avb.py sign`: OpenSSL's pkcs11 provider
signs the padded digest without padding of its own, as avbtool's own
`openssl rsautl -raw` does with a key file, and no private key is ever
in a file of the build. --trusted-key is the public key phone-initramfs
checks vbmeta images against (phone-ota's avb.pub.pem): a key that is
not it fails the build.

    phone-avb.py rollback-index VERSION
    phone-avb.py vbmeta --avbtool AVBTOOL (--key avb.key.pem | --pkcs11-uri URI [--pkcs11-module LIB]) \\
        [--trusted-key avb.pub.pem] --rollback-index N \\
        --slot IMAGE.ext4.verity [--root-name rootfs] [--boot IMAGE.abboot [--boot-name boot]] \\
        [--system-out IMAGE.vbmeta_system [--system-name vbmeta_system] \\
         (--system-key avb-system.key.pem | --system-pkcs11-uri URI) [--trusted-system-key avb-system.pub.pem]] \\
        --work DIR --out IMAGE.vbmeta
    phone-avb.py pubkey --pkcs11-uri URI [--pkcs11-module LIB] --out avb.pub.pem
"""
import argparse
import os
import re
import shlex
import shutil
import subprocess
import sys

BLOCK = 4096
# The libavb version the images may need: U-Boot 2026.01's libavb refuses
# images needing 1.2 (ERROR_UNSUPPORTED_VERSION, make yocto-uboot-test).
LIBAVB = "1.0"
# A release's version (make release, PHONE_VERSION; shell/update.go's
# releaseVersion): dot-separated numbers, maybe a pre-release after "-".
RELEASE = re.compile(r"^(\d+)((?:\.\d+)*)(-[0-9A-Za-z.]+)?$")


class Fail(Exception):
    pass


def rollback_index(version):
    """A release's rollback index: major·10⁶ + minor·10³ + patch (each below
    1000), so every release's is above the one before; a pre-release has
    its release's, and further numbers do not count. A development build
    (no version) has 0, which every stored minimum of a development phone
    is."""
    if not version:
        return 0
    m = RELEASE.match(version)
    if not m:
        raise Fail(f"{version!r} is not a release's version (1.2.3, 1.2.3-rc1)")
    parts = [int(m.group(1))] + [int(p) for p in m.group(2).split(".")[1:]]
    parts = (parts + [0, 0])[:3]
    if any(p > 999 for p in parts):
        raise Fail(f"{version}: a number above 999 has no rollback index")
    return parts[0] * 1000000 + parts[1] * 1000 + parts[2]


def descriptor(path):
    """The slot's verity descriptor (phone-verity.bbclass)."""
    want = {"data_blocks": r"[0-9]{1,12}", "hash_offset": r"[0-9]{1,15}", "salt": r"[0-9a-f]{2,128}",
            "root_hash": r"[0-9a-f]{64}"}
    d = {}
    with open(path) as f:
        for line in f:
            k, _, v = line.rstrip("\n").partition("=")
            if k in want and re.fullmatch(want[k], v):
                d[k] = v
    if set(d) != set(want):
        raise Fail(f"{path}: not a verity descriptor")
    if int(d["hash_offset"]) != int(d["data_blocks"]) * BLOCK:
        raise Fail(f"{path}: the hash tree is not right after the data")
    return d


def run(cmd, env=None):
    r = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, env=env)
    if r.returncode != 0:
        raise Fail(f"{' '.join(cmd)}:\n{r.stdout}")
    return r.stdout


# avbtool's only key type; the padded digest it gives the helper is as
# long as the signature.
SIGN_ALGORITHMS = {"SHA256_RSA4096": 512}
# What PKCS#11 says when the PIN is not the token's (CKR_PIN_INCORRECT,
# CKR_PIN_LEN_RANGE, CKR_PIN_LOCKED, CKR_PIN_EXPIRED), as OpenSSL's
# pkcs11 provider passes it on.
PIN_REFUSED = re.compile(r"CKR_PIN_|PIN_INCORRECT|incorrect PIN|PIN is incorrect", re.I)


def token_uri(uri, kind):
    """uri naming the token's object of type kind (private or public): the
    path's other attributes and the query (pin-source) as they are."""
    if not uri.startswith("pkcs11:"):
        raise Fail(f"{uri!r} is not a PKCS#11 URI (pkcs11:token=...;object=...)")
    path, q, query = uri[len("pkcs11:"):].partition("?")
    attrs = [p for p in path.split(";") if p and not p.startswith("type=")]
    if "pin-value=" in query:
        raise Fail("the PKCS#11 URI holds its PIN: give it through pin-source=file:... instead")
    return "pkcs11:" + ";".join(attrs + ["type=" + kind]) + q + query


def token_env(module):
    env = dict(os.environ)
    if module:
        env["PKCS11_PROVIDER_MODULE"] = module
    return env


def token_openssl(args, module):
    return subprocess.run(["openssl", *args, "-provider", "pkcs11", "-provider", "default"], stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, text=True, env=token_env(module))


def token_failed(what, r):
    if PIN_REFUSED.search(r.stderr):
        return Fail(f"{what}: the token refused the PIN (the PKCS#11 URI's pin-source)")
    return Fail(f"{what} through PKCS#11 failed:\n{r.stderr.strip()}")


def pubkey(uri, module, out):
    """The token's public key, as phone-initramfs and avbtool take it."""
    r = token_openssl(["pkey", "-in", token_uri(uri, "public"), "-pubin", "-pubout", "-out", out], module)
    if r.returncode != 0:
        raise token_failed("reading the AVB key's public half", r)


def sign(algorithm, path):
    """avbtool's --signing_helper_with_files: the file holds the padded
    digest and gets the signature."""
    size = SIGN_ALGORITHMS.get(algorithm)
    if size is None:
        raise Fail(f"{algorithm}: only {', '.join(SIGN_ALGORITHMS)} is signed through PKCS#11")
    if os.path.getsize(path) != size:
        raise Fail(f"{path}: {os.path.getsize(path)} bytes to sign, not {size}")
    uri, module = os.environ.get("PHONE_AVB_PKCS11_URI", ""), os.environ.get("PHONE_AVB_PKCS11_MODULE", "")
    out = path + ".sig"
    r = token_openssl(["pkeyutl", "-sign", "-inkey", token_uri(uri, "private"), "-pkeyopt", "rsa_padding_mode:none",
                       "-in", path, "-out", out], module)
    if r.returncode != 0:
        raise token_failed("signing the vbmeta image", r)
    with open(out, "rb") as f:
        sig = f.read()
    os.remove(out)
    if len(sig) != size:
        raise Fail(f"the token's signature has {len(sig)} bytes, not {size}")
    # avbtool reads the signature back through its own open file.
    with open(path, "r+b") as f:
        f.write(sig)


def signer(key, uri, module, work, name="avb"):
    """avbtool's key, its signing arguments and their environment: the key
    file itself, or the token's public key (<work>/<name>.pub.pem) and the
    helper."""
    if not uri:
        return key, [], None
    pub = os.path.join(work, name + ".pub.pem")
    pubkey(uri, module, pub)
    helper = os.path.join(work, "sign")
    with open(helper, "w") as f:
        f.write(f"#!/bin/sh\nexec {shlex.quote(sys.executable)} {shlex.quote(os.path.abspath(__file__))} sign \"$1\" \"$3\"\n")
    os.chmod(helper, 0o755)
    env = dict(os.environ, PHONE_AVB_PKCS11_URI=uri, PHONE_AVB_PKCS11_MODULE=module or "")
    return pub, ["--signing_helper_with_files", helper], env


def same_key(avbtool, key, trusted, work, what="the AVB key"):
    """key's public half is trusted's."""
    def public(k, name):
        out = os.path.join(work, name)
        run(avbtool + ["extract_public_key", "--key", k, "--output", out])
        with open(out, "rb") as f:
            return f.read()
    if public(key, "key.avbpk") != public(trusted, "trusted.avbpk"):
        raise Fail(f"{what} is not the one phone-initramfs trusts ({trusted})")


def hashtree_info(info, name):
    """The hashtree descriptor of the partition name in avbtool info_image's
    output."""
    for block in info.split("Hashtree descriptor:")[1:]:
        fields = {k: re.sub(r" bytes$", "", v) for k, v in
                  re.findall(r"^\s+([A-Za-z -]+?):\s+(.*?)\s*$", block.split("descriptor:")[0], re.M)}
        if fields.get("Partition Name") == name:
            return fields
    raise Fail(f"the vbmeta image has no hashtree descriptor for {name}")


def vbmeta(a):
    avbtool = [sys.executable, shutil.which(a.avbtool) or a.avbtool]
    desc = descriptor(a.slot + ".desc")
    shutil.rmtree(a.work, ignore_errors=True)
    os.makedirs(os.path.join(a.work, "check"))
    key, signing, env = signer(a.key, a.pkcs11_uri, a.pkcs11_module, a.work)
    if a.trusted_key:
        same_key(avbtool, key, a.trusted_key, a.work)
    if a.system_out:
        system_key, system_signing, system_env = signer(a.system_key, a.system_pkcs11_uri, a.pkcs11_module, a.work,
                                                        "avb-system")
        if a.trusted_system_key:
            same_key(avbtool, system_key, a.trusted_system_key, a.work, "the system AVB key")
    # The slot's data alone: avbtool appends its own tree to the copy.
    data = os.path.join(a.work, "root.img")
    run(["cp", "--sparse=always", "--reflink=auto", a.slot, data])
    os.truncate(data, int(desc["hash_offset"]))
    root_vbmeta = os.path.join(a.work, "root.vbmeta")
    run(avbtool + ["add_hashtree_footer", "--image", data, "--partition_name", a.root_name, "--hash_algorithm", "sha256",
                   "--block_size", str(BLOCK), "--salt", desc["salt"], "--do_not_generate_fec",
                   "--do_not_append_vbmeta_image", "--output_vbmeta_image", root_vbmeta])
    os.remove(data)
    include = []
    if a.boot:
        boot = os.path.join(a.work, "boot.img")
        shutil.copyfile(a.boot, boot)
        run(avbtool + ["add_hash_footer", "--image", boot, "--partition_name", a.boot_name, "--hash_algorithm", "sha256",
                       "--dynamic_partition_size"])
        include += ["--include_descriptors_from_image", boot]
    tree_image = a.out
    if a.system_out:
        # Location 1 is the chain descriptor's, which libavb uses for a
        # chained image; one in its header would need libavb 1.2.
        run(avbtool + ["make_vbmeta_image", "--output", a.system_out, "--key", system_key, "--algorithm", "SHA256_RSA4096",
                       "--rollback_index", str(a.rollback_index), "--padding_size", str(BLOCK),
                       "--include_descriptors_from_image", root_vbmeta] + system_signing, system_env)
        system_pub = os.path.join(a.work, "avb-system.avbpubkey")
        run(avbtool + ["extract_public_key", "--key", system_key, "--output", system_pub])
        chain = f"{a.system_name}:1:{system_pub}"
        include += ["--chain_partition", chain]
        tree_image = a.system_out
    else:
        include += ["--include_descriptors_from_image", root_vbmeta]
    run(avbtool + ["make_vbmeta_image", "--output", a.out, "--key", key, "--algorithm", "SHA256_RSA4096",
                   "--rollback_index", str(a.rollback_index), "--padding_size", str(BLOCK)] + signing + include, env)
    # verify_image finds each partition's image beside the vbmeta image.
    check = os.path.join(a.work, "check")
    os.symlink(os.path.abspath(a.out), os.path.join(check, "vbmeta.img"))
    os.symlink(os.path.abspath(a.slot), os.path.join(check, a.root_name + ".img"))
    if a.boot:
        os.symlink(os.path.abspath(a.boot), os.path.join(check, a.boot_name + ".img"))
    if a.system_out:
        # Each with its own key: verify_image following the chain would
        # hold the chained image to vbmeta's key.
        os.symlink(os.path.abspath(a.system_out), os.path.join(check, a.system_name + ".img"))
        run(avbtool + ["verify_image", "--image", os.path.join(check, "vbmeta.img"), "--key", key,
                       "--expected_chain_partition", chain])
        run(avbtool + ["verify_image", "--image", os.path.join(check, a.system_name + ".img"), "--key", system_key])
    else:
        run(avbtool + ["verify_image", "--image", os.path.join(check, "vbmeta.img"), "--key", key])
    for image in [a.out] + ([a.system_out] if a.system_out else []):
        need = re.search(r"^Minimum libavb version:\s+(\S+)$", run(avbtool + ["info_image", "--image", image]), re.M)
        if not need or need.group(1) != LIBAVB:
            raise Fail(f"{image} needs libavb {need and need.group(1)}, not {LIBAVB}: an older bootloader's libavb "
                       "refuses it (U-Boot 2026.01's refuses 1.2)")
    tree = hashtree_info(run(avbtool + ["info_image", "--image", tree_image]), a.root_name)
    what = f"the {a.system_name} image" if a.system_out else "the vbmeta image"
    if (tree.get("Root Digest"), tree.get("Salt")) != (desc["root_hash"], desc["salt"]):
        raise Fail(f"{what}'s root digest {tree.get('Root Digest')} is not the verity descriptor's {desc['root_hash']}")
    if tree.get("Image Size") != desc["hash_offset"] or tree.get("Tree Offset") != desc["hash_offset"]:
        raise Fail(f"{what}'s hashtree descriptor has another layout than the verity descriptor")
    shutil.rmtree(a.work)


def main():
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    sub = p.add_subparsers(dest="cmd", required=True)
    r = sub.add_parser("rollback-index")
    r.add_argument("version")
    v = sub.add_parser("vbmeta")
    v.add_argument("--avbtool", default="avbtool")
    v.add_argument("--key", help="the private key's file, unless --pkcs11-uri names a token's")
    v.add_argument("--pkcs11-uri", default="", help="the private key in a PKCS#11 token (RFC 7512, pin-source=file:...)")
    v.add_argument("--pkcs11-module", default="", help="the token's PKCS#11 library (OpenSSL's pkcs11 provider's default otherwise)")
    v.add_argument("--trusted-key", help="the public key phone-initramfs checks vbmeta images against")
    v.add_argument("--rollback-index", type=int, required=True)
    v.add_argument("--slot", required=True, help="the slot image (ext4.verity), its verity descriptor beside it (.desc)")
    v.add_argument("--root-name", default="rootfs", help="the root pair's partition name without its slot suffix")
    v.add_argument("--boot", help="the boot image, where the slot has one")
    v.add_argument("--boot-name", default="boot")
    v.add_argument("--system-out", help="the chained vbmeta_system image: the root's hashtree descriptor goes there, "
                   "and vbmeta chains to it (rollback index location 1)")
    v.add_argument("--system-name", default="vbmeta_system", help="the chained partition's name without its slot suffix")
    v.add_argument("--system-key", help="the system AVB key's file, unless --system-pkcs11-uri names a token's")
    v.add_argument("--system-pkcs11-uri", default="", help="the system AVB key in a PKCS#11 token (the same library)")
    v.add_argument("--trusted-system-key", help="the public key phone-initramfs checks vbmeta_system images against")
    v.add_argument("--work", required=True)
    v.add_argument("--out", required=True)
    k = sub.add_parser("pubkey", help="the token's public key for the key directory (avb.pub.pem, avb-system.pub.pem)")
    k.add_argument("--pkcs11-uri", required=True)
    k.add_argument("--pkcs11-module", default="")
    k.add_argument("--out", required=True)
    s = sub.add_parser("sign", help="avbtool's signing helper (the vbmeta command writes the script that runs it)")
    s.add_argument("algorithm")
    s.add_argument("file")
    a = p.parse_args()
    try:
        if a.cmd == "rollback-index":
            print(rollback_index(a.version))
        elif a.cmd == "pubkey":
            pubkey(a.pkcs11_uri, a.pkcs11_module, a.out)
        elif a.cmd == "sign":
            sign(a.algorithm, a.file)
        else:
            if not a.pkcs11_uri and not (a.key and os.path.exists(a.key)):
                raise Fail(f"no AVB key {a.key} (yocto/ota-keys.sh makes the development one)")
            if a.system_out and not a.system_pkcs11_uri and not (a.system_key and os.path.exists(a.system_key)):
                raise Fail(f"no system AVB key {a.system_key} (yocto/ota-keys.sh makes the development one)")
            vbmeta(a)
    except Fail as e:
        print(f"phone-avb: {e}", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
