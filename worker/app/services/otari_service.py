"""Otari.ai OpenAI-compatible chat transport."""

from .provider_base import ProviderConfig, OpenAICompatProvider


class _OtariProvider(OpenAICompatProvider):
    def _normalize_model_name(self, model: str) -> str:
        return str(model or "").strip().removeprefix("otari::")

    def _pricing_for_model(self, model: str, purpose: str) -> dict:
        # Otari rates are account-scoped and a catalog ID can route to a
        # different offering. Use the amount returned in the reply.
        return {
            "pricing_model_family": self._normalize_model_name(model),
            "pricing_source": "unknown_otari",
            "input_per_mtok_usd": 0.0,
            "output_per_mtok_usd": 0.0,
        }

    def _llm_meta(self, requested_model: str, purpose: str, usage: dict | None = None) -> dict:
        usage = usage or {}
        result = super()._llm_meta(requested_model, purpose, usage)
        reported_cost = usage.get("otari_cost_usd")
        if reported_cost is not None:
            result["estimated_cost_usd"] = reported_cost
            source = usage.get("otari_pricing_source")
            result["pricing_source"] = f"otari_reported_{source}" if source in {"organization", "deployment", "defaults", "reported"} else "otari_reported"
        return result


_config = ProviderConfig(
    provider_name="otari",
    env_prefix="OTARI",
    pricing_source_version="unknown_otari",
    api_base_url="https://api.otari.ai/api/v1/chat/completions",
    api_base_url_env="OTARI_API_BASE_URL",
    include_resolved_model_in_meta=True,
)
_p = _OtariProvider(_config)

extract_facts = _p.extract_facts
summarize = _p.summarize
check_summary_faithfulness = _p.check_summary_faithfulness
check_facts = _p.check_facts
translate_title = _p.translate_title
compose_digest = _p.compose_digest
ask_question = _p.ask_question
ask_rerank = _p.ask_rerank
compose_digest_cluster_draft = _p.compose_digest_cluster_draft
rank_feed_suggestions = _p.rank_feed_suggestions
generate_briefing_navigator = _p.generate_briefing_navigator
compose_ai_navigator_brief = _p.compose_ai_navigator_brief
generate_item_navigator = _p.generate_item_navigator
generate_audio_briefing_script = _p.generate_audio_briefing_script
generate_ask_navigator = _p.generate_ask_navigator
generate_source_navigator = _p.generate_source_navigator
suggest_feed_seed_sites = _p.suggest_feed_seed_sites

extract_facts_async = _p.extract_facts_async
summarize_async = _p.summarize_async
check_summary_faithfulness_async = _p.check_summary_faithfulness_async
check_facts_async = _p.check_facts_async
translate_title_async = _p.translate_title_async
compose_digest_async = _p.compose_digest_async
ask_question_async = _p.ask_question_async
ask_rerank_async = _p.ask_rerank_async
compose_digest_cluster_draft_async = _p.compose_digest_cluster_draft_async
rank_feed_suggestions_async = _p.rank_feed_suggestions_async
generate_briefing_navigator_async = _p.generate_briefing_navigator_async
compose_ai_navigator_brief_async = _p.compose_ai_navigator_brief_async
generate_item_navigator_async = _p.generate_item_navigator_async
generate_audio_briefing_script_async = _p.generate_audio_briefing_script_async
generate_ask_navigator_async = _p.generate_ask_navigator_async
generate_source_navigator_async = _p.generate_source_navigator_async
suggest_feed_seed_sites_async = _p.suggest_feed_seed_sites_async
