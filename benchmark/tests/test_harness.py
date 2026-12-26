"""Unit tests for the harness's pure parts: statistics, run order and cgroup parsing.

    .venv/bin/python -m unittest discover -s tests
"""
import contextlib
import http.client
import http.server
import io
import json
from pathlib import Path
import random
import sys
import threading
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

import benchmark  # noqa: E402
import cgroups  # noqa: E402
import claude_api  # noqa: E402
import engines  # noqa: E402
import gateway  # noqa: E402
import serve  # noqa: E402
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
             for variant in map(engines.VARIANTS.get, ("mhl", "mhl-cache", "langgraph", "langgraph-cache"))]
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
                             ["langgraph", "langgraph-cache", "mhl", "mhl-cache"])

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

    def test_sample_memory_now_and_cpu_so_far(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root)
            (path / "memory.current").write_text("30000000\n")
            (path / "memory.stat").write_text("anon 12000000\nfile 18000000\n")
            (path / "cpu.stat").write_text("usage_usec 2500\n")
            self.assertEqual(cgroups.Meter.sample(path), (30.0, 12.0, 2.5))

    def test_a_slow_launcher_stops_the_run_before_it_measures(self):
        benchmark.check_calibration(None)
        benchmark.check_calibration({"launcher_ms": 0.8})
        with self.assertRaisesRegex(SystemExit, "favordynmods"):
            benchmark.check_calibration({"launcher_ms": 48.0})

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


class ConcurrencyPlan(unittest.TestCase):
    def test_each_block_is_one_level_with_the_server_and_the_cold_runs(self):
        args = benchmark.parse_args(["--suites", "concurrency", "--concurrency", "16,1,4", "--concurrency-reps", "2"])
        jobs = benchmark.plan(args, [{"id": "1"}])
        self.assertEqual(args.concurrency, [1, 4, 16])
        self.assertEqual(len(jobs), 3 * 2 * 4)
        for i in range(0, len(jobs), 4):
            block = jobs[i:i + 4]
            self.assertEqual({job.variant.key for job in block}, {"mhl", "mhl-serve", "langgraph", "langgraph-serve"})
            self.assertEqual(len({(job.concurrency, job.rep) for job in block}), 1)

    def test_langgraph_workers_default_to_the_workload_cpus(self):
        self.assertEqual(benchmark.parse_args(["--cpus-workload", "1-3"]).langgraph_workers, 3)
        self.assertEqual(benchmark.parse_args(["--langgraph-workers", "2"]).langgraph_workers, 2)
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()):
            benchmark.parse_args(["--langgraph-workers", "0"])

    def test_offline_includes_it_and_bad_levels_are_refused(self):
        self.assertIn("concurrency", benchmark.parse_args([]).suites)
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()):
            benchmark.parse_args(["--concurrency", "0,4"])


