"""Unit tests for the harness's pure parts: statistics, run order and cgroup parsing.

    .venv/bin/python -m unittest discover -s tests
"""
from pathlib import Path
import random
import sys
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

import benchmark  # noqa: E402
import cgroups  # noqa: E402
import stats  # noqa: E402


class PairedDifference(unittest.TestCase):
    def test_identical_answers_have_a_zero_width_interval(self):
        pairs = [(True, True)] * 30 + [(False, False)] * 10
        self.assertEqual(stats.paired_difference(pairs), (0.0, 0.0, 0.0))
        self.assertTrue(stats.equivalent(stats.paired_difference(pairs), 0.03))

    def test_difference_and_interval_follow_the_discordant_pairs(self):
        pairs = [(True, True)] * 80 + [(True, False)] * 15 + [(False, True)] * 5
        diff, low, high = stats.paired_difference(pairs)
        self.assertAlmostEqual(diff, 0.10)
        self.assertLess(low, diff)
        self.assertGreater(high, diff)
        self.assertGreater(low, 0)  # 15 vs 5 discordant pairs out of 100
        self.assertFalse(stats.equivalent((diff, low, high), 0.03))

    def test_pairing_narrows_the_interval(self):
        # The same marginals, but every case agrees: the unpaired bootstrap would still be wide.
        pairs = [(True, True)] * 70 + [(False, False)] * 30
        _, low, high = stats.paired_difference(pairs)
        self.assertEqual((low, high), (0.0, 0.0))


class CohenKappa(unittest.TestCase):
    def test_perfect_and_chance_agreement(self):
        self.assertEqual(stats.cohen_kappa("aabb", "aabb"), (1.0, 1.0))
        agreement, kappa = stats.cohen_kappa("abab", "aabb")
        self.assertEqual(agreement, 0.5)
        self.assertAlmostEqual(kappa, 0.0)

    def test_single_label(self):
        self.assertEqual(stats.cohen_kappa("aaa", "aaa"), (1.0, 1.0))


def blocks():
    return [[benchmark.Job("resume", variant, "classify", fault=fault, rep=rep)
             for variant in (benchmark.MHL, benchmark.MHL_CACHE, benchmark.LANGGRAPH, benchmark.LANGGRAPH_CACHE)]
            for rep in range(3) for fault in benchmark.FAULTS]


class Arrange(unittest.TestCase):
    def test_shuffle_is_seeded_and_keeps_every_variant_once_per_block(self):
        first = benchmark.arrange(blocks(), "shuffle", random.Random(42))
        second = benchmark.arrange(blocks(), "shuffle", random.Random(42))
        key = lambda jobs: [(j.variant.key, j.fault, j.rep) for j in jobs]  # noqa: E731
        self.assertEqual(key(first), key(second))
        self.assertNotEqual(key(first), key(benchmark.arrange(blocks(), "rotate", random.Random(42))))
        for start in range(0, len(first), 4):
            block = first[start:start + 4]
            self.assertEqual(len({(j.fault, j.rep) for j in block}), 1)
            self.assertEqual(sorted(j.variant.key for j in block),
                             sorted(benchmark.VARIANTS))

    def test_rotate_keeps_the_declared_order(self):
        jobs = benchmark.arrange(blocks(), "rotate", random.Random(1))
        self.assertEqual([(j.fault, j.rep) for j in jobs[::4]],
                         [(fault, rep) for rep in range(3) for fault in benchmark.FAULTS])


class CgroupFiles(unittest.TestCase):
    def test_read_memory_peak_and_cpu(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root)
            (path / "memory.peak").write_text("52428800\n")
            (path / "cpu.stat").write_text("usage_usec 123456\nuser_usec 100000\nsystem_usec 23456\n")
            self.assertEqual(cgroups.Meter.read(path), (52.4288, 123.456))

    def test_parse_cpus(self):
        self.assertEqual(cgroups.parse_cpus("0"), {0})
        self.assertEqual(cgroups.parse_cpus("1-3,6"), {1, 2, 3, 6})


class ArmCore(unittest.TestCase):
    def test_graviton_core_from_cpuinfo(self):
        graviton3 = "processor\t: 0\nBogoMIPS\t: 2100.00\nCPU implementer\t: 0x41\nCPU architecture: 8\nCPU part\t: 0xd40\n"
        self.assertEqual(benchmark.arm_core(graviton3), "Neoverse-V1")
        self.assertIsNone(benchmark.arm_core("model name\t: Intel(R) Xeon(R)\n"))
        self.assertIsNone(benchmark.arm_core("CPU implementer\t: 0x61\nCPU part\t: 0x022\n"))  # Apple


if __name__ == "__main__":
    unittest.main()
