import unittest

from app.services.router_observe import _langfuse_llm_update, llm_usage_summary


class ReasoningUsageObserveTests(unittest.TestCase):
    def test_optional_reasoning_tokens_are_exposed_without_changing_totals(self):
        result = {
            "llm": {
                "provider": "xiaomi_mimo",
                "model": "mimo-v2-flash",
                "input_tokens": 100,
                "output_tokens": 80,
                "reasoning_tokens": 30,
                "estimated_cost_usd": 0.01,
            }
        }

        summary = llm_usage_summary(result)
        observed = _langfuse_llm_update(result)

        self.assertEqual(summary["reasoning_tokens"], 30)
        self.assertNotIn("reasoning_tokens", observed["usage_details"])
        self.assertEqual(observed["usage_details"]["total"], 180)
        self.assertEqual(observed["cost_details"]["total"], 0.01)

    def test_zero_reasoning_tokens_is_kept_when_present(self):
        result = {"llm": {"input_tokens": 1, "output_tokens": 2, "reasoning_tokens": 0}}

        self.assertEqual(llm_usage_summary(result)["reasoning_tokens"], 0)
        self.assertEqual(_langfuse_llm_update(result)["usage_details"]["total"], 3)

    def test_omitted_reasoning_tokens_preserves_existing_shape(self):
        result = {"llm": {"input_tokens": 1, "output_tokens": 2}}

        self.assertNotIn("reasoning_tokens", llm_usage_summary(result))
        self.assertNotIn("reasoning_tokens", _langfuse_llm_update(result)["usage_details"])


if __name__ == "__main__":
    unittest.main()
