-- Do not destroy retained failure evidence during an application rollback.
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM eval_lab_job_observations WHERE error_codes && ARRAY[
    'shadow_timeout', 'shadow_rate_limited', 'shadow_provider_authentication', 'shadow_provider_unavailable',
    'shadow_provider_rejected', 'shadow_transport_error', 'shadow_configuration_error', 'shadow_provider_error',
    'shadow_schema_invalid', 'shadow_canceled', 'shadow_failure_unknown', 'shadow_persistence_database_error', 'shadow_key_lookup_failed'
  ]::text[]) OR EXISTS (SELECT 1 FROM eval_lab_job_observations WHERE finish_source='durable_step_result') THEN
    RAISE EXCEPTION 'Shadow observation evidence must be retained; roll back application code without narrowing the constraint';
  END IF;
END $$;
ALTER TABLE eval_lab_job_observations DROP CONSTRAINT eval_lab_job_observations_error_codes_check;
ALTER TABLE eval_lab_job_observations ADD CONSTRAINT eval_lab_job_observations_error_codes_check CHECK (error_codes <@ ARRAY[
  'queue_daily_failed', 'queue_processing_failed', 'signal_backfill_failed', 'change_detection_failed', 'article_cost_failed',
  'delivery_retry', 'delivery_failed', 'delivery_finalize_failed', 'shadow_evaluation_failed', 'shadow_persistence_failed',
  'unknown', 'app_url_unavailable', 'channel_unavailable', 'recipient_lookup_failed', 'invalid_delivery',
  'provider_rate_limited', 'provider_unavailable', 'provider_authentication', 'provider_rejected', 'provider_timeout', 'invalid_provider_response'
]::text[]);
ALTER TABLE eval_lab_job_observations DROP COLUMN finish_source;