class LiveSuite(unittest.TestCase):
    def test_only_the_servers_run_and_only_when_named(self):
        self.assertNotIn("live", benchmark.parse_args(["--suites", "all"]).suites)
        args = benchmark.parse_args(["--suites", "live", "--model", "claude-fable-5-2", "--live-concurrency", "4,1",
                                     "--live-reps", "2"])
        jobs = benchmark.plan(args, [{"id": "1", "utt": "x", "scenario": "a", "intent": "b"}] * 2)
        self.assertEqual({job.suite for job in jobs}, {"live"})
        self.assertEqual({job.variant.key for job in jobs}, {"mhl-serve", "langgraph-serve"})
        self.assertEqual({job.backend for job in jobs}, {"anthropic"})
        self.assertEqual(sorted(job.concurrency for job in jobs), [1, 1, 1, 1, 4, 4, 4, 4])

    def test_the_call_budget_covers_the_levels(self):
        args = benchmark.parse_args(["--suites", "live", "--live-concurrency", "1,4", "--live-reps", "1",
                                     "--live-window", "9", "--live-warmup", "1"])
        self.assertEqual(args.max_calls, round(2.5 * 11 * 5 * 2))  # 11 requests a client, 5 clients, 2 engines
        self.assertEqual(benchmark.parse_args(["--suites", "live", "--max-calls", "7"]).max_calls, 7)

    def test_provider_of_a_model(self):
        self.assertEqual(benchmark.parse_args(["--model", "claude-fable-5-2"]).provider, "anthropic")
        haiku = benchmark.parse_args([])
        self.assertEqual((haiku.provider, haiku.model_id), ("bedrock", "global.anthropic.claude-haiku-5-5"))
        direct = benchmark.parse_args(["--provider", "anthropic"])
        self.assertEqual((direct.provider, direct.model_id), ("anthropic", "claude-haiku-5-5"))
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()):
            benchmark.parse_args(["--model", "claude-fable-5-2", "--provider", "gemini"])

    def test_the_cost_ceiling_is_said_before_the_run(self):
        results = [{"usageMetadata": {"promptTokenCount": 300, "candidatesTokenCount": 10}},
                   {"usageMetadata": {"promptTokenCount": 500, "candidatesTokenCount": 20}}]
        line = benchmark.budget_line("Bedrock", results, (0.10, 0.50), 100000)
        self.assertIn("400 tokens de entrada e 15 de saída por chamada", line)
        self.assertIn("≈ US$ 4.75 no máximo", line)
        self.assertNotIn("US$", benchmark.budget_line("Bedrock", results, None, 100000))

    def test_the_price_of_a_model_can_be_given(self):
        self.assertEqual(benchmark.parse_args(["--model-price", "0.12,0.6"]).model_price, [0.12, 0.6])
        self.assertIsNone(benchmark.parse_args([]).model_price)
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()):
            benchmark.parse_args(["--model-price", "caro"])

    def test_no_credential_reaches_a_workflow(self):
        self.assertEqual(claude_api.SECRETS, ("ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"))

    def test_an_answer_is_faithful_when_it_is_the_models_own(self):
        calls = [{"task": "scenario", "status": 200, "label": "alarm"}, {"task": "intent", "status": 200, "label": "set"}]
        self.assertTrue(serve.faithful({"scenario": "alarm", "intent": "set"}, calls))
        self.assertFalse(serve.faithful({"scenario": "alarm", "intent": "query"}, calls))
        self.assertFalse(serve.faithful({"scenario": "alarm", "intent": "set"}, calls[:1]))
        self.assertFalse(serve.faithful({"scenario": "alarm", "intent": "set"}, [{**calls[0], "status": 502}, calls[1]]))


class ClaudeRequest(unittest.TestCase):
    def setUp(self):
        self.claude = claude_api.Claude("claude-fable-5-2", {"ANTHROPIC_API_KEY": "test"})

    def test_the_request_leaves_thinking_to_the_model(self):
        schema = {"type": "object", "properties": {"label": {"type": "string", "enum": ["a", "b"]}}, "required": ["label"]}
        params = self.claude.params("classifique", schema)
        self.assertEqual(params["model"], "claude-fable-5-2")
        self.assertNotIn("thinking", params)  # Fable refuses any explicit setting but adaptive
        self.assertNotIn("temperature", params)
        self.assertEqual(params["output_config"]["effort"], "low")
        self.assertIs(params["output_config"]["format"]["schema"]["additionalProperties"], False)
        self.assertNotIn("additionalProperties", schema)
        self.assertNotIn("format", self.claude.params("passo 1", None)["output_config"])

    def test_the_answer_comes_back_in_geminis_shape(self):
        from types import SimpleNamespace as N
        message = N(content=[N(type="thinking", thinking=""), N(type="text", text='{"label": "a"}')],
                    stop_reason="end_turn", model="claude-fable-5-2",
                    usage=N(input_tokens=400, output_tokens=90, cache_read_input_tokens=None))
        result = claude_api.Claude.as_gemini(message)
        self.assertEqual(gateway.answer_label(result), "a")
        self.assertEqual(result["usageMetadata"], {"promptTokenCount": 400, "candidatesTokenCount": 90,
                                                   "cachedContentTokenCount": 0, "totalTokenCount": 490})
        self.assertEqual(result["candidates"][0]["finishReason"], "STOP")

    def test_a_refusal_and_an_api_error_fail_the_call(self):
        from types import SimpleNamespace as N
        sdk = self.claude.sdk
        refused = N(parse=lambda: N(stop_reason="refusal", content=[], usage=None, model="m"), retries_taken=0)
        self.claude.client = N(messages=N(with_raw_response=N(create=lambda **_: refused)))
        with self.assertRaisesRegex(claude_api.ApiError, "refusal"):
            self.claude.generate("x", None)

        def limited(**_):
            raise sdk.APITimeoutError(request=None)
        self.claude.client = N(messages=N(with_raw_response=N(create=limited)))
        with self.assertRaisesRegex(claude_api.ApiError, "timeout"):
            self.claude.generate("x", None)


