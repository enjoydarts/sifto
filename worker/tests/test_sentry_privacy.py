from unittest.mock import patch

import pytest
import sentry_sdk
from sentry_sdk.consts import VERSION
from app import main


@pytest.fixture
def worker_sentry_options():
    with patch.object(main, "_SENTRY_DSN", "https://public@example.com/1"), patch.object(
        sentry_sdk, "init"
    ) as init:
        main._configure_sentry()
    return init.call_args.kwargs


def test_worker_sentry_never_captures_locals_or_request_bodies(worker_sentry_options):
    options = worker_sentry_options
    assert options["max_request_body_size"] == "never"
    hooks = ["before_send"]
    if VERSION.startswith("2."):
        assert options["include_local_variables"] is False
        assert options["send_default_pii"] is False
        hooks.append("before_send_transaction")
    else:
        collection = options["data_collection"]
        assert collection["stack_frame_variables"] is False
        assert collection["user_info"] is False
        assert collection["http_bodies"] == []
        assert collection["gen_ai"] == {"inputs": False, "outputs": False}

    event = {
        "event_id": "123",
        "request": {"headers": {"X-Google-Api-Key": "secret"}, "data": "private article"},
        "extra": {"api_key": "secret", "prompt": "private article"},
        "user": {"email": "private@example.com"},
        "breadcrumbs": {"values": [{"message": "private article"}]},
        "logentry": {"message": "private article"},
        "tags": {"api_key": "secret"},
        "contexts": {"custom": {"prompt": "private article"}, "trace": {"trace_id": "abc"}},
        "spans": [{"op": "http.client", "description": "url?api_key=secret", "data": {"prompt": "private article"}}],
        "exception": {"values": [{"type": "ValueError", "value": "private article",
            "stacktrace": {"frames": [{"function": "summarize", "vars": {"api_key": "secret"}}]}}]},
    }
    for hook in hooks:
        scrubbed = options[hook](event, {})
        assert scrubbed["event_id"] == "123"
        assert "secret" not in str(scrubbed)
        assert "private" not in str(scrubbed)
        assert scrubbed["exception"]["values"][0]["type"] == "ValueError"
        assert scrubbed["exception"]["values"][0]["stacktrace"]["frames"][0]["function"] == "summarize"


@pytest.fixture
def captured_sentry(worker_sentry_options):
    sent = []

    class CaptureTransport(sentry_sdk.transport.Transport):
        def capture_envelope(self, envelope):
            sent.append(envelope)

    client = sentry_sdk.Client(
        **{**worker_sentry_options, "traces_sample_rate": 1.0},
        default_integrations=False,
        transport=CaptureTransport,
    )
    try:
        yield client, sent
    finally:
        client.close()


def test_sdk_sends_only_scrubbed_error_event(captured_sentry):
    client, sent = captured_sentry
    client.capture_event({
        "level": "error",
        "request": {"headers": {"X-Google-Api-Key": "secret"}, "data": "private article"},
        "exception": {"values": [{"type": "ValueError", "value": "private article: secret",
            "stacktrace": {"frames": [{"function": "summarize", "vars": {"api_key": "secret"}}]}}]},
    })
    events = [item.payload.json for envelope in sent for item in envelope.items if item.type == "event"]
    assert len(events) == 1
    assert "secret" not in str(events[0])
    assert "private article" not in str(events[0])
    assert events[0]["exception"]["values"][0]["type"] == "ValueError"


@pytest.mark.skipif(VERSION.startswith("2."), reason="SDK 2 uses transaction-based tracing")
def test_sdk_streams_spans_without_private_data_or_logs(captured_sentry):
    from sentry_sdk import logger

    client, sent = captured_sentry
    with sentry_sdk.isolation_scope() as scope:
        scope.set_client(client)
        with sentry_sdk.start_span(
            name="/summarize",
            attributes={
                "sentry.op": "http.server",
                "sentry.segment.name.source": "route",
                "http.route": "/summarize",
            },
        ):
            with sentry_sdk.start_span(
                name="POST https://example.com/?api_key=secret",
                attributes={"sentry.op": "http.client", "gen_ai.request.messages": "private article"},
            ):
                logger.info("private article: secret")
    client.flush()

    items = [item for envelope in sent for item in envelope.items]
    spans = [span for item in items if item.type == "span" for span in item.payload.json["items"]]
    assert len(spans) == 2
    assert "secret" not in str(spans)
    assert "private article" not in str(spans)
    by_operation = {span["attributes"]["sentry.op"]["value"]: span for span in spans}
    assert by_operation["http.server"]["name"] == "/summarize"
    assert by_operation["http.client"]["name"] == "[Filtered]"
    assert not any(item.type == "log" for item in items)
