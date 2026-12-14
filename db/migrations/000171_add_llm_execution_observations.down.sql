ALTER TABLE llm_execution_events
    DROP COLUMN used_fallback,
    DROP COLUMN worker_elapsed_ms;

ALTER TABLE llm_usage_logs
    DROP COLUMN request_count;
