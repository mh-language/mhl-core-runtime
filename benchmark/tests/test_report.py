"""Unit tests for report.py and compare.py: number formatting per language, the messages table,
the equivalence wording and a synthetic schema-3 run rendered in both languages.

    .venv/bin/python -m unittest discover -s tests
"""
import json
from pathlib import Path
import re
import sys
import tempfile
import unittest
import xml.etree.ElementTree as ET

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

import compare  # noqa: E402
import report  # noqa: E402


class NumberFormatting(unittest.TestCase):
    def test_separators_follow_the_language(self):
        self.assertEqual(report.fmt_num(1234.5, 1, "pt"), "1.234,5")
        self.assertEqual(report.fmt_num(1234.5, 1, "en"), "1,234.5")
        self.assertEqual(report.fmt_num(1234567), "1.234.567")  # pt is the default, as benchmark.py expects

    def test_durations(self):
        self.assertEqual(report.fmt_ms(12345, "pt"), "12,3 s")
        self.assertEqual(report.fmt_ms(12345, "en"), "12.3 s")
        self.assertEqual(report.fmt_ms(1321.5, "en"), "1.32 s")
        self.assertEqual(report.fmt_ms(30.26, "pt"), "30,3 ms")
        self.assertEqual(report.fmt_ms(0.001, "en"), "0.00 ms")
        self.assertEqual(report.fmt_ms(None), "—")

    def test_percentages_ratios_and_points(self):
        self.assertEqual(report.fmt_pct(0.684, 1, "pt"), "68,4%")
        self.assertEqual(report.fmt_pct(0.684, 1, "en"), "68.4%")
        self.assertEqual(report.fmt_ratio(9.62, "pt"), "9,6×")
        self.assertEqual(report.fmt_pp(0.0153, "pt"), "+1,5 pp")
        self.assertEqual(report.fmt_pp(-0.02, "en"), "−2.0 pp")
        self.assertEqual(report.fmt_pp(0.0001, "en"), "0.0 pp")
        self.assertEqual(report.fmt_signed(-0.123, 2, "pt"), "−0,12")
        self.assertEqual(report.fmt_signed(-0.001, 2, "en"), "0.00")

    def test_context_uses_its_language(self):
        pt, en = report.Ctx(lang="pt"), report.Ctx(lang="en")
        self.assertEqual(pt.ms(2500), "2,50 s")
        self.assertEqual(en.ms(2500), "2.50 s")
        self.assertEqual(en.join(["a", "b", "c"]), "a, b and c")
        self.assertEqual(pt.join(["a", "b"]), "a e b")
        with self.assertRaises(ValueError):
            report.Ctx(lang="fr")


class Messages(unittest.TestCase):
    def test_every_message_exists_in_both_languages_with_the_same_placeholders(self):
        intentional = {"q.utterance"}  # the English header names the dataset's language
        for table in (report.MSG, compare.CMSG):
            for key, value in table.items():
                self.assertEqual(len(value), len(report.LANGS), key)
                if not isinstance(value[0], str) or key in intentional:
                    continue
                pt, en = (set(re.findall(r"(?<!\{)\{(\w+)\}", text)) for text in value)
                self.assertEqual(pt, en, key)
                self.assertTrue(value[1].strip(), key)

    def test_html_messages_escape_their_values(self):
        c = report.Ctx(lang="en")
        self.assertIn("&lt;b&gt;", c.h("m.dirty_h", v="<b>"))
        self.assertIn("<b>", c.h("m.dirty_h", v=report.Raw("<b>")))

    def test_variant_labels_are_translated_only_when_known(self):
        labels = {"mhl-cache": "MHL + cache de agente", "x": "Algo próprio"}
        self.assertEqual(report.Ctx(lang="en", labels=labels).label("mhl-cache"), "MHL + agent cache")
        self.assertEqual(report.Ctx(lang="pt", labels=labels).label("mhl-cache"), "MHL + cache de agente")
        self.assertEqual(report.Ctx(lang="en", labels=labels).label("x"), "Algo próprio")
        self.assertEqual(report.Ctx(lang="en").label("langgraph-cache"), "LangGraph + node cache")

    def test_scrub_cuts_absolute_paths(self):
        self.assertEqual(report.scrub("open /Users/me/dev/x/mhl: denied"), "open …/mhl: denied")
        self.assertEqual(report.scrub("see https://example.com/a/b"), "see https://example.com/a/b")


