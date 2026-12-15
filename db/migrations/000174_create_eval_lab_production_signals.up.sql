CREATE TABLE eval_lab_production_settings (
  user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  enabled boolean NOT NULL DEFAULT false,
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by uuid REFERENCES users(id) ON DELETE SET NULL
);

ALTER TABLE item_quality_evaluations
  ADD COLUMN dimension_thresholds_json jsonb NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN prompt_hash text,
  ADD COLUMN rubric_hash text,
  ADD COLUMN format_hash text,
  ADD COLUMN decision_rules_hash text,
  ADD COLUMN execution_config_hash text,
  ADD COLUMN request_hash text,
  ADD COLUMN comparison_fingerprint text;

CREATE TABLE production_evaluation_routes (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  item_id uuid NOT NULL REFERENCES items(id) ON DELETE CASCADE,
  evaluation_type text NOT NULL CHECK (evaluation_type IN ('facts', 'faithfulness')),
  trigger_id text NOT NULL CHECK (length(trigger_id) <= 256),
  attempt_index integer NOT NULL CHECK (attempt_index >= 0),
  routing_attempt_id text NOT NULL UNIQUE,
  routing_config_hash text,
  provider text,
  model_id text,
  decision text NOT NULL CHECK (decision IN ('review_requested', 'continue', 'error', 'unknown')),
  decision_reason text,
  decided_at timestamptz NOT NULL DEFAULT now(),
  detailed_review_job_id text,
  dispatched_at timestamptz,
  completed_at timestamptz,
  completion_status text CHECK (completion_status IS NULL OR completion_status IN ('completed', 'failed', 'unknown')),
  UNIQUE (item_id, evaluation_type, trigger_id, attempt_index)
);

CREATE INDEX production_evaluation_routes_decided_idx
  ON production_evaluation_routes (user_id, evaluation_type, decided_at);
CREATE INDEX production_evaluation_routes_dispatched_idx
  ON production_evaluation_routes (user_id, evaluation_type, dispatched_at);

CREATE TABLE eval_daily_signals (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  signal_source text NOT NULL CHECK (signal_source = 'production'),
  local_date date NOT NULL,
  timezone text NOT NULL DEFAULT 'Asia/Tokyo',
  evaluation_type text NOT NULL CHECK (evaluation_type IN ('facts', 'faithfulness')),
  provider text NOT NULL CHECK (length(provider) <= 128),
  model_id text NOT NULL CHECK (length(model_id) <= 512),
  comparison_fingerprint text NOT NULL CHECK (length(comparison_fingerprint) <= 128),
  baseline_id uuid,
  config_unknown boolean NOT NULL DEFAULT true,
  configuration jsonb NOT NULL DEFAULT '{}'::jsonb,
  valid_count integer NOT NULL DEFAULT 0,
  pass_count integer NOT NULL DEFAULT 0,
  review_count integer NOT NULL DEFAULT 0,
  error_count integer NOT NULL DEFAULT 0,
  pass_rate double precision,
  low_score_count integer NOT NULL DEFAULT 0,
  low_score_rate double precision,
  criterion_distribution jsonb NOT NULL DEFAULT '{}'::jsonb,
  unique_routing_attempts integer NOT NULL DEFAULT 0,
  review_requested_count integer NOT NULL DEFAULT 0,
  direct_continue_count integer NOT NULL DEFAULT 0,
  routing_error_count integer NOT NULL DEFAULT 0,
  routing_unknown_count integer NOT NULL DEFAULT 0,
  review_dispatched_count integer NOT NULL DEFAULT 0,
  review_completed_count integer NOT NULL DEFAULT 0,
  escalation_requested_rate double precision,
  escalation_dispatched_rate double precision,
  escalation_completed_rate double precision,
  followup_coverage double precision,
  avg_cost_usd double precision,
  sample_count integer NOT NULL DEFAULT 0,
  baseline_rate double precision,
  delta_pp double precision,
  aggregation_complete boolean NOT NULL DEFAULT true,
  revision integer NOT NULL DEFAULT 1,
  aggregated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (user_id, signal_source, local_date, timezone, evaluation_type, provider, model_id, comparison_fingerprint)
);

CREATE INDEX eval_daily_signals_series_idx ON eval_daily_signals
  (user_id, signal_source, evaluation_type, provider, model_id, comparison_fingerprint, local_date DESC);

CREATE TABLE eval_daily_signal_revisions (
  signal_day_id uuid NOT NULL REFERENCES eval_daily_signals(id) ON DELETE CASCADE,
  revision integer NOT NULL,
  aggregation_cutoff timestamptz NOT NULL,
  snapshot jsonb NOT NULL,
  PRIMARY KEY (signal_day_id, revision)
);

