"""Unit tests for site_concurrency.py: the logarithmic axis, the direct labels, and both editions
built from the runs published in docs/site (skipped when the checkout has no docs/site).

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

import site_concurrency as sc  # noqa: E402


class LogAxis(unittest.TestCase):
    def test_the_range_snaps_to_1_2_5_steps(self):
        self.assertEqual(sc.snap(2.4, up=False), 2)
        self.assertEqual(sc.snap(17029, up=True), 20000)
        self.assertEqual(sc.snap(303, up=False), 200)
        self.assertEqual(sc.snap(100, up=True), 100)

    def test_ticks_are_the_decades_and_the_ends_far_from_them(self):
        self.assertEqual(sc.log_ticks(2, 20000), [2, 10, 100, 1000, 10000])
        self.assertEqual(sc.log_ticks(20, 5000), [20, 100, 1000, 5000])


class DirectLabels(unittest.TestCase):
    def test_labels_never_overlap_and_stay_in_the_plot(self):
        placed = sc.place_labels([(100, "a"), (104, "b"), (106, "c"), (230, "d")], top=34, bottom=234)
        ys = [y for y, _ in placed]
        self.assertEqual([name for _, name in placed], ["a", "b", "c", "d"])
        self.assertTrue(all(b - a >= 14 for a, b in zip(ys, ys[1:])))
        self.assertTrue(all(34 <= y <= 234 for y in ys))

    def test_a_pile_at_the_bottom_leaves_the_labels_above_it_in_place(self):
        placed = sc.place_labels([(100, "a"), (150, "b"), (230, "c"), (232, "d"), (234, "e")], top=34, bottom=234)
        self.assertEqual([y for y, _ in placed], [100, 150, 206, 220, 234])


@unittest.skipUnless(all((sc.SITE / "benchmarks" / r / "manifest.json").exists() for r in (*sc.RUN_IDS, *sc.PREVIOUS_RUN_IDS)),
                     "the published runs are not in this checkout")
class PublishedPages(unittest.TestCase):
    def test_both_editions_render_from_the_published_runs(self):
        with tempfile.TemporaryDirectory() as tmp:
            site = Path(tmp)
            (site / "benchmarks").symlink_to(sc.SITE / "benchmarks")
            for name in sc.CHROME.values():
                (site / name).write_text((sc.SITE / name).read_text(encoding="utf-8"), encoding="utf-8")
            with redirect_stdout(io.StringIO()):
                sc.main(["--site", str(site)])
            pages = {lang: (site / sc.PAGE[lang]).read_text(encoding="utf-8") for lang in sc.PAGE}
        pt, en = pages["pt"], pages["en"]
        self.assertIn('<html lang="pt-BR">', pt)
        self.assertRegex(pt, r'<a id="lang-toggle" [^>]*href="benchmark-concurrency-en\.html"')
        self.assertRegex(en, r'<a id="lang-toggle" [^>]*href="benchmark-concurrency\.html"')
        self.assertIn('<link rel="canonical" href="https://mh-language.github.io/mhl-core-runtime/benchmark-concurrency.html">', pt)
        sections = lambda html: re.findall(r'<section id="([^"]+)"', html)  # noqa: E731
        self.assertEqual(sections(pt), [sid for sid, _, _ in sc.SECTIONS])
        self.assertEqual(sections(en), sections(pt))
        for html in (pt, en):
            for chart in re.findall(r'<svg class="(?:chart|diagram)".*?</svg>', html, re.S):
                ET.fromstring(chart)  # every chart and the diagram are well-formed XML
            self.assertEqual(html.count('data-tip="'), 480)
        self.assertIn("211,8 req/s", pt)
        self.assertIn("211.8 req/s", en)


if __name__ == "__main__":
    unittest.main()
