DROP TABLE IF EXISTS eval_change_point_state;
DROP TABLE IF EXISTS eval_change_points;
DROP TABLE IF EXISTS eval_daily_signal_revisions;
DROP TABLE IF EXISTS eval_daily_signals;
DROP FUNCTION IF EXISTS eval_archive_daily_signal_revision();
DROP TABLE IF EXISTS eval_production_baselines;
DROP TABLE IF EXISTS production_evaluation_routes;
DROP TABLE IF EXISTS eval_lab_production_settings;
ALTER TABLE item_quality_evaluations
  DROP COLUMN IF EXISTS dimension_thresholds_json,
  DROP COLUMN IF EXISTS prompt_hash,
  DROP COLUMN IF EXISTS rubric_hash,
  DROP COLUMN IF EXISTS format_hash,
  DROP COLUMN IF EXISTS decision_rules_hash,
  DROP COLUMN IF EXISTS execution_config_hash,
  DROP COLUMN IF EXISTS request_hash,
  DROP COLUMN IF EXISTS comparison_fingerprint;
