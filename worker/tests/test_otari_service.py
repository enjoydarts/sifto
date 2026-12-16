import unittest
from unittest.mock import Mock, patch

from app.services.openai_compat_transport import usage_from_chat_response
from app.services.otari_service import _config, _p
from app.services.openai_compat_transport import (
    ProviderConcurrencyBusy,
    _acquire_redis_provider_lease,
    _provider_user_max_concurrency,
)


class OtariWorkerTests(unittest.TestCase):
    def test_global_concurrency_is_capped_at_three(self):
        self.assertEqual(_provider_user_max_concurrency("otari"), 3)

    def test_otari_requires_redis_and_fails_closed(self):
        with patch("app.services.openai_compat_transport._redis_client", return_value=None):
            with self.assertRaises(ProviderConcurrencyBusy):
                _acquire_redis_provider_lease("otari", None)

    def test_otari_uses_global_redis_key(self):
        client = Mock()
        client.eval.return_value = 1
        with patch("app.services.openai_compat_transport._redis_client", return_value=client):
            lease = _acquire_redis_provider_lease("otari", None)
        self.assertEqual(lease.key, "sifto:llm-concurrency:otari:global")
        self.assertEqual(lease.ttl_ms, 3_600_000)
        self.assertEqual(client.eval.call_args.args[4], 3)
        lease.release()
        client.zrem.assert_called_once_with(lease.key, lease.member)

    def test_provider_uses_openai_compatible_chat_endpoint(self):
        self.assertEqual(_config.provider_name, "otari")
        self.assertEqual(_config.api_base_url, "https://api.otari.ai/api/v1/chat/completions")
        self.assertEqual(_p._normalize_model_name("otari::vendor/model"), "vendor/model")
        self.assertEqual(_p._normalize_model_name("otari::nebius:vendor/model"), "nebius:vendor/model")

    def test_transport_preserves_otari_reported_cost_separately(self):
        usage = usage_from_chat_response({
            "id": "req-1",
            "model": "vendor/model-v2",
            "usage": {
                "prompt_tokens": 120,
                "completion_tokens": 40,
                "cost_usd": "0.000123",
                "pricing_source": "organization",
            },
        })
        self.assertEqual(usage["otari_cost_usd"], 0.000123)
        self.assertEqual(usage["otari_pricing_source"], "organization")
        self.assertNotIn("billed_cost_usd", usage)
        self.assertEqual(usage["resolved_model"], "vendor/model-v2")

    def test_invalid_cost_does_not_become_zero_cost(self):
        usage = usage_from_chat_response({"usage": {"cost_usd": "unknown"}})
        self.assertNotIn("otari_cost_usd", usage)

    def test_usage_metadata_keeps_reported_cost_and_source(self):
        metadata = _p._llm_meta(
            "otari::vendor/model-v2",
            "summary",
            {
                "requested_model": "otari::vendor/model-v2",
                "resolved_model": "vendor/model-v2",
                "input_tokens": 120,
                "output_tokens": 40,
                "otari_cost_usd": 0.000123,
                "otari_pricing_source": "organization",
            },
        )
        self.assertEqual(metadata["provider"], "otari")
        self.assertEqual(metadata["estimated_cost_usd"], 0.000123)
        self.assertEqual(metadata["pricing_source"], "otari_reported_organization")
        self.assertEqual(metadata["resolved_model"], "vendor/model-v2")

    def test_missing_cost_is_unknown_even_if_a_direct_provider_has_a_list_price(self):
        metadata = _p._llm_meta("otari::gpt-5.4", "summary", {"input_tokens": 1_000_000})
        self.assertEqual(metadata["pricing_source"], "unknown_otari")
        self.assertEqual(metadata["estimated_cost_usd"], 0)


if __name__ == "__main__":
    unittest.main()
