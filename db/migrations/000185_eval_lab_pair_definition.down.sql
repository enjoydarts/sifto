-- Refuse a schema downgrade that would discard v3.1 audit evidence.
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM eval_pair_outcomes) OR EXISTS (SELECT 1 FROM eval_pair_day_snapshots) OR EXISTS (SELECT 1 FROM eval_production_pair_plans) OR EXISTS (SELECT 1 FROM eval_evaluator_pair_days_v31) THEN
    RAISE EXCEPTION 'v3.1 evidence must be retained; roll back application code without removing audit columns';
  END IF;
END $$;
DROP TRIGGER eval_capture_pair_outcome ON item_quality_evaluations;
DROP FUNCTION eval_capture_pair_outcome();
DROP TABLE eval_pair_outcomes;
DROP VIEW eval_current_pair_days, eval_pair_day_history;
DROP TABLE eval_pair_day_snapshots, eval_production_pair_plans, eval_evaluator_pair_days_v31;
ALTER TABLE eval_evaluator_pair_days DROP COLUMN metric_definition_version;
