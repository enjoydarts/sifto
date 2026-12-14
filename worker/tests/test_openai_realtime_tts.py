import base64
import io
import json
import unittest
import wave
from unittest.mock import patch

from app.services.openai_tts import synthesize_openai_tts


class FakeConnection:
    def __init__(self, events):
        self.events = iter(events)
        self.sent = []

    def __enter__(self):
        return self

    def __exit__(self, *_):
        return False

    def send(self, message):
        self.sent.append(json.loads(message))

    def recv(self, timeout=None):
        return json.dumps(next(self.events))


def _audio_delta(pcm):
    return {"type": "response.output_audio.delta", "delta": base64.b64encode(pcm).decode()}


class OpenAIRealtimeTTSTests(unittest.TestCase):
    def _synthesize(self, fake, *, voice="marin", rate=1.0):
        return synthesize_openai_tts(
            endpoint="https://api.openai.com",
            api_key="test-key",
            model="gpt-realtime-2.1-mini",
            voice_id=voice,
            text="Please read this exact text.",
            speech_rate=rate,
            timeout_sec=5,
        )

    def test_uses_realtime_websocket_and_returns_wav_with_measured_duration(self):
        pcm = b"\x01\x00" * 48000
        fake = FakeConnection([
            {"type": "session.created"},
            {"type": "session.updated"},
            _audio_delta(pcm[:24000]),
            _audio_delta(pcm[24000:]),
            {"type": "response.done", "response": {"status": "completed"}},
        ])

        with patch("app.services.openai_tts.connect", return_value=fake) as connect:
            audio, content_type, suffix, duration = self._synthesize(fake, rate=2.0)

        connect.assert_called_once_with(
            "wss://api.openai.com/v1/realtime?model=gpt-realtime-2.1-mini",
            additional_headers={"Authorization": "Bearer test-key"},
            open_timeout=5.0,
            close_timeout=5,
        )
        self.assertEqual((content_type, suffix, duration), ("audio/wav", ".wav", 2))
        with wave.open(io.BytesIO(audio), "rb") as wav:
            self.assertEqual((wav.getnchannels(), wav.getsampwidth(), wav.getframerate()), (1, 2, 24000))
            self.assertEqual(wav.getnframes(), 48000)
            self.assertEqual(wav.readframes(2), b"\x01\x00" * 2)
        session = fake.sent[0]["session"]
        self.assertEqual(session["model"], "gpt-realtime-2.1-mini")
        self.assertEqual(session["audio"]["output"]["voice"], "marin")
        self.assertEqual(session["audio"]["output"]["speed"], 1.5)
        self.assertEqual(fake.sent[1]["item"]["content"][0]["text"], "Please read this exact text.")
        self.assertEqual(fake.sent[2]["type"], "response.create")

    def test_rejects_failed_or_empty_responses(self):
        failed = FakeConnection([
            {"type": "session.created"}, {"type": "session.updated"},
            {"type": "response.done", "response": {"status": "incomplete"}},
        ])
        with patch("app.services.openai_tts.connect", return_value=failed):
            with self.assertRaisesRegex(RuntimeError, "incomplete"):
                self._synthesize(failed)

        empty = FakeConnection([
            {"type": "session.created"}, {"type": "session.updated"},
            {"type": "response.done", "response": {"status": "completed"}},
        ])
        with patch("app.services.openai_tts.connect", return_value=empty):
            with self.assertRaisesRegex(RuntimeError, "no audio"):
                self._synthesize(empty)

    def test_surfaces_api_errors(self):
        fake = FakeConnection([
            {"type": "session.created"}, {"type": "session.updated"},
            {"type": "error", "error": {"message": "unsupported voice"}},
        ])
        with patch("app.services.openai_tts.connect", return_value=fake):
            with self.assertRaisesRegex(RuntimeError, "unsupported voice"):
                self._synthesize(fake, voice="unknown")


if __name__ == "__main__":
    unittest.main()
