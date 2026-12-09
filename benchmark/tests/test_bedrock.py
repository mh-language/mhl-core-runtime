"""bedrock.py and the gateway's live path, without the network."""
from datetime import datetime, timedelta, timezone
import json
from pathlib import Path
import sys
import unittest
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

import bedrock  # noqa: E402
import gateway  # noqa: E402

VANILLA = bedrock.Credentials("AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY")


class Signing(unittest.TestCase):
    def test_aws_sigv4_suite_get_vanilla(self):
        # The "get-vanilla" case of AWS's Signature Version 4 test suite.
        when = datetime(2015, 8, 30, 12, 36, tzinfo=timezone.utc)
        headers = bedrock.sign("GET", "example.amazonaws.com", "/", {}, b"", "us-east-1", "service", VANILLA, when)
        self.assertEqual(headers["authorization"],
                         "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, "
                         "SignedHeaders=host;x-amz-date, "
                         "Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31")
        self.assertEqual(headers["x-amz-date"], "20150830T123600Z")

    def test_session_token_is_signed(self):
        creds = bedrock.Credentials("AKID", "secret", token="session")
        headers = bedrock.sign("POST", "h", "/model/x/converse", {"content-type": "application/json"}, b"{}",
                               "sa-east-1", "bedrock", creds, datetime(2026, 12, 9, tzinfo=timezone.utc))
        self.assertEqual(headers["x-amz-security-token"], "session")
        self.assertIn("SignedHeaders=content-type;host;x-amz-date;x-amz-security-token,", headers["authorization"])
        self.assertIn("/20261209/sa-east-1/bedrock/aws4_request", headers["authorization"])

    def test_request_targets_the_regional_converse_endpoint(self):
        provider = bedrock.CredentialProvider({"AWS_ACCESS_KEY_ID": "AKID", "AWS_SECRET_ACCESS_KEY": "s"})
        client = bedrock.Bedrock("global.anthropic.claude-haiku-5-5", "sa-east-1", provider)
        request = client.request("frase", {"type": "object", "properties": {}})
        self.assertEqual(request.full_url, "https://bedrock-runtime.sa-east-1.amazonaws.com/model/"
                                           "global.anthropic.claude-haiku-5-5/converse")
        self.assertTrue(request.get_header("Authorization").startswith("AWS4-HMAC-SHA256 Credential=AKID/"))
        bearer = bedrock.Bedrock("m", "us-east-1", bedrock.CredentialProvider({"AWS_BEARER_TOKEN_BEDROCK": "k"}))
        self.assertEqual(bearer.request("p", None).get_header("Authorization"), "Bearer k")


class Translation(unittest.TestCase):
    def test_body_closes_the_schema_and_turns_thinking_off(self):
        schema = {"type": "object", "properties": {"label": {"type": "string", "enum": ["a", "b"]}},
                  "required": ["label"]}
        body = bedrock.Bedrock.body("p", schema)
        self.assertEqual(body["additionalModelRequestFields"], {"thinking": {"type": "disabled"}})
        self.assertEqual(body["inferenceConfig"], {"maxTokens": 128})
        sent = json.loads(body["outputConfig"]["textFormat"]["structure"]["jsonSchema"]["schema"])
        self.assertIs(sent["additionalProperties"], False)
        self.assertNotIn("additionalProperties", schema)  # the gateway's copy is left alone
        self.assertNotIn("outputConfig", bedrock.Bedrock.body("p", None))

    def test_nested_objects_are_closed_too(self):
        closed = bedrock.closed({"type": "object", "properties": {
            "inner": {"type": "object", "properties": {}}, "items": {"type": "array", "items": {"type": "object"}}}})
        self.assertIs(closed["properties"]["inner"]["additionalProperties"], False)
        self.assertIs(closed["properties"]["items"]["items"]["additionalProperties"], False)

    def test_answer_comes_back_in_generate_content_shape(self):
        converse = {"output": {"message": {"role": "assistant", "content": [{"text": '{"label": "alarm"}'}]}},
                    "stopReason": "end_turn", "usage": {"inputTokens": 310, "outputTokens": 9, "totalTokens": 319}}
        result = bedrock.Bedrock.as_gemini(converse)
        self.assertEqual(gateway.answer_label(result), "alarm")
        self.assertEqual(result["usageMetadata"]["promptTokenCount"], 310)
        self.assertEqual(result["usageMetadata"]["candidatesTokenCount"], 9)
        self.assertEqual(result["candidates"][0]["finishReason"], "STOP")
        self.assertEqual(bedrock.Bedrock.as_gemini({**converse, "stopReason": "max_tokens"})
                         ["candidates"][0]["finishReason"], "MAX_TOKENS")


