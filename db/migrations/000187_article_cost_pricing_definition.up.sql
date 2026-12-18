ALTER TABLE eval_article_task_cost_baselines
  ADD COLUMN pricing_definition_version text NOT NULL DEFAULT 'v3'
  CHECK (pricing_definition_version IN ('v3','v3.1'));
