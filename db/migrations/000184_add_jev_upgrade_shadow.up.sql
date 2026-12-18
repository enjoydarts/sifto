CREATE TABLE eval_jev_shadow_campaigns (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    reference_run_id uuid NOT NULL REFERENCES eval_runs(id) ON DELETE CASCADE,
    candidate_run_id uuid NOT NULL REFERENCES eval_runs(id) ON DELETE CASCADE,
    start_at timestamptz NOT NULL,
    end_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    stopped_at timestamptz,
    CHECK (end_at = start_at + interval '168 hours'),
    CHECK (start_at = date_trunc('day', start_at AT TIME ZONE 'Asia/Tokyo') AT TIME ZONE 'Asia/Tokyo')
);
CREATE INDEX eval_jev_shadow_active ON eval_jev_shadow_campaigns(user_id, end_at) WHERE stopped_at IS NULL;
CREATE TABLE eval_jev_shadow_samples (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    campaign_id uuid NOT NULL REFERENCES eval_jev_shadow_campaigns(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    item_id uuid NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('facts','faithfulness')),
    logical_trigger text NOT NULL,
    material_hash text NOT NULL,
    attempt integer NOT NULL,
    reserved_at timestamptz NOT NULL,
    sample_hour timestamp GENERATED ALWAYS AS (date_trunc('hour', reserved_at AT TIME ZONE 'Asia/Tokyo')) STORED,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','success','error','canceled')),
    reference jsonb NOT NULL,
    candidate jsonb,
    UNIQUE (campaign_id, item_id, kind),
    UNIQUE (campaign_id, kind, sample_hour)
);
