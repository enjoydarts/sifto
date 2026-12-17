ALTER TABLE llm_execution_events
    ADD COLUMN worker_elapsed_ms INTEGER CHECK (worker_elapsed_ms >= 0),
    ADD COLUMN used_fallback BOOLEAN;

ALTER TABLE llm_usage_logs
    ADD COLUMN request_count INTEGER CHECK (request_count > 0);
