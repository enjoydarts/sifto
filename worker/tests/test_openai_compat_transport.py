import unittest
import threading
import time
import os
from unittest.mock import patch

import httpx

from app.services.openai_compat_transport import (
    ProviderConcurrencyBusy,
    _acquire_redis_provider_lease,
    _is_non_retryable_quota_response,
    _provider_user_concurrency_wait_sec,
    _provider_user_max_concurrency,
    provider_request_context,
    run_chat_json,
    run_chat_json_async,
    usage_from_chat_response,
)


class _FakeClient:
    last_json = None

    def __init__(self, *args, **kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def post(self, url, headers=None, json=None):
        _FakeClient.last_json = json
        return httpx.Response(
            200,
            json={
                "choices": [{"message": {"content": '{"answer":"ok"}'}}],
                "usage": {"prompt_tokens": 1, "completion_tokens": 1},
            },
        )


class _FakeAsyncClient:
    last_json = None

    def __init__(self, *args, **kwargs):
        pass

    async def __aenter__(self):
        return self

    async def __aexit__(self, exc_type, exc, tb):
        return False

    async def post(self, url, headers=None, json=None):
        _FakeAsyncClient.last_json = json
        return httpx.Response(
            200,
            json={"choices": [{"message": {"content": '{"answer":"ok"}'}}], "usage": {"prompt_tokens": 1, "completion_tokens": 1}},
        )


class _EmptyChoicesClient:
    def __init__(self, *args, **kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def post(self, url, headers=None, json=None):
        return httpx.Response(
            200,
            json={
                "choices": [],
                "error": {"message": "upstream overloaded"},
                "provider": "openrouter",
            },
        )


class _ResolvedModelClient:
    def __init__(self, *args, **kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def post(self, url, headers=None, json=None):
        return httpx.Response(
            200,
            json={
                "model": "openai/gpt-oss-120b",
                "choices": [{"message": {"content": '{"answer":"ok"}'}}],
                "usage": {"prompt_tokens": 1, "completion_tokens": 1},
            },
        )


class _ResolvedModelWithCostClient:
    def __init__(self, *args, **kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def post(self, url, headers=None, json=None):
        return httpx.Response(
            200,
            json={
                "id": "gen-123",
                "model": "anthropic/claude-4.6-opus-20260205",
                "choices": [{"message": {"content": '{"answer":"ok"}'}}],
                "usage": {
                    "prompt_tokens": 12,
                    "completion_tokens": 34,
                    "cost": 0.1234,
                },
            },
        )


class _EmptyContentClient:
    def __init__(self, *args, **kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def post(self, url, headers=None, json=None):
        return httpx.Response(
            200,
            json={
                "choices": [
                    {
                        "finish_reason": "stop",
                        "message": {
                            "content": "",
                            "tool_calls": [{"type": "function", "function": {"name": "emit_json"}}],
                            "refusal": "",
                            "reasoning": {"tokens": 12},
                        },
                    }
                ],
                "provider": "openrouter",
                "usage": {"prompt_tokens": 1, "completion_tokens": 0},
            },
        )


class _RetryThenSuccessClient:
    call_count = 0

    def __init__(self, *args, **kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def post(self, url, headers=None, json=None):
        _RetryThenSuccessClient.call_count += 1
        if _RetryThenSuccessClient.call_count == 1:
            return httpx.Response(
                429,
                json={
                    "error": {"message": "Rate limit reached"},
                },
            )
        return httpx.Response(
            200,
            json={
                "model": "openai/gpt-oss-120b",
                "choices": [{"message": {"content": '{"answer":"ok"}'}}],
                "usage": {"prompt_tokens": 1, "completion_tokens": 1},
            },
        )


class _QuotaExhaustedClient:
    call_count = 0

    def __init__(self, *args, **kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def post(self, url, headers=None, json=None):
        _QuotaExhaustedClient.call_count += 1
        return httpx.Response(
            429,
            json={"error": {"message": "quota exhausted"}},
        )


class _EmptyLengthThenSuccessClient:
    call_count = 0

    def __init__(self, *args, **kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def post(self, url, headers=None, json=None):
        _EmptyLengthThenSuccessClient.call_count += 1
        if _EmptyLengthThenSuccessClient.call_count == 1:
            return httpx.Response(
                200,
                json={
                    "provider": "DeepInfra",
                    "choices": [
                        {
                            "finish_reason": "length",
                            "message": {
                                "content": None,
                                "refusal": "",
                                "reasoning": {"tokens": 123},
                            },
                        }
                    ],
                    "usage": {"prompt_tokens": 11, "completion_tokens": 6400},
                },
            )
        return httpx.Response(
            200,
            json={
                "model": "moonshotai/kimi-k2.5",
                "provider": "DeepInfra",
                "choices": [{"finish_reason": "stop", "message": {"content": '{"answer":"ok"}'}}],
                "usage": {"prompt_tokens": 12, "completion_tokens": 34},
            },
        )


class _ListLogger:
    def __init__(self):
        self.messages = []

    def warning(self, msg, *args):
        if args:
            msg = msg % args
        self.messages.append(msg)


class _ConcurrentTrackingClient:
    active_count = 0
    max_active_count = 0
    lock = threading.Lock()

    def __init__(self, *args, **kwargs):
        pass

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def post(self, url, headers=None, json=None):
        with _ConcurrentTrackingClient.lock:
            _ConcurrentTrackingClient.active_count += 1
            if _ConcurrentTrackingClient.active_count > _ConcurrentTrackingClient.max_active_count:
                _ConcurrentTrackingClient.max_active_count = _ConcurrentTrackingClient.active_count
        time.sleep(0.05)
        with _ConcurrentTrackingClient.lock:
            _ConcurrentTrackingClient.active_count -= 1
        return httpx.Response(
            200,
            json={
                "choices": [{"message": {"content": '{"answer":"ok"}'}}],
                "usage": {"prompt_tokens": 1, "completion_tokens": 1},
            },
        )


class _BusyRedisLeaseClient:
    def eval(self, script, numkeys, *args):
        return 0


class RunChatJsonTests(unittest.TestCase):
    def test_featherless_user_concurrency_defaults_to_one(self):
        previous = os.environ.get("FEATHERLESS_USER_MAX_CONCURRENCY")
        os.environ.pop("FEATHERLESS_USER_MAX_CONCURRENCY", None)
        try:
            self.assertEqual(_provider_user_max_concurrency("featherless"), 1)
        finally:
            if previous is not None:
                os.environ["FEATHERLESS_USER_MAX_CONCURRENCY"] = previous

    def test_featherless_user_concurrency_wait_defaults_to_five_seconds(self):
        previous = os.environ.get("FEATHERLESS_USER_CONCURRENCY_WAIT_SEC")
        os.environ.pop("FEATHERLESS_USER_CONCURRENCY_WAIT_SEC", None)
        try:
            self.assertEqual(_provider_user_concurrency_wait_sec(), 5)
        finally:
            if previous is not None:
                os.environ["FEATHERLESS_USER_CONCURRENCY_WAIT_SEC"] = previous

    def test_featherless_redis_wait_timeout_raises_provider_busy(self):
        previous = {
            "FEATHERLESS_USER_CONCURRENCY_WAIT_SEC": os.environ.get("FEATHERLESS_USER_CONCURRENCY_WAIT_SEC"),
            "FEATHERLESS_USER_CONCURRENCY_POLL_SEC": os.environ.get("FEATHERLESS_USER_CONCURRENCY_POLL_SEC"),
        }
        os.environ["FEATHERLESS_USER_CONCURRENCY_WAIT_SEC"] = "1"
        os.environ["FEATHERLESS_USER_CONCURRENCY_POLL_SEC"] = "0.05"
        try:
            with (
                patch("app.services.openai_compat_transport._redis_client", return_value=_BusyRedisLeaseClient()),
                provider_request_context("user-1"),
            ):
                with self.assertRaises(ProviderConcurrencyBusy):
                    _acquire_redis_provider_lease("featherless", None)
        finally:
            for key, value in previous.items():
                if value is None:
                    os.environ.pop(key, None)
                else:
                    os.environ[key] = value

    def setUp(self):
        _FakeClient.last_json = None
        _RetryThenSuccessClient.call_count = 0
        _EmptyLengthThenSuccessClient.call_count = 0
        _ConcurrentTrackingClient.active_count = 0
        _ConcurrentTrackingClient.max_active_count = 0

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_zai_requests_disable_thinking(self):
        run_chat_json(
            "Return JSON",
            "glm-5",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="zai",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "disabled"})

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_zai_requests_use_low_effort_when_thinking_is_required(self):
        for model in ("glm-5.3", "glm-5.3-flash", "glm-5.3-flashx", "glm-5.4"):
            with self.subTest(model=model):
                run_chat_json(
                    "Return JSON",
                    model,
                    "test-key",
                    url="https://example.com/chat/completions",
                    normalize_model_name=lambda value: value,
                    supports_strict_schema=lambda value: False,
                    timeout_sec=5,
                    attempts=1,
                    base_sleep_sec=0,
                    provider_name="zai",
                    logger=None,
                    response_schema={"type": "object"},
                )

                self.assertIsNotNone(_FakeClient.last_json)
                self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "enabled"})
                self.assertEqual(_FakeClient.last_json.get("reasoning_effort"), "low")

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_minimax_m4_requests_reserve_completion_tokens_for_json(self):
        for model in ("MiniMax-M4", "MiniMax-M4-Highspeed"):
            with self.subTest(model=model):
                run_chat_json(
                    "Return JSON",
                    model,
                    "test-key",
                    url="https://example.com/chat/completions",
                    normalize_model_name=lambda value: value,
                    supports_strict_schema=lambda value: False,
                    timeout_sec=5,
                    attempts=1,
                    base_sleep_sec=0,
                    provider_name="minimax",
                    logger=None,
                    response_schema={"type": "object"},
                    max_output_tokens=1000,
                )

                body = _FakeClient.last_json
                self.assertEqual(body["reasoning_effort"], "low")
                self.assertEqual(body["max_completion_tokens"], 4096)
                self.assertNotIn("max_tokens", body)
                self.assertNotIn("temperature", body)

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_moonshot_requests_disable_thinking(self):
        run_chat_json(
            "Return JSON",
            "kimi-k2.5",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="moonshot",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "disabled"})

    @patch("app.services.openai_compat_transport._redis_client")
    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_otari_mimo_v26_flash_structured_tasks_disable_reasoning_only_for_supported_selectors(self, redis_client):
        redis_client.return_value.eval.return_value = 1
        selectors = (
            "xiaomi/mimo-v2.6-flash",
            "DeepInfra:XiaomiMiMo/MiMo-V2.6-Flash",
            "TokenHub:MiMo-V2.6-Flash",
        )
        for model in selectors:
            for schema_name, max_output_tokens in (
                ("facts", 3000),
                ("facts_localized", 1200),
                ("summary", 1400),
            ):
                with self.subTest(model=model, schema_name=schema_name):
                    run_chat_json(
                        "Return JSON", model, "test-key",
                        url="https://example.com/chat/completions",
                        normalize_model_name=lambda value: value,
                        supports_strict_schema=lambda value: False,
                        timeout_sec=5, attempts=1, base_sleep_sec=0,
                        provider_name="otari", logger=None,
                        response_schema={"type": "object"}, schema_name=schema_name,
                        max_output_tokens=max_output_tokens,
                    )
                    body = _FakeClient.last_json
                    self.assertEqual(body.get("reasoning_effort"), "none")
                    self.assertEqual(body.get("max_tokens"), max_output_tokens)
                    self.assertNotIn("max_completion_tokens", body)
                    self.assertNotIn("thinking", body)

        for provider, model, schema_name in (
            ("otari", "xiaomi/mimo-v2.6-flash", "facts_check"),
            ("otari", "other-model", "facts"),
            ("deepinfra", "XiaomiMiMo/MiMo-V2.6-Flash", "summary"),
            ("xiaomi_mimo", "mimo-v2.6-flash", "summary"),
        ):
            with self.subTest(provider=provider, model=model, schema_name=schema_name):
                run_chat_json(
                    "Return JSON", model, "test-key",
                    url="https://example.com/chat/completions",
                    normalize_model_name=lambda value: value,
                    supports_strict_schema=lambda value: False,
                    timeout_sec=5, attempts=1, base_sleep_sec=0,
                    provider_name=provider, logger=None,
                    response_schema={"type": "object"}, schema_name=schema_name,
                    max_output_tokens=1400,
                )
                self.assertNotEqual(_FakeClient.last_json.get("reasoning_effort"), "none")

    @patch("app.services.openai_compat_transport._redis_client")
    @patch("app.services.openai_compat_transport.httpx.AsyncClient", _FakeAsyncClient)
    def test_otari_mimo_v26_flash_async_structured_requests_disable_reasoning(self, redis_client):
        import asyncio

        redis_client.return_value.eval.return_value = 1

        for schema_name, max_output_tokens in (
            ("facts", 3000),
            ("facts_localized", 1200),
            ("summary", 1400),
        ):
            with self.subTest(schema_name=schema_name):
                asyncio.run(run_chat_json_async(
                    "Return JSON", "TokenHub:MiMo-V2.6-Flash", "test-key",
                    url="https://example.com/chat/completions",
                    normalize_model_name=lambda value: value,
                    supports_strict_schema=lambda value: False,
                    timeout_sec=5, attempts=1, base_sleep_sec=0,
                    provider_name="otari", logger=None,
                    response_schema={"type": "object"}, schema_name=schema_name,
                    max_output_tokens=max_output_tokens,
                ))
                self.assertEqual(_FakeAsyncClient.last_json.get("reasoning_effort"), "none")
                self.assertEqual(_FakeAsyncClient.last_json.get("max_tokens"), max_output_tokens)
                self.assertNotIn("thinking", _FakeAsyncClient.last_json)

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_kimi_k3_requests_use_max_reasoning_and_omit_fixed_sampling(self):
        run_chat_json(
            "Return JSON",
            "kimi-k3",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: True,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="moonshot",
            logger=None,
            response_schema={"type": "object"},
            temperature=1.0,
            top_p=0.95,
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("reasoning_effort"), "max")
        self.assertNotIn("thinking", _FakeClient.last_json)
        self.assertNotIn("temperature", _FakeClient.last_json)
        self.assertNotIn("top_p", _FakeClient.last_json)
        self.assertNotIn("max_tokens", _FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("max_completion_tokens"), 1200)
        self.assertEqual(_FakeClient.last_json.get("response_format", {}).get("type"), "json_schema")

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_kimi_k31_pro_requests_preserve_thinking_and_strict_schema(self):
        for model in ("kimi-k3.1-pro", "kimi-k3.1-pro-highspeed"):
            with self.subTest(model=model):
                run_chat_json(
                    "Return JSON", model, "test-key",
                    url="https://example.com/chat/completions",
                    normalize_model_name=lambda value: value,
                    supports_strict_schema=lambda value: True,
                    timeout_sec=5, attempts=1, base_sleep_sec=0,
                    provider_name="moonshot", logger=None,
                    response_schema={"type": "object"},
                    temperature=0.2, top_p=0.8,
                )
                body = _FakeClient.last_json
                self.assertEqual(body.get("reasoning_effort"), "max")
                for field in ("thinking", "temperature", "top_p", "max_tokens"):
                    self.assertNotIn(field, body)
                self.assertEqual(body.get("max_completion_tokens"), 1200)
                self.assertTrue(body["response_format"]["json_schema"]["strict"])

    def test_kimi_cache_usage_retains_read_and_write_tokens(self):
        usage = usage_from_chat_response({
            "usage": {
                "prompt_tokens": 1_000_000,
                "completion_tokens": 100,
                "prompt_tokens_details": {
                    "cached_tokens": 250_000,
                    "cache_write_tokens": 500_000,
                },
            },
        })
        self.assertEqual(usage["input_tokens"], 1_000_000)
        self.assertEqual(usage["cache_read_input_tokens"], 250_000)
        self.assertEqual(usage["cache_creation_input_tokens"], 500_000)

    def test_reasoning_usage_is_optional_and_a_subset_of_completion_tokens(self):
        for value in (0, 40):
            with self.subTest(value=value):
                usage = usage_from_chat_response({"usage": {
                    "completion_tokens": 100,
                    "completion_tokens_details": {"reasoning_tokens": value},
                }})
                self.assertEqual(usage["output_tokens"], 100)
                self.assertEqual(usage["reasoning_tokens"], value)
        for value in (None, True, -1, 101, "40"):
            with self.subTest(value=value):
                usage = usage_from_chat_response({"usage": {
                    "completion_tokens": 100,
                    "completion_tokens_details": {"reasoning_tokens": value},
                }})
                self.assertEqual(usage["output_tokens"], 100)
                self.assertNotIn("reasoning_tokens", usage)

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_deepseek_flash_requests_disable_thinking(self):
        run_chat_json(
            "Return JSON",
            "deepseek-flash",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="deepseek",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "disabled"})

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_deepseek_v4_pro_requests_disable_thinking(self):
        run_chat_json(
            "Return JSON",
            "deepseek-v4-pro",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="deepseek",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "disabled"})

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_featherless_deepseek_v4_flash_requests_disable_thinking(self):
        run_chat_json(
            "Return JSON",
            "deepseek-ai/DeepSeek-V4-Flash",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="featherless",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "disabled"})
        self.assertEqual(_FakeClient.last_json.get("reasoning"), {"enabled": False})
        self.assertEqual(
            _FakeClient.last_json.get("chat_template_kwargs"),
            {"enable_thinking": False},
        )

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_featherless_requests_disable_qwen_thinking_via_chat_template_kwargs(self):
        run_chat_json(
            "Return JSON",
            "Qwen/Qwen3.5-27B",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="featherless",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(
            _FakeClient.last_json.get("chat_template_kwargs"),
            {"enable_thinking": False},
        )
        self.assertNotIn("reasoning", _FakeClient.last_json)
        self.assertNotIn("thinking", _FakeClient.last_json)

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_featherless_requests_disable_kimi_k25_thinking_via_top_level_thinking(self):
        run_chat_json(
            "Return JSON",
            "moonshotai/Kimi-K2.5",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="featherless",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "disabled"})
        self.assertEqual(
            _FakeClient.last_json.get("reasoning"),
            {"enabled": False},
        )
        self.assertEqual(
            _FakeClient.last_json.get("chat_template_kwargs"),
            {"enable_thinking": False},
        )

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_deepinfra_requests_disable_kimi_thinking_via_all_supported_switches(self):
        run_chat_json(
            "Return JSON",
            "moonshotai/Kimi-K2.5",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="deepinfra",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "disabled"})
        self.assertEqual(_FakeClient.last_json.get("reasoning"), {"enabled": False})
        self.assertEqual(
            _FakeClient.last_json.get("chat_template_kwargs"),
            {"enable_thinking": False},
        )

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_deepinfra_requests_disable_qwen_thinking_via_chat_template_kwargs(self):
        run_chat_json(
            "Return JSON",
            "Qwen/Qwen3.5-27B",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="deepinfra",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(
            _FakeClient.last_json.get("chat_template_kwargs"),
            {"enable_thinking": False},
        )
        self.assertNotIn("thinking", _FakeClient.last_json)

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_deepinfra_requests_disable_glm_thinking_like_native_zai(self):
        run_chat_json(
            "Return JSON",
            "zai-org/GLM-5.1",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="deepinfra",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "disabled"})

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_featherless_requests_disable_glm_thinking_like_native_zai(self):
        run_chat_json(
            "Return JSON",
            "zai-org/GLM-5.1",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="featherless",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("thinking"), {"type": "disabled"})
        self.assertNotIn("chat_template_kwargs", _FakeClient.last_json)

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_non_zai_requests_do_not_set_thinking(self):
        _text, usage = run_chat_json(
            "Return JSON",
            "gpt-5-mini",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="openai",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertNotIn("thinking", _FakeClient.last_json)
        self.assertEqual(usage.get("requested_model"), "gpt-5-mini")

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_custom_temperature_and_top_p_override_defaults(self):
        run_chat_json(
            "Return JSON",
            "gpt-4.1-mini",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="openai",
            logger=None,
            response_schema={"type": "object"},
            temperature=0.7,
            top_p=0.98,
        )

        self.assertEqual(_FakeClient.last_json.get("temperature"), 0.7)
        self.assertEqual(_FakeClient.last_json.get("top_p"), 0.98)

    @patch("app.services.openai_compat_transport.httpx.Client", _FakeClient)
    def test_fireworks_caps_non_streaming_max_tokens_at_provider_limit(self):
        run_chat_json(
            "Return JSON",
            "fireworks/kimi-k2p5",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="fireworks",
            logger=None,
            response_schema={"type": "object"},
            max_output_tokens=60000,
        )

        self.assertIsNotNone(_FakeClient.last_json)
        self.assertEqual(_FakeClient.last_json.get("max_tokens"), 4096)

    @patch("app.services.openai_compat_transport.httpx.Client", _EmptyChoicesClient)
    def test_empty_choices_error_includes_response_snippet(self):
        with self.assertRaises(RuntimeError) as ctx:
            run_chat_json(
                "Return JSON",
                "openai/gpt-oss-20b",
                "test-key",
                url="https://example.com/chat/completions",
                normalize_model_name=lambda model: model,
                supports_strict_schema=lambda model: False,
                timeout_sec=5,
                attempts=1,
                base_sleep_sec=0,
                provider_name="openrouter",
                logger=None,
                response_schema={"type": "object"},
            )

        self.assertIn("empty choices", str(ctx.exception))
        self.assertIn("upstream overloaded", str(ctx.exception))

    @patch("app.services.openai_compat_transport.httpx.Client", _ResolvedModelClient)
    def test_usage_includes_requested_and_resolved_model(self):
        _text, usage = run_chat_json(
            "Return JSON",
            "openrouter::auto",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="openrouter",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertEqual(usage.get("requested_model"), "openrouter::auto")
        self.assertEqual(usage.get("resolved_model"), "openai/gpt-oss-120b")

    @patch("app.services.openai_compat_transport.httpx.Client", _ResolvedModelWithCostClient)
    def test_usage_includes_openrouter_billed_cost_and_generation_id(self):
        _text, usage = run_chat_json(
            "Return JSON",
            "openrouter::auto",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="openrouter",
            logger=None,
            response_schema={"type": "object"},
        )

        self.assertEqual(usage.get("resolved_model"), "anthropic/claude-4.6-opus-20260205")
        self.assertEqual(usage.get("billed_cost_usd"), 0.1234)
        self.assertEqual(usage.get("generation_id"), "gen-123")

    @patch("app.services.openai_compat_transport.httpx.Client", _EmptyContentClient)
    def test_empty_content_logs_message_shape(self):
        logger = _ListLogger()

        text, usage = run_chat_json(
            "Return JSON",
            "openai/gpt-oss-20b",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=1,
            base_sleep_sec=0,
            provider_name="openrouter",
            logger=logger,
            response_schema={"type": "object"},
        )

        self.assertEqual(text, "")
        self.assertEqual(usage["input_tokens"], 1)
        self.assertTrue(logger.messages)
        self.assertIn("empty message content", logger.messages[0])
        self.assertIn("tool_calls_count=1", logger.messages[0])
        self.assertIn("message_keys=['content', 'reasoning', 'refusal', 'tool_calls']", logger.messages[0])

    @patch("app.services.openai_compat_transport.httpx.Client", _RetryThenSuccessClient)
    def test_retryable_status_is_recorded_as_execution_failure_when_later_success(self):
        _text, usage = run_chat_json(
            "Return JSON",
            "openrouter::auto",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=2,
            base_sleep_sec=0,
            provider_name="openrouter",
            logger=_ListLogger(),
            response_schema={"type": "object"},
        )

        self.assertEqual(
            usage.get("execution_failures"),
            [{"model": "openrouter::auto", "reason": "status=429 body={\"error\":{\"message\":\"Rate limit reached\"}}"}],
        )

    @patch("app.services.openai_compat_transport.httpx.Client", _QuotaExhaustedClient)
    def test_quota_exhausted_does_not_retry_same_provider(self):
        _QuotaExhaustedClient.call_count = 0

        with self.assertRaisesRegex(RuntimeError, "quota exhausted"):
            run_chat_json(
                "Return JSON",
                "mimo::mimo-v2-pro",
                "test-key",
                url="https://example.com/chat/completions",
                normalize_model_name=lambda model: model,
                supports_strict_schema=lambda model: False,
                timeout_sec=5,
                attempts=3,
                base_sleep_sec=0,
                provider_name="mimo",
                logger=_ListLogger(),
                response_schema={"type": "object"},
            )

        self.assertEqual(_QuotaExhaustedClient.call_count, 1)

    def test_only_permanent_quota_429_is_non_retryable(self):
        self.assertTrue(
            _is_non_retryable_quota_response(httpx.Response(429, text="Insufficient balance or no resource package"))
        )
        self.assertTrue(
            _is_non_retryable_quota_response(httpx.Response(429, text='{"code":1113}'))
        )
        self.assertFalse(
            _is_non_retryable_quota_response(httpx.Response(429, text="Rate limit reached"))
        )
        self.assertFalse(
            _is_non_retryable_quota_response(httpx.Response(503, text="quota exhausted"))
        )

    @patch("app.services.openai_compat_transport.httpx.Client", _EmptyLengthThenSuccessClient)
    def test_empty_json_content_with_length_retries_and_records_execution_failure(self):
        _text, usage = run_chat_json(
            "Return JSON",
            "openrouter::moonshotai/kimi-k2.5",
            "test-key",
            url="https://example.com/chat/completions",
            normalize_model_name=lambda model: model,
            supports_strict_schema=lambda model: False,
            timeout_sec=5,
            attempts=2,
            base_sleep_sec=0,
            provider_name="openrouter",
            logger=_ListLogger(),
            response_schema={"type": "object"},
        )

        self.assertEqual(_text, '{"answer":"ok"}')
        self.assertEqual(usage["input_tokens"], 23)
        self.assertEqual(usage["output_tokens"], 6434)
        self.assertEqual(
            usage.get("execution_failures"),
            [{"model": "openrouter::moonshotai/kimi-k2.5", "reason": "empty_json_content finish_reason=length provider=DeepInfra"}],
        )
        self.assertEqual(usage.get("resolved_model"), "moonshotai/kimi-k2.5")

    @patch("app.services.openai_compat_transport.httpx.Client", _EmptyContentClient)
    def test_empty_json_content_with_stop_retries_and_records_execution_failure(self):
        class _EmptyStopThenSuccessClient:
            call_count = 0

            def __init__(self, *args, **kwargs):
                pass

            def __enter__(self):
                return self

            def __exit__(self, exc_type, exc, tb):
                return False

            def post(self, url, headers=None, json=None):
                _EmptyStopThenSuccessClient.call_count += 1
                if _EmptyStopThenSuccessClient.call_count == 1:
                    return httpx.Response(
                        200,
                        json={
                            "provider": "DeepInfra",
                            "choices": [
                                {
                                    "finish_reason": "stop",
                                    "message": {
                                        "content": "",
                                        "refusal": "",
                                        "reasoning": {"tokens": 12},
                                    },
                                }
                            ],
                            "usage": {"prompt_tokens": 11, "completion_tokens": 0},
                        },
                    )
                return httpx.Response(
                    200,
                    json={
                        "model": "z-ai/glm-4.7-flash",
                        "provider": "DeepInfra",
                        "choices": [{"finish_reason": "stop", "message": {"content": '{"answer":"ok"}'}}],
                        "usage": {"prompt_tokens": 12, "completion_tokens": 34},
                    },
                )

        _EmptyStopThenSuccessClient.call_count = 0
        with patch("app.services.openai_compat_transport.httpx.Client", _EmptyStopThenSuccessClient):
            _text, usage = run_chat_json(
                "Return JSON",
                "openrouter::z-ai/glm-4.7-flash",
                "test-key",
                url="https://example.com/chat/completions",
                normalize_model_name=lambda model: model,
                supports_strict_schema=lambda model: False,
                timeout_sec=5,
                attempts=2,
                base_sleep_sec=0,
                provider_name="openrouter",
                logger=_ListLogger(),
                response_schema={"type": "object"},
            )

        self.assertEqual(_text, '{"answer":"ok"}')
        self.assertEqual(
            usage.get("execution_failures"),
            [{"model": "openrouter::z-ai/glm-4.7-flash", "reason": "empty_json_content finish_reason=stop provider=DeepInfra"}],
        )
        self.assertEqual(usage.get("resolved_model"), "z-ai/glm-4.7-flash")

    @patch("app.services.openai_compat_transport.httpx.Client", _ConcurrentTrackingClient)
    def test_zai_requests_are_serialized_by_default(self):
        previous = os.environ.get("ZAI_MAX_CONCURRENCY")
        os.environ["ZAI_MAX_CONCURRENCY"] = "1"
        try:
            threads = [
                threading.Thread(
                    target=run_chat_json,
                    kwargs={
                        "prompt": "Return JSON",
                        "model": "glm-5-turbo",
                        "api_key": "test-key",
                        "url": "https://example.com/chat/completions",
                        "normalize_model_name": lambda model: model,
                        "supports_strict_schema": lambda model: False,
                        "timeout_sec": 5,
                        "attempts": 1,
                        "base_sleep_sec": 0,
                        "provider_name": "zai",
                        "logger": _ListLogger(),
                        "response_schema": {"type": "object"},
                    },
                )
                for _ in range(2)
            ]
            for thread in threads:
                thread.start()
            for thread in threads:
                thread.join()
        finally:
            if previous is None:
                os.environ.pop("ZAI_MAX_CONCURRENCY", None)
            else:
                os.environ["ZAI_MAX_CONCURRENCY"] = previous

        self.assertEqual(_ConcurrentTrackingClient.max_active_count, 1)

    @patch("app.services.openai_compat_transport.httpx.Client", _ConcurrentTrackingClient)
    def test_featherless_requests_are_limited_to_one(self):
        previous = os.environ.get("FEATHERLESS_MAX_CONCURRENCY")
        os.environ["FEATHERLESS_MAX_CONCURRENCY"] = "10"
        try:
            threads = [
                threading.Thread(
                    target=run_chat_json,
                    kwargs={
                        "prompt": "Return JSON",
                        "model": "featherless::Qwen/Qwen3.5-9B",
                        "api_key": "test-key",
                        "url": "https://example.com/chat/completions",
                        "normalize_model_name": lambda model: model,
                        "supports_strict_schema": lambda model: False,
                        "timeout_sec": 5,
                        "attempts": 1,
                        "base_sleep_sec": 0,
                        "provider_name": "featherless",
                        "logger": _ListLogger(),
                        "response_schema": {"type": "object"},
                    },
                )
                for _ in range(8)
            ]
            for thread in threads:
                thread.start()
            for thread in threads:
                thread.join()
        finally:
            if previous is None:
                os.environ.pop("FEATHERLESS_MAX_CONCURRENCY", None)
            else:
                os.environ["FEATHERLESS_MAX_CONCURRENCY"] = previous

        self.assertEqual(_ConcurrentTrackingClient.max_active_count, 1)


if __name__ == "__main__":
    unittest.main()
