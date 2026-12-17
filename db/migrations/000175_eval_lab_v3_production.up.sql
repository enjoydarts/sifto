ALTER TABLE item_quality_evaluations
  ADD COLUMN eval_logical_trigger text,
  ADD COLUMN eval_material_hash text,
  ADD COLUMN eval_pair_planned boolean;

ALTER TABLE eval_daily_signals
  ADD COLUMN confidence_sample_count integer NOT NULL DEFAULT 0,
  ADD COLUMN low_confidence_count integer NOT NULL DEFAULT 0,
  ADD COLUMN decision_reasons jsonb NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE eval_lab_production_settings
  ADD COLUMN cusum_allowance double precision NOT NULL DEFAULT 0.05
    CHECK (cusum_allowance > 0 AND cusum_allowance < 1),
  ADD COLUMN cusum_threshold double precision NOT NULL DEFAULT 0.25
    CHECK (cusum_threshold > 0 AND cusum_threshold <= 10);

ALTER TABLE eval_production_baselines
  ADD COLUMN predecessor_id uuid REFERENCES eval_production_baselines(id) ON DELETE SET NULL;

CREATE TABLE eval_evaluator_pair_days (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  local_date date NOT NULL,
  evaluation_type text NOT NULL CHECK (evaluation_type IN ('facts', 'faithfulness')),
  series_key text NOT NULL,
  as_of timestamptz NOT NULL,
  revision integer NOT NULL DEFAULT 1,
  metrics jsonb NOT NULL,
  PRIMARY KEY (user_id, local_date, evaluation_type, series_key)
);

CREATE TABLE eval_backtest_reports (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  period_start date NOT NULL,
  period_end date NOT NULL CHECK (period_end >= period_start),
  as_of timestamptz NOT NULL,
  report_key text NOT NULL,
  summary jsonb NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, period_start, period_end, as_of, report_key)
);

-- Recomputing identical counts does not move the earliest known cutoff.
-- Otherwise a replay between two identical aggregations loses an observation.
CREATE OR REPLACE FUNCTION eval_archive_daily_signal_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (to_jsonb(OLD) - ARRAY['aggregated_at','revision','baseline_id','baseline_rate','delta_pp'])
        IS DISTINCT FROM (to_jsonb(NEW) - ARRAY['aggregated_at','revision','baseline_id','baseline_rate','delta_pp']) THEN
        INSERT INTO eval_daily_signal_revisions(signal_day_id,revision,aggregation_cutoff,snapshot)
        VALUES (OLD.id,OLD.revision,OLD.aggregated_at,to_jsonb(OLD));
        NEW.revision := OLD.revision + 1;
    ELSE
        NEW.aggregated_at := OLD.aggregated_at;
    END IF;
    RETURN NEW;
END;
$$;
