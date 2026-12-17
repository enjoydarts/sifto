CREATE OR REPLACE FUNCTION eval_archive_daily_signal_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF (to_jsonb(OLD) - ARRAY['aggregated_at','revision','baseline_id','baseline_rate','delta_pp'])
        IS DISTINCT FROM (to_jsonb(NEW) - ARRAY['aggregated_at','revision','baseline_id','baseline_rate','delta_pp']) THEN
        INSERT INTO eval_daily_signal_revisions(signal_day_id,revision,aggregation_cutoff,snapshot)
        VALUES (OLD.id,OLD.revision,OLD.aggregated_at,to_jsonb(OLD));
        NEW.revision := OLD.revision + 1;
    END IF;
    RETURN NEW;
END;
$$;

DROP TABLE eval_backtest_reports, eval_evaluator_pair_days;
ALTER TABLE eval_production_baselines DROP COLUMN predecessor_id;
ALTER TABLE eval_lab_production_settings DROP COLUMN cusum_threshold, DROP COLUMN cusum_allowance;
ALTER TABLE eval_daily_signals DROP COLUMN decision_reasons, DROP COLUMN low_confidence_count, DROP COLUMN confidence_sample_count;
ALTER TABLE item_quality_evaluations DROP COLUMN eval_pair_planned, DROP COLUMN eval_material_hash, DROP COLUMN eval_logical_trigger;
