import unittest
from unittest.mock import patch

from app.services.llm_catalog import model_pricing, provider_api_key_header, provider_for_model
from app.services.xiaomi_mimo_service import _p, summarize


class XiaomiMiMoServiceTests(unittest.TestCase):
    def test_provider_for_model_detects_xiaomi_mimo(self):
        self.assertEqual(provider_for_model("mimo-v2.6-pro"), "xiaomi_mimo")
        self.assertEqual(provider_for_model("mimo-v2.6-flash"), "xiaomi_mimo")

    def test_provider_api_key_header_uses_openai_compatible_internal_header(self):
        self.assertEqual(provider_api_key_header("xiaomi_mimo"), "x-openai-api-key")

    def test_provider_uses_standard_api_endpoint_and_auth_header(self):
        self.assertEqual(_p._get_chat_url(), "https://api.xiaomimimo.com/v1/chat/completions")
        self.assertEqual(_p.config.auth_header_name, "api-key")
        self.assertEqual(_p.config.env_prefix, "XIAOMI_MIMO")

    def test_standard_api_models_have_token_pricing_and_cache_rates(self):
        pricing = model_pricing("mimo-v2.6-flash")
        self.assertGreater(pricing["input_per_mtok_usd"], 0)
        self.assertGreater(pricing["output_per_mtok_usd"], 0)
        self.assertGreater(pricing["cache_read_per_mtok_usd"], 0)

    @patch("app.services.xiaomi_mimo_service._p._chat_json")
    def test_summarize_preserves_genre(self, chat_json):
        chat_json.return_value = (
            '{"summary":"要約です。","topics":["AI"],"genre":"ai","other_label":"","translated_title":"翻訳済みタイトル","score_breakdown":{"importance":0.8,"novelty":0.5,"actionability":0.6,"reliability":0.9,"relevance":0.7},"score_reason":"理由です。"}',
            {"input_tokens": 1, "output_tokens": 1},
        )

        result = summarize(
            title="Example title",
            facts=["Fact 1"],
            source_text_chars=1200,
            model="mimo-v2-pro",
            api_key="mimo-key",
        )

        self.assertEqual(result["genre"], "ai")
        self.assertEqual(result["other_label"], "")


if __name__ == "__main__":
    unittest.main()