class ConcurrencyWindow(unittest.TestCase):
    def test_it_stretches_only_when_the_first_requests_are_slow(self):
        self.assertEqual(serve.window_for(30, [0.3, 0.4, 0.5]), 30)
        self.assertEqual(serve.window_for(30, [44, 45, 46]), 135)
        self.assertEqual(serve.window_for(30, []), 30)


class Engines(unittest.TestCase):
    def test_selection_follows_the_registry_and_always_has_the_reference(self):
        self.assertEqual(engines.parse_engines("langgraph"), ["mhl", "langgraph"])
        self.assertEqual(engines.parse_engines(" python , mhl"), ["mhl", "python"])
        self.assertEqual(engines.parse_engines("all"), list(engines.ENGINES))
        self.assertEqual(benchmark.parse_args([]).engines, list(engines.DEFAULT_ENGINES))
        with self.assertRaisesRegex(ValueError, "nope"):
            engines.parse_engines("mhl,nope")
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()):
            benchmark.parse_args(["--engines", "nope"])

    def test_registry_is_consistent(self):
        self.assertEqual(len(engines.VARIANTS), sum(len(e.variants) for e in engines.ENGINES.values()))
        self.assertEqual(len({e.color for e in engines.ENGINES.values()}), len(engines.ENGINES))
        for key, engine in engines.ENGINES.items():
            self.assertEqual((engine.key, engine.cold.key, engine.served.key), (key, key, f"{key}-serve"))
            self.assertTrue(all(variant.engine == key for variant in engine.variants))
            self.assertTrue((engines.WORKFLOWS / engine.source).is_file(), engine.source)

    def test_every_engine_runs_in_every_suite(self):
        args = benchmark.parse_args(["--engines", "all", "--runs", "2", "--reps", "1", "--concurrency-reps", "1",
                                     "--concurrency", "1,4", "--steps", "1,8"])
        planned = {}
        for job in benchmark.plan(args, [{"id": "1"}, {"id": "2"}]):
            planned.setdefault(job.suite, []).append(job.variant.key)
        cold = [engine.cold.key for engine in engines.ENGINES.values()]
        served = [engine.served.key for engine in engines.ENGINES.values()]
        cached = [engine.cached.key for engine in engines.ENGINES.values() if engine.cached]
        self.assertEqual(sorted(planned["overhead"]), sorted(cold * 2))
        self.assertEqual(sorted(planned["scaling"]), sorted(cold * 4))
        self.assertEqual(sorted(planned["resume"]), sorted((cold + cached) * len(benchmark.FAULTS)))
        self.assertEqual(sorted(planned["concurrency"]), sorted((cold + served) * 2))

    def test_the_call_budget_follows_the_engines(self):
        self.assertEqual(benchmark.parse_args(["--quality-cases", "10"]).max_calls, 40)
        self.assertEqual(benchmark.parse_args(["--quality-cases", "10", "--engines", "all"]).max_calls, 120)

    def test_the_aws_scripts_know_every_engine(self):
        run = (benchmark.ROOT / "aws" / "run.sh").read_text(encoding="utf-8")
        self.assertIn(f'echo "{" ".join(engines.ENGINES)}"', run)
        self.assertIn(" | ".join(key for key in engines.ENGINES if key != engines.REFERENCE), run)

    def test_crewai_has_its_own_python_and_home_and_sends_nothing(self):
        crewai, others = engines.ENGINES["crewai"], [e for e in engines.ENGINES.values() if e.key != "crewai"]
        self.assertTrue(all(engine.environment() == {} for engine in others))
        env = crewai.environment()
        self.assertEqual((env["CREWAI_DISABLE_TELEMETRY"], env["OTEL_SDK_DISABLED"], env["CREWAI_TRACING_ENABLED"]),
                         ("true", "true", "false"))
        self.assertTrue(Path(env["HOME"]).is_relative_to(engines.BUILD))
        self.assertIn(".venv-crewai", crewai.server(benchmark.argparse.Namespace(
            args=benchmark.parse_args([])), Path("."), 1)[0])
        self.assertEqual(engines.ENGINES["langgraph"].python, sys.executable)

    def test_a_build_is_identified_by_its_sources(self):
        jit, aot = engines.ENGINES["agent-framework"], engines.ENGINES["agent-framework-aot"]
        self.assertNotEqual(jit.build_dir(), aot.build_dir())
        names = {str(path.relative_to(jit.project)) for path in jit.sources()}
        self.assertLessEqual({"Classify.cs", "Chain.cs", "cold/packages.lock.json", "server/packages.aot.lock.json"},
                             names)
        self.assertFalse([name for name in names if "/obj/" in name or "/bin/" in name])


