CREATE TABLE IF NOT EXISTS eval_article_task_cost_baselines (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  purpose text NOT NULL CHECK (purpose IN ('facts','facts_localization','facts_check','facts_check_precheck','faithfulness_check','faithfulness_check_precheck','summary')),
  period_start date NOT NULL,
  period_end date NOT NULL,
  eligible_day_count integer NOT NULL CHECK (eligible_day_count = 7),
  baseline_cost_per_article_usd double precision NOT NULL CHECK (baseline_cost_per_article_usd >= 0),
  baseline_metrics jsonb NOT NULL DEFAULT '{}'::jsonb,
  pricing_signature jsonb NOT NULL DEFAULT '{}'::jsonb,
  daily_values jsonb NOT NULL,
  status text NOT NULL DEFAULT 'pending_review' CHECK (status IN ('pending_review','active','rejected','retired')),
  created_by uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  reviewed_by uuid REFERENCES users(id) ON DELETE SET NULL,
  reviewed_at timestamptz,
  review_reason text,
  CHECK (period_end = period_start + 6),
  CHECK (status <> 'active' OR (reviewed_at IS NOT NULL AND reviewed_by IS NOT NULL))
);
ALTER TABLE eval_article_task_cost_baselines
  ADD COLUMN IF NOT EXISTS baseline_metrics jsonb NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN IF NOT EXISTS pricing_signature jsonb NOT NULL DEFAULT '{}'::jsonb;
CREATE UNIQUE INDEX IF NOT EXISTS eval_article_task_cost_one_active_idx
  ON eval_article_task_cost_baselines(user_id,purpose) WHERE status='active';
CREATE INDEX IF NOT EXISTS eval_article_task_cost_baseline_history_idx
  ON eval_article_task_cost_baselines(user_id,purpose,created_at DESC);

CREATE TABLE IF NOT EXISTS eval_article_task_cost_alerts (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  baseline_id uuid NOT NULL REFERENCES eval_article_task_cost_baselines(id) ON DELETE CASCADE,
  purpose text NOT NULL,
  metric_key text NOT NULL,
  reason_code text NOT NULL CHECK (reason_code IN ('task_cost_shift','task_cost_large_shift','task_metric_shift','task_metric_large_shift')),
  direction text NOT NULL CHECK (direction IN ('up','down')),
  severity text NOT NULL CHECK (severity IN ('warning','critical')),
  suspected_start_day date NOT NULL,
  last_seen_day date NOT NULL,
  occurrence_count integer NOT NULL DEFAULT 1,
  evidence jsonb NOT NULL DEFAULT '{}',
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved')),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  resolved_at timestamptz,
  deduplication_key text NOT NULL UNIQUE
);
ALTER TABLE eval_article_task_cost_alerts
  DROP CONSTRAINT IF EXISTS eval_article_task_cost_alerts_reason_code_check,
  ADD CONSTRAINT eval_article_task_cost_alerts_reason_code_check CHECK (reason_code IN ('task_cost_shift','task_cost_large_shift','task_metric_shift','task_metric_large_shift'));
CREATE INDEX IF NOT EXISTS eval_article_task_cost_alerts_open_idx
  ON eval_article_task_cost_alerts(user_id,last_seen_day DESC) WHERE status='open';
