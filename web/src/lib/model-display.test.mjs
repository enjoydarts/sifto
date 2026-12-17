import test from "node:test";
import assert from "node:assert/strict";

import { formatModelDisplayName, providerLabel } from "./model-display.ts";

test("formatModelDisplayName formats Mistral Large 4 consistently", () => {
  assert.equal(formatModelDisplayName("mistral-large-4"), "Mistral Large 4");
});

test("formatModelDisplayName formats Xiaomi MiMo models with branded casing", () => {
  assert.equal(formatModelDisplayName("mimo-v2-pro"), "MiMo-V2-Pro");
  assert.equal(formatModelDisplayName("mimo-v2-omni"), "MiMo-V2-Omni");
  assert.equal(formatModelDisplayName("mimo-v2.6-pro"), "MiMo-V2.6-Pro");
  assert.equal(formatModelDisplayName("mimo-v2.6-flash"), "MiMo-V2.6-Flash");
});

test("providerLabel formats Xiaomi MiMo provider labels consistently", () => {
  assert.equal(providerLabel("xiaomi_mimo"), "Xiaomi MiMo");
  assert.equal(providerLabel("xiaomi_mimo_token_plan"), "Xiaomi MiMo (TokenPlan)");
});

test("providerLabel formats Featherless consistently", () => {
  assert.equal(providerLabel("featherless"), "Featherless.ai");
});

test("providerLabel formats DeepInfra consistently", () => {
  assert.equal(providerLabel("deepinfra"), "DeepInfra");
});

test("Otari uses the same brand label for provider IDs and saved model labels", () => {
  assert.equal(providerLabel("otari"), "Otari.ai");
  assert.equal(providerLabel("OTARI.AI"), "Otari.ai");
  assert.equal(providerLabel("otari::vendor/model"), "Otari.ai");
  assert.equal(formatModelDisplayName("otari::nebius:vendor/model"), "nebius:vendor/model");
  assert.equal(formatModelDisplayName("otari / otari::vendor/model"), "Otari.ai / vendor/model");
});

test("providerLabel formats Jev with branded casing", () => {
  assert.equal(providerLabel("jev"), "Jev");
});

test("formatModelDisplayName strips Featherless alias prefix", () => {
  assert.equal(
    formatModelDisplayName("featherless::Qwen/Qwen3.5-9B"),
    "Qwen/Qwen3.5-9B",
  );
});

test("formatModelDisplayName strips DeepInfra alias prefix", () => {
  assert.equal(
    formatModelDisplayName("deepinfra::meta-llama/Llama-4-Scout"),
    "meta-llama/Llama-4-Scout",
  );
});
