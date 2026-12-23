import base64
import io
import json as jsonlib
import unittest
import os
import wave
from unittest.mock import patch

import httpx

import app.services.aivis_speech as aivis_speech
import app.services.audio_briefing_tts as audio_briefing_tts
import app.services.gemini_tts as gemini_tts
from app.services.audio_briefing_tts import (
    AivisRateLimiter,
    AivisRedisRateLimiter,
    AudioBriefingHeartbeatLoop,
    AudioBriefingTTSService,
)


class AivisRateLimiterTests(unittest.TestCase):
    def test_acquire_waits_to_keep_requests_under_seven_per_minute(self):
        limiter = AivisRateLimiter(min_interval_sec=8.6)

        with (
            patch("app.services.aivis_speech.time.monotonic", side_effect=[100.0, 103.0]),
            patch("app.services.aivis_speech.time.sleep") as sleep_mock,
        ):
            limiter.acquire("shared-key")
            limiter.acquire("shared-key")

        sleep_mock.assert_called_once()
        slept = sleep_mock.call_args.args[0]
        self.assertAlmostEqual(slept, 5.6, places=1)

    def test_redis_acquire_waits_until_shared_slot_is_available(self):
        class FakeRedis:
            def __init__(self):
                self.set_calls = 0

            def set(self, key, value, nx=False, px=None):
                self.set_calls += 1
                return self.set_calls != 2

            def pttl(self, key):
                return 5600

        limiter = AivisRedisRateLimiter(
            redis_client=FakeRedis(),
            min_interval_sec=8.6,
            fallback=AivisRateLimiter(min_interval_sec=8.6),
        )

        with patch("app.services.aivis_speech.time.sleep") as sleep_mock:
            limiter.acquire("shared-key")
            limiter.acquire("shared-key")

        sleep_mock.assert_called_once()
        slept = sleep_mock.call_args.args[0]
        self.assertAlmostEqual(slept, 5.6, places=1)

    def test_redis_acquire_falls_back_after_max_wait(self):
        class FakeRedis:
            def set(self, key, value, nx=False, px=None):
                return False

            def pttl(self, key):
                return 200000

        fallback = AivisRateLimiter(min_interval_sec=8.6)
        limiter = AivisRedisRateLimiter(
            redis_client=FakeRedis(),
            min_interval_sec=8.6,
            fallback=fallback,
            max_wait_sec=5.0,
        )

        with (
            patch("app.services.aivis_speech.time.monotonic", side_effect=[100.0, 100.0, 106.0]),
            patch("app.services.aivis_speech.time.sleep") as sleep_mock,
            patch.object(fallback, "acquire") as fallback_acquire_mock,
        ):
            limiter.acquire("shared-key")

        self.assertGreaterEqual(sleep_mock.call_count, 1)
        fallback_acquire_mock.assert_called_once_with("shared-key")


class GeminiTTSPromptTests(unittest.TestCase):
    def test_build_gemini_duo_prompt_emphasizes_distinct_speakers(self):
        prompt = gemini_tts.build_gemini_duo_audio_briefing_prompt(
            host_persona="native",
            partner_persona="analyst",
            turns=[
                {"speaker": "host", "text": "最初の話題です。"},
                {"speaker": "partner", "text": "補足します。"},
            ],
            section_type="article",
        )

        self.assertIn("NATIVE と ANALYST は明確に別人物として演じてください。", prompt)
        self.assertIn("二人の声色・話速・抑揚が似すぎないようにしてください。", prompt)
        self.assertIn("同じテンポや同じ感情の置き方に寄せないでください。", prompt)

    def test_build_gemini_duo_prompt_uses_persona_aliases(self):
        prompt = gemini_tts.build_gemini_duo_audio_briefing_prompt(
            host_persona="native",
            partner_persona="analyst",
            turns=[
                {"speaker": "host", "text": "最初の話題です。"},
                {"speaker": "partner", "text": "補足します。"},
            ],
            section_type="article",
        )

        self.assertIn("話者ラベルは NATIVE と ANALYST を使います。", prompt)
        self.assertIn("NATIVE のトーン指示:", prompt)
        self.assertIn("ANALYST のトーン指示:", prompt)

    def test_synthesize_gemini_multi_speaker_tts_uses_persona_aliases_in_payload(self):
        captured: dict[str, object] = {}

        def fake_post(url, headers=None, json=None, timeout=None):
            captured["url"] = url
            captured["headers"] = headers
            captured["json"] = json
            request = httpx.Request("POST", url)
            return httpx.Response(200, request=request, json={"audioContent": base64.b64encode(b"mp3").decode("ascii")})

        with (
            patch("app.services.gemini_tts._cloud_tts_headers", return_value={"Authorization": "Bearer test"}),
            patch("app.services.gemini_tts.httpx.post", side_effect=fake_post),
        ):
            audio_bytes, content_type, suffix, duration_sec = gemini_tts.synthesize_gemini_multi_speaker_tts(
                model="gemini-2.5-flash-tts",
                host_voice_name="Erinome",
                partner_voice_name="Zephyr",
                host_persona="native",
                partner_persona="analyst",
                section_type="article",
                turns=[
                    {"speaker": "host", "text": "冒頭です"},
                    {"speaker": "partner", "text": "補足です"},
                ],
            )

        payload = captured["json"]
        self.assertIsInstance(payload, dict)
        turns = payload["input"]["multiSpeakerMarkup"]["turns"]
        self.assertEqual(turns[0]["speaker"], "NATIVE")
        self.assertEqual(turns[1]["speaker"], "ANALYST")
        configs = payload["voice"]["multiSpeakerVoiceConfig"]["speakerVoiceConfigs"]
        self.assertEqual(configs[0]["speakerAlias"], "NATIVE")
        self.assertEqual(configs[0]["speakerId"], "Erinome")
        self.assertEqual(configs[1]["speakerAlias"], "ANALYST")
        self.assertEqual(configs[1]["speakerId"], "Zephyr")
        self.assertEqual(content_type, "audio/mpeg")
        self.assertEqual(suffix, ".mp3")
        self.assertEqual(audio_bytes, b"mp3")
        self.assertGreaterEqual(duration_sec, 0)

    def test_cloud_tts_headers_use_api_key_without_adc(self):
        headers = gemini_tts._cloud_tts_headers("google-key")

        self.assertEqual(
            headers,
            {
                "x-goog-api-key": "google-key",
                "Content-Type": "application/json",
            },
        )

    def test_redis_execution_gate_waits_until_shared_request_finishes(self):
        class FakeRedis:
            def __init__(self):
                self.set_calls = 0
                self.values = {}

            def set(self, key, value, nx=False, px=None):
                self.set_calls += 1
                if self.set_calls == 1:
                    self.values[key] = value
                    return True
                if self.set_calls == 2:
                    return False
                self.values[key] = value
                return True

            def pttl(self, key):
                return 700

            def get(self, key):
                return self.values.get(key)

            def delete(self, key):
                self.values.pop(key, None)

        fallback = aivis_speech.AivisProcessExecutionGate()
        gate = aivis_speech.AivisRedisExecutionGate(
            redis_client=FakeRedis(),
            lease_sec=30.0,
            fallback=fallback,
            poll_sec=0.1,
        )

        with patch("app.services.aivis_speech.time.sleep") as sleep_mock:
            first = gate.acquire("shared-key")
            gate.release("shared-key", first)
            second = gate.acquire("shared-key")

        self.assertIsNotNone(first)
        self.assertIsNotNone(second)
        sleep_mock.assert_called_once()
        self.assertAlmostEqual(sleep_mock.call_args.args[0], 0.7, places=1)


