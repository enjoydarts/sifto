DELETE FROM eval_change_points WHERE metric_key='review_workload_shift';
DELETE FROM eval_production_baselines WHERE metric_key='detailed_review_records_per_100_articles';

ALTER TABLE eval_production_baselines
  DROP CONSTRAINT eval_production_baselines_metric_values_check,
  DROP CONSTRAINT eval_production_baselines_metric_key_check,
  DROP COLUMN detailed_review_logs,
  DROP COLUMN logs_per_100_articles,
  ALTER COLUMN pass_count SET NOT NULL,
  ALTER COLUMN pass_rate SET NOT NULL,
  ADD CONSTRAINT eval_production_baselines_metric_key_check
    CHECK (metric_key IN ('pass_rate','escalation_requested_rate'));
