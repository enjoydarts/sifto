import test from "node:test";
import assert from "node:assert/strict";

import { buildOptionsForChatModel, buildOptionsForPurpose, buildUnavailableSelectedModelWarnings } from "./llm-model-options.ts";
import { inferProviderLabelFromModelID } from "./llm-provider-metadata.ts";

const t = (key, fallback) => fallback ?? key;

test("long-context pricing inherits omitted base rates and allows models without caching", () => {
  const catalog = {
    chat_models: [
      { id: "cached-model", provider: "alibaba", available_purposes: ["summary"], pricing: {
        input_per_mtok_usd: 1, output_per_mtok_usd: 2, cache_read_per_mtok_usd: 0.1,
        long_context: { input_token_threshold: 100, input_per_mtok_usd: 3 },
      } },
      { id: "uncached-model", provider: "alibaba", available_purposes: ["summary"], pricing: {
        input_per_mtok_usd: 1, output_per_mtok_usd: 2,
        long_context: { input_token_threshold: 100, input_per_mtok_usd: 3, output_per_mtok_usd: 4 },
      } },
      { id: "free-cache-model", provider: "alibaba", available_purposes: ["summary"], pricing: {
        input_per_mtok_usd: 1, output_per_mtok_usd: 2, cache_read_per_mtok_usd: 0.1,
        long_context: { input_token_threshold: 100, cache_read_per_mtok_usd: 0 },
      } },
    ],
    embedding_models: [],
  };
  const translate = (key) => key === "settings.modelGuide.longContextPrice"
    ? "Above {threshold}: in {input} / out {output} / cached in {cacheRead}" : key;
  const options = buildOptionsForPurpose(catalog, "summary", undefined, translate);
  assert.match(options[0].note, /Above 100: in \$3 \/ out \$2 \/ cached in \$0\.1/);
  assert.match(options[1].note, /Above 100: in \$3 \/ out \$4 \/ cached in -/);
  assert.match(options[2].note, /Above 100: in \$1 \/ out \$2 \/ cached in \$0/);
});

test("Otari catalog IDs retain provider identity and show fetched prices", () => {
  const catalog = {
    chat_models: [{
      id: "otari::openai/gpt-oss-120b",
      provider: "otari",
      available_purposes: ["summary"],
      pricing: {
        input_per_mtok_usd: 0.15,
        output_per_mtok_usd: 0.6,
        cache_read_per_mtok_usd: 0.05,
      },
    }],
    embedding_models: [],
  };
  const [option] = buildOptionsForPurpose(catalog, "summary", undefined, t);
  assert.equal(option.value, "otari::openai/gpt-oss-120b");
  assert.equal(option.provider, "Otari.ai");
  assert.equal(option.selectedLabel, "Otari.ai / openai/gpt-oss-120b");
  assert.match(option.note, /cached in \$0\.05/);
  assert.match(option.note, /in \$0\.15/);
  assert.match(option.note, /out \$0\.6/);
  assert.equal(inferProviderLabelFromModelID(option.value, t), "Otari.ai");
});

test("buildOptionsForPurpose keeps featherless unavailable and removed models visible but disabled", () => {
  const catalog = {
    chat_models: [
      {
        id: "featherless::available-model",
        provider: "featherless",
        available_purposes: ["summary"],
        pricing: null,
        availability: "available",
      },
      {
        id: "featherless::gated-model",
        provider: "featherless",
        available_purposes: ["summary"],
        pricing: null,
        availability: "unavailable",
        raw_availability: "not_on_plan",
        reason: "not_on_plan",
        available_on_current_plan: false,
      },
      {
        id: "featherless::removed-model",
        provider: "featherless",
        available_purposes: ["summary"],
        pricing: null,
        availability: "removed",
        raw_availability: "removed",
        reason: "removed",
      },
    ],
    embedding_models: [],
  };

  const options = buildOptionsForPurpose(catalog, "summary", undefined, t);
  assert.equal(options.length, 3);
  assert.deepEqual(
    options.map((option) => ({
      value: option.value,
      disabled: option.disabled ?? false,
      badge: option.badge ?? null,
    })),
    [
      { value: "featherless::available-model", disabled: false, badge: null },
      { value: "featherless::gated-model", disabled: true, badge: "Unavailable" },
      { value: "featherless::removed-model", disabled: true, badge: "Removed" },
    ],
  );
});

test("buildOptionsForChatModel marks featherless unavailable and removed entries", () => {
  const catalog = {
    chat_models: [
      {
        id: "featherless::gated-model",
        provider: "featherless",
        available_purposes: ["summary"],
        pricing: null,
        availability: "unavailable",
        raw_availability: "not_on_plan",
        reason: "not_on_plan",
      },
      {
        id: "featherless::removed-model",
        provider: "featherless",
        available_purposes: ["summary"],
        pricing: null,
        availability: "removed",
        raw_availability: "removed",
        reason: "removed",
      },
    ],
    embedding_models: [],
  };

  const options = buildOptionsForChatModel(catalog, undefined, t);
  assert.equal(options[0].disabled, true);
  assert.equal(options[0].badge, "Unavailable");
  assert.equal(options[1].disabled, true);
  assert.equal(options[1].badge, "Removed");
});

