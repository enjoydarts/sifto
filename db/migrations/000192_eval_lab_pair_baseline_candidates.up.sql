-- Pair disagreement references have their own learning window and approval
-- lifecycle. They must not rotate either evaluator's fixed pass-rate baseline.
CREATE TABLE eval_production_pair_baselines (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  evaluation_type text NOT NULL CHECK (evaluation_type IN ('facts','faithfulness')),
  series_key text NOT NULL,
  a_baseline_id uuid NOT NULL REFERENCES eval_production_baselines(id),
  b_baseline_id uuid NOT NULL REFERENCES eval_production_baselines(id),
  period_start date NOT NULL,
  period_end date NOT NULL,
  day_count integer NOT NULL CHECK (day_count >= 7),
  sample_count integer NOT NULL CHECK (sample_count >= 700),
  disagreement_count integer NOT NULL CHECK (disagreement_count >= 0),
  disagreement_rate double precision NOT NULL CHECK (disagreement_rate >= 0 AND disagreement_rate <= 1),
  status text NOT NULL DEFAULT 'pending_review' CHECK (status IN ('pending_review','active','rejected','retired')),
  created_at timestamptz NOT NULL DEFAULT now(),
  reviewed_at timestamptz,
  reviewed_by uuid REFERENCES users(id) ON DELETE SET NULL,
  review_reason text,
  retired_at timestamptz,
  retirement_reason text,
  CHECK (period_end >= period_start)
);
CREATE UNIQUE INDEX eval_one_pending_pair_baseline
  ON eval_production_pair_baselines(user_id,evaluation_type,series_key)
  WHERE status='pending_review';
CREATE UNIQUE INDEX eval_one_active_pair_baseline
  ON eval_production_pair_baselines(user_id,evaluation_type,series_key)
  WHERE status='active';
CREATE INDEX eval_pair_baselines_history_idx
  ON eval_production_pair_baselines(user_id,evaluation_type,series_key,created_at DESC);
