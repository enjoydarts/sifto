CREATE TABLE IF NOT EXISTS llm_subscription_plans (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    plan_name TEXT NOT NULL,
    contract_fee NUMERIC(12, 4) NOT NULL CHECK (contract_fee >= 0),
    allocated_fee NUMERIC(12, 4),
    currency CHAR(3) NOT NULL DEFAULT 'USD' CHECK (currency = UPPER(currency)),
    billing_cycle TEXT NOT NULL DEFAULT 'monthly' CHECK (billing_cycle IN ('monthly', 'annual')),
    included_tokens BIGINT CHECK (included_tokens IS NULL OR included_tokens >= 0),
    effective_from DATE NOT NULL,
    effective_until DATE,
    billing_timezone TEXT NOT NULL DEFAULT 'Asia/Tokyo',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (effective_until IS NULL OR effective_until > effective_from),
    CHECK (length(btrim(provider)) > 0),
    CHECK (length(btrim(plan_name)) > 0),
    CHECK (length(currency) = 3),
    CHECK (allocated_fee IS NULL OR (allocated_fee >= 0 AND allocated_fee <= contract_fee)),
    CHECK (billing_timezone = 'Asia/Tokyo')
);

CREATE EXTENSION IF NOT EXISTS btree_gist;

ALTER TABLE llm_subscription_plans
    ADD CONSTRAINT llm_subscription_plans_no_overlap
    EXCLUDE USING gist (
        user_id WITH =,
        provider WITH =,
        daterange(effective_from, effective_until, '[)') WITH &&
    );

CREATE INDEX IF NOT EXISTS llm_subscription_plans_user_effective_idx
    ON llm_subscription_plans (user_id, effective_from, effective_until);

CREATE INDEX IF NOT EXISTS llm_subscription_plans_user_provider_idx
    ON llm_subscription_plans (user_id, provider);
