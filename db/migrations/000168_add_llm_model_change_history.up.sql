CREATE TABLE IF NOT EXISTS llm_model_change_history (
    id BIGSERIAL PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    setting_key TEXT NOT NULL,
    old_model TEXT,
    new_model TEXT,
    changed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS llm_model_change_history_user_changed_idx
    ON llm_model_change_history (user_id, changed_at DESC);

CREATE OR REPLACE FUNCTION record_llm_model_setting_changes()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
DECLARE
    setting_key TEXT;
    previous_value TEXT;
    next_value TEXT;
BEGIN
    FOR setting_key IN
        SELECT unnest(ARRAY[
            'facts_model', 'facts_fallback_model', 'facts_secondary_model',
            'facts_secondary_rate_percent',
            'summary_model', 'summary_fallback_model', 'summary_secondary_model',
            'summary_secondary_rate_percent',
            'digest_cluster_model', 'digest_model', 'ask_model',
            'source_suggestion_model', 'embedding_model',
            'facts_check_model', 'facts_check_fallback_model',
            'faithfulness_check_model', 'faithfulness_check_fallback_model',
            'audio_briefing_script_model', 'audio_briefing_script_fallback_model',
            'ai_navigator_brief_model', 'ai_navigator_brief_fallback_model',
            'navigator_model', 'navigator_fallback_model',
            'tts_markup_preprocess_model'
        ])
    LOOP
        previous_value := to_jsonb(OLD) ->> setting_key;
        next_value := to_jsonb(NEW) ->> setting_key;
        IF previous_value IS DISTINCT FROM next_value THEN
            INSERT INTO llm_model_change_history (user_id, setting_key, old_model, new_model)
            VALUES (NEW.user_id, setting_key, previous_value, next_value);
        END IF;
    END LOOP;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS user_settings_llm_model_change_history ON user_settings;
CREATE TRIGGER user_settings_llm_model_change_history
AFTER UPDATE ON user_settings
FOR EACH ROW
EXECUTE FUNCTION record_llm_model_setting_changes();
