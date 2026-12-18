-- Refuse a schema downgrade that would discard v3.1 audit evidence.
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM eval_lab_alert_deliveries WHERE first_failure_at IS NOT NULL OR provider_http_status IS NOT NULL) OR EXISTS (SELECT 1 FROM eval_lab_job_observations WHERE error_codes && ARRAY['unknown','app_url_unavailable','channel_unavailable','recipient_lookup_failed','invalid_delivery','provider_rate_limited','provider_unavailable','provider_authentication','provider_rejected','provider_timeout','invalid_provider_response']::text[]) THEN
    RAISE EXCEPTION 'v3.1 evidence must be retained; roll back application code without removing audit columns';
  END IF;
END $$;
UPDATE eval_lab_job_observations
SET error_codes=ARRAY(SELECT DISTINCT CASE WHEN code IN ('unknown','app_url_unavailable','channel_unavailable','recipient_lookup_failed','invalid_delivery','provider_rate_limited','provider_unavailable','provider_authentication','provider_rejected','provider_timeout','invalid_provider_response') THEN 'delivery_failed' ELSE code END FROM unnest(error_codes) code)
WHERE error_codes && ARRAY['unknown','app_url_unavailable','channel_unavailable','recipient_lookup_failed','invalid_delivery','provider_rate_limited','provider_unavailable','provider_authentication','provider_rejected','provider_timeout','invalid_provider_response']::text[];
ALTER TABLE eval_lab_job_observations DROP CONSTRAINT eval_lab_job_observations_error_codes_check;
ALTER TABLE eval_lab_job_observations ADD CONSTRAINT eval_lab_job_observations_error_codes_check CHECK (error_codes <@ ARRAY[
  'queue_daily_failed', 'queue_processing_failed', 'signal_backfill_failed', 'change_detection_failed', 'article_cost_failed',
  'delivery_retry', 'delivery_failed', 'delivery_finalize_failed', 'shadow_evaluation_failed', 'shadow_persistence_failed'
]::text[]);
ALTER TABLE eval_lab_alert_deliveries
  DROP COLUMN last_failure_code,
  DROP COLUMN terminal_reason,
  DROP COLUMN first_failure_at,
  DROP COLUMN last_failure_at,
  DROP COLUMN retryable,
  DROP COLUMN failure_stage,
  DROP COLUMN provider_http_status;
DROP TABLE eval_lab_delivery_failure_policy;
