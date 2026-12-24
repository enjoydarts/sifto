-- Shadow observations distinguish provider errors from persistence failures.
-- Keep the database allowlist aligned with the writer's bounded error codes.
ALTER TABLE eval_lab_job_observations DROP CONSTRAINT eval_lab_job_observations_error_codes_check;
ALTER TABLE eval_lab_job_observations ADD CONSTRAINT eval_lab_job_observations_error_codes_check CHECK (error_codes <@ ARRAY[
  'queue_daily_failed', 'queue_processing_failed', 'signal_backfill_failed', 'change_detection_failed', 'article_cost_failed',
  'delivery_retry', 'delivery_failed', 'delivery_finalize_failed', 'shadow_evaluation_failed', 'shadow_persistence_failed',
  'unknown', 'app_url_unavailable', 'channel_unavailable', 'recipient_lookup_failed', 'invalid_delivery',
  'provider_rate_limited', 'provider_unavailable', 'provider_authentication', 'provider_rejected', 'provider_timeout', 'invalid_provider_response',
  'shadow_timeout', 'shadow_rate_limited', 'shadow_provider_authentication', 'shadow_provider_unavailable',
  'shadow_provider_rejected', 'shadow_transport_error', 'shadow_configuration_error', 'shadow_provider_error',
  'shadow_schema_invalid', 'shadow_canceled', 'shadow_failure_unknown', 'shadow_persistence_database_error', 'shadow_key_lookup_failed'
]::text[]);

ALTER TABLE eval_lab_job_observations ADD COLUMN finish_source text CHECK (finish_source IN ('direct', 'durable_step_result'));
