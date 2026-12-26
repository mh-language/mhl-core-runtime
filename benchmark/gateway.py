"""The model gateway both workflows call in place of the model's API.

Every generateContent request of a run arrives here (both workflows speak Gemini's API to it).
The gateway answers it from one of two backends and records when each request arrived and when
its answer left, so the harness can split a run's wall time into time spent waiting on the model
and time spent orchestrating.

- sim: waits a fixed latency and answers the expected label ("ok" for a chain step).
  Deterministic and free, so what varies between runs is the orchestrator alone.
- the live model (the quality suite): sends one normalized request upstream (the same prompt,
  schema and generation config whichever workflow asked) and returns its answer, from the
  Gemini API, from Claude on Amazon Bedrock (bedrock.py, the Converse API) or from Claude on the
  Anthropic API (claude_api.py). Transient errors are retried here, inside the model time, so
  they never count against an orchestrator.

POST /fault is the hook of the injected failure: it holds the failing branch until the domain
call has answered, so the failure always lands after one completed model call. For the `kill`
fault it then kills the whole workflow process tree (SIGKILL) instead of answering: a crash in
the middle of the parallel group, with Domain finished and Intent not yet called.
"""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from threading import Event, Lock, Thread
from time import perf_counter, sleep
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

import bedrock
import claude_api

GEMINI_API = "https://generativelanguage.googleapis.com"
API_TIMEOUT_S = 30  # one attempt
RETRY_BUDGET_S = 50  # every attempt and wait of one call
MAX_ATTEMPTS = 5
RETRYABLE = {408, 429, 500, 502, 503, 504}


def model_path(model: str, version: str = "v1beta") -> str:
    return f"/{version}/models/{model}:generateContent"


class Exchange:
    """One execution's view of the gateway: how to answer it, and every call it made."""

    def __init__(self, backend: str, latency_s: float, answers: dict, accept_any: bool = False):
        self.backend = backend
        self.latency_s = latency_s
        self.answers = answers  # prompt -> (task, expected label)
        self.accept_any = accept_any  # chain steps: any prompt is a "step"
        self.phase = "initial"
        self.calls = []
        self.domain_done = Event()
        self.fault = "none"
        self.kill = None  # set by the harness: kills the running workflow's process tree
        # The concurrency suite: many requests share one exchange, each with prompts of its own;
        # owners maps a prompt to the request it belongs to, recorded as the call's "req".
        self.owners = {}


class _Server(ThreadingHTTPServer):
    # Up to 2 × N model calls connect at once under the concurrency suite: a backlog of 5 (the
    # default) would drop connections and turn the retry into orchestration time.
    request_queue_size = 1024
    daemon_threads = True


class Gateway:
    """model is the name the workflows ask for (the request path); upstream answers the live
    model's calls (GeminiUpstream, BedrockUpstream or claude_api.Claude), None when only the
    simulated one runs."""

    def __init__(self, model: str, upstream=None, max_calls: int = 0, schemas: dict | None = None):
        self.model = model
        self.upstream = upstream
        self.max_calls = max_calls
        self.schemas = schemas or {}
        self.api_calls = 0
        self.budget_exhausted = False
        self.exchange: Exchange | None = None
        self.lock = Lock()
        self.server = _Server(("127.0.0.1", 0), self._handler())
        self.thread = Thread(target=self.server.serve_forever, daemon=True)

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self.server.server_port}"

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *_):
        self.server.shutdown()
        self.thread.join()
        self.server.server_close()

    def begin(self, exchange: Exchange) -> Exchange:
        self.exchange = exchange
        return exchange

    def _handler(self):
        gateway = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_):
                return

            def do_POST(self):
                arrived = perf_counter()
                path = self.path.partition("?")[0]
                exchange = gateway.exchange
                body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                if exchange is None:
                    self.send_error(503, "no benchmark run in progress")
                elif path == "/fault":
                    self.fault(exchange)
                elif path in (model_path(gateway.model), model_path(gateway.model, "v1")):
                    self.generate(exchange, body, arrived)
                else:
                    self.send_error(404)

            def fault(self, exchange):
                if not exchange.domain_done.wait(timeout=55):
                    self.send_error(504, "domain call did not finish")
                    return
                sleep(0.2)  # lets the orchestrator store the domain answer before the branch fails
                if exchange.fault == "kill" and exchange.kill:
                    exchange.kill()
                    self.close_connection = True
                    return
                self.reply({})

            def generate(self, exchange, body, arrived):
                try:
                    prompt = json.loads(body)["contents"][0]["parts"][0]["text"]
                except (IndexError, KeyError, TypeError, ValueError):
                    self.send_error(400, "expected a generateContent request")
                    return
                task, expected = exchange.answers.get(prompt, ("step", None))
                if prompt not in exchange.answers and not exchange.accept_any:
                    self.send_error(400, "unexpected prompt for the current case")
                    return
                call = {"task": task, "phase": exchange.phase, "t_start": arrived}
                owner = exchange.owners.get(prompt)
                if owner is not None:
                    call["req"] = owner
                try:
                    if exchange.backend == "sim":
                        sleep(exchange.latency_s)
                        text = json.dumps({"label": expected}) if expected else "ok"
                        result, status = sim_response(text), 200
                        call.update(label=expected, input_tokens=0, output_tokens=0,
                                    cached_input_tokens=0, retries=0)
                    else:
                        result, status = self.live(prompt, task, call)
                finally:
                    call["t_end"] = perf_counter()
                    if task == "scenario":
                        exchange.domain_done.set()
                call["status"] = status
                with gateway.lock:
                    exchange.calls.append(call)
                if status == 200:
                    self.reply(result)
                else:
                    self.send_error(status, call.get("error", "model unavailable"))

            def live(self, prompt, task, call):
                upstream = gateway.upstream
                if upstream is None:
                    call["error"] = "no live model configured"
                    return None, 503
                with gateway.lock:
                    if gateway.max_calls and gateway.api_calls >= gateway.max_calls:
                        gateway.budget_exhausted = True
                        call["error"] = "benchmark API call budget exhausted"
                        return None, 429
                    gateway.api_calls += 1
                try:
                    result, retries = upstream.generate(prompt, gateway.schemas.get(task))
                except HTTPError as error:
                    call["error"] = f"{upstream.name} HTTP {error.code}"
                    return None, 502
                except claude_api.ApiError as error:
                    call["error"] = f"{upstream.name} {error}"
                    return None, 502
                except (URLError, TimeoutError, ValueError, bedrock.CredentialError) as error:
                    call["error"] = f"{upstream.name} {type(error).__name__}"
                    return None, 502
                usage = result.get("usageMetadata", {})
                call.update(label=answer_label(result), model_version=result.get("modelVersion"),
                            input_tokens=usage.get("promptTokenCount", 0),
                            cached_input_tokens=usage.get("cachedContentTokenCount", 0),
                            output_tokens=usage.get("candidatesTokenCount", 0)
                            + usage.get("thoughtsTokenCount", 0),
                            retries=retries)
                return result, 200

            def reply(self, data):
                payload = json.dumps(data).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                # One connection per call. HTTP/1.0 closes it anyway, but .NET's client needs to be told:
                # it would pool the connection and lose a later call to the close.
                self.send_header("Connection", "close")
                self.end_headers()
                self.wfile.write(payload)

        return Handler


