import asyncio
import unittest
from unittest.mock import Mock, patch

from app.services.gemini_transport import build_generation_config, generate_content, generate_content_async


class _FakeResponse:
    status_code = 200
    text = ""

    def json(self):
        return {
            "candidates": [{"finishReason": "STOP", "content": {"parts": [{"text": "ok"}]}}],
            "usageMetadata": {
                "promptTokenCount": 1,
                "candidatesTokenCount": 1,
            },
        }


class _FakeClient:
    last_json = None

    def __init__(self, **_kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, *_args):
        return None

    def post(self, _url, *, json, params):
        type(self).last_json = json
        return _FakeResponse()


class _FakeAsyncClient:
    last_json = None

    def __init__(self, **_kwargs):
        pass

    async def __aenter__(self):
        return self

    async def __aexit__(self, *_args):
        return None

    async def post(self, _url, *, json, params):
        type(self).last_json = json
        return _FakeResponse()


def _normalize(model):
    return model.removeprefix("models/")


class GeminiTransportSamplingTests(unittest.TestCase):
    def test_latest_gemini_models_use_supported_generation_config(self):
        for model, expected_max_tokens in (
            ("gemini-helium", 65536),
            ("models/gemini-helium-high", 65536),
            ("gemini-4-neon", 65536),
            ("models/gemini-4-neon-xhigh", 65536),
            ("gemini-4-carbon", 32768),
        ):
            with self.subTest(model=model):
                config = build_generation_config(
                    model,
                    max_output_tokens=1200,
                    response_mime_type="application/json",
                    temperature=0.2,
                    top_p=0.8,
                )
                self.assertEqual(config["maxOutputTokens"], expected_max_tokens)
                self.assertEqual(config["responseMimeType"], "application/json")
                self.assertNotIn("temperature", config)
                self.assertNotIn("topP", config)

    @patch("app.services.gemini_transport.httpx.Client", _FakeClient)
    def test_new_models_omit_sampling_parameters_sync(self):
        for model in (
            "gemini-helium",
            "gemini-4-neon",
            "models/gemini-4-neon-high",
            "gemini-4-carbon",
            "gemini-3.8-flash",
            "gemini-3.7-flash",
            "models/gemini-3.7-flash",
            "gemini-3.6-flash",
            "gemini-3.5-flash-lite",
            "models/gemini-3.6-flash-20260721",
        ):
            with self.subTest(model=model):
                generate_content(
                    "prompt",
                    model,
                    "key",
                    normalize_model_name=_normalize,
                    logger=Mock(),
                    temperature=0.7,
                    top_p=0.8,
                    response_schema={"type": "OBJECT", "properties": {"summary": {"type": "STRING"}}},
                )
                config = _FakeClient.last_json["generationConfig"]
                self.assertNotIn("temperature", config)
                self.assertNotIn("topP", config)
                expected_max_tokens = 32768 if "carbon" in model else 65536 if "helium" in model or "neon" in model else 1024
                self.assertEqual(config["maxOutputTokens"], expected_max_tokens)
                self.assertEqual(config["responseMimeType"], "application/json")
                self.assertEqual(config["responseSchema"]["properties"]["summary"]["type"], "STRING")

    @patch("app.services.gemini_transport.httpx.Client", _FakeClient)
    @patch("app.services.gemini_transport.get_or_create_cached_content")
    def test_latest_models_bypass_explicit_context_cache_sync(self, cache):
        for model in ("gemini-helium", "gemini-4-neon"):
            with self.subTest(model=model):
                generate_content(
                    "prompt",
                    model,
                    "key",
                    normalize_model_name=_normalize,
                    logger=Mock(),
                    system_instruction="system",
                    context_cache_key="cache-key",
                )
                body = _FakeClient.last_json
                self.assertIn("systemInstruction", body)
                self.assertNotIn("cachedContent", body)
        cache.assert_not_called()

    @patch("app.services.gemini_transport.httpx.Client", _FakeClient)
    def test_legacy_model_keeps_sampling_parameters_sync(self):
        generate_content(
            "prompt",
            "gemini-2.5-flash",
            "key",
            normalize_model_name=_normalize,
            logger=Mock(),
            temperature=0.7,
            top_p=0.8,
        )
        config = _FakeClient.last_json["generationConfig"]
        self.assertEqual(config["temperature"], 0.7)
        self.assertEqual(config["topP"], 0.8)

    @patch("app.services.gemini_transport.httpx.AsyncClient", _FakeAsyncClient)
    def test_new_models_omit_sampling_parameters_async(self):
        for model in (
            "gemini-helium",
            "gemini-4-neon",
            "models/gemini-4-neon-medium",
            "gemini-4-carbon",
            "gemini-3.8-flash",
            "gemini-3.7-flash",
            "models/gemini-3.7-flash",
            "gemini-3.6-flash",
            "gemini-3.5-flash-lite",
            "models/gemini-3.5-flash-lite-20260721",
        ):
            with self.subTest(model=model):
                asyncio.run(
                    generate_content_async(
                        "prompt",
                        model,
                        "key",
                        normalize_model_name=_normalize,
                        logger=Mock(),
                        temperature=0.7,
                        top_p=0.8,
                        response_schema={"type": "OBJECT", "properties": {"summary": {"type": "STRING"}}},
                    )
                )
                config = _FakeAsyncClient.last_json["generationConfig"]
                self.assertNotIn("temperature", config)
                self.assertNotIn("topP", config)
                expected_max_tokens = 32768 if "carbon" in model else 65536 if "helium" in model or "neon" in model else 1024
                self.assertEqual(config["maxOutputTokens"], expected_max_tokens)
                self.assertEqual(config["responseMimeType"], "application/json")
                self.assertEqual(config["responseSchema"]["properties"]["summary"]["type"], "STRING")

    @patch("app.services.gemini_transport.httpx.AsyncClient", _FakeAsyncClient)
    @patch("app.services.gemini_transport.get_or_create_cached_content_async")
    def test_latest_models_bypass_explicit_context_cache_async(self, cache):
        for model in ("gemini-helium", "gemini-4-neon"):
            with self.subTest(model=model):
                asyncio.run(
                    generate_content_async(
                        "prompt",
                        model,
                        "key",
                        normalize_model_name=_normalize,
                        logger=Mock(),
                        system_instruction="system",
                        context_cache_key="cache-key",
                    )
                )
                body = _FakeAsyncClient.last_json
                self.assertIn("systemInstruction", body)
                self.assertNotIn("cachedContent", body)
        cache.assert_not_called()


if __name__ == "__main__":
    unittest.main()
