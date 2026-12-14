import test from "node:test";
import assert from "node:assert/strict";

import { buildOpenAITTSModelOptions, isOpenAITTSVoiceCompatible } from "./tts-model-options.ts";

test("OpenAI Realtime model rejects retired speech voices while legacy choices remain compatible", () => {
  const metadata = JSON.stringify({ supported_models: ["tts-1", "gpt-4o-mini-tts"] });
  const nova = { voice_id: "nova", metadata_json: metadata };
  const marin = { voice_id: "marin", metadata_json: metadata };

  assert.equal(isOpenAITTSVoiceCompatible(nova, "gpt-realtime-2.1-mini"), false);
  assert.equal(isOpenAITTSVoiceCompatible({ voice_id: "nova", metadata_json: null }, "gpt-realtime-2.1-mini"), false);
  assert.equal(isOpenAITTSVoiceCompatible(marin, "gpt-realtime-2.1-mini"), true);
  assert.equal(isOpenAITTSVoiceCompatible(nova, "tts-1"), true);
  assert.equal(isOpenAITTSVoiceCompatible({ voice_id: "nova", metadata_json: JSON.stringify({ supported_models: [] }) }, "tts-1"), true);
  assert.ok(buildOpenAITTSModelOptions("tts-1").some((option) => option.value === "tts-1"));
});