class EquivalenceVerdict(unittest.TestCase):
    def test_inside_the_margin_is_equivalent(self):
        self.assertEqual(report.equivalence_verdict((0.005, -0.02, 0.025), 3, 1.0), "equivalent")

    def test_outside_the_margin_is_inconclusive_not_different(self):
        self.assertEqual(report.equivalence_verdict((0.01, -0.04, 0.06), 3, 0.8), "inconclusive")
        # The interval excludes 0, but McNemar does not agree: still inconclusive.
        self.assertEqual(report.equivalence_verdict((0.06, 0.01, 0.11), 3, 0.12), "inconclusive")

    def test_different_needs_both_the_interval_and_mcnemar(self):
        self.assertEqual(report.equivalence_verdict((0.08, 0.04, 0.12), 3, 0.01), "different")
        self.assertEqual(report.equivalence_verdict((-0.08, -0.12, -0.04), 3, 0.01), "different")

    def test_no_margin_no_verdict(self):
        self.assertIsNone(report.equivalence_verdict((0.0, 0.0, 0.0), None, 1.0))
        self.assertIsNone(report.equivalence_verdict(None, 3, 1.0))

    def test_wording(self):
        pt, en = report.Ctx(lang="pt"), report.Ctx(lang="en")
        self.assertEqual(report.verdict_text(pt, "equivalent", 3), "equivalentes dentro de ±3 pp")
        self.assertEqual(report.verdict_text(en, "equivalent", 3), "equivalent within ±3 pp")
        self.assertEqual(report.verdict_text(en, "inconclusive", 3), "inconclusive")
        self.assertEqual(report.verdict_text(en, None, 3), "")


class Spearman(unittest.TestCase):
    def test_monotone_and_constant(self):
        self.assertAlmostEqual(report.spearman([1, 2, 3, 4], [10, 20, 25, 40]), 1.0)
        self.assertAlmostEqual(report.spearman([1, 2, 3, 4], [4, 3, 2, 1]), -1.0)
        self.assertIsNone(report.spearman([1, 2, 3], [5, 5, 5]))
        self.assertIsNone(report.spearman([1, 2], [1, 2]))

    def test_ties_share_their_rank(self):
        self.assertEqual(report.ranks([3, 1, 3]), [2.5, 1.0, 2.5])


def process(phase="initial", exit_code=0, wall=350.0, orchestration=45.0, cpu=40.0, mem=None, rss=None,
            calls=2, executed=None):
    return {"phase": phase, "exit_code": exit_code, "wall_ms": wall, "cpu_ms": cpu, "max_rss_mb": rss,
            "mem_peak_mb": mem, "cpu_tree_ms": cpu + 1 if mem else None, "model_calls": calls, "model_ms": 305.0,
            "orchestration_ms": orchestration, "startup_ms": 30.0, "tail_ms": 10.0, "executed": executed,
            "parallel_overlap": 1.0}


def call(task, phase="initial", start=30.0, end=335.0):
    return {"task": task, "phase": phase, "status": 200, "start_ms": start, "end_ms": end}