class GatewayReply(unittest.TestCase):
    def test_the_connection_close_is_announced(self):
        """.NET's HttpClient pools an HTTP/1.0 connection unless told otherwise, and then loses calls."""
        with gateway.Gateway("sim-model") as gw:
            gw.begin(gateway.Exchange("sim", 0, {"frase": ("scenario", "alarm")}))
            conn = http.client.HTTPConnection("127.0.0.1", int(gw.url.rsplit(":", 1)[1]), timeout=5)
            self.addCleanup(conn.close)
            body = {"contents": [{"role": "user", "parts": [{"text": "frase"}]}]}
            conn.request("POST", "/v1beta/models/sim-model:generateContent", json.dumps(body),
                         {"Content-Type": "application/json"})
            response = conn.getresponse()
            self.assertEqual((response.status, response.getheader("Connection")), (200, "close"))
            response.read()


class EventStream(unittest.TestCase):
    def test_the_last_event_is_the_response(self):
        body = (b'event: message\ndata: {"method": "notifications/progress"}\n\n'
                b'event: message\r\ndata: {"id": 1,\r\ndata: "result": {}}\r\n\r\n')
        self.assertEqual(json.loads(serve.event_data(body)), {"id": 1, "result": {}})
        self.assertEqual(serve.event_data(b""), b"")


class PsTime(unittest.TestCase):
    def test_macos_and_linux_formats(self):
        self.assertAlmostEqual(serve.cputime("0:01.25"), 1.25)
        self.assertAlmostEqual(serve.cputime("1:02:03.5"), 3723.5)
        self.assertAlmostEqual(serve.cputime("00:01:02"), 62)
        self.assertAlmostEqual(serve.cputime("2-00:00:01"), 172801)


class FakeMcp(http.server.BaseHTTPRequestHandler):
    """Answers like `mhl serve mcp --http`: a session on initialize, then tools/call."""
    protocol_version = "HTTP/1.1"
    seen = []
    events = False  # answer with an event stream, like the C# SDK

    def log_message(self, *_):
        return

    def do_POST(self):
        message = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        FakeMcp.seen.append((message["method"], self.headers.get("Mcp-Session-Id")))
        headers = {}
        if message["method"] == "initialize":
            result, headers = {"protocolVersion": serve.PROTOCOL}, {"Mcp-Session-Id": "s-1"}
        elif message["method"] == "notifications/initialized":
            self.send_response(202)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        elif message["params"]["arguments"].get("scenario_prompt") == "fail":
            result = {"isError": True, "content": [{"type": "text", "text": "step Domain failed"}]}
        else:
            result = {"isError": False, "content": [], "structuredContent": {"scenario": "alarm"}}
        body = json.dumps({"jsonrpc": "2.0", "id": message["id"], "result": result}).encode()
        kind = "application/json"
        if self.events:
            kind, body = "text/event-stream", b"event: message\ndata: " + body + b"\n\n"
        self.send_response(200)
        for key, value in {"Content-Type": kind, "Content-Length": str(len(body)), **headers}.items():
            self.send_header(key, value)
        self.end_headers()
        self.wfile.write(body)


class McpClient(unittest.TestCase):
    def test_session_tool_call_and_tool_error(self):
        for events in (False, True):
            with self.subTest(events=events):
                self.converse(events)

    def converse(self, events):
        FakeMcp.seen = []
        handler = type("Handler", (FakeMcp,), {"events": events})
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            client = serve.McpClient(server.server_port)
            client.initialize()
            self.assertEqual(client.classify({"scenario_prompt": "ok"}), {"scenario": "alarm"})
            with self.assertRaisesRegex(serve.RequestError, "step Domain failed"):
                client.classify({"scenario_prompt": "fail"})
            client.close()
        finally:
            server.shutdown()
            server.server_close()
        self.assertEqual(FakeMcp.seen[0], ("initialize", None))
        self.assertTrue(all(session == "s-1" for _, session in FakeMcp.seen[1:]))
