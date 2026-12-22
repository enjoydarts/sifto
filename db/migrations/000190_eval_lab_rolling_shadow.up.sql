CREATE TABLE eval_production_rolling_shadow (
    signal_day_id uuid NOT NULL REFERENCES eval_daily_signals(id) ON DELETE CASCADE,
    revision integer NOT NULL,
    aggregation_cutoff timestamptz NOT NULL,
    evidence jsonb NOT NULL,
    PRIMARY KEY (signal_day_id,revision)
);