def synthetic_run(root: Path, memory_method: str, failure: bool = True) -> Path:
    """A small schema-3 run: overhead for two engines, the kill fault for four variants, quality pairs and
    (failure) one failed run whose error names a local path."""
    mem = 40.0 if memory_method == "cgroup" else None
    rss = 35.0 if memory_method == "rusage" else None
    rows, seq = [], 0

    def add(row):
        nonlocal seq
        seq += 1
        rows.append({"seq": seq, "started_s": seq * 0.4, "workload": "classify", "backend": "sim",
                     "latency_ms": 300, "steps": None, "kind": None, "rep": 0, "status": "ok",
                     "expected": {"scenario": "alarm", "intent": "alarm_query"}, **row})

    for i in range(3):
        for variant, wall in (("mhl", 350.0), ("langgraph", 700.0)):
            add({"suite": "overhead", "variant": variant, "engine": variant, "case_id": "1", "fault": "none",
                 "output": {"scenario": "alarm", "intent": "alarm_query"},
                 "correct": {"scenario": True, "intent": True},
                 "processes": [process(wall=wall + i, orchestration=wall - 305, mem=mem, rss=rss,
                                       executed=["Domain", "Intent", "Done"])],
                 "calls": [call("scenario"), call("intent")]})
    if failure:
        add({"suite": "overhead", "variant": "mhl", "engine": "mhl", "case_id": "1", "fault": "none",
             "status": "error", "error": "workflow failed (exit 1): open /Users/someone/work/run/classify.mh: no such file",
             "processes": [], "calls": []})
    for variant, repeated in (("mhl", True), ("mhl-cache", False), ("langgraph", False), ("langgraph-cache", False)):
        engine = variant.split("-")[0]
        resume_calls = [call("intent", "resume")] + ([call("scenario", "resume")] if repeated else [])
        add({"suite": "resume", "variant": variant, "engine": engine, "case_id": "1", "fault": "kill",
             "output": {"scenario": "alarm", "intent": "alarm_query"}, "correct": {"scenario": True, "intent": True},
             "processes": [process(exit_code=-9, wall=550.0, calls=1, mem=mem, rss=rss),
                           process("resume", wall=380.0, calls=len(resume_calls), mem=mem, rss=rss,
                                   executed=["Domain", "Intent", "Done"] if engine == "mhl" else ["intent", "done"])],
             "calls": [call("scenario")] + resume_calls})
    cases = []
    for i in range(12):
        cases.append({"id": str(100 + i), "utt": f"frase {i}", "scenario": "alarm", "intent": "alarm_query"})
        for variant in ("mhl", "langgraph"):
            right = i % 4 != 0
            add({"suite": "quality", "variant": variant, "engine": variant, "case_id": str(100 + i), "fault": "none",
                 "backend": "gemini", "output": {"scenario": "alarm" if right else "news", "intent": "alarm_query"},
                 "correct": {"scenario": right, "intent": True},
                 "processes": [process(wall=2000.0, mem=mem, rss=rss)], "calls": [call("scenario"), call("intent")]})
    manifest = {
        "schema": 3, "started_at": "2026-12-08T16:43:35-03:00", "suites": ["overhead", "resume", "quality"],
        "config": {"seed": 42, "runs": 3, "reps": 1, "scaling_reps": 1, "resume_reps": 1, "steps": [1, 8],
                   "faults": ["intent", "done", "kill"], "sim_latency_ms": 300, "quality_cases": 12, "max_calls": 48,
                   "model": "gemini-3.5-flash-lite", "warmup": 1, "order": "shuffle", "order_seed": 7,
                   "memory_method": memory_method, "cpus": {"harness": "0", "workload": "1-3"},
                   "calibration": {"launcher_ms": 0.4, "plain_start_ms": 0.6, "samples": 30}
                   if memory_method == "cgroup" else None, "equivalence_margin_pp": 3},
        "dataset": {"name": "MASSIVE 1.1", "locale": "pt-PT", "partition": "test", "cases": cases},
        "environment": {"mhl": "mhl 3.5.1", "mhl_sha256": "ab" * 32, "python": "3.13.9", "cpu": "Neoverse-V1",
                        "cores": 4, "os": "Linux 6.1", "os_release": "Amazon Linux 2023", "machine": "aarch64",
                        "ec2": {"instance_type": "c7g.xlarge", "region": "us-east-1"},
                        "provenance": {"release": "v3.5.1"}, "work_dir_fs": "tmpfs", "repo_commit": "abc1234"},
        "variants": {k: {"engine": k.split("-")[0], "label": report.DEFAULT_LABELS[k],
                         "agent_cache": k.endswith("cache")} for k in report.ORDER},
        "load": {"overhead": {"start": [0.5, 0.2, 0.1]}, "end": [0.6, 0.2, 0.1]},
        "duration_s": 1234.5}
    run = root / f"run-{memory_method}{'' if failure else '-clean'}"
    run.mkdir()
    (run / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False), encoding="utf-8")
    (run / "results.jsonl").write_text("".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows),
                                       encoding="utf-8")
    return run


