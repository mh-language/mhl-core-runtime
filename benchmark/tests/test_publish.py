"""Unit tests for publish.py: the sanitizer that refuses private data, the marker splice and an
end-to-end publish into a temporary site.

    .venv/bin/python -m unittest discover -s tests
"""
import contextlib
import io
import json
from pathlib import Path
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

import publish  # noqa: E402
from test_report import synthetic_run  # noqa: E402


def kinds(problems):
    return " | ".join(problems)


# A key-shaped fake, assembled so the file itself never holds one (secret scanners).
FAKE_KEY = "AIza" + "SyA1234567890" + "abcdefghijklmnopqrstuv"


class Sanitizer(unittest.TestCase):
    def test_each_kind_of_private_data_is_found_with_its_field(self):
        manifest = {"environment": {
            "mhl_path": "/Users/me/dev/mhl",
            "work": "/home/ubuntu/bench",
            "role": "arn:aws:iam::123456789012:role/bench",
            "instance": "i-0abc1234def567890",
            "host": "ip-172-31-5-9.ec2.internal",
            "ips": ["10.0.3.4", "172.20.1.1", "192.168.0.10"],
            "key": FAKE_KEY,
            "tmp": "/private/var/folders/x", "root": "/root/.cache", "t": "/tmp/mhl-bench-1"}}
        problems = publish.scan(manifest)
        text = kinds(problems)
        self.assertIn("environment.mhl_path: caminho absoluto do binário mhl", text)
        for field, kind in (("environment.work", "caminho absoluto"), ("environment.role", "id de conta AWS"),
                            ("environment.instance", "id de instância EC2"),
                            ("environment.host", "hostname ip- do EC2"),
                            ("environment.ips[0]", "IPv4 privado"), ("environment.ips[1]", "IPv4 privado"),
                            ("environment.ips[2]", "IPv4 privado"), ("environment.key", "chave de API do Google"),
                            ("environment.tmp", "caminho absoluto"), ("environment.root", "caminho absoluto"),
                            ("environment.t", "caminho absoluto")):
            self.assertIn(f"{field}: {kind}", text)
        self.assertNotIn(FAKE_KEY[:20], text)  # a key is never echoed whole
        self.assertNotIn("123456789012", text)

    def test_ordinary_manifest_values_pass(self):
        clean = {"dataset": {"archive_sha256": "4cba5faa11c71437928e17cb1b9b3d8b8e727e7ea363a3a9a8045e19c0491577",
                             "cases": [{"id": "5985", "utt": "há algum alarme a desligar hoje"}]},
                 "environment": {"ec2": {"instance_type": "c7g.xlarge", "ami_id": "ami-0abcdef1234567890",
                                         "availability_zone": "us-east-1a"},
                                 "source": "https://github.com/mh-language/mhl-core-runtime/releases/download/"
                                           "packages-v1.4.0/mhl-model-google.tar.gz#sha256=" + "7c" * 32,
                                 "ips": ["172.32.0.1", "8.8.8.8", "1.10.0.0.1"], "packages": ["certifi==2026.11.20"],
                                 "memory": {"MemTotal": "8124452 kB"}, "started_at": "2026-12-08T16:43:35-03:00",
                                 "big": 1234567890123, "bool": True},
                 "config": {"cpus": {"harness": "0", "workload": "1-3"}}}
        self.assertEqual(publish.scan(clean), [])

    def test_sha256_with_a_long_run_of_digits_is_not_an_account_id(self):
        self.assertEqual(publish.scan({"sha": "ab123456789012cd" + "e" * 48}), [])
        self.assertEqual(publish.scan({"sha": "123456789012" + "ab" * 26}), [])

    def test_strip_mhl_path_drops_only_that_field(self):
        manifest = {"schema": 2, "environment": {"mhl": "mhl v3.5.0", "mhl_path": "/Users/me/mhl", "cpu": "M4"}}
        published, problems, changed = publish.check_manifest(manifest, strip_mhl_path=True)
        self.assertTrue(changed)
        self.assertEqual(problems, [])
        self.assertEqual(published["environment"], {"mhl": "mhl v3.5.0", "cpu": "M4"})
        self.assertIn("mhl_path", manifest["environment"])  # the run's own manifest is untouched
        _, problems, _ = publish.check_manifest(manifest)
        self.assertEqual(len(problems), 1)

    def test_strip_does_not_hide_other_paths(self):
        manifest = {"environment": {"mhl_path": "/Users/me/mhl", "note": "built in /Users/me/dev"}}
        _, problems, _ = publish.check_manifest(manifest, strip_mhl_path=True)
        self.assertEqual(len(problems), 1)
        self.assertIn("manifest.json: environment.note: caminho absoluto", problems[0])


