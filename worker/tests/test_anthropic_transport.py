import asyncio
import json
import unittest
from unittest.mock import AsyncMock, Mock, patch
from types import SimpleNamespace

import anthropic
import httpx2 as httpx

from app.services.anthropic_transport import (
    call_with_model_fallback,
    message_text,
    messages_create,
    messages_create_async,
)


class AnthropicTransportTests(unittest.TestCase):
    def test_56_adaptive_options_reach_sdk_http_request(self):
        for model in ("claude-opus-5-6", "claude-sonnet-5-6"):
            with self.subTest(model=model):
                requests = []

                def respond(request):
                    requests.append(json.loads(request.content))
                    return httpx.Response(200, json={
                        "id": "msg_test", "type": "message", "role": "assistant",
                        "model": model, "content": [{"type": "text", "text": "{}"}],
                        "stop_reason": "end_turn", "stop_sequence": None,
                        "usage": {"input_tokens": 10, "output_tokens": 2},
                    })

                with anthropic.Anthropic(api_key="test-key", http_client=httpx.Client(transport=httpx.MockTransport(respond))) as client:
                    with patch("app.services.anthropic_transport.client_for_api_key", return_value=client):
                        message = messages_create("prompt", model, max_tokens=200, api_key="test-key", temperature=0.2)

                self.assertEqual(message_text(message), "{}")
                self.assertEqual(requests[0]["model"], model)
                self.assertEqual(requests[0]["max_tokens"], 400)
                self.assertEqual(requests[0]["thinking"], {"type": "adaptive"})
                self.assertEqual(requests[0]["output_config"], {"effort": "low"})
                self.assertNotIn("temperature", requests[0])

    @patch("app.services.anthropic_transport.client_for_api_key")
    def test_56_models_use_adaptive_low_effort_and_double_answer_budget(self, client_for_api_key):
        for model in ("claude-opus-5-6", "claude-sonnet-5-6"):
            with self.subTest(model=model):
                client = Mock()
                client.messages.create.return_value = SimpleNamespace(
                    content=[{"type": "text", "text": "{}"}], stop_reason="end_turn"
                )
                client_for_api_key.return_value = client

                messages_create(
                    "prompt", model, max_tokens=200, api_key="test-key",
                    temperature=0.2, top_p=0.8,
                )

                kwargs = client.messages.create.call_args.kwargs
                self.assertEqual(kwargs["max_tokens"], 400)
                self.assertEqual(kwargs["extra_body"], {
                    "thinking": {"type": "adaptive"},
                    "output_config": {"effort": "low"},
                })
                self.assertNotIn("temperature", kwargs)
                self.assertNotIn("top_p", kwargs)

    @patch("app.services.anthropic_transport.client_for_api_key")
    def test_56_answer_budget_is_capped(self, client_for_api_key):
        client = Mock()
        client.messages.create.return_value = SimpleNamespace(
            content=[{"type": "text", "text": "{}"}], stop_reason="end_turn"
        )
        client_for_api_key.return_value = client

        messages_create("prompt", "claude-sonnet-5-6", max_tokens=100000, api_key="test-key")

        self.assertEqual(client.messages.create.call_args.kwargs["max_tokens"], 128000)

    @patch("app.services.anthropic_transport.client_for_api_key")
    def test_56_latest_compatibility_alias_uses_official_model_id(self, client_for_api_key):
        client = Mock()
        client.messages.create.return_value = SimpleNamespace(
            content=[{"type": "text", "text": "{}"}], stop_reason="end_turn"
        )
        client_for_api_key.return_value = client

        messages_create("prompt", "claude-opus-5-6-latest", max_tokens=100, api_key="test-key")

        kwargs = client.messages.create.call_args.kwargs
        self.assertEqual(kwargs["model"], "claude-opus-5-6")
        self.assertEqual(kwargs["max_tokens"], 200)
        self.assertEqual(kwargs["extra_body"]["thinking"], {"type": "adaptive"})

    @patch("app.services.anthropic_transport.async_client_for_api_key")
    def test_56_async_uses_same_adaptive_options(self, async_client_for_api_key):
        client = Mock()
        client.messages.create = AsyncMock(return_value=SimpleNamespace(
            content=[{"type": "text", "text": "{}"}], stop_reason="end_turn"
        ))
        async_client_for_api_key.return_value = client

        asyncio.run(messages_create_async(
            "prompt", "claude-opus-5-6", max_tokens=300, api_key="test-key",
            temperature=0.4,
        ))

        kwargs = client.messages.create.call_args.kwargs
        self.assertEqual(kwargs["max_tokens"], 600)
        self.assertEqual(kwargs["extra_body"], {
            "thinking": {"type": "adaptive"},
            "output_config": {"effort": "low"},
        })
        self.assertNotIn("temperature", kwargs)

    def test_56_response_requires_end_turn_and_text(self):
        from app.services.anthropic_transport import _validate_answer_text

        for stop_reason in ("max_tokens", "refusal", "schema_enforcement_failed", "tool_use", None):
            with self.subTest(stop_reason=stop_reason):
                message = SimpleNamespace(
                    content=[{"type": "text", "text": '{"facts":[]}'}],
                    stop_reason=stop_reason,
                )
                with self.assertRaisesRegex(RuntimeError, "incomplete response"):
                    _validate_answer_text(message, "claude-sonnet-5-6")

        thinking_only = SimpleNamespace(
            content=[{"type": "thinking", "thinking": "private reasoning"}],
            stop_reason="end_turn",
        )
        with self.assertRaisesRegex(RuntimeError, "returned no text"):
            _validate_answer_text(thinking_only, "claude-opus-5-6")

    def test_56_response_skips_thinking_and_preserves_usage(self):
        from app.services.anthropic_transport import _validate_answer_text, message_usage

        message = SimpleNamespace(
            content=[
                {"type": "thinking", "thinking": "private reasoning"},
                {"type": "text", "text": '{"facts":[]}'}],
            stop_reason="end_turn",
            usage=SimpleNamespace(
                input_tokens=11, output_tokens=19,
                cache_creation_input_tokens=2, cache_read_input_tokens=3,
            ),
        )
        self.assertIs(_validate_answer_text(message, "claude-sonnet-5-6"), message)
        self.assertEqual(message_text(message), '{"facts":[]}')
        self.assertEqual(message_usage(message), {
            "input_tokens": 11, "output_tokens": 19,
            "cache_creation_input_tokens": 2, "cache_read_input_tokens": 3,
        })

    @patch("app.services.anthropic_transport.call_with_retries")
    @patch("app.services.anthropic_transport.client_for_api_key", return_value=object())
    def test_56_invalid_terminal_response_flows_to_configured_fallback(self, _client, call_with_retries):
        fallback_message = SimpleNamespace(
            content=[{"type": "text", "text": '{"facts":[]}'}], stop_reason="end_turn"
        )
        call_with_retries.side_effect = [
            RuntimeError("anthropic claude-sonnet-5-6 returned incomplete response (stop_reason=max_tokens)"),
            fallback_message,
        ]

        message, used_model, failures = call_with_model_fallback(
            "prompt", "claude-sonnet-5-6", "claude-sonnet-5-5",
            api_key="test-key", max_tokens=200,
        )

        self.assertIs(message, fallback_message)
        self.assertEqual(used_model, "claude-sonnet-5-5")
        self.assertEqual(failures[0]["model"], "claude-sonnet-5-6")
        self.assertEqual(call_with_retries.call_count, 2)

    def test_sonnet_5_5_thinking_reaches_sdk_http_request(self):
        requests = []

        def respond(request):
            requests.append(json.loads(request.content))
            return httpx.Response(200, json={
                "id": "msg_test", "type": "message", "role": "assistant",
                "model": "claude-sonnet-5-5", "content": [{"type": "text", "text": "{}"}],
                "stop_reason": "end_turn", "stop_sequence": None,
                "usage": {"input_tokens": 10, "output_tokens": 2},
            })

        with anthropic.Anthropic(api_key="test-key", http_client=httpx.Client(transport=httpx.MockTransport(respond))) as client:
            with patch("app.services.anthropic_transport.client_for_api_key", return_value=client):
                message = messages_create("prompt", "claude-sonnet-5-5", api_key="test-key", temperature=0.2)

        self.assertEqual(message_text(message), "{}")
        self.assertEqual(requests[0]["thinking"], {"type": "between_tools"})
        self.assertNotIn("temperature", requests[0])

    @patch("app.services.anthropic_transport.client_for_api_key")
    def test_messages_create_omits_sampling_parameters_for_sonnet_5_5(self, client_for_api_key):
        client = type("Client", (), {})()
        client.messages = type("Messages", (), {})()
        client.messages.create = Mock(return_value=SimpleNamespace(content=[{"type": "text", "text": "{}"}], stop_reason="end_turn"))
        client_for_api_key.return_value = client

        messages_create(
            "prompt",
            "claude-sonnet-5-5",
            api_key="anthropic-key",
            temperature=0.2,
            top_p=0.8,
        )

        kwargs = client.messages.create.call_args.kwargs
        self.assertNotIn("temperature", kwargs)
        self.assertNotIn("top_p", kwargs)
        self.assertEqual(kwargs.get("extra_body"), {"thinking": {"type": "between_tools"}})

    @patch("app.services.anthropic_transport.async_client_for_api_key")
    def test_sonnet_5_5_async_uses_between_tools_thinking(self, async_client_for_api_key):
        client = Mock()
        client.messages.create = AsyncMock(return_value=SimpleNamespace(content=[{"type": "text", "text": "{}"}], stop_reason="end_turn"))
        async_client_for_api_key.return_value = client

        asyncio.run(messages_create_async(
            "prompt", "claude-sonnet-5-5", api_key="anthropic-key",
            temperature=0.2, top_p=0.8,
        ))

        kwargs = client.messages.create.call_args.kwargs
        self.assertEqual(kwargs.get("extra_body"), {"thinking": {"type": "between_tools"}})
        self.assertNotIn("temperature", kwargs)
        self.assertNotIn("top_p", kwargs)

    @patch("app.services.anthropic_transport.client_for_api_key")
    def test_messages_create_omits_sampling_parameters_for_sonnet_5(self, client_for_api_key):
        client = type("Client", (), {})()
        client.messages = type("Messages", (), {})()
        client.messages.create = Mock(return_value=object())
        client_for_api_key.return_value = client

        messages_create(
            "prompt",
            "claude-sonnet-5",
            api_key="anthropic-key",
            temperature=0.2,
            top_p=0.8,
        )

        kwargs = client.messages.create.call_args.kwargs
        self.assertNotIn("temperature", kwargs)
        self.assertNotIn("top_p", kwargs)

    @patch("app.services.anthropic_transport.client_for_api_key")
    def test_messages_create_omits_sampling_parameters_for_opus_5_5(self, client_for_api_key):
        client = type("Client", (), {})()
        client.messages = type("Messages", (), {})()
        client.messages.create = Mock(return_value=SimpleNamespace(content=[{"type": "text", "text": "{}"}], stop_reason="end_turn"))
        client_for_api_key.return_value = client

        messages_create(
            "prompt",
            "claude-opus-5-5",
            api_key="anthropic-key",
            temperature=0.2,
            top_p=0.8,
        )

        kwargs = client.messages.create.call_args.kwargs
        self.assertNotIn("temperature", kwargs)
        self.assertNotIn("top_p", kwargs)

    def test_message_text_skips_thinking_blocks(self):
        message = type(
            "Message",
            (),
            {
                "content": [
                    type("ThinkingBlock", (), {"type": "thinking", "thinking": "..."})(),
                    type("TextBlock", (), {"type": "text", "text": "本文"})(),
                ]
            },
        )()

        self.assertEqual(message_text(message), "本文")

    def test_message_text_joins_multiple_text_blocks(self):
        message = type(
            "Message",
            (),
            {
                "content": [
                    type("TextBlock", (), {"type": "text", "text": "前半"})(),
                    type("TextBlock", (), {"type": "text", "text": "後半"})(),
                ]
            },
        )()

        self.assertEqual(message_text(message), "前半\n後半")

    @patch("app.services.anthropic_transport.client_for_api_key")
    def test_messages_create_omits_sampling_parameters_for_opus_5(self, client_for_api_key):
        client = type("Client", (), {})()
        client.messages = type("Messages", (), {})()
        client.messages.create = Mock(return_value=object())
        client_for_api_key.return_value = client

        messages_create(
            "prompt",
            "claude-opus-5",
            api_key="anthropic-key",
            temperature=0.2,
            top_p=0.8,
        )

        kwargs = client.messages.create.call_args.kwargs
        self.assertNotIn("temperature", kwargs)
        self.assertNotIn("top_p", kwargs)

    @patch("app.services.anthropic_transport.async_client_for_api_key")
    def test_messages_create_async_omits_sampling_parameters_for_opus_5(self, async_client_for_api_key):
        client = type("Client", (), {})()
        client.messages = type("Messages", (), {})()
        client.messages.create = AsyncMock(return_value=object())
        async_client_for_api_key.return_value = client

        asyncio.run(
            messages_create_async(
                "prompt",
                "claude-opus-5",
                api_key="anthropic-key",
                temperature=0.2,
                top_p=0.8,
            )
        )

        kwargs = client.messages.create.call_args.kwargs
        self.assertNotIn("temperature", kwargs)
        self.assertNotIn("top_p", kwargs)


if __name__ == "__main__":
    unittest.main()