class AudioBriefingTTSServiceTests(unittest.TestCase):
    @patch.dict(os.environ, {"AUDIO_BRIEFING_HEARTBEAT_BASE_URL": "https://api.example.com"})
    def test_heartbeat_loop_posts_bearer_token(self):
        class FakeResponse:
            def raise_for_status(self):
                return None

        class FakeClient:
            def __init__(self):
                self.calls = []

            def __enter__(self):
                return self

            def __exit__(self, exc_type, exc, tb):
                return False

            def post(self, url, headers):
                self.calls.append((url, headers))
                return FakeResponse()

        fake_client = FakeClient()
        loop = AudioBriefingHeartbeatLoop(
            heartbeat_url="https://api.example.com/api/internal/audio-briefings/chunks/00000000-0000-4000-8000-000000000001/heartbeat",
            heartbeat_token="heartbeat-token",
            interval_sec=20.0,
            timeout_sec=10.0,
        )

        with patch("app.services.audio_briefing_tts.httpx.Client", return_value=fake_client):
            loop._send_once()

        self.assertEqual(
            fake_client.calls,
            [
                (
                    "https://api.example.com/api/internal/audio-briefings/chunks/00000000-0000-4000-8000-000000000001/heartbeat",
                    {"Authorization": "Bearer heartbeat-token"},
                )
            ],
        )

    def test_build_aivis_payload_includes_user_dictionary_uuid_and_configured_trailing_silence(self):
        payload = audio_briefing_tts.build_aivis_payload(
            voice_model="model-uuid",
            voice_style="speaker-uuid:1",
            text="hello",
            speech_rate=1.0,
            emotional_intensity=1.0,
            tempo_dynamics=1.0,
            line_break_silence_seconds=0.4,
            chunk_trailing_silence_seconds=1.0,
            pitch=0.0,
            volume_gain=0.0,
            user_dictionary_uuid="5b6f7aa3-2c34-4ad7-aad0-4e1d683d7861",
        )

        self.assertEqual(payload["user_dictionary_uuid"], "5b6f7aa3-2c34-4ad7-aad0-4e1d683d7861")
        self.assertEqual(payload["trailing_silence_seconds"], 1.0)

    def test_build_aivis_payload_wraps_and_escapes_plain_text_for_ssml(self):
        payload = audio_briefing_tts.build_aivis_payload(
            voice_model="model-uuid",
            voice_style="speaker-uuid:1",
            text="A & B < C > D",
            speech_rate=1.0,
            emotional_intensity=1.0,
            tempo_dynamics=1.0,
            line_break_silence_seconds=0.4,
            chunk_trailing_silence_seconds=1.0,
            pitch=0.0,
            volume_gain=0.0,
        )

        self.assertEqual(payload["text"], "<speak>A &amp; B &lt; C &gt; D</speak>")
        self.assertTrue(payload["use_ssml"])

    def test_build_aivis_payload_normalizes_escaped_and_real_line_breaks(self):
        payload = audio_briefing_tts.build_aivis_payload(
            voice_model="model-uuid",
            voice_style="speaker-uuid:1",
            text="First\\nSecond\\r\\nThird\r\nFourth",
            speech_rate=1.0,
            emotional_intensity=1.0,
            tempo_dynamics=1.0,
            line_break_silence_seconds=0.7,
            chunk_trailing_silence_seconds=1.0,
            pitch=0.0,
            volume_gain=0.0,
        )

        self.assertEqual(payload["text"], "<speak>First\nSecond\nThird\nFourth</speak>")
        self.assertEqual(payload["line_break_silence_seconds"], 0.7)

    def test_build_aivis_payload_preserves_existing_ssml_and_plain_letter_n(self):
        payload = audio_briefing_tts.build_aivis_payload(
            voice_model="model-uuid",
            voice_style="speaker-uuid:1",
            text="<speak>News N\\nNext</speak>",
            speech_rate=1.0,
            emotional_intensity=1.0,
            tempo_dynamics=1.0,
            line_break_silence_seconds=0.4,
            chunk_trailing_silence_seconds=1.0,
            pitch=0.0,
            volume_gain=0.0,
        )

        self.assertEqual(payload["text"], "<speak>News N\nNext</speak>")

    def test_init_reads_aivis_timeout_from_env(self):
        with patch.dict("os.environ", {"AIVIS_TTS_TIMEOUT_SEC": "420"}, clear=False):
            service = AudioBriefingTTSService()

        self.assertEqual(service.aivis_timeout_sec, 420.0)

    def test_resolve_bucket_prefers_explicit_bucket_override(self):
        service = AudioBriefingTTSService()
        service.r2_bucket = "briefings-standard"
        service.r2_ia_bucket = "briefings-ia"

        self.assertEqual(service.resolve_bucket("briefings-ia"), "briefings-ia")

    def test_presign_audio_url_uses_bucket_override(self):
        service = AudioBriefingTTSService()
        service.r2_bucket = "briefings-standard"
        service.r2_ia_bucket = "briefings-ia"

        class FakeClient:
            def generate_presigned_url(self, method, Params, ExpiresIn):
                assert method == "get_object"
                assert Params == {"Bucket": "briefings-ia", "Key": "audio-briefings/job/episode.mp3"}
                assert ExpiresIn == 900
                return "https://signed.example.com/audio.mp3"

        with patch.object(service, "r2_client", return_value=FakeClient()):
            got = service.presign_audio_url("audio-briefings/job/episode.mp3", expires_sec=900, bucket_override="briefings-ia")

        self.assertEqual(got, "https://signed.example.com/audio.mp3")

    def test_delete_objects_uses_bucket_override(self):
        service = AudioBriefingTTSService()
        service.r2_bucket = "briefings-standard"
        service.r2_ia_bucket = "briefings-ia"

        class FakeClient:
            def __init__(self):
                self.calls = []

            def delete_objects(self, Bucket, Delete):
                self.calls.append((Bucket, Delete))
                return {"Deleted": Delete["Objects"]}

        fake_client = FakeClient()

        with patch.object(service, "r2_client", return_value=fake_client):
            deleted = service.delete_objects(["one.mp3", "two.mp3"], bucket_override="briefings-ia")

        self.assertEqual(deleted, 2)
        self.assertEqual(
            fake_client.calls,
            [("briefings-ia", {"Objects": [{"Key": "one.mp3"}, {"Key": "two.mp3"}], "Quiet": True})],
        )

    def test_delete_objects_batches_non_empty_keys(self):
        service = AudioBriefingTTSService()
        service.r2_bucket = "briefings"

        class FakeClient:
            def __init__(self):
                self.calls = []

            def delete_objects(self, Bucket, Delete):
                self.calls.append((Bucket, Delete))
                return {"Deleted": Delete["Objects"]}

        fake_client = FakeClient()

        with patch.object(service, "r2_client", return_value=fake_client):
            deleted = service.delete_objects(["one.mp3", "", "two.mp3", "one.mp3"])

        self.assertEqual(deleted, 2)
        self.assertEqual(
            fake_client.calls,
            [("briefings", {"Objects": [{"Key": "one.mp3"}, {"Key": "two.mp3"}], "Quiet": True})],
        )

    def test_presign_audio_url_uses_r2_client(self):
        service = AudioBriefingTTSService()
        service.r2_bucket = "briefings"

        class FakeClient:
            def generate_presigned_url(self, method, Params, ExpiresIn):
                assert method == "get_object"
                assert Params == {"Bucket": "briefings", "Key": "audio-briefings/job/episode.mp3"}
                assert ExpiresIn == 900
                return "https://signed.example.com/audio.mp3"

        with patch.object(service, "r2_client", return_value=FakeClient()):
            got = service.presign_audio_url("audio-briefings/job/episode.mp3", expires_sec=900)

        self.assertEqual(got, "https://signed.example.com/audio.mp3")

    def test_copy_objects_copies_each_key_between_buckets(self):
        service = AudioBriefingTTSService()
        service.r2_bucket = "briefings-standard"
        service.r2_ia_bucket = "briefings-ia"

        class FakeClient:
            def __init__(self):
                self.calls = []

            def copy_object(self, Bucket, Key, CopySource):
                self.calls.append((Bucket, Key, CopySource))

        fake_client = FakeClient()

        with patch.object(service, "r2_client", return_value=fake_client):
            copied = service.copy_objects(
                source_bucket="briefings-standard",
                target_bucket="briefings-ia",
                object_keys=["one.mp3", "", "two.mp3", "one.mp3"],
            )

        self.assertEqual(copied, 2)
        self.assertEqual(
            fake_client.calls,
            [
                ("briefings-ia", "one.mp3", {"Bucket": "briefings-standard", "Key": "one.mp3"}),
                ("briefings-ia", "two.mp3", {"Bucket": "briefings-standard", "Key": "two.mp3"}),
            ],
        )

    def test_synthesize_and_upload_uses_xai_provider(self):
        service = AudioBriefingTTSService()

        with patch.object(service, "synthesize_single_speaker_audio", return_value=(b"mp3", "audio/mpeg", ".mp3", 12)) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_and_upload(
                    provider="xai",
                    voice_model="voice-1",
                    voice_style="",
                    tts_model="",
                    text="hello",
                    speech_rate=1.0,
                    emotional_intensity=1.0,
                    tempo_dynamics=1.0,
                    line_break_silence_seconds=0.0,
                    chunk_trailing_silence_seconds=0.0,
                    pitch=0.0,
                    volume_gain=0.0,
                    output_object_key="audio/test",
                )

        synth.assert_called_once()
        upload.assert_called_once()
        self.assertEqual(duration_sec, 12)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_and_upload_uses_openai_provider(self):
        service = AudioBriefingTTSService()

        with patch.object(service, "synthesize_single_speaker_audio", return_value=(b"mp3", "audio/mpeg", ".mp3", 12)) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_and_upload(
                    provider="openai",
                    voice_model="alloy",
                    voice_style="",
                    tts_model="gpt-4o-mini-tts",
                    text="hello",
                    speech_rate=1.0,
                    emotional_intensity=1.0,
                    tempo_dynamics=1.0,
                    line_break_silence_seconds=0.0,
                    chunk_trailing_silence_seconds=0.0,
                    pitch=0.0,
                    volume_gain=0.0,
                    output_object_key="audio/test",
                    openai_api_key="openai-key",
                )

        synth.assert_called_once()
        upload.assert_called_once()
        self.assertEqual(duration_sec, 12)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_and_upload_uses_fish_provider(self):
        service = AudioBriefingTTSService()

        with patch.object(service, "synthesize_single_speaker_audio", return_value=(b"mp3", "audio/mpeg", ".mp3", 12)) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_and_upload(
                    provider="fish",
                    voice_model="fish-model-1",
                    voice_style="",
                    tts_model="s2-pro",
                    text="hello",
                    speech_rate=1.0,
                    emotional_intensity=1.0,
                    tempo_dynamics=1.0,
                    line_break_silence_seconds=0.0,
                    chunk_trailing_silence_seconds=0.0,
                    pitch=0.0,
                    volume_gain=0.25,
                    output_object_key="audio/test",
                    fish_api_key="fish-key",
                )

        synth.assert_called_once_with(
            provider="fish",
            persona="",
            voice_id="fish-model-1",
            tts_model="s2-pro",
            text="hello",
            speech_rate=1.0,
            volume_gain=0.25,
            line_break_silence_seconds=0.0,
            pitch=0.0,
            google_api_key=None,
            fish_api_key="fish-key",
            elevenlabs_api_key=None,
            xai_api_key=None,
            openai_api_key=None,
            azure_speech_api_key=None,
            azure_speech_region=None,
        )
        upload.assert_called_once()
        self.assertEqual(duration_sec, 12)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_and_upload_uses_elevenlabs_provider(self):
        service = AudioBriefingTTSService()

        with patch.object(service, "synthesize_single_speaker_audio", return_value=(b"mp3", "audio/mpeg", ".mp3", 14)) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_and_upload(
                    provider="elevenlabs",
                    voice_model="voice-1",
                    voice_style="",
                    tts_model="eleven_multilingual_v2",
                    text="hello",
                    speech_rate=1.0,
                    emotional_intensity=1.0,
                    tempo_dynamics=1.0,
                    line_break_silence_seconds=0.0,
                    chunk_trailing_silence_seconds=0.0,
                    pitch=0.0,
                    volume_gain=0.0,
                    output_object_key="audio/test",
                    elevenlabs_api_key="eleven-key",
                )

        synth.assert_called_once_with(
            provider="elevenlabs",
            persona="",
            voice_id="voice-1",
            tts_model="eleven_multilingual_v2",
            text="hello",
            speech_rate=1.0,
            volume_gain=0.0,
            line_break_silence_seconds=0.0,
            pitch=0.0,
            google_api_key=None,
            fish_api_key=None,
            elevenlabs_api_key="eleven-key",
            xai_api_key=None,
            openai_api_key=None,
            azure_speech_api_key=None,
            azure_speech_region=None,
        )
        upload.assert_called_once()
        self.assertEqual(duration_sec, 14)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_and_upload_dispatches_by_provider_key(self):
        service = AudioBriefingTTSService()
        cases = [
            {
                "provider": "xai",
                "voice_model": "voice-1",
                "tts_model": "",
                "patch_name": "synthesize_single_speaker_audio",
                "call_kwargs": {"xai_api_key": "xai-key"},
            },
            {
                "provider": "openai",
                "voice_model": "alloy",
                "tts_model": "gpt-4o-mini-tts",
                "patch_name": "synthesize_single_speaker_audio",
                "call_kwargs": {"openai_api_key": "openai-key"},
            },
            {
                "provider": "gemini_tts",
                "voice_model": "Kore",
                "tts_model": "gemini-2.5-flash-preview-tts",
                "patch_name": "synthesize_single_speaker_audio",
                "call_kwargs": {"google_api_key": "google-key"},
            },
            {
                "provider": "fish",
                "voice_model": "fish-model-1",
                "tts_model": "s2-pro",
                "patch_name": "synthesize_single_speaker_audio",
                "call_kwargs": {"fish_api_key": "fish-key"},
            },
            {
                "provider": "elevenlabs",
                "voice_model": "voice-1",
                "tts_model": "eleven_multilingual_v2",
                "patch_name": "synthesize_single_speaker_audio",
                "call_kwargs": {"elevenlabs_api_key": "eleven-key"},
            },
        ]

        for case in cases:
            with self.subTest(provider=case["provider"]):
                with patch.object(service, case["patch_name"], return_value=(b"mp3", "audio/mpeg", ".mp3", 12)) as synth:
                    with patch.object(service, "upload_bytes") as upload:
                        object_key, duration_sec = service.synthesize_and_upload(
                            provider=case["provider"],
                            voice_model=case["voice_model"],
                            voice_style="",
                            tts_model=case["tts_model"],
                            text="hello",
                            speech_rate=1.0,
                            emotional_intensity=1.0,
                            tempo_dynamics=1.0,
                            line_break_silence_seconds=0.0,
                            chunk_trailing_silence_seconds=0.0,
                            pitch=0.0,
                            volume_gain=0.0,
                            output_object_key="audio/test",
                            **case["call_kwargs"],
                        )

                synth.assert_called_once()
                upload.assert_called_once()
                self.assertEqual(duration_sec, 12)
                self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_elevenlabs_duo_and_upload_requires_eleven_v3(self):
        service = AudioBriefingTTSService()

        with self.assertRaisesRegex(RuntimeError, "eleven_v3"):
            service.synthesize_elevenlabs_duo_and_upload(
                tts_model="eleven_multilingual_v2",
                host_persona="editor",
                partner_persona="analyst",
                host_voice_model="host-voice",
                partner_voice_model="partner-voice",
                section_type="article",
                turns=[
                    {"speaker": "host", "text": "最初の話題です。"},
                    {"speaker": "partner", "text": "補足します。"},
                ],
                output_object_key="audio/test",
                api_key_override="eleven-key",
            )

    def test_synthesize_elevenlabs_duo_and_upload_uses_dialogue_tts(self):
        service = AudioBriefingTTSService()

        with patch("app.services.audio_briefing_tts.synthesize_elevenlabs_dialogue_tts", return_value=(b"mp3", "audio/mpeg", ".mp3", 16)) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_elevenlabs_duo_and_upload(
                    tts_model="eleven_v3",
                    host_persona="editor",
                    partner_persona="analyst",
                    host_voice_model="host-voice",
                    partner_voice_model="partner-voice",
                    section_type="article",
                    turns=[
                        {"speaker": "host", "text": "最初の話題です。"},
                        {"speaker": "partner", "text": "補足します。"},
                    ],
                    output_object_key="audio/test",
                    api_key_override="eleven-key",
                )

        synth.assert_called_once_with(
            endpoint=service.elevenlabs_tts_endpoint,
            api_key="eleven-key",
            model="eleven_v3",
            turns=[
                {"text": "最初の話題です。", "voice_id": "host-voice"},
                {"text": "補足します。", "voice_id": "partner-voice"},
            ],
            timeout_sec=service.elevenlabs_timeout_sec,
        )
        upload.assert_called_once()
        self.assertEqual(duration_sec, 16)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_openai_audio_uses_current_openai_payload_shape(self):
        captured: dict[str, object] = {}
        service = AudioBriefingTTSService()

        def fake_post(url, headers=None, json=None, timeout=None):
            captured["url"] = url
            captured["headers"] = headers
            captured["json"] = json
            captured["timeout"] = timeout
            request = httpx.Request("POST", url)
            return httpx.Response(200, content=b"audio", request=request)

        with patch("app.services.openai_tts.httpx.post", side_effect=fake_post):
            audio_bytes, content_type, suffix, duration_sec = service.synthesize_single_speaker_audio(
                provider="openai",
                persona="",
                voice_id="alloy",
                tts_model="gpt-4o-mini-tts",
                text="summary text",
                speech_rate=1.0,
                volume_gain=0.0,
                openai_api_key="openai-key",
            )

        self.assertEqual(audio_bytes, b"audio")
        self.assertEqual(content_type, "audio/mpeg")
        self.assertEqual(suffix, ".mp3")
        self.assertEqual(duration_sec, 1)
        self.assertEqual(captured["url"], "https://api.openai.com/v1/audio/speech")
        self.assertEqual(captured["headers"], {"Authorization": "Bearer openai-key"})
        self.assertEqual(
            captured["json"],
            {
                "model": "gpt-4o-mini-tts",
                "voice": "alloy",
                "input": "summary text",
                "language": "ja",
                "response_format": "mp3",
            },
        )

    def test_synthesize_gemini_audio_uses_gemini_speech_generation_payload(self):
        service = AudioBriefingTTSService()
        with patch("app.services.gemini_tts.synthesize_gemini_cloud_tts", return_value=(b"mp3", "audio/mpeg", ".mp3", 1)) as synth:
            audio_bytes, content_type, suffix, duration_sec = service.synthesize_single_speaker_audio(
                provider="gemini_tts",
                persona="editor",
                voice_id="Kore",
                tts_model="gemini-2.5-flash-tts",
                text="summary text",
                speech_rate=0.95,
                volume_gain=0.0,
                google_api_key=None,
            )

        synth.assert_called_once_with(
            model="gemini-2.5-flash-tts",
            voice_name="Kore",
            prompt="あなたは音声ブリーフィング番組を担当するAIナビゲーターです。\n以下のペルソナ指示を反映しつつ、日本語で自然に読み上げてください。\nトーン指示: 落ち着いた編集者として、重要度と意味合いを端正に語る。\n話し方指示: 静かで端正な語り口。言い切りは落ち着いていて、余計に煽らない。\n読み上げ速度は通常の約0.95倍を目安に、自然さを保ってください。\n原稿は改変しないでください。追加説明や要約は入れないでください。\n\nsummary text",
            text="summary text",
            api_key=None,
        )
        self.assertEqual(content_type, "audio/mpeg")
        self.assertEqual(suffix, ".mp3")
        self.assertEqual(duration_sec, 1)
        self.assertEqual(audio_bytes, b"mp3")

    def test_synthesize_and_upload_uses_gemini_provider_with_persona(self):
        service = AudioBriefingTTSService()

        with patch.object(service, "synthesize_single_speaker_audio", return_value=(b"mp3", "audio/mpeg", ".mp3", 12)) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_and_upload(
                    provider="gemini_tts",
                    voice_model="Kore",
                    voice_style="",
                    persona="editor",
                    tts_model="gemini-2.5-flash-tts",
                    text="hello",
                    speech_rate=1.0,
                    emotional_intensity=1.0,
                    tempo_dynamics=1.0,
                    line_break_silence_seconds=0.0,
                    chunk_trailing_silence_seconds=0.0,
                    pitch=0.0,
                    volume_gain=0.0,
                    output_object_key="audio/test",
                    google_api_key=None,
                )

        synth.assert_called_once_with(
            provider="gemini_tts",
            persona="editor",
            voice_id="Kore",
            tts_model="gemini-2.5-flash-tts",
            text="hello",
            speech_rate=1.0,
            volume_gain=0.0,
            line_break_silence_seconds=0.0,
            pitch=0.0,
            google_api_key=None,
            fish_api_key=None,
            elevenlabs_api_key=None,
            xai_api_key=None,
            openai_api_key=None,
            azure_speech_api_key=None,
            azure_speech_region=None,
        )
        upload.assert_called_once()
        self.assertEqual(duration_sec, 12)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_fish_duo_and_upload_uses_multi_speaker_payload(self):
        service = AudioBriefingTTSService()

        with patch(
            "app.services.audio_briefing_tts.synthesize_fish_multi_speaker_tts",
            return_value=(b"mp3", "audio/mpeg", ".mp3", 18),
        ) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_fish_duo_and_upload(
                    tts_model="s2-pro",
                    host_persona="snark",
                    partner_persona="analyst",
                    host_voice_model="fish-host",
                    partner_voice_model="fish-partner",
                    section_type="article",
                    turns=[
                        {"speaker": "host", "text": "冒頭です"},
                        {"speaker": "partner", "text": "補足です"},
                    ],
                    output_object_key="audio/test",
                    api_key_override="fish-key",
                )

        synth.assert_called_once_with(
            model="s2-pro",
            host_voice_name="fish-host",
            partner_voice_name="fish-partner",
            turns=[
                {"speaker": "host", "text": "冒頭です"},
                {"speaker": "partner", "text": "補足です"},
            ],
            api_key="fish-key",
            timeout_sec=service.fish_timeout_sec,
        )
        upload.assert_called_once()
        self.assertEqual(duration_sec, 18)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_fish_duo_and_upload_passes_preprocessed_text(self):
        service = AudioBriefingTTSService()

        with patch(
            "app.services.audio_briefing_tts.synthesize_fish_multi_speaker_tts",
            return_value=(b"mp3", "audio/mpeg", ".mp3", 18),
        ) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_fish_duo_and_upload(
                    tts_model="s2-pro",
                    host_persona="snark",
                    partner_persona="analyst",
                    host_voice_model="fish-host",
                    partner_voice_model="fish-partner",
                    section_type="article",
                    turns=[
                        {"speaker": "host", "text": "冒頭です"},
                        {"speaker": "partner", "text": "補足です"},
                    ],
                    preprocessed_text="<|speaker:0|>[自然に]冒頭です<|speaker:1|>[落ち着いて]補足です",
                    output_object_key="audio/test",
                    api_key_override="fish-key",
                )

        synth.assert_called_once_with(
            model="s2-pro",
            host_voice_name="fish-host",
            partner_voice_name="fish-partner",
            turns=[
                {"speaker": "host", "text": "冒頭です"},
                {"speaker": "partner", "text": "補足です"},
            ],
            text="<|speaker:0|>[自然に]冒頭です<|speaker:1|>[落ち着いて]補足です",
            api_key="fish-key",
            timeout_sec=service.fish_timeout_sec,
        )
        upload.assert_called_once()
        self.assertEqual(duration_sec, 18)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_gemini_duo_and_upload_uses_multi_speaker_payload(self):
        service = AudioBriefingTTSService()

        with patch(
            "app.services.audio_briefing_tts.synthesize_gemini_multi_speaker_tts",
            return_value=(b"mp3", "audio/mpeg", ".mp3", 18),
        ) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_gemini_duo_and_upload(
                    tts_model="gemini-2.5-flash-tts",
                    host_persona="snark",
                    partner_persona="analyst",
                    host_voice_model="Kore",
                    partner_voice_model="Fenrir",
                    section_type="article",
                    turns=[
                        {"speaker": "host", "text": "冒頭です"},
                        {"speaker": "partner", "text": "補足です"},
                    ],
                    output_object_key="audio/test",
                    api_key_override=None,
                )

        synth.assert_called_once_with(
            model="gemini-2.5-flash-tts",
            host_voice_name="Kore",
            partner_voice_name="Fenrir",
            host_persona="snark",
            partner_persona="analyst",
            section_type="article",
            turns=[
                {"speaker": "host", "text": "冒頭です"},
                {"speaker": "partner", "text": "補足です"},
            ],
            api_key=None,
        )
        upload.assert_called_once()
        self.assertEqual(duration_sec, 18)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_and_upload_uses_azure_speech_provider(self):
        service = AudioBriefingTTSService()

        with patch.object(service, "synthesize_single_speaker_audio", return_value=(b"mp3", "audio/mpeg", ".mp3", 11)) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_and_upload(
                    provider="azure_speech",
                    voice_model="ja-JP-NanamiNeural",
                    voice_style="",
                    tts_model="",
                    text="hello",
                    speech_rate=1.05,
                    emotional_intensity=1.0,
                    tempo_dynamics=1.0,
                    line_break_silence_seconds=0.5,
                    chunk_trailing_silence_seconds=0.0,
                    pitch=0.2,
                    volume_gain=0.1,
                    output_object_key="audio/test",
                    azure_speech_api_key="azure-key",
                    azure_speech_region="japaneast",
                )

        synth.assert_called_once_with(
            provider="azure_speech",
            persona="",
            voice_id="ja-JP-NanamiNeural",
            tts_model="",
            text="hello",
            speech_rate=1.05,
            volume_gain=0.1,
            line_break_silence_seconds=0.5,
            pitch=0.2,
            google_api_key=None,
            fish_api_key=None,
            elevenlabs_api_key=None,
            xai_api_key=None,
            openai_api_key=None,
            azure_speech_api_key="azure-key",
            azure_speech_region="japaneast",
        )
        upload.assert_called_once()
        self.assertEqual(duration_sec, 11)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_azure_speech_duo_and_upload_uses_duo_payload(self):
        service = AudioBriefingTTSService()

        with patch("app.services.audio_briefing_tts.synthesize_azure_speech_duo_tts", return_value=(b"mp3", "audio/mpeg", ".mp3", 19)) as synth:
            with patch.object(service, "upload_bytes") as upload:
                object_key, duration_sec = service.synthesize_azure_speech_duo_and_upload(
                    host_voice_model="ja-JP-NanamiNeural",
                    partner_voice_model="ja-JP-KeitaNeural",
                    turns=[
                        {"speaker": "host", "text": "冒頭です"},
                        {"speaker": "partner", "text": "補足です"},
                    ],
                    output_object_key="audio/test",
                    speech_rate=1.05,
                    line_break_silence_seconds=0.5,
                    pitch=0.2,
                    volume_gain=0.1,
                    api_key_override="azure-key",
                    region_override="japaneast",
                )

        synth.assert_called_once_with(
            region="japaneast",
            api_key="azure-key",
            host_voice_name="ja-JP-NanamiNeural",
            partner_voice_name="ja-JP-KeitaNeural",
            turns=[
                {"speaker": "host", "text": "冒頭です"},
                {"speaker": "partner", "text": "補足です"},
            ],
            preprocessed_text=None,
            speech_rate=1.05,
            line_break_silence_seconds=0.5,
            pitch=0.2,
            volume_gain=0.1,
            timeout_sec=service.azure_speech_timeout_sec,
        )
        upload.assert_called_once()
        self.assertEqual(duration_sec, 19)
        self.assertTrue(object_key.endswith(".mp3"))

    def test_synthesize_aivis_audio_uses_exponential_backoff_after_429(self):
        service = AudioBriefingTTSService()
        service.aivis_tts_endpoint = "https://example.test/v1/tts/synthesize"
        service.aivis_retry_attempts = 3
        service.aivis_retry_fallback_sec = 9.0

        class FakeResponse:
            def __init__(self, status_code: int, content: bytes = b"", headers: dict | None = None):
                self.status_code = status_code
                self.content = content
                self.headers = headers or {}
                self.text = "rate limited" if status_code == 429 else "ok"

            def raise_for_status(self):
                if self.status_code >= 400:
                    request = httpx.Request("POST", "https://example.test/v1/tts/synthesize")
                    response = httpx.Response(self.status_code, request=request, headers=self.headers, text=self.text)
                    raise httpx.HTTPStatusError("boom", request=request, response=response)

        class FakeClient:
            def __init__(self):
                self.calls = 0

            def __enter__(self):
                return self

            def __exit__(self, exc_type, exc, tb):
                return False

            def post(self, url, json, headers):
                self.calls += 1
                if self.calls < 3:
                    return FakeResponse(429)
                return FakeResponse(200, content=b"mp3-bytes")

        fake_client = FakeClient()

        with (
            patch("app.services.aivis_speech.httpx.Client", return_value=fake_client),
            patch("app.services.aivis_speech.probe_duration_seconds", return_value=12),
            patch.object(aivis_speech.AIVIS_RATE_LIMITER, "acquire") as acquire_mock,
            patch("app.services.aivis_speech.time.sleep") as sleep_mock,
        ):
            audio_bytes, content_type, suffix, duration_sec = service.synthesize_aivis_audio(
                voice_model="model-uuid",
                voice_style="speaker-uuid:0",
                text="hello",
                speech_rate=1.0,
                emotional_intensity=1.0,
                tempo_dynamics=1.0,
                line_break_silence_seconds=0.4,
                chunk_trailing_silence_seconds=1.0,
                pitch=0.0,
                volume_gain=0.0,
                user_dictionary_uuid=None,
                api_key_override="key",
            )

        self.assertEqual(audio_bytes, b"mp3-bytes")
        self.assertEqual(content_type, "audio/mpeg")
        self.assertEqual(suffix, ".mp3")
        self.assertEqual(duration_sec, 12)
        self.assertEqual(fake_client.calls, 3)
        self.assertEqual(acquire_mock.call_count, 3)
        self.assertEqual([call.args[0] for call in sleep_mock.call_args_list], [9.0, 18.0])

    def test_synthesize_aivis_audio_retries_after_504(self):
        service = AudioBriefingTTSService()
        service.aivis_tts_endpoint = "https://example.test/v1/tts/synthesize"
        service.aivis_retry_attempts = 2
        service.aivis_retry_fallback_sec = 9.0

        class FakeResponse:
            def __init__(self, status_code: int, content: bytes = b"", headers: dict | None = None):
                self.status_code = status_code
                self.content = content
                self.headers = headers or {}
                self.text = "gateway timeout" if status_code == 504 else "ok"

            def raise_for_status(self):
                if self.status_code >= 400:
                    request = httpx.Request("POST", "https://example.test/v1/tts/synthesize")
                    response = httpx.Response(self.status_code, request=request, headers=self.headers, text=self.text)
                    raise httpx.HTTPStatusError("boom", request=request, response=response)

        class FakeClient:
            def __init__(self):
                self.calls = 0

            def __enter__(self):
                return self

            def __exit__(self, exc_type, exc, tb):
                return False

            def post(self, url, json, headers):
                self.calls += 1
                if self.calls == 1:
                    return FakeResponse(504)
                return FakeResponse(200, content=b"mp3-bytes")

        fake_client = FakeClient()

        with (
            patch("app.services.aivis_speech.httpx.Client", return_value=fake_client),
            patch("app.services.aivis_speech.probe_duration_seconds", return_value=12),
            patch.object(aivis_speech.AIVIS_RATE_LIMITER, "acquire"),
            patch("app.services.aivis_speech.time.sleep") as sleep_mock,
        ):
            audio_bytes, content_type, suffix, duration_sec = service.synthesize_aivis_audio(
                voice_model="model-uuid",
                voice_style="speaker-uuid:0",
                text="hello",
                speech_rate=1.0,
                emotional_intensity=1.0,
                tempo_dynamics=1.0,
                line_break_silence_seconds=0.4,
                chunk_trailing_silence_seconds=1.0,
                pitch=0.0,
                volume_gain=0.0,
                user_dictionary_uuid=None,
                api_key_override="key",
            )

        self.assertEqual(audio_bytes, b"mp3-bytes")
        self.assertEqual(content_type, "audio/mpeg")
        self.assertEqual(suffix, ".mp3")
        self.assertEqual(duration_sec, 12)
        self.assertEqual(fake_client.calls, 2)
        self.assertEqual([call.args[0] for call in sleep_mock.call_args_list], [9.0])

    def test_synthesize_aivis_audio_does_not_use_synthesis_gate(self):
        service = AudioBriefingTTSService()
        service.aivis_tts_endpoint = "https://example.test/v1/tts/synthesize"

        class FakeResponse:
            status_code = 200
            content = b"mp3-bytes"
            headers = {}
            text = "ok"

            def raise_for_status(self):
                return None

        class FakeClient:
            def __enter__(self):
                return self

            def __exit__(self, exc_type, exc, tb):
                return False

            def post(self, url, json, headers):
                return FakeResponse()

        with (
            patch("app.services.aivis_speech.httpx.Client", return_value=FakeClient()),
            patch("app.services.aivis_speech.probe_duration_seconds", return_value=12),
            patch.object(aivis_speech.AIVIS_RATE_LIMITER, "acquire"),
            patch.object(aivis_speech.AIVIS_SYNTHESIS_GATE, "acquire") as gate_acquire_mock,
            patch.object(aivis_speech.AIVIS_SYNTHESIS_GATE, "release") as gate_release_mock,
        ):
            audio_bytes, content_type, suffix, duration_sec = service.synthesize_aivis_audio(
                voice_model="model-uuid",
                voice_style="speaker-uuid:0",
                text="hello",
                speech_rate=1.0,
                emotional_intensity=1.0,
                tempo_dynamics=1.0,
                line_break_silence_seconds=0.4,
                chunk_trailing_silence_seconds=1.0,
                pitch=0.0,
                volume_gain=0.0,
                user_dictionary_uuid=None,
                api_key_override="key",
            )

        self.assertEqual(audio_bytes, b"mp3-bytes")
        self.assertEqual(content_type, "audio/mpeg")
        self.assertEqual(suffix, ".mp3")
        self.assertEqual(duration_sec, 12)
        gate_acquire_mock.assert_not_called()
        gate_release_mock.assert_not_called()


if __name__ == "__main__":
    unittest.main()