class SyntheticRun(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def pages(self, memory_method):
        run = synthetic_run(self.root, memory_method)
        return run, {lang: report.build(run, lang) for lang in report.LANGS}

    def test_both_languages_render_every_section_with_well_formed_charts(self):
        _, pages = self.pages("cgroup")
        for lang, page in pages.items():
            for section in ("resumo", "overhead", "resume", "quality", "metodo"):
                self.assertIn(f'<section id="{section}"', page, (lang, section))
            for chart in re.findall(r"<svg[\s\S]*?</svg>", page):
                ET.fromstring(chart)
            self.assertNotIn("/Users/", page)
        self.assertIn('lang="en"', pages["en"])
        self.assertIn("1,234.5 s", pages["en"])
        self.assertIn("1.234,5 s", pages["pt"])
        self.assertNotIn("Conclusões", pages["en"])

    def test_cgroup_memory_is_the_process_tree(self):
        run, pages = self.pages("cgroup")
        a = report.Analysis(run)
        self.assertEqual(a.mem_field, "mem_peak_mb")
        self.assertIn("memory.peak", pages["en"])
        self.assertIn("40 MB", pages["en"])

    def test_no_memory_method_shows_no_memory_numbers(self):
        run, pages = self.pages("none")
        self.assertIsNone(report.Analysis(run).mem_field)
        self.assertNotIn(" MB<", pages["en"])
        self.assertIn("Memory was not measured", pages["en"])

    def test_rusage_memory_is_labelled_largest_process(self):
        _, pages = self.pages("rusage")
        self.assertIn("largest process", pages["en"])
        self.assertIn("maior processo", pages["pt"])

    def test_kill_fault_finding_and_paired_comparison(self):
        run = synthetic_run(self.root, "cgroup")
        c = report.Ctx(report.Analysis(run), "en")
        found = dict(report.findings(c))
        kill = found["SIGKILL in the middle of the parallel group"]
        self.assertIn("MHL repeats 1 model call(s) per resume", kill)
        self.assertIn("LangGraph + node cache repeats no call", kill)
        self.assertIn("does not rerun the completed branch", kill)
        compared = c.a.quality["compare"]["tasks"]
        self.assertEqual(compared["scenario"]["diff"], (0.0, 0.0, 0.0))
        self.assertEqual(compared["scenario"]["verdict"], "equivalent")
        self.assertIn("Accuracy equivalence", found)

    def test_site_fragment_has_only_sections_and_site_links(self):
        run = synthetic_run(self.root, "cgroup")
        fragment = report.build(run, "en", site=True)
        self.assertTrue(fragment.lstrip().startswith('<section id="resumo">'))
        self.assertNotIn("<html", fragment)
        self.assertNotIn("<style", fragment)
        self.assertIn(f'href="benchmarks/{run.name}/manifest.json"', fragment)
        self.assertIn(f'href="benchmarks/{run.name}/report-en.html"', fragment)

    def test_console_summary_keeps_portuguese_by_default(self):
        run = synthetic_run(self.root, "cgroup")
        self.assertTrue(report.console_summary(run).startswith("Conclusões"))
        self.assertTrue(report.console_summary(run, lang="en").startswith("Findings"))

    def test_compare_warns_when_configs_differ(self):
        a, b = synthetic_run(self.root, "cgroup"), synthetic_run(self.root, "rusage")
        page, warnings = compare.build([a, b], "en")
        self.assertTrue(warnings)
        self.assertIn("memory method", "\n".join(warnings))
        self.assertIn('<section id="machines">', page)
        self.assertIn("largest process: not comparable", page)
        fragment, _ = compare.build([a, b], "pt", site=True)
        self.assertTrue(fragment.startswith('<section id="machines">'))
        for chart in re.findall(r"<svg[\s\S]*?</svg>", page):
            ET.fromstring(chart)


if __name__ == "__main__":
    unittest.main()