test("buildOptionsForChatModel identifies a missing MiMo V2.6 model as Xiaomi MiMo", () => {
  const [option] = buildOptionsForChatModel(null, "mimo-v2.6-pro", t);

  assert.equal(option.provider, "Xiaomi MiMo");
  assert.equal(option.label, "MiMo-V2.6-Pro");
  assert.equal(option.selectedLabel, "Xiaomi MiMo / MiMo-V2.6-Pro");
});

test("buildOptionsForPurpose formats DeepInfra entries with provider label and pricing", () => {
  const catalog = {
    chat_models: [
      {
        id: "deepinfra::meta-llama/Llama-4-Scout",
        provider: "deepinfra",
        available_purposes: ["summary"],
        pricing: {
          input_per_mtok_usd: 0.12,
          output_per_mtok_usd: 0.34,
          cache_read_per_mtok_usd: 0,
        },
      },
    ],
    embedding_models: [],
  };

  const [option] = buildOptionsForPurpose(catalog, "summary", undefined, t);
  assert.equal(option.provider, "DeepInfra");
  assert.equal(option.label, "meta-llama/Llama-4-Scout");
  assert.equal(option.selectedLabel, "DeepInfra / meta-llama/Llama-4-Scout");
  assert.equal(option.note, "in $0.12 / out $0.34 / 1M tok");
});

test("buildOptionsForPurpose formats cache read pricing before input and output pricing", () => {
  const catalog = {
    chat_models: [
      {
        id: "deepinfra::meta-llama/Llama-4-Scout",
        provider: "deepinfra",
        available_purposes: ["summary"],
        pricing: {
          input_per_mtok_usd: 0.14,
          output_per_mtok_usd: 0.28,
          cache_read_per_mtok_usd: 0.028,
        },
      },
    ],
    embedding_models: [],
  };

  const [option] = buildOptionsForPurpose(catalog, "summary", undefined, t);
  assert.equal(option.note, "cached in $0.028 / in $0.14 / out $0.28 / 1M tok");
});

test("buildOptionsForPurpose hides unavailable OpenRouter models unless currently selected", () => {
  const catalog = {
    chat_models: [
      {
        id: "openrouter::available-model",
        provider: "openrouter",
        available_purposes: ["summary"],
        pricing: null,
        capabilities: { supports_structured_output: true },
      },
      {
        id: "openrouter::unavailable-model",
        provider: "openrouter",
        available_purposes: ["summary"],
        pricing: null,
        capabilities: { supports_structured_output: false },
      },
    ],
    embedding_models: [],
  };

  const options = buildOptionsForPurpose(catalog, "summary", undefined, t);
  assert.deepEqual(options.map((option) => option.value), ["openrouter::available-model"]);
});

test("buildOptionsForPurpose keeps selected unavailable OpenRouter model visible but disabled", () => {
  const catalog = {
    chat_models: [
      {
        id: "openrouter::unavailable-model",
        provider: "openrouter",
        available_purposes: ["summary"],
        pricing: null,
        capabilities: { supports_structured_output: false },
      },
    ],
    embedding_models: [],
  };

  const [option] = buildOptionsForPurpose(catalog, "summary", "openrouter::unavailable-model", t);
  assert.equal(option.value, "openrouter::unavailable-model");
  assert.equal(option.disabled, true);
  assert.equal(option.badge, "Unavailable");
});

test("removed OpenAI models stay visible only when selected and show a reselect warning", () => {
  const model = {
    id: "gpt-5",
    provider: "openai",
    available_purposes: [],
    highlights: ["removed"],
    pricing: { input_per_mtok_usd: 1, output_per_mtok_usd: 2 },
  };
  const catalog = { chat_models: [model], embedding_models: [] };

  assert.deepEqual(buildOptionsForPurpose(catalog, "summary", undefined, t), []);
  const [selected] = buildOptionsForPurpose(catalog, "summary", "gpt-5", t);
  assert.equal(selected.value, "gpt-5");
  assert.equal(selected.disabled, true);
  assert.equal(selected.badge, "Removed");
  assert.equal(buildUnavailableSelectedModelWarnings(catalog, { summary: "gpt-5" }, t).length, 1);
});

test("buildOptionsForPurpose keeps missing selected DeepInfra model visible with provider fallback", () => {
  const options = buildOptionsForPurpose(
    { chat_models: [], embedding_models: [] },
    "summary",
    "deepinfra::Qwen/Qwen3-32B",
    t,
  );

  assert.equal(options.length, 1);
  assert.equal(options[0].provider, "DeepInfra");
  assert.equal(options[0].selectedLabel, "DeepInfra / Qwen/Qwen3-32B");
});