def sim_response(text: str) -> dict:
    return {"candidates": [{"content": {"role": "model", "parts": [{"text": text}]},
                            "finishReason": "STOP", "index": 0}],
            "usageMetadata": {"promptTokenCount": 0, "candidatesTokenCount": 0, "totalTokenCount": 0},
            "modelVersion": "sim"}


def answer_label(result: dict):
    try:
        parts = result["candidates"][0]["content"]["parts"]
        return json.loads("".join(p.get("text", "") for p in parts if not p.get("thought")))["label"]
    except (IndexError, KeyError, TypeError, ValueError):
        return None


def with_retries(make_request, budget_s: float = RETRY_BUDGET_S, attempt_s: float = API_TIMEOUT_S):
    """One upstream call: (parsed JSON answer, retries).

    make_request builds each attempt's request (Bedrock signs every attempt anew). A transient
    error (408, 429, 5xx, a network failure) is retried with exponential backoff, or after the
    server's Retry-After, for as long as the whole call stays within budget_s, by default below
    the 60 s the workflows wait for a reply.
    """
    started = perf_counter()
    for attempt in range(MAX_ATTEMPTS):
        remaining = budget_s - (perf_counter() - started)
        try:
            with urlopen(make_request(), timeout=max(1.0, min(attempt_s, remaining))) as response:
                return json.load(response), attempt
        except HTTPError as error:
            if error.code not in RETRYABLE:
                raise
            failure, wait = error, retry_after(error) or 2 ** attempt
        except (URLError, TimeoutError) as error:
            failure, wait = error, 2 ** attempt
        if attempt == MAX_ATTEMPTS - 1 or perf_counter() - started + wait > budget_s:
            raise failure
        sleep(wait)
    raise AssertionError("unreachable")


class GeminiUpstream:
    """The Gemini API: one normalized generateContent call per request."""

    name = "Gemini"

    def __init__(self, api_key: str, model: str):
        self.api_key = api_key
        self.model = model

    def generate(self, prompt: str, schema: dict | None, **limits):
        config = {"thinkingConfig": {"thinkingLevel": "MINIMAL"}, "maxOutputTokens": 128}
        if schema:
            config.update(responseMimeType="application/json", responseJsonSchema=schema)
        payload = json.dumps({"contents": [{"role": "user", "parts": [{"text": prompt}]}],
                              "generationConfig": config}).encode()
        return with_retries(lambda: Request(GEMINI_API + model_path(self.model), payload,
                                            {"Content-Type": "application/json", "x-goog-api-key": self.api_key}),
                            **limits)


class BedrockUpstream:
    """Claude on Amazon Bedrock: one Converse call per request, answered in Gemini's shape."""

    name = "Bedrock"

    def __init__(self, client: bedrock.Bedrock):
        self.client = client

    def generate(self, prompt: str, schema: dict | None, **limits):
        response, retries = with_retries(lambda: self.client.request(prompt, schema), **limits)
        return bedrock.Bedrock.as_gemini(response), retries


def retry_after(error: HTTPError) -> float | None:
    try:
        return min(float(error.headers.get("Retry-After", "")), 20.0)
    except (TypeError, ValueError):
        return None
