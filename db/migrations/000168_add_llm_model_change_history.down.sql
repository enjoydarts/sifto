DROP TRIGGER IF EXISTS user_settings_llm_model_change_history ON user_settings;
DROP FUNCTION IF EXISTS record_llm_model_setting_changes();
DROP TABLE IF EXISTS llm_model_change_history;
