DELETE FROM llm_usage_logs WHERE execution_scope = 'evaluation_lab';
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
ALTER TABLE llm_usage_logs DROP COLUMN eval_case_key, DROP COLUMN eval_run_id, DROP COLUMN execution_scope;
DROP TABLE eval_audit, eval_upgrade_reviews, eval_drift_alerts, eval_attempts, eval_run_results,
    eval_runs, eval_baselines, eval_schedules, eval_targets, eval_dataset_items, eval_dataset_versions, eval_datasets;
DROP FUNCTION eval_require_draft_item_version();
DROP FUNCTION IF EXISTS eval_protect_dataset_version();
