ALTER TABLE eval_production_baselines
  DROP CONSTRAINT eval_production_baselines_metric_key_check,
  ALTER COLUMN pass_count DROP NOT NULL,
  ALTER COLUMN pass_rate DROP NOT NULL,
  ADD COLUMN detailed_review_logs bigint,
  ADD COLUMN logs_per_100_articles double precision,
  ADD CONSTRAINT eval_production_baselines_metric_key_check
    CHECK (metric_key IN ('pass_rate','escalation_requested_rate','detailed_review_records_per_100_articles')),
  ADD CONSTRAINT eval_production_baselines_metric_values_check CHECK (
    (metric_key='detailed_review_records_per_100_articles'
      AND pass_count IS NULL AND pass_rate IS NULL
      AND detailed_review_logs IS NOT NULL AND detailed_review_logs>=0
      AND logs_per_100_articles IS NOT NULL AND logs_per_100_articles>=0)
    OR (metric_key IN ('pass_rate','escalation_requested_rate')
      AND pass_count IS NOT NULL AND pass_rate IS NOT NULL
      AND detailed_review_logs IS NULL AND logs_per_100_articles IS NULL)
  );
