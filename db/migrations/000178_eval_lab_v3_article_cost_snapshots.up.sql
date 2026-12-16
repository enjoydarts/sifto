CREATE TABLE eval_article_task_cost_daily_snapshots (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  execution_scope text NOT NULL DEFAULT 'production' CHECK (execution_scope='production'),
  purpose text NOT NULL,
  local_date date NOT NULL,
  revision integer NOT NULL CHECK (revision>0),
  is_current boolean NOT NULL DEFAULT true,
  as_of timestamptz NOT NULL,
  aggregation_cutoff timestamptz NOT NULL,
  baseline_id uuid REFERENCES eval_article_task_cost_baselines(id) ON DELETE SET NULL,
  article_count bigint NOT NULL CHECK(article_count>=0),
  reached_article_count bigint NOT NULL CHECK(reached_article_count>=0),
  pricing_signature jsonb NOT NULL DEFAULT '{}',
  metric_values jsonb NOT NULL DEFAULT '{}',
  snapshot_hash text NOT NULL CHECK(length(snapshot_hash)=64),
  last_processed_as_of timestamptz NOT NULL DEFAULT now(),
  last_processed_at timestamptz NOT NULL DEFAULT now(),
  captured_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE(user_id,purpose,local_date,revision)
);
ALTER TABLE eval_article_task_cost_daily_snapshots
  ADD COLUMN IF NOT EXISTS last_processed_as_of timestamptz NOT NULL DEFAULT now(),
  ADD COLUMN IF NOT EXISTS last_processed_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE eval_article_task_cost_daily_snapshots
  DROP CONSTRAINT IF EXISTS eval_article_task_cost_daily_snapshots_purpose_check,
  ADD CONSTRAINT eval_article_task_cost_daily_snapshots_purpose_check CHECK (length(purpose) BETWEEN 1 AND 128);
CREATE UNIQUE INDEX eval_article_task_cost_snapshot_current_idx
  ON eval_article_task_cost_daily_snapshots(user_id,purpose,local_date) WHERE is_current;
CREATE INDEX eval_article_task_cost_snapshot_history_idx
  ON eval_article_task_cost_daily_snapshots(user_id,local_date DESC,purpose,revision DESC);
