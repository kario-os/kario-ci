"""Tests of the release's files in the repository (docs/38-contributing.md
§12): the steps of .github/workflows/release.yml run in bash against fake
programs (sudo, scripts/ci-apt.sh, go, make, cargo, zip, gh); the issue forms of
.github/ISSUE_TEMPLATE/ against what GitHub reads of them; the README's
check of a release's files against files signed here; the release key's
allowed_signers line once the owner has committed it.

    python3 -m unittest scripts/release_test.py
"""
import os
import re
import shutil
import subprocess
import tarfile
import tempfile
import textwrap
import unittest
from unittest import mock

try:
    import yaml
except ImportError:
    yaml = None

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
WORKFLOW = os.path.join(ROOT, ".github/workflows/release.yml")
TEMPLATES = os.path.join(ROOT, ".github/ISSUE_TEMPLATE")
SHA = "0123456789abcdef0123456789abcdef01234567"

# What make build leaves: the programs in build/bin, the system staged in
# build/usr (scripts/stage.sh), kario among the former only.
FAKE_MAKE = """#!/bin/sh
mkdir -p build/bin build/usr/bin
for p in kario kario-system; do printf '#!/bin/sh\\necho %s\\n' "$p" > "build/bin/$p"; chmod 755 "build/bin/$p"; done
cp build/bin/kario-system build/usr/bin/kario-system
ln -sf kario-system build/usr/bin/phone-shell
"""
FAKE_CARGO = "#!/bin/sh\nmkdir -p target/release && : > target/release/phone-paint\n"
FAKE_ZIP = "#!/bin/sh\n: > \"$2\"\n"
FAKE_GH = "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > \"$GH_ARGS\"\n"


def steps(text):
    """Each named step of the workflow's job with the script it runs."""
    out, name, block, lines = {}, None, None, []

    def end():
        out[name] = textwrap.dedent("\n".join(lines)).strip() + "\n"

    for line in text.split("\n    steps:\n", 1)[1].splitlines():
        indent = len(line) - len(line.lstrip())
        if block is not None and (not line.strip() or indent > block):
            lines.append(line)
            continue
        if block is not None:
            end()
            block = None
        m = re.match(r"^ *- (?:name: (.*))?", line)
        if m:
            name = m.group(1)
            continue
        m = re.match(r"^( *)run: (.*)$", line)
        if m and name:
            if m.group(2) in ("|", ">"):
                block, lines = len(m.group(1)), []
            else:
                out[name] = m.group(2) + "\n"
    if block is not None:
        end()
    return out


def read(path):
    with open(path, encoding="utf-8") as f:
        return f.read()


