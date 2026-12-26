"""Claude through the Anthropic API for the gateway: the live model of the `live` suite.

The workflows keep calling the gateway with Gemini's generateContent. The gateway sends each
normalized request as one Messages call through the official SDK and hands the answer back in
Gemini's shape, as bedrock.py does for the Converse API.

Credentials, in order: ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN (the harness takes both out of the
environment and hands them here, so no workflow sees them), else what the SDK resolves by itself,
which includes the profile of `ant auth login`.

The request is the same for every Claude 5 model: the prompt alone, structured output with the
task's schema, and effort `low`. Thinking is left to the model: Claude Fable 5.2 and Opus 5.6
refuse to turn it off, so the ceiling of MAX_TOKENS leaves room for it (thinking is billed as
output and counts against the ceiling). No fallback model is asked for: a call another model
answered would not be a measurement of this one, so a refusal is recorded as a failed call.
"""
from bedrock import closed

SECRETS = ("ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN")
MAX_TOKENS = 1024
EFFORT = "low"
ATTEMPT_TIMEOUT_S = 30  # one attempt; the workflows wait 60 s for a reply
MAX_RETRIES = 2  # the SDK's own: 408, 409, 429 and 5xx, after the server's retry-after
STOP = {"end_turn": "STOP", "stop_sequence": "STOP", "max_tokens": "MAX_TOKENS"}
# USD per million tokens (input, output), first-party API, as of 2026-12-10: for the report's cost
# line. The manifest keeps the pair the run used.
PRICES = {"claude-fable-5-2": (8.00, 40.00), "claude-opus-5-6": (4.00, 20.00),
          "claude-sonnet-5-6": (2.00, 10.00), "claude-haiku-5-5": (0.10, 0.50)}


class ApiError(Exception):
    """A call the API did not answer, worded for the call's record ("HTTP 429", "timeout")."""


class Claude:
    """Messages requests for one model. One client for every gateway thread: the SDK's connection
    pool is shared between them."""

    name = "Anthropic"

    def __init__(self, model: str, secrets: dict):
        import anthropic  # only a run with this live model needs the package

        self.sdk = anthropic
        self.model = model
        options = {"timeout": ATTEMPT_TIMEOUT_S, "max_retries": MAX_RETRIES}
        if secrets.get("ANTHROPIC_API_KEY"):
            self.client, self.source = anthropic.Anthropic(api_key=secrets["ANTHROPIC_API_KEY"], **options), "api-key"
        elif secrets.get("ANTHROPIC_AUTH_TOKEN"):
            self.client, self.source = anthropic.Anthropic(auth_token=secrets["ANTHROPIC_AUTH_TOKEN"], **options), "auth-token"
        else:
            try:
                self.client, self.source = anthropic.Anthropic(**options), "profile"
            except anthropic.AnthropicError as error:
                raise ApiError(str(error)) from None

    def params(self, prompt: str, schema: dict | None) -> dict:
        """The normalized request."""
        output = {"effort": EFFORT}
        if schema:
            output["format"] = {"type": "json_schema", "schema": closed(schema)}
        return {"model": self.model, "max_tokens": MAX_TOKENS, "output_config": output,
                "messages": [{"role": "user", "content": prompt}]}

    def generate(self, prompt: str, schema: dict | None, attempt_s: float | None = None, **_):
        """One call: (the answer in generateContent's shape, the retries it took)."""
        sdk = self.sdk
        client = self.client.with_options(timeout=attempt_s) if attempt_s else self.client
        try:
            raw = client.messages.with_raw_response.create(**self.params(prompt, schema))
            message = raw.parse()
        except sdk.RateLimitError:
            raise ApiError("HTTP 429") from None
        except sdk.APIStatusError as error:
            raise ApiError(f"HTTP {error.status_code}: {str(error.message)[:200]}") from None
        except sdk.APITimeoutError:
            raise ApiError("timeout") from None
        except sdk.APIConnectionError as error:
            raise ApiError(f"network ({type(error.__cause__ or error).__name__})") from None
        except sdk.AnthropicError as error:  # no credentials, an expired sign-in
            raise ApiError(str(error)[:200]) from None
        if message.stop_reason == "refusal":
            raise ApiError("refusal")
        return self.as_gemini(message), raw.retries_taken

    @staticmethod
    def as_gemini(message) -> dict:
        """A Messages response in generateContent's shape, which is what the workflows parse. The
        output count includes the thinking tokens, as the API bills them."""
        text = "".join(block.text for block in message.content if block.type == "text")
        usage = message.usage
        return {"candidates": [{"content": {"role": "model", "parts": [{"text": text}]},
                                "finishReason": STOP.get(message.stop_reason, "OTHER"), "index": 0}],
                "usageMetadata": {"promptTokenCount": usage.input_tokens or 0,
                                  "candidatesTokenCount": usage.output_tokens or 0,
                                  "cachedContentTokenCount": usage.cache_read_input_tokens or 0,
                                  "totalTokenCount": (usage.input_tokens or 0) + (usage.output_tokens or 0)},
                "modelVersion": message.model}
