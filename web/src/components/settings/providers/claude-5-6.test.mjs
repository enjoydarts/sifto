import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

import { buildOptionsForPurpose } from "./llm-model-options.ts";
import { enDict } from "../../../i18n/dictionaries/en.ts";
import { jaDict } from "../../../i18n/dictionaries/ja.ts";

const catalog = JSON.parse(readFileSync(new URL("../../../../../shared/llm_catalog.json", import.meta.url), "utf8"));

for (const [locale, dictionary] of [["en", enDict], ["ja", jaDict]]) {
  test(`Claude 5.6 models are selectable with localized guidance in ${locale}`, () => {
    const t = (key, fallback) => dictionary[key] ?? fallback ?? key;
    for (const [model, input, output, cacheRead] of [
      ["claude-opus-5-6", 4, 20, 0.2],
      ["claude-sonnet-5-6", 2, 10, 0.1],
    ]) {
      const entry = catalog.chat_models.find((item) => item.id === model);
      assert.ok(entry);
      assert.ok(entry.highlights.includes("latest"));
      assert.equal(entry.pricing.input_per_mtok_usd, input);
      assert.equal(entry.pricing.output_per_mtok_usd, output);
      assert.equal(entry.pricing.cache_write_per_mtok_usd, input * 1.25);
      assert.equal(entry.pricing.cache_read_per_mtok_usd, cacheRead);
      assert.equal(entry.capabilities.supports_strict_json_schema, false);
      for (const purpose of ["facts", "summary", "digest_cluster_draft", "digest", "ask", "source_suggestion"]) {
        const option = buildOptionsForPurpose(catalog, purpose, undefined, t).find((item) => item.value === model);
        assert.ok(option, `${model} should be available for ${purpose}`);
        assert.equal(option.provider, "Anthropic");
        assert.equal(option.disabled, false);
      }
      assert.ok(dictionary[`settings.modelGuide.comments.${model}`]);
    }

    for (const model of ["claude-opus-5-5", "claude-sonnet-5-5"]) {
      assert.ok(!catalog.chat_models.find((item) => item.id === model).highlights.includes("latest"));
    }
  });
}
