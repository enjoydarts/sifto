CREATE TABLE eval_lab_job_observation_policy (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  installed_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO eval_lab_job_observation_policy DEFAULT VALUES;

CREATE TABLE eval_lab_job_observations (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  job_name text NOT NULL CHECK (job_name IN (
    'queue-evaluation-lab-daily', 'process-evaluation-lab-queue',
    'aggregate-production-leading-signals', 'deliver-evaluation-lab-alerts', 'evaluate-d1-shadow'
  )),
  scheduled_slot timestamptz,
  idle_bucket timestamptz,
  -- Tenant-bound digest. Raw scheduler IDs, event payloads and provider errors are excluded.
  run_key text NOT NULL CHECK (run_key ~ '^[a-f0-9]{64}$'),
  attempt integer NOT NULL CHECK (attempt >= 0),
  started_at timestamptz NOT NULL,
  finished_at timestamptz,
  status text NOT NULL CHECK (status IN ('running', 'succeeded', 'noop', 'partial', 'failed')),
  planned_targets integer NOT NULL CHECK (planned_targets >= 0),
  processed_targets integer NOT NULL DEFAULT 0 CHECK (processed_targets >= 0 AND processed_targets <= planned_targets),
  succeeded_targets integer NOT NULL DEFAULT 0 CHECK (succeeded_targets >= 0),
  failed_targets integer NOT NULL DEFAULT 0 CHECK (failed_targets >= 0),
  error_codes text[] NOT NULL DEFAULT '{}',
  revision text CHECK (revision ~ '^[a-f0-9]{40}$'),
  UNIQUE (user_id, job_name, run_key, attempt),
  UNIQUE (user_id, job_name, idle_bucket),
  CHECK ((status = 'running') = (finished_at IS NULL)),
  CHECK (finished_at IS NULL OR finished_at >= started_at),
  CHECK (succeeded_targets + failed_targets <= processed_targets),
  CHECK (status <> 'noop' OR succeeded_targets + failed_targets = 0),
  CHECK (idle_bucket IS NULL OR (status = 'noop' AND planned_targets = 0 AND scheduled_slot IS NOT NULL)),
  CHECK (error_codes <@ ARRAY[
    'queue_daily_failed', 'queue_processing_failed', 'signal_backfill_failed',
    'change_detection_failed', 'article_cost_failed', 'delivery_retry', 'delivery_failed',
    'delivery_finalize_failed', 'shadow_evaluation_failed', 'shadow_persistence_failed'
  ]::text[])
);

CREATE INDEX eval_lab_job_observations_user_time_idx
  ON eval_lab_job_observations(user_id, started_at DESC, job_name);
CREATE INDEX eval_lab_job_observations_slot_idx
  ON eval_lab_job_observations(user_id, job_name, scheduled_slot DESC)
  WHERE scheduled_slot IS NOT NULL;
CREATE INDEX eval_lab_job_observations_retention_idx
  ON eval_lab_job_observations(started_at);