class WorkflowTest(unittest.TestCase):
    def setUp(self):
        self.text = read(WORKFLOW)
        self.steps = steps(self.text)
        self.dir = tempfile.mkdtemp(prefix="release-")
        self.addCleanup(shutil.rmtree, self.dir)
        self.bin = os.path.join(self.dir, "fakebin")
        os.mkdir(self.bin)
        self.work = os.path.join(self.dir, "work")
        os.mkdir(self.work)
        env = mock.patch.dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
        env.start()
        self.addCleanup(env.stop)

    def fake(self, name, script):
        p = os.path.join(self.bin, name)
        with open(p, "w", encoding="utf-8") as f:
            f.write(script)
        os.chmod(p, 0o755)

    def write(self, path, text="x\n"):
        p = os.path.join(self.work, path)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8") as f:
            f.write(text)

    def run_step(self, name, **env):
        """The step's script as GitHub runs it (bash -eo pipefail), in the
        work directory, the fakes first on PATH."""
        script = os.path.join(self.dir, "step.sh")
        with open(script, "w", encoding="utf-8") as f:
            f.write(self.steps[name])
        full = dict(os.environ, PATH=self.bin + os.pathsep + os.environ["PATH"], GITHUB_SHA=SHA,
                    V="0.6.0", DRAFT="true", PRERELEASE="true", NOTES="")
        full.update(env)
        return subprocess.run(["bash", "--noprofile", "--norc", "-eo", "pipefail", script], cwd=self.work, env=full,
                              capture_output=True, text=True)

    def test_the_inputs_reach_the_scripts_through_the_environment(self):
        self.assertEqual(set(self.steps), {"Check the inputs", "Build", "Publish"})
        for name, script in self.steps.items():
            with self.subTest(step=name):
                self.assertNotIn("${{", script)
        for var, inp in (("V", "version"), ("DRAFT", "draft"), ("PRERELEASE", "prerelease"), ("NOTES", "notes")):
            self.assertRegex(self.text, rf"\n      {var}: \$\{{\{{ inputs\.{inp} \}}\}}\n")

    def test_draft_and_prerelease_by_default(self):
        inputs = self.text.split("\n    inputs:\n", 1)[1].split("\n\n", 1)[0]
        for name in ("draft", "prerelease"):
            block = re.search(rf"^      {name}:\n((?:        .*\n?)+)", inputs, re.M)
            self.assertIsNotNone(block, name)
            self.assertIn("type: boolean", block.group(1))
            self.assertIn("default: true", block.group(1))
        notes = re.search(r"^      notes:\n((?:        .*\n?)+)", inputs, re.M)
        self.assertIsNotNone(notes)
        self.assertIn("required: false", notes.group(1))

    def test_the_inputs_are_checked_before_the_build(self):
        subprocess.run(["git", "init", "-q", self.work], check=True)
        self.write("docs/releases/0.6.0.md")
        subprocess.run(["git", "-C", self.work, "add", "."], check=True)
        self.write("notes.md")
        for version, notes, ok in (("0.6.0", "", True), ("0.6.0", "docs/releases/0.6.0.md", True),
                                   ("0.6.0-rc.1", "", True), ("v0.6.0", "", False), ("0.6", "", False),
                                   ("0.6.0 x", "", False), ("0.6.0", "notes.md", False),
                                   ("0.6.0", "missing.md", False), ("0.6.0", "docs", False),
                                   ("0.6.0", "/etc/hostname", False), ("0.6.0", "-", False)):
            with self.subTest(version=version, notes=notes):
                r = self.run_step("Check the inputs", V=version, NOTES=notes)
                self.assertEqual(r.returncode == 0, ok, r.stdout + r.stderr)
                if not ok:
                    self.assertIn("::error::", r.stdout)

    def test_the_tarball_holds_the_kario_command(self):
        # make build leaves kario outside build/usr: users of a release run
        # it for kario device bugreport (docs/27-usb-typec.md §4).
        for name, script in (("sudo", "#!/bin/sh\n"), ("go", "#!/bin/sh\n"), ("make", FAKE_MAKE),
                             ("cargo", FAKE_CARGO), ("zip", FAKE_ZIP)):
            self.fake(name, script)
        os.makedirs(os.path.join(self.work, "paint"))
        self.write("docs/README.md")
        self.write("scripts/ci-apt.sh", "#!/bin/sh\n")
        r = self.run_step("Build")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        with tarfile.open(os.path.join(self.work, "kario-0.6.0-linux-amd64.tar.gz")) as t:
            names = {m.name: m for m in t.getmembers()}
            self.assertIn("usr/bin/phone-shell", names)
            self.assertIn("usr/bin/kario", names)
            kario = names["usr/bin/kario"]
            self.assertTrue(kario.isfile())
            self.assertEqual(kario.mode & 0o111, 0o111)
            self.assertEqual(t.extractfile(kario).read(), b"#!/bin/sh\necho kario\n")
        for asset in ("phone-paint-0.6.0-linux-amd64.tar.gz", "kario-docs-0.6.0.zip"):
            self.assertTrue(os.path.exists(os.path.join(self.work, asset)), asset)

    def publish(self, **env):
        self.fake("gh", FAKE_GH)
        for asset in ("kario-0.6.0-linux-amd64.tar.gz", "phone-paint-0.6.0-linux-amd64.tar.gz",
                      "kario-docs-0.6.0.zip"):
            self.write(asset)
        args = os.path.join(self.dir, "gh-args")
        r = self.run_step("Publish", GH_ARGS=args, **env)
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
        return read(args).splitlines()

    def test_a_draft_pre_release_with_generated_notes_by_default(self):
        self.assertEqual(self.publish(), [
            "release", "create", "v0.6.0", "--target", SHA, "--title", "v0.6.0", "--draft", "--prerelease",
            "--generate-notes", "kario-0.6.0-linux-amd64.tar.gz", "phone-paint-0.6.0-linux-amd64.tar.gz",
            "kario-docs-0.6.0.zip"])

    def test_published_at_once_with_the_notes_of_a_file(self):
        self.assertEqual(self.publish(DRAFT="false", PRERELEASE="false", NOTES="docs/releases/0.6 notes.md"), [
            "release", "create", "v0.6.0", "--target", SHA, "--title", "v0.6.0",
            "--notes-file", "docs/releases/0.6 notes.md", "kario-0.6.0-linux-amd64.tar.gz",
            "phone-paint-0.6.0-linux-amd64.tar.gz", "kario-docs-0.6.0.zip"])
        args = self.publish(DRAFT="false", PRERELEASE="true")
        self.assertNotIn("--draft", args)
        self.assertIn("--prerelease", args)


FORM_TYPES = {"markdown", "input", "textarea", "dropdown", "checkboxes"}