CREATE FUNCTION eval_archive_daily_signal_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (to_jsonb(OLD) - ARRAY['aggregated_at','revision','baseline_id','baseline_rate','delta_pp'])
        IS DISTINCT FROM (to_jsonb(NEW) - ARRAY['aggregated_at','revision','baseline_id','baseline_rate','delta_pp']) THEN
        INSERT INTO eval_daily_signal_revisions(signal_day_id,revision,aggregation_cutoff,snapshot)
        VALUES (OLD.id,OLD.revision,OLD.aggregated_at,to_jsonb(OLD));
        NEW.revision := OLD.revision + 1;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER eval_archive_daily_signal BEFORE UPDATE ON eval_daily_signals
FOR EACH ROW EXECUTE FUNCTION eval_archive_daily_signal_revision();

CREATE TABLE eval_production_baselines (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  evaluation_type text NOT NULL CHECK (evaluation_type IN ('facts','faithfulness')),
  provider text NOT NULL CHECK (length(provider) <= 128),
  model_id text NOT NULL CHECK (length(model_id) <= 512),
  comparison_fingerprint text NOT NULL CHECK (length(comparison_fingerprint) <= 128),
  metric_key text NOT NULL DEFAULT 'pass_rate' CHECK (metric_key IN ('pass_rate','escalation_requested_rate')),
  config_unknown boolean NOT NULL DEFAULT true,
  baseline_kind text NOT NULL CHECK (baseline_kind IN ('fixed_condition','historical_observation')),
  period_start date NOT NULL,
  period_end date NOT NULL,
  day_count integer NOT NULL CHECK (day_count >= 7),
  sample_count integer NOT NULL CHECK (sample_count >= 30),
  minimum_daily_count integer NOT NULL DEFAULT 100 CHECK (minimum_daily_count > 0),
  minimum_followup_coverage double precision NOT NULL DEFAULT .90 CHECK (minimum_followup_coverage > 0 AND minimum_followup_coverage <= 1),
  pass_count integer NOT NULL,
  pass_rate double precision NOT NULL,
  criterion_metrics jsonb NOT NULL DEFAULT '{}'::jsonb,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','retired')),
  created_by uuid REFERENCES users(id) ON DELETE SET NULL,
  approved_by uuid REFERENCES users(id) ON DELETE SET NULL,
  reason text,
  created_at timestamptz NOT NULL DEFAULT now(),
  activated_at timestamptz,
  retired_at timestamptz,
  CHECK (period_end >= period_start)
);

CREATE UNIQUE INDEX eval_one_active_production_baseline ON eval_production_baselines
  (user_id,evaluation_type,provider,model_id,comparison_fingerprint) WHERE status='active';
CREATE INDEX eval_production_baselines_history_idx ON eval_production_baselines
  (user_id,evaluation_type,provider,model_id,comparison_fingerprint,created_at DESC);
ALTER TABLE eval_daily_signals ADD CONSTRAINT eval_daily_signals_production_baseline_fk
  FOREIGN KEY (baseline_id) REFERENCES eval_production_baselines(id) ON DELETE SET NULL;

CREATE TABLE eval_change_points (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  signal_source text NOT NULL CHECK (signal_source = 'production'),
  series_key text NOT NULL,
  metric_key text NOT NULL,
  criterion_key text,
  baseline_id uuid REFERENCES eval_production_baselines(id) ON DELETE SET NULL,
  detector_version text NOT NULL,
  algorithm text NOT NULL,
  direction text NOT NULL CHECK (direction IN ('up', 'down')),
  suspected_start_day date NOT NULL,
  last_normal_day date,
  detected_at timestamptz NOT NULL DEFAULT now(),
  signal_day_id uuid REFERENCES eval_daily_signals(id) ON DELETE SET NULL,
  pre_rate double precision,
  post_rate double precision,
  delta_pp double precision,
  sample_count integer NOT NULL DEFAULT 0,
  evidence_snapshot jsonb NOT NULL DEFAULT '{}'::jsonb,
  data_gap boolean NOT NULL DEFAULT false,
  confidence_status text NOT NULL DEFAULT 'suspected' CHECK (confidence_status IN ('suspected', 'corroborated', 'inconclusive')),
  state text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'acknowledged', 'resolved')),
  state_reason text,
  state_updated_by uuid REFERENCES users(id) ON DELETE SET NULL,
  state_updated_at timestamptz,
  dedupe_key text NOT NULL UNIQUE
);

CREATE TABLE eval_change_point_state (
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  series_key text NOT NULL,
  detector_version text NOT NULL,
  last_signal_day date,
  cumulative_up double precision NOT NULL DEFAULT 0,
  cumulative_down double precision NOT NULL DEFAULT 0,
  last_zero_day date,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, series_key)
);
