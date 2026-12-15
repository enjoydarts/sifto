CREATE TABLE eval_datasets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    description text NOT NULL DEFAULT '',
    evaluation_type text NOT NULL CHECK (evaluation_type IN ('faithfulness', 'facts')),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE eval_dataset_versions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    dataset_id uuid NOT NULL REFERENCES eval_datasets(id) ON DELETE CASCADE,
    version integer NOT NULL CHECK (version > 0),
    status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'archived')),
    content_hash text,
    published_at timestamptz,
    published_by uuid REFERENCES users(id) ON DELETE SET NULL,
    archived_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (dataset_id, version),
    CHECK (status <> 'published' OR content_hash IS NOT NULL)
);

CREATE TABLE eval_dataset_items (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    dataset_version_id uuid NOT NULL REFERENCES eval_dataset_versions(id) ON DELETE CASCADE,
    case_key text NOT NULL,
    snapshot jsonb NOT NULL,
    input_hash text NOT NULL,
    reviewed_by uuid REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at timestamptz,
    UNIQUE (dataset_version_id, case_key)
);

CREATE TABLE eval_targets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name text NOT NULL,
    provider text NOT NULL CHECK (provider IN ('jev', 'd1')),
    model_id text NOT NULL,
    evaluation_type text NOT NULL DEFAULT 'faithfulness',
    config jsonb NOT NULL,
    enabled boolean NOT NULL DEFAULT false,
    approved_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE eval_schedules (
    user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    dataset_version_id uuid REFERENCES eval_dataset_versions(id),
    target_version_ids uuid[] NOT NULL DEFAULT '{}',
    enabled boolean NOT NULL DEFAULT false,
    case_limit integer NOT NULL DEFAULT 100 CHECK (case_limit > 0),
    call_limit integer NOT NULL DEFAULT 200 CHECK (call_limit > 0),
    group_cost_limit numeric(18,9) NOT NULL DEFAULT 1 CHECK (group_cost_limit > 0),
    daily_cost_limit numeric(18,9) NOT NULL DEFAULT 2 CHECK (daily_cost_limit > 0),
    cron text NOT NULL DEFAULT '0 3 * * *' CHECK (cron = '0 3 * * *'),
    timezone text NOT NULL DEFAULT 'Asia/Tokyo' CHECK (timezone = 'Asia/Tokyo')
);

CREATE TABLE eval_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    dataset_version_id uuid NOT NULL REFERENCES eval_dataset_versions(id),
    target_version_id uuid NOT NULL REFERENCES eval_targets(id),
    experiment_group_id uuid NOT NULL,
    run_mode text NOT NULL CHECK (run_mode IN ('pinned_daily', 'current_config', 'candidate_compare', 'confirmation')),
    replicate_index integer NOT NULL DEFAULT 0,
    parent_run_id uuid REFERENCES eval_runs(id),
    scheduled_for date NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'completed', 'partial', 'failed', 'canceled')),
    idempotency_key text NOT NULL,
    plan jsonb NOT NULL,
    planned_count integer NOT NULL CHECK (planned_count > 0),
    valid_count integer NOT NULL DEFAULT 0,
    pass_count integer NOT NULL DEFAULT 0,
    review_count integer NOT NULL DEFAULT 0,
    error_count integer NOT NULL DEFAULT 0,
    skipped_count integer NOT NULL DEFAULT 0,
    cost_usd numeric(18,9),
    coverage double precision,
    aggregate_metrics jsonb NOT NULL DEFAULT '{}',
    baseline_id uuid,
    UNIQUE (user_id, idempotency_key)
);
CREATE INDEX eval_runs_daily_idx ON eval_runs(user_id, scheduled_for, run_mode);
CREATE INDEX eval_runs_queue_idx ON eval_runs(created_at) WHERE status IN ('queued', 'running');

CREATE TABLE eval_run_results (
    run_id uuid NOT NULL REFERENCES eval_runs(id) ON DELETE CASCADE,
    dataset_item_id uuid NOT NULL REFERENCES eval_dataset_items(id),
    case_key text NOT NULL,
    manifest jsonb NOT NULL,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'pass', 'review', 'error', 'skipped')),
    observation jsonb NOT NULL DEFAULT '{}',
    error_code text,
    started_at timestamptz,
    finished_at timestamptz,
    PRIMARY KEY (run_id, dataset_item_id)
);

CREATE TABLE eval_attempts (
    run_id uuid NOT NULL,
    dataset_item_id uuid NOT NULL,
    attempt integer NOT NULL CHECK (attempt > 0),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    reserved_day date NOT NULL,
    provider_attempted boolean NOT NULL DEFAULT true,
    reserved_usd numeric(18,9) NOT NULL CHECK (reserved_usd >= 0),
    cost_usd numeric(18,9),
    usage_log_id uuid,
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    PRIMARY KEY (run_id, dataset_item_id, attempt),
    FOREIGN KEY (run_id, dataset_item_id) REFERENCES eval_run_results(run_id, dataset_item_id) ON DELETE CASCADE
);
CREATE INDEX eval_attempts_budget_idx ON eval_attempts(user_id, reserved_day);

CREATE TABLE eval_baselines (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    comparison_fingerprint text NOT NULL,
    source_run_ids uuid[] NOT NULL,
    case_metrics jsonb NOT NULL,
    reason text NOT NULL,
    activated_at timestamptz NOT NULL DEFAULT now(),
    retired_at timestamptz
);
CREATE UNIQUE INDEX eval_one_active_baseline ON eval_baselines(user_id, comparison_fingerprint) WHERE retired_at IS NULL;
ALTER TABLE eval_runs ADD FOREIGN KEY (baseline_id) REFERENCES eval_baselines(id) ON DELETE SET NULL;

