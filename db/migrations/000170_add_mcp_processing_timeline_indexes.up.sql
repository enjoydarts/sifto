CREATE INDEX IF NOT EXISTS idx_items_visible_fetched_at
  ON items (fetched_at DESC)
  WHERE fetched_at IS NOT NULL AND deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_item_facts_extracted_at
  ON item_facts (extracted_at DESC)
  WHERE extracted_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_item_summaries_summarized_at
  ON item_summaries (summarized_at DESC)
  WHERE summarized_at IS NOT NULL;
