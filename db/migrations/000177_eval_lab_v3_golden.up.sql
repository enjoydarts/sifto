-- Managed Golden baseline transitions. A series is scoped to an immutable
-- comparison fingerprint; activating a new series never mutates its parent.
CREATE TABLE eval_golden_series (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    comparison_fingerprint text NOT NULL,
    status text NOT NULL CHECK (status IN ('collecting','pending_review','active','degraded','retired')),
    baseline_id uuid REFERENCES eval_baselines(id) ON DELETE SET NULL,
    predecessor_id uuid REFERENCES eval_golden_series(id) ON DELETE SET NULL,
    predecessor_baseline_id uuid REFERENCES eval_baselines(id) ON DELETE SET NULL,
    collecting_since date NOT NULL,
    eligible_days integer NOT NULL DEFAULT 0,
    degraded_reason text,
    reason text,
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    approved_by uuid REFERENCES users(id) ON DELETE SET NULL,
    approved_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX eval_golden_series_user_status_idx ON eval_golden_series(user_id,status);
CREATE UNIQUE INDEX eval_one_active_golden_series ON eval_golden_series(user_id,comparison_fingerprint)
    WHERE status='active';
CREATE UNIQUE INDEX eval_one_open_golden_series ON eval_golden_series(user_id,comparison_fingerprint)
    WHERE status IN ('collecting','pending_review','degraded');
ALTER TABLE eval_baselines ADD COLUMN status text NOT NULL DEFAULT 'active'
    CHECK (status IN ('pending_review','active','retired'));
ALTER TABLE eval_baselines ALTER COLUMN activated_at DROP NOT NULL;
UPDATE eval_baselines SET status='retired' WHERE retired_at IS NOT NULL;
DROP INDEX eval_one_active_baseline;
CREATE UNIQUE INDEX eval_one_active_baseline ON eval_baselines(user_id, comparison_fingerprint)
    WHERE status='active' AND retired_at IS NULL;
INSERT INTO eval_golden_series(user_id,comparison_fingerprint,status,baseline_id,collecting_since,eligible_days,reason,approved_at,created_at,updated_at)
SELECT user_id,comparison_fingerprint,status,id,coalesce((SELECT min(r.scheduled_for) FROM eval_runs r WHERE r.id=ANY(source_run_ids)),activated_at::date),
       cardinality(source_run_ids),reason,activated_at,activated_at,activated_at
FROM eval_baselines;
ALTER TABLE eval_runs ADD COLUMN rolling_version_id uuid;

-- Audit metadata for deterministic rolling samples. Dataset items themselves
-- remain ordinary draft items and require human labels and approval.
CREATE TABLE eval_rolling_versions (
    dataset_version_id uuid PRIMARY KEY REFERENCES eval_dataset_versions(id) ON DELETE CASCADE,
    dataset_id uuid NOT NULL REFERENCES eval_datasets(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    month_key date NOT NULL,
    period_start date NOT NULL,
    period_end date NOT NULL,
    seed text NOT NULL,
    observed_count integer NOT NULL,
    population_count integer NOT NULL,
    target_count integer NOT NULL,
    strata jsonb NOT NULL,
    selected jsonb NOT NULL,
    excluded jsonb NOT NULL DEFAULT '[]',
    status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','published','archived')),
    published_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE(dataset_id, month_key),
    CHECK (period_end >= period_start),
    CHECK (target_count BETWEEN 1 AND 40)
);

ALTER TABLE eval_runs ADD CONSTRAINT eval_runs_rolling_version_fk
    FOREIGN KEY (rolling_version_id) REFERENCES eval_rolling_versions(dataset_version_id) ON DELETE SET NULL;
CREATE UNIQUE INDEX eval_one_rolling_run_per_target
    ON eval_runs(rolling_version_id,target_version_id) WHERE rolling_version_id IS NOT NULL;