CREATE TABLE eval_drift_alerts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    run_id uuid NOT NULL REFERENCES eval_runs(id) ON DELETE CASCADE,
    baseline_id uuid REFERENCES eval_baselines(id) ON DELETE CASCADE,
    reason_code text NOT NULL,
    severity text NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    metric_key text NOT NULL,
    evidence jsonb NOT NULL,
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'acknowledged', 'resolved')),
    deduplication_key text NOT NULL,
    occurrence_count integer NOT NULL DEFAULT 1,
    first_detected_at timestamptz NOT NULL DEFAULT now(),
    last_detected_at timestamptz NOT NULL DEFAULT now(),
    acknowledged_at timestamptz,
    resolved_at timestamptz,
    UNIQUE (user_id, deduplication_key)
);

CREATE TABLE eval_upgrade_reviews (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    baseline_run_id uuid NOT NULL REFERENCES eval_runs(id) ON DELETE CASCADE,
    candidate_run_id uuid NOT NULL REFERENCES eval_runs(id) ON DELETE CASCADE,
    comparison jsonb NOT NULL,
    review_status text NOT NULL CHECK (review_status IN ('pending','approved','rejected','inconclusive')),
    reason text,
    reviewed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (baseline_run_id, candidate_run_id)
);

CREATE TABLE eval_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    action text NOT NULL,
    details jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE llm_usage_logs
    ADD COLUMN execution_scope text NOT NULL DEFAULT 'production'
        CHECK (execution_scope IN ('production', 'evaluation_lab')),
    ADD COLUMN eval_run_id uuid,
    ADD COLUMN eval_case_key text;

ALTER TABLE llm_usage_logs
  DROP CONSTRAINT IF EXISTS llm_usage_logs_purpose_check;

ALTER TABLE llm_usage_logs
  ADD CONSTRAINT llm_usage_logs_purpose_check
  CHECK (purpose IN (
    'facts',
    'facts_localization',
    'facts_check',
    'facts_check_precheck',
    'summary',
    'digest',
    'embedding',
    'source_suggestion',
    'digest_cluster_draft',
    'ask',
    'faithfulness_check',
    'faithfulness_check_precheck',
    'evaluation_lab',
    'briefing_navigator',
    'item_navigator',
    'source_navigator',
    'ask_navigator',
    'audio_briefing_script',
    'ai_navigator_brief',
    'fish_preprocess',
    'gemini_tts_preprocess',
    'elevenlabs_tts_preprocess',
    'xai_tts_preprocess',
    'azure_speech_tts_preprocess'
  ));

CREATE FUNCTION eval_require_draft_item_version() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    target uuid;
    version_status text;
BEGIN
    target := CASE WHEN TG_OP = 'INSERT' THEN NEW.dataset_version_id ELSE OLD.dataset_version_id END;
    SELECT status INTO version_status FROM eval_dataset_versions WHERE id = target FOR UPDATE;
    IF version_status IS NOT NULL AND version_status <> 'draft' THEN
        -- A user deletion may anonymize the reviewer through the foreign key.
        IF TG_OP = 'UPDATE' AND pg_trigger_depth() > 1
           AND NEW.reviewed_by IS NULL AND OLD.reviewed_by IS NOT NULL
           AND (to_jsonb(NEW) - 'reviewed_by') = (to_jsonb(OLD) - 'reviewed_by') THEN
            RETURN NEW;
        END IF;
        RAISE EXCEPTION 'evaluation dataset version is immutable' USING ERRCODE = '23514';
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.dataset_version_id <> OLD.dataset_version_id THEN
        RAISE EXCEPTION 'evaluation item cannot move between versions' USING ERRCODE = '23514';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER eval_require_draft BEFORE INSERT OR UPDATE OR DELETE ON eval_dataset_items
FOR EACH ROW EXECUTE FUNCTION eval_require_draft_item_version();

CREATE FUNCTION eval_protect_dataset_version() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status <> 'draft' AND (
        NEW.status NOT IN ('published', 'archived') OR
        OLD.status = 'archived' AND NEW.status <> 'archived' OR
        NEW.id IS DISTINCT FROM OLD.id OR
        NEW.dataset_id IS DISTINCT FROM OLD.dataset_id OR
        NEW.version IS DISTINCT FROM OLD.version OR
        NEW.content_hash IS DISTINCT FROM OLD.content_hash OR
        NEW.published_at IS DISTINCT FROM OLD.published_at
    ) THEN
        RAISE EXCEPTION 'evaluation dataset version is immutable' USING ERRCODE = '23514';
    END IF;
    IF OLD.status = 'draft' AND NEW.status = 'published' AND (
        NOT EXISTS (SELECT 1 FROM eval_dataset_items WHERE dataset_version_id = OLD.id) OR
        EXISTS (SELECT 1 FROM eval_dataset_items WHERE dataset_version_id = OLD.id AND (reviewed_by IS NULL OR reviewed_at IS NULL))
    ) THEN
        RAISE EXCEPTION 'evaluation dataset version needs approved cases' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER eval_protect_version BEFORE UPDATE ON eval_dataset_versions
FOR EACH ROW EXECUTE FUNCTION eval_protect_dataset_version();
