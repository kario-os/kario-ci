"""Tests of the Makefile's downloads (QuickJS-ng's and SQLite's tarballs)
through their own rules, against a server on 127.0.0.1: two 503s and then
the file still give the tarball, checked against its digest; a 404 fails
once the tries are spent and leaves no tarball. Every curl download in the
Makefile, the workflows and the web view's Containerfiles retries the same.

    python3 -m unittest scripts/fetch_test.py
"""
import glob
import hashlib
import http.server
import os
import re
import subprocess
import tempfile
import threading
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)
BODY = b"kario fetch test\n" * 64
SHA = hashlib.sha256(BODY).hexdigest()
TRIES = 6  # the first and FETCH's --retry 5


class Server:
    """Answers each GET with the next status of plan (the last one repeats); a 200 sends BODY."""

    def __init__(self, plan):
        self.plan = list(plan)
        self.seen = []
        server = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                status = server.plan[min(len(server.seen), len(server.plan) - 1)]
                server.seen.append(status)
                body = BODY if status == 200 else b"not now\n"
                self.send_response(status)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *args):
                pass

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = "http://127.0.0.1:%d/file.tar.gz" % self.httpd.server_address[1]

    def __enter__(self):
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()
        return self

    def __exit__(self, *exc):
        self.httpd.shutdown()
        self.httpd.server_close()


class FetchTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)

    def make(self, prefix, url, sha=SHA):
        """The Makefile's rule for prefix's tarball, written into a temporary directory, with an empty cache."""
        tar = os.path.join(self.tmp.name, prefix.lower(), "dl", "file.tar.gz")
        cache = os.path.join(self.tmp.name, prefix.lower(), "cache")
        drop = ("MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY")
        env = {k: v for k, v in os.environ.items() if k.upper() not in drop}
        r = subprocess.run(["make", "-s", "-C", ROOT, f"{prefix}_TAR={tar}", f"{prefix}_URL={url}",
                            f"{prefix}_SHA256={sha}", f"QJS_CACHE={cache}", tar],
                           capture_output=True, text=True, timeout=120, env=env)
        return r, tar, cache

    def test_server_errors_are_tried_again(self):
        for prefix in ("QJS", "SQLITE"):
            with self.subTest(prefix), Server([503, 503, 200]) as s:
                r, tar, cache = self.make(prefix, s.url)
                self.assertEqual(r.returncode, 0, r.stderr)
                self.assertEqual(s.seen, [503, 503, 200])
                with open(tar, "rb") as f:
                    self.assertEqual(f.read(), BODY)
                self.assertTrue(os.path.isfile(os.path.join(cache, "file.tar.gz")))

    def test_a_missing_file_fails_after_the_tries(self):
        with Server([404]) as s:
            r, tar, cache = self.make("QJS", s.url)
            self.assertNotEqual(r.returncode, 0)
            self.assertEqual(len(s.seen), TRIES)
            self.assertFalse(os.path.exists(tar))
            self.assertFalse(os.path.exists(os.path.join(cache, "file.tar.gz")))

    def test_a_wrong_digest_still_fails(self):
        with Server([200]) as s:
            r, tar, cache = self.make("SQLITE", s.url, sha="0" * 64)
            self.assertNotEqual(r.returncode, 0)
            self.assertEqual(s.seen, [200])
            self.assertFalse(os.path.exists(tar))

    def test_every_download_retries(self):
        files = [os.path.join(ROOT, "Makefile")]
        files += sorted(glob.glob(os.path.join(ROOT, ".github", "workflows", "*.yml")))
        files += sorted(glob.glob(os.path.join(ROOT, "webview", "*Containerfile")))
        seen = 0
        for path in files:
            with open(path, encoding="utf-8") as f:
                for n, line in enumerate(f, 1):
                    if re.search(r"\b(curl\s+-|wget\s)", line):
                        seen += 1
                        self.assertIn("--retry-all-errors", line, f"{os.path.relpath(path, ROOT)}:{n}")
        self.assertGreaterEqual(seen, 4)


if __name__ == "__main__":
    unittest.main()
