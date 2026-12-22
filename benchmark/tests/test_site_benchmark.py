"""Unit test for site_benchmark.py: both editions built from the runs published in docs/site
(skipped when the checkout has no docs/site).

    .venv/bin/python -m unittest discover -s tests
"""
from contextlib import redirect_stdout
import io
from pathlib import Path
import re
import sys
import tempfile
import unittest
import xml.etree.ElementTree as ET

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

import site_benchmark as sb  # noqa: E402
import site_concurrency as sc  # noqa: E402


@unittest.skipUnless(all((sc.SITE / "benchmarks" / r / "manifest.json").exists()
                         for r in (*sb.RUN_IDS, *sb.PREVIOUS, *sb.FIVE, *sb.OLD_TIMING)),
                     "the published runs are not in this checkout")
class PublishedPages(unittest.TestCase):
    def test_both_editions_render_from_the_published_runs(self):
        with tempfile.TemporaryDirectory() as tmp:
            site = Path(tmp)
            (site / "benchmarks").symlink_to(sc.SITE / "benchmarks")
            before = {lang: (sc.SITE / name).read_text(encoding="utf-8") for lang, name in sb.PAGE.items()}
            for lang, name in sb.PAGE.items():
                (site / name).write_text(before[lang], encoding="utf-8")
            with redirect_stdout(io.StringIO()):
                sb.main(["--site", str(site)])
            pages = {lang: (site / name).read_text(encoding="utf-8") for lang, name in sb.PAGE.items()}
        # The published pages are what the generator writes: an edit by hand would be lost.
        self.assertEqual(pages, before)
        pt, en = pages["pt"], pages["en"]
        sections = lambda html: re.findall(r'<section id="([^"]+)"', html)  # noqa: E731
        self.assertEqual(sections(pt), [sid for sid, _, _ in sb.SECTIONS])
        self.assertEqual(sections(en), sections(pt))
        for html in (pt, en):
            for chart in re.findall(r'<svg class="(?:chart|diagram)".*?</svg>', html, re.S):
                ET.fromstring(chart)  # every chart and diagram is well-formed XML
            self.assertEqual(html.count('data-tip="'), 444)
        self.assertIn("12,9 ms", pt)
        self.assertIn("12.9 ms", en)


if __name__ == "__main__":
    unittest.main()
