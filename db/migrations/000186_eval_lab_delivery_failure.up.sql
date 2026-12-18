-- Record the last known cause separately from the delivery's terminal disposition.
CREATE TABLE eval_lab_delivery_failure_policy (
  id boolean PRIMARY KEY DEFAULT true CHECK (id),
  installed_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO eval_lab_delivery_failure_policy DEFAULT VALUES;

ALTER TABLE eval_lab_alert_deliveries
  ADD COLUMN last_failure_code text CHECK (last_failure_code IN ('unknown','app_url_unavailable','channel_unavailable','recipient_lookup_failed','invalid_delivery','provider_rate_limited','provider_unavailable','provider_authentication','provider_rejected','provider_timeout','invalid_provider_response')),
  ADD COLUMN terminal_reason text CHECK (terminal_reason IN ('unknown','attempts_exhausted','configuration_stop','provider_rejected','invalid_delivery','disabled','alert_inactive','recipient_unavailable','administrator_access_required','push_subscription_missing')),
  ADD COLUMN first_failure_at timestamptz,
  ADD COLUMN last_failure_at timestamptz,
  ADD COLUMN retryable boolean,
  ADD COLUMN failure_stage text CHECK (failure_stage IN ('unknown','configuration','recipient','payload','provider')),
  ADD COLUMN provider_http_status integer CHECK (provider_http_status BETWEEN 100 AND 599),
  ADD CHECK (first_failure_at IS NULL OR (last_failure_at IS NOT NULL AND first_failure_at<=last_failure_at));

-- The old generic codes can represent multiple causes. Preserve the old
-- disposition and leave timestamps, retryability and HTTP status unknown.
UPDATE eval_lab_alert_deliveries SET
  last_failure_code=CASE WHEN status='failed' OR failure_code='provider_transient' THEN 'unknown' END,
  failure_stage=CASE WHEN status='failed' OR failure_code='provider_transient' THEN 'unknown' END,
  terminal_reason=CASE WHEN status='failed' THEN CASE WHEN failure_code='attempts_exhausted' THEN 'attempts_exhausted' ELSE 'unknown' END
    WHEN status='suppressed' THEN CASE WHEN failure_code IN ('disabled','recipient_unavailable','administrator_access_required','push_subscription_missing') THEN failure_code ELSE 'unknown' END END
WHERE status IN ('failed','suppressed') OR failure_code='provider_transient';

ALTER TABLE eval_lab_job_observations DROP CONSTRAINT eval_lab_job_observations_error_codes_check;
ALTER TABLE eval_lab_job_observations ADD CONSTRAINT eval_lab_job_observations_error_codes_check CHECK (error_codes <@ ARRAY[
  'queue_daily_failed', 'queue_processing_failed', 'signal_backfill_failed', 'change_detection_failed', 'article_cost_failed',
  'delivery_retry', 'delivery_failed', 'delivery_finalize_failed', 'shadow_evaluation_failed', 'shadow_persistence_failed',
  'unknown','app_url_unavailable','channel_unavailable','recipient_lookup_failed','invalid_delivery','provider_rate_limited',
  'provider_unavailable','provider_authentication','provider_rejected','provider_timeout','invalid_provider_response'
]::text[]);