@unittest.skipIf(yaml is None, "needs PyYAML (python3-yaml)")
class IssueFormsTest(unittest.TestCase):
    """GitHub drops an issue form it cannot read without a word, so the
    template chooser would offer a blank issue only."""

    def load(self, name):
        with open(os.path.join(TEMPLATES, name), encoding="utf-8") as f:
            return yaml.safe_load(f)

    def test_the_bug_report_is_a_form_github_reads(self):
        form = self.load("bug_report.yml")
        self.assertIsInstance(form.get("name"), str)
        self.assertIsInstance(form.get("description"), str)
        ids = []
        for el in form["body"]:
            with self.subTest(element=el.get("id", el["type"])):
                self.assertIn(el["type"], FORM_TYPES)
                attrs = el["attributes"]
                if el["type"] == "markdown":
                    self.assertIsInstance(attrs["value"], str)
                    continue
                self.assertRegex(el["id"], r"^[A-Za-z0-9_-]+$")
                ids.append(el["id"])
                self.assertIsInstance(attrs["label"], str)
                if el["type"] == "dropdown":
                    self.assertTrue(attrs["options"])
                    self.assertEqual(len(set(attrs["options"])), len(attrs["options"]))
        self.assertEqual(len(set(ids)), len(ids))
        self.assertEqual(set(ids), {"release", "where", "model", "steps", "expected", "actual", "logs"})

    def test_the_bug_report_asks_for_what_a_report_needs_and_warns(self):
        form = self.load("bug_report.yml")
        by_id = {el.get("id"): el["attributes"] for el in form["body"]}
        self.assertIn("About phone", by_id["release"]["description"])
        self.assertTrue(any(o.startswith("OnePlus 6T") for o in by_id["where"]["options"]))
        self.assertTrue(any(o.startswith("QEMU") for o in by_id["where"]["options"]))
        self.assertIn("kario device bugreport", by_id["logs"]["description"])
        warning = form["body"][0]["attributes"]["value"]
        for word in ("IMEI", "serial", "phone numbers", "SECURITY.md"):
            self.assertIn(word, warning)

    def test_security_reports_are_sent_to_the_policy(self):
        config = self.load("config.yml")
        self.assertIsInstance(config["blank_issues_enabled"], bool)
        for link in config["contact_links"]:
            self.assertEqual(set(link), {"name", "url", "about"})
            self.assertTrue(link["url"].startswith("https://"))
        self.assertTrue(any(link["url"].endswith("/security/policy") for link in config["contact_links"]))
        self.assertTrue(os.path.exists(os.path.join(ROOT, "SECURITY.md")))


def documented(name, prefix):
    """The lines of a document's code blocks that start with prefix."""
    blocks = re.findall(r"^```[a-z]*\n(.*?)^```", read(os.path.join(ROOT, name)), re.M | re.S)
    return [line for b in blocks for line in b.splitlines() if line.startswith(prefix)]


@unittest.skipIf(shutil.which("ssh-keygen") is None or shutil.which("sha256sum") is None,
                 "needs ssh-keygen and sha256sum")
class CheckingTest(unittest.TestCase):
    """The README's check of a release's files, signed here with a key made
    for the test: the release key never leaves the owner."""

    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix="release-check-")
        self.addCleanup(shutil.rmtree, self.dir)
        for name in ("boot-oneplus-fajita.img", "kario-0.6.0-linux-amd64.tar.gz"):
            with open(os.path.join(self.dir, name), "w", encoding="utf-8") as f:
                f.write(name + "\n")
        for cmd in ("sha256sum boot-oneplus-fajita.img kario-0.6.0-linux-amd64.tar.gz > SHA256SUMS",
                    "ssh-keygen -q -t ed25519 -N '' -C test -f key", "ssh-keygen -q -Y sign -f key -n file SHA256SUMS"):
            r = self.sh(cmd)
            self.assertEqual(r.returncode, 0, cmd + ": " + r.stderr)
        kind, blob = read(os.path.join(self.dir, "key.pub")).split()[:2]
        with open(os.path.join(self.dir, "allowed_signers"), "w", encoding="utf-8") as f:
            f.write(f"release@kario-os {kind} {blob}\n")

    def sh(self, cmd):
        return subprocess.run(["bash", "-c", cmd], cwd=self.dir, capture_output=True, text=True)

    def test_the_readmes_check_passes_and_fails_on_a_change(self):
        for doc in ("README.md", "README.en.md"):
            verify, = documented(doc, "ssh-keygen -Y verify ")
            sums, = documented(doc, "sha256sum -c ")
            with self.subTest(doc=doc):
                r = self.sh(verify)
                self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
                self.assertIn('Good "file" signature for release@kario-os', r.stdout + r.stderr)
                self.assertEqual(self.sh(sums).returncode, 0)
        with open(os.path.join(self.dir, "boot-oneplus-fajita.img"), "a", encoding="utf-8") as f:
            f.write("changed\n")
        self.assertNotEqual(self.sh(sums).returncode, 0)
        with open(os.path.join(self.dir, "SHA256SUMS"), "a", encoding="utf-8") as f:
            f.write("0" * 64 + "  more.img\n")
        self.assertNotEqual(self.sh(verify).returncode, 0)


class AllowedSignersTest(unittest.TestCase):
    def test_the_release_key_is_a_line_the_readmes_check_reads(self):
        path = os.path.join(ROOT, "allowed_signers")
        if not os.path.exists(path):
            self.skipTest("the release key is not published yet (docs/38-contributing.md §12)")
        lines = [line for line in read(path).splitlines() if line.strip() and not line.startswith("#")]
        self.assertTrue(lines)
        for line in lines:
            self.assertRegex(line, r'^release@kario-os (?:namespaces="file" )?'
                                   r'(?:ssh-ed25519|sk-ssh-ed25519@openssh\.com) [A-Za-z0-9+/]+={0,2}(?: .*)?$')


if __name__ == "__main__":
    unittest.main()
