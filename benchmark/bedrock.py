"""Amazon Bedrock for the gateway: the Converse API with the standard library alone.

The quality suite's live model can be Claude on Bedrock. The workflows keep calling the gateway
with Gemini's generateContent; the gateway sends each normalized request as one Converse call,
signed with AWS Signature Version 4 (the harness has no AWS SDK), and hands the answer back in
Gemini's shape.

Credentials, in order: a Bedrock API key (AWS_BEARER_TOKEN_BEDROCK), the AWS_ACCESS_KEY_ID /
AWS_SECRET_ACCESS_KEY / AWS_SESSION_TOKEN variables, the EC2 instance role (IMDSv2) or, on a
workstation, `aws configure export-credentials` (AWS CLI v2: profiles and SSO). Temporary
credentials are fetched again five minutes before they expire.
"""
import copy
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
import hashlib
import hmac
import json
from pathlib import Path
import subprocess
from threading import Lock
from urllib.parse import quote
from urllib.request import Request, urlopen

SERVICE = "bedrock"  # the signing name of bedrock-runtime
SECRETS = ("AWS_BEARER_TOKEN_BEDROCK", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN")
IMDS = "http://169.254.169.254"
REFRESH_BEFORE = timedelta(minutes=5)
MAX_TOKENS = 128  # the same ceiling the Gemini backend sets
STOP = {"end_turn": "STOP", "stop_sequence": "STOP", "max_tokens": "MAX_TOKENS"}
# USD per million tokens (input, output) for the report's cost line: the model's list price, which
# Bedrock's own may not match in every region (--model-price says otherwise).
PRICES = {"global.anthropic.claude-haiku-5-5": (0.10, 0.50), "global.anthropic.claude-haiku-4-5-20251001-v1:0": (1.00, 5.00)}


class CredentialError(RuntimeError):
    pass


@dataclass(frozen=True)
class Credentials:
    access_key: str = ""
    secret_key: str = ""
    token: str | None = None
    expires: datetime | None = None
    bearer: str | None = None
    source: str = ""


def now() -> datetime:
    return datetime.now(timezone.utc)


def parse_time(text: str | None) -> datetime | None:
    if not text:
        return None
    return datetime.fromisoformat(text.replace("Z", "+00:00"))


def on_ec2() -> bool:
    try:
        return Path("/sys/class/dmi/id/sys_vendor").read_text().strip() == "Amazon EC2"
    except OSError:
        return False


def imds_get(path: str, timeout: float = 2.0) -> str:
    token = urlopen(Request(IMDS + "/latest/api/token", method="PUT",
                            headers={"X-aws-ec2-metadata-token-ttl-seconds": "300"}), timeout=timeout).read()
    request = Request(IMDS + path, headers={"X-aws-ec2-metadata-token": token.decode()})
    return urlopen(request, timeout=timeout).read().decode()


def imds_credentials() -> Credentials | None:
    if not on_ec2():
        return None
    try:
        role = imds_get("/latest/meta-data/iam/security-credentials/").split()[0]
        data = json.loads(imds_get(f"/latest/meta-data/iam/security-credentials/{role}"))
        return Credentials(data["AccessKeyId"], data["SecretAccessKey"], data.get("Token"),
                           parse_time(data.get("Expiration")), source="instance-role")
    except (OSError, ValueError, KeyError, IndexError):
        return None


def cli_credentials() -> Credentials | None:
    try:
        out = subprocess.run(["aws", "configure", "export-credentials", "--format", "process"],
                             capture_output=True, text=True, timeout=60, check=True).stdout
        data = json.loads(out)
        return Credentials(data["AccessKeyId"], data["SecretAccessKey"], data.get("SessionToken"),
                           parse_time(data.get("Expiration")), source="aws-cli")
    except (OSError, subprocess.SubprocessError, ValueError, KeyError):
        return None


def default_region(environ) -> str:
    """AWS_REGION, AWS_DEFAULT_REGION, the instance's region, the AWS CLI's, else us-east-1."""
    region = environ.get("AWS_REGION") or environ.get("AWS_DEFAULT_REGION")
    if region:
        return region
    if on_ec2():
        try:
            return imds_get("/latest/meta-data/placement/region").strip()
        except OSError:
            pass
    try:
        region = subprocess.run(["aws", "configure", "get", "region"], capture_output=True, text=True,
                                timeout=20).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        region = ""
    return region or "us-east-1"


class CredentialProvider:
    """The first credentials that resolve, kept until five minutes before they expire."""

    def __init__(self, secrets: dict):
        # The harness pops the secret variables out of os.environ and hands them here, so no
        # child process (the workflows included) ever sees them.
        self.bearer = secrets.get("AWS_BEARER_TOKEN_BEDROCK")
        self.static = (secrets.get("AWS_ACCESS_KEY_ID"), secrets.get("AWS_SECRET_ACCESS_KEY"),
                       secrets.get("AWS_SESSION_TOKEN"))
        self.lock = Lock()
        self.current: Credentials | None = None

    def get(self) -> Credentials:
        with self.lock:
            current = self.current
            if current and (current.expires is None or current.expires - now() > REFRESH_BEFORE):
                return current
            self.current = self.resolve()
            return self.current

    def resolve(self) -> Credentials:
        if self.bearer:
            return Credentials(bearer=self.bearer, source="api-key")
        key, secret, token = self.static
        if key and secret:
            return Credentials(key, secret, token, source="environment")
        found = imds_credentials() or cli_credentials()
        if found:
            return found
        raise CredentialError("sem credenciais da AWS: use a role da instância, AWS_ACCESS_KEY_ID/"
                              "AWS_SECRET_ACCESS_KEY, AWS_BEARER_TOKEN_BEDROCK ou um perfil do AWS CLI "
                              "(aws sso login)")


def sign(method: str, host: str, path: str, headers: dict, body: bytes, region: str, service: str,
         creds: Credentials, when: datetime) -> dict:
    """AWS Signature Version 4, without a query string: the headers to send, Authorization included.

    path is the request's path as sent (each segment already URI-encoded once); the canonical
    request encodes it again, as every service but S3 expects.
    """
    stamp = when.strftime("%Y%m%dT%H%M%SZ")
    signed = {"host": host, "x-amz-date": stamp, **{k.lower(): v for k, v in headers.items()}}
    if creds.token:
        signed["x-amz-security-token"] = creds.token
    names = sorted(signed)
    canonical = "\n".join([method, quote(path, safe="/-_.~"), "",
                           "".join(f"{name}:{' '.join(str(signed[name]).split())}\n" for name in names),
                           ";".join(names), hashlib.sha256(body).hexdigest()])
    scope = f"{stamp[:8]}/{region}/{service}/aws4_request"
    to_sign = "\n".join(["AWS4-HMAC-SHA256", stamp, scope, hashlib.sha256(canonical.encode()).hexdigest()])
    key = ("AWS4" + creds.secret_key).encode()
    for part in (stamp[:8], region, service, "aws4_request"):
        key = hmac.new(key, part.encode(), hashlib.sha256).digest()
    signature = hmac.new(key, to_sign.encode(), hashlib.sha256).hexdigest()
    signed["authorization"] = (f"AWS4-HMAC-SHA256 Credential={creds.access_key}/{scope}, "
                               f"SignedHeaders={';'.join(names)}, Signature={signature}")
    return signed


def closed(schema: dict) -> dict:
    """The schema with additionalProperties: false on every object, which Bedrock's structured
    output requires."""
    schema = copy.deepcopy(schema)

    def walk(node):
        if isinstance(node, dict):
            if node.get("type") == "object":
                node.setdefault("additionalProperties", False)
            for value in node.values():
                walk(value)
        elif isinstance(node, list):
            for value in node:
                walk(value)

    walk(schema)
    return schema


class Bedrock:
    """Converse requests for one model through one region's endpoint."""

    def __init__(self, model_id: str, region: str, credentials: CredentialProvider):
        self.model_id = model_id
        self.region = region
        self.credentials = credentials
        self.host = f"bedrock-runtime.{region}.amazonaws.com"
        self.path = f"/model/{quote(model_id, safe='')}/converse"

    @staticmethod
    def body(prompt: str, schema: dict | None) -> dict:
        """The normalized request: the prompt alone, a 128-token ceiling, thinking off (Claude
        Haiku 5.5 thinks by default, billed as output) and, with a schema, structured output."""
        body = {"messages": [{"role": "user", "content": [{"text": prompt}]}],
                "inferenceConfig": {"maxTokens": MAX_TOKENS},
                "additionalModelRequestFields": {"thinking": {"type": "disabled"}}}
        if schema:
            body["outputConfig"] = {"textFormat": {"type": "json_schema", "structure": {"jsonSchema": {
                "schema": json.dumps(closed(schema)), "name": "classification",
                "description": "The chosen label."}}}}
        return body

    def request(self, prompt: str, schema: dict | None) -> Request:
        """A freshly signed request: each attempt of a retried call gets its own date."""
        payload = json.dumps(self.body(prompt, schema)).encode()
        headers = {"content-type": "application/json", "accept": "application/json"}
        creds = self.credentials.get()
        if creds.bearer:
            headers["authorization"] = f"Bearer {creds.bearer}"
        else:
            headers = sign("POST", self.host, self.path, headers, payload, self.region, SERVICE, creds, now())
            headers.pop("host")  # urllib sends it
        return Request(f"https://{self.host}{self.path}", payload, headers, method="POST")

    @staticmethod
    def as_gemini(response: dict) -> dict:
        """A Converse response in generateContent's shape, which is what the workflows parse."""
        blocks = response.get("output", {}).get("message", {}).get("content", [])
        text = "".join(block["text"] for block in blocks if "text" in block)
        usage = response.get("usage", {})
        return {"candidates": [{"content": {"role": "model", "parts": [{"text": text}]},
                                "finishReason": STOP.get(response.get("stopReason"), "OTHER"), "index": 0}],
                "usageMetadata": {"promptTokenCount": usage.get("inputTokens", 0),
                                  "candidatesTokenCount": usage.get("outputTokens", 0),
                                  "cachedContentTokenCount": usage.get("cacheReadInputTokens", 0),
                                  "totalTokenCount": usage.get("totalTokens", 0)}}