class Credentials(unittest.TestCase):
    def test_order_api_key_then_environment_then_instance_then_cli(self):
        self.assertEqual(bedrock.CredentialProvider({"AWS_BEARER_TOKEN_BEDROCK": "k", "AWS_ACCESS_KEY_ID": "a",
                                                     "AWS_SECRET_ACCESS_KEY": "s"}).get().source, "api-key")
        self.assertEqual(bedrock.CredentialProvider({"AWS_ACCESS_KEY_ID": "a", "AWS_SECRET_ACCESS_KEY": "s"})
                         .get().source, "environment")
        role = bedrock.Credentials("a", "s", "t", source="instance-role")
        with mock.patch.object(bedrock, "imds_credentials", return_value=role), \
                mock.patch.object(bedrock, "cli_credentials") as cli:
            self.assertEqual(bedrock.CredentialProvider({}).get().source, "instance-role")
            cli.assert_not_called()
        with mock.patch.object(bedrock, "imds_credentials", return_value=None), \
                mock.patch.object(bedrock, "cli_credentials", return_value=None):
            with self.assertRaises(bedrock.CredentialError):
                bedrock.CredentialProvider({}).get()

    def test_temporary_credentials_are_fetched_again_before_they_expire(self):
        soon = bedrock.Credentials("a", "s", "t", expires=bedrock.now() + timedelta(minutes=2), source="aws-cli")
        later = bedrock.Credentials("b", "s", "t", expires=bedrock.now() + timedelta(hours=1), source="aws-cli")
        with mock.patch.object(bedrock, "imds_credentials", return_value=None), \
                mock.patch.object(bedrock, "cli_credentials", side_effect=[soon, later]) as cli:
            provider = bedrock.CredentialProvider({})
            self.assertEqual(provider.get().access_key, "a")
            self.assertEqual(provider.get().access_key, "b")  # 2 min left: under the 5 min margin
            self.assertEqual(provider.get().access_key, "b")
            self.assertEqual(cli.call_count, 2)


class LivePath(unittest.TestCase):
    def test_gateway_records_the_upstream_answer_and_its_failures(self):
        class Upstream:
            name = "Bedrock"

            def __init__(self):
                self.fail = False

            def generate(self, prompt, schema):
                if self.fail:
                    raise TimeoutError()
                return bedrock.Bedrock.as_gemini({"output": {"message": {"content": [{"text": '{"label":"x"}'}]}},
                                                  "stopReason": "end_turn",
                                                  "usage": {"inputTokens": 5, "outputTokens": 2}}), 1

        upstream = Upstream()
        with gateway.Gateway("claude-haiku-5-5", upstream, schemas={"scenario": {}}) as gw:
            exchange = gw.begin(gateway.Exchange("bedrock", 0, {"frase": ("scenario", "x")}))
            from urllib.request import Request, urlopen
            body = json.dumps({"contents": [{"parts": [{"text": "frase"}]}]}).encode()
            url = gw.url + gateway.model_path("claude-haiku-5-5")
            with urlopen(Request(url, body, {"Content-Type": "application/json"})) as response:
                self.assertEqual(gateway.answer_label(json.load(response)), "x")
            upstream.fail = True
            with self.assertRaises(OSError):
                urlopen(Request(url, body, {"Content-Type": "application/json"}))
        ok, failed = exchange.calls
        self.assertEqual((ok["label"], ok["input_tokens"], ok["output_tokens"], ok["retries"]), ("x", 5, 2, 1))
        self.assertEqual((failed["status"], failed["error"]), (502, "Bedrock TimeoutError"))


if __name__ == "__main__":
    unittest.main()
