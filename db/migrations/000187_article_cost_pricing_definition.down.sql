-- Refuse a schema downgrade that would discard v3.1 audit evidence.
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM eval_article_task_cost_baselines WHERE pricing_definition_version='v3.1') THEN
    RAISE EXCEPTION 'v3.1 evidence must be retained; roll back application code without removing audit columns';
  END IF;
END $$;
ALTER TABLE eval_article_task_cost_baselines DROP COLUMN pricing_definition_version;