class Splice(unittest.TestCase):
    def test_replaces_only_between_the_markers(self):
        page = f"<main>head {publish.BEGIN}\nold\n{publish.END} tail</main>"
        self.assertEqual(publish.splice(page, "<section>new</section>\n"),
                         f"<main>head {publish.BEGIN}\n<section>new</section>\n{publish.END} tail</main>")

    def test_missing_duplicated_or_reversed_markers_leave_the_page_alone(self):
        self.assertIsNone(publish.splice("<main></main>", "x"))
        self.assertIsNone(publish.splice(f"{publish.BEGIN}{publish.END}{publish.BEGIN}{publish.END}", "x"))
        self.assertIsNone(publish.splice(f"{publish.END} … {publish.BEGIN}", "x"))


class EndToEnd(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.site = self.root / "site"
        self.site.mkdir()
        (self.site / "benchmark.html").write_text(f"<main>{publish.BEGIN}\nold\n{publish.END}</main>")
        (self.site / "benchmark-en.html").write_text("<main>no markers</main>")

    def tearDown(self):
        self.tmp.cleanup()

    def run_main(self, *args):
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = publish.main([*map(str, args)])
        return code, out.getvalue(), err.getvalue()

    def test_refuses_and_writes_nothing(self):
        run = synthetic_run(self.root, "cgroup", failure=False)
        manifest = json.loads((run / "manifest.json").read_text())
        manifest["environment"]["mhl_path"] = "/Users/me/dev/mhl"
        (run / "manifest.json").write_text(json.dumps(manifest))
        code, _, err = self.run_main(run, "--site", self.site)
        self.assertEqual(code, 1)
        self.assertIn("environment.mhl_path", err)
        self.assertFalse((self.site / "benchmarks").exists())

    def test_a_path_in_results_is_refused(self):
        run = synthetic_run(self.root, "cgroup")  # one failed run's error names /Users/someone/…
        code, _, err = self.run_main(run, "--site", self.site)
        self.assertEqual(code, 1)
        self.assertIn("results.jsonl:", err)
        self.assertIn(".error: caminho absoluto", err)
        self.assertFalse((self.site / "benchmarks").exists())

    def test_dry_run_writes_nothing(self):
        run = synthetic_run(self.root, "cgroup", failure=False)
        code, out, _ = self.run_main(run, "--site", self.site, "--dry-run")
        self.assertEqual(code, 0)
        self.assertIn("[dry-run]", out)
        self.assertFalse((self.site / "benchmarks").exists())
        self.assertIn("old", (self.site / "benchmark.html").read_text())

    def test_publishes_files_and_splices_only_marked_pages(self):
        run = synthetic_run(self.root, "cgroup", failure=False)
        code, _, err = self.run_main(run, "--site", self.site)
        self.assertEqual(code, 0)
        target = self.site / "benchmarks" / run.name
        self.assertEqual(sorted(p.name for p in target.iterdir()),
                         ["MASSIVE-LICENSE.txt", "manifest.json", "report-en.html", "report.html", "results.jsonl"])
        page = (self.site / "benchmark.html").read_text()
        self.assertNotIn("old", page)
        self.assertIn('<section id="resumo">', page)
        self.assertEqual((self.site / "benchmark-en.html").read_text(), "<main>no markers</main>")
        self.assertIn("benchmark-en.html", err)


if __name__ == "__main__":
    unittest.main()
