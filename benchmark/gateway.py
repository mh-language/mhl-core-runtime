"""The model gateway both workflows call in place of the Gemini API.

Every generateContent request of a run arrives here. The gateway answers it from one of two
backends and records when each request arrived and when its answer left, so the harness can
split a run's wall time into time spent waiting on the model and time spent orchestrating.

- sim: waits a fixed latency and answers the expected label ("ok" for a chain step).
  Deterministic and free, so what varies between runs is the orchestrator alone.
- gemini: sends one normalized request to the Gemini API (the same prompt, schema and
  generation config whichever workflow asked) and returns its answer. Transient errors are
  retried here, inside the model time, so they never count against an orchestrator.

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

GEMINI_API = "https://generativelanguage.googleapis.com"
API_TIMEOUT_S = 30  # one attempt
RETRY_BUDGET_S = 50  # every attempt and wait of one call
MAX_ATTEMPTS = 5
RETRYABLE = {429, 500, 502, 503, 504}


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


class Gateway:
    def __init__(self, model: str, api_key: str | None = None, max_calls: int = 0,
                 schemas: dict | None = None):
        self.model = model
        self.api_key = api_key
        self.max_calls = max_calls
        self.schemas = schemas or {}
        self.api_calls = 0
        self.budget_exhausted = False
        self.exchange: Exchange | None = None
        self.lock = Lock()
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), self._handler())
        self.server.daemon_threads = True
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
                try:
                    if exchange.backend == "sim":
                        sleep(exchange.latency_s)
                        text = json.dumps({"label": expected}) if expected else "ok"
                        result, status = sim_response(text), 200
                        call.update(label=expected, input_tokens=0, output_tokens=0,
                                    cached_input_tokens=0, retries=0)
                    else:
                        result, status = self.gemini(prompt, task, call)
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

            def gemini(self, prompt, task, call):
                with gateway.lock:
                    if gateway.max_calls and gateway.api_calls >= gateway.max_calls:
                        gateway.budget_exhausted = True
                        call["error"] = "benchmark API call budget exhausted"
                        return None, 429
                    gateway.api_calls += 1
                try:
                    result, retries = call_gemini(gateway.api_key, gateway.model, prompt,
                                                  gateway.schemas.get(task))
                except HTTPError as error:
                    call["error"] = f"Gemini HTTP {error.code}"
                    return None, 502
                except (URLError, TimeoutError, ValueError) as error:
                    call["error"] = f"Gemini {type(error).__name__}"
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


def call_gemini(api_key: str, model: str, prompt: str, schema: dict | None):
    """One normalized generateContent call: (result, retries).

    A transient error (429, 5xx, a network failure) is retried with exponential backoff, or
    after the server's Retry-After, for as long as the whole call stays within RETRY_BUDGET_S,
    below the 60 s the workflows wait for a reply.
    """
    config = {"thinkingConfig": {"thinkingLevel": "MINIMAL"}, "maxOutputTokens": 128}
    if schema:
        config.update(responseMimeType="application/json", responseJsonSchema=schema)
    payload = json.dumps({"contents": [{"role": "user", "parts": [{"text": prompt}]}],
                          "generationConfig": config}).encode()
    started = perf_counter()
    for attempt in range(MAX_ATTEMPTS):
        remaining = RETRY_BUDGET_S - (perf_counter() - started)
        request = Request(GEMINI_API + model_path(model), payload,
                          {"Content-Type": "application/json", "x-goog-api-key": api_key})
        try:
            with urlopen(request, timeout=max(1.0, min(API_TIMEOUT_S, remaining))) as response:
                return json.load(response), attempt
        except HTTPError as error:
            if error.code not in RETRYABLE:
                raise
            failure, wait = error, retry_after(error) or 2 ** attempt
        except (URLError, TimeoutError) as error:
            failure, wait = error, 2 ** attempt
        if attempt == MAX_ATTEMPTS - 1 or perf_counter() - started + wait > RETRY_BUDGET_S:
            raise failure
        sleep(wait)
    raise AssertionError("unreachable")


def retry_after(error: HTTPError) -> float | None:
    try:
        return min(float(error.headers.get("Retry-After", "")), 20.0)
    except (TypeError, ValueError):
        return None
