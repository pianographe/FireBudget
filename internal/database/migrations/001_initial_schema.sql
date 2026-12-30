-- fire V0 — schéma initial.
-- gen_random_uuid() est une fonction native de PostgreSQL depuis la version 13
-- (aucune extension pgcrypto requise).

CREATE TABLE IF NOT EXISTS entities (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    kind       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_entities_kind CHECK (kind IN ('personal', 'company'))
);

CREATE TABLE IF NOT EXISTS eb_connections (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    entity_id          UUID NOT NULL REFERENCES entities(id),
    aspsp_name         TEXT NOT NULL,
    aspsp_country      CHAR(2) NOT NULL DEFAULT 'FR',
    display_name       TEXT,
    status             TEXT NOT NULL DEFAULT 'pending',
    eb_session_id_enc  BYTEA,
    valid_until        TIMESTAMPTZ,
    authorized_at      TIMESTAMPTZ,
    last_sync_at       TIMESTAMPTZ,
    last_error         TEXT,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_eb_connections_status CHECK (status IN ('pending', 'active', 'expiring', 'expired', 'revoked', 'error'))
);
CREATE INDEX IF NOT EXISTS idx_eb_connections_status ON eb_connections(status);

CREATE TABLE IF NOT EXISTS eb_authorizations (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id UUID NOT NULL REFERENCES eb_connections(id),
    state         TEXT NOT NULL UNIQUE,
    expires_at    TIMESTAMPTZ NOT NULL,
    consumed_at   TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS accounts (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    entity_id      UUID NOT NULL REFERENCES entities(id),
    connection_id  UUID REFERENCES eb_connections(id),
    eb_account_uid TEXT,
    name           TEXT NOT NULL,
    iban           TEXT,
    currency       CHAR(3) NOT NULL DEFAULT 'EUR',
    kind           TEXT NOT NULL,
    is_active      BOOLEAN NOT NULL DEFAULT TRUE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_accounts_kind CHECK (kind IN ('checking', 'savings', 'loan', 'card', 'investment', 'other')),
    CONSTRAINT uq_accounts_connection_eb_uid UNIQUE (connection_id, eb_account_uid)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_accounts_iban ON accounts(iban) WHERE iban IS NOT NULL;

CREATE TABLE IF NOT EXISTS categories (
    id        UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    parent_id UUID REFERENCES categories(id),
    slug      TEXT NOT NULL UNIQUE,
    name      TEXT NOT NULL,
    kind      TEXT NOT NULL,
    CONSTRAINT chk_categories_kind CHECK (kind IN ('expense', 'income', 'transfer', 'tax', 'internal'))
);

CREATE TABLE IF NOT EXISTS transactions (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id         UUID NOT NULL REFERENCES accounts(id),
    status             TEXT NOT NULL,
    booking_date       DATE NOT NULL,
    value_date         DATE,
    amount             NUMERIC(14, 2) NOT NULL,
    currency           CHAR(3) NOT NULL,
    counterparty       TEXT,
    description        TEXT,
    eb_entry_reference TEXT,
    dedup_hash         TEXT NOT NULL,
    raw                JSONB,
    category_id        UUID REFERENCES categories(id),
    categorized_by     TEXT,
    rule_id            UUID,
    needs_review       BOOLEAN NOT NULL DEFAULT FALSE,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_transactions_status CHECK (status IN ('booked', 'pending')),
    CONSTRAINT chk_transactions_categorized_by CHECK (categorized_by IS NULL OR categorized_by IN ('rule', 'manual'))
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_transactions_dedup_hash_booked ON transactions(dedup_hash) WHERE status = 'booked';
CREATE INDEX IF NOT EXISTS idx_transactions_account_id_booking_date ON transactions(account_id, booking_date DESC);
CREATE INDEX IF NOT EXISTS idx_transactions_needs_review ON transactions(needs_review) WHERE needs_review;

CREATE TABLE IF NOT EXISTS category_rules (
    id                   UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    priority             INT NOT NULL,
    category_id          UUID NOT NULL REFERENCES categories(id),
    counterparty_pattern TEXT,
    description_pattern  TEXT,
    amount_min           NUMERIC(14, 2),
    amount_max           NUMERIC(14, 2),
    account_id           UUID REFERENCES accounts(id),
    entity_id            UUID REFERENCES entities(id),
    is_active            BOOLEAN NOT NULL DEFAULT TRUE,
    hit_count            BIGINT NOT NULL DEFAULT 0,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_category_rules_priority ON category_rules(priority) WHERE is_active;

CREATE TABLE IF NOT EXISTS balance_snapshots (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id    UUID NOT NULL REFERENCES accounts(id),
    snapshot_date DATE NOT NULL,
    balance       NUMERIC(14, 2) NOT NULL,
    currency      CHAR(3) NOT NULL,
    CONSTRAINT uq_balance_snapshots_account_date UNIQUE (account_id, snapshot_date)
);

CREATE TABLE IF NOT EXISTS assets (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    entity_id  UUID NOT NULL REFERENCES entities(id),
    name       TEXT NOT NULL,
    kind       TEXT NOT NULL,
    currency   CHAR(3) NOT NULL DEFAULT 'EUR',
    is_liquid  BOOLEAN NOT NULL DEFAULT FALSE,
    notes      TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_assets_kind CHECK (kind IN ('real_estate', 'life_insurance', 'pea', 'crypto', 'other'))
);

CREATE TABLE IF NOT EXISTS asset_valuations (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    asset_id        UUID NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    valuation_date  DATE NOT NULL,
    value           NUMERIC(14, 2) NOT NULL,
    source          TEXT NOT NULL DEFAULT 'manual',
    CONSTRAINT uq_asset_valuations_asset_date UNIQUE (asset_id, valuation_date)
);

CREATE TABLE IF NOT EXISTS liabilities (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    entity_id          UUID NOT NULL REFERENCES entities(id),
    account_id         UUID REFERENCES accounts(id),
    name               TEXT NOT NULL,
    kind               TEXT NOT NULL DEFAULT 'mortgage',
    principal_initial  NUMERIC(14, 2) NOT NULL,
    annual_rate        NUMERIC(6, 4) NOT NULL,
    monthly_payment    NUMERIC(14, 2) NOT NULL,
    start_date         DATE NOT NULL,
    end_date           DATE
);

CREATE TABLE IF NOT EXISTS liability_snapshots (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    liability_id        UUID NOT NULL REFERENCES liabilities(id) ON DELETE CASCADE,
    snapshot_date       DATE NOT NULL,
    remaining_principal NUMERIC(14, 2) NOT NULL,
    source              TEXT NOT NULL DEFAULT 'computed',
    CONSTRAINT chk_liability_snapshots_source CHECK (source IN ('computed', 'manual', 'bank')),
    CONSTRAINT uq_liability_snapshots_liability_date UNIQUE (liability_id, snapshot_date)
);

CREATE TABLE IF NOT EXISTS net_worth_snapshots (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    snapshot_date     DATE NOT NULL,
    entity_id         UUID REFERENCES entities(id),
    assets_total      NUMERIC(14, 2) NOT NULL,
    liabilities_total NUMERIC(14, 2) NOT NULL,
    net               NUMERIC(14, 2) NOT NULL,
    -- NULLS NOT DISTINCT (PG15+) : entity_id est NULL pour un snapshot CONSOLIDÉ
    -- (toutes entités). Une UNIQUE classique traite NULL comme distinct de
    -- lui-même et laisserait passer plusieurs lignes consolidées pour la même
    -- date ; NULLS NOT DISTINCT ferme ce trou (F3).
    CONSTRAINT uq_net_worth_snapshots_date_entity UNIQUE NULLS NOT DISTINCT (snapshot_date, entity_id)
);

CREATE TABLE IF NOT EXISTS tax_provisions (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    entity_id    UUID NOT NULL REFERENCES entities(id),
    kind         TEXT NOT NULL,
    period_start DATE NOT NULL,
    period_end   DATE NOT NULL,
    amount       NUMERIC(14, 2) NOT NULL,
    due_date     DATE NOT NULL,
    status       TEXT NOT NULL DEFAULT 'open',
    computed     BOOLEAN NOT NULL DEFAULT FALSE,
    CONSTRAINT chk_tax_provisions_kind CHECK (kind IN ('vat', 'is', 'urssaf', 'cfe', 'other')),
    CONSTRAINT chk_tax_provisions_status CHECK (status IN ('open', 'paid'))
);
CREATE INDEX IF NOT EXISTS idx_tax_provisions_due_date_open ON tax_provisions(due_date) WHERE status = 'open';

CREATE TABLE IF NOT EXISTS energy_daily (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    day         DATE NOT NULL UNIQUE,
    kwh         NUMERIC(10, 3),
    cost_eur    NUMERIC(10, 2),
    tempo_color TEXT,
    raw         JSONB,
    CONSTRAINT chk_energy_daily_tempo_color CHECK (tempo_color IS NULL OR tempo_color IN ('bleu', 'blanc', 'rouge'))
);

CREATE TABLE IF NOT EXISTS fire_scenarios (
    id                       UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name                     TEXT NOT NULL,
    is_default               BOOLEAN NOT NULL DEFAULT FALSE,
    annual_expenses          NUMERIC(14, 2) NOT NULL,
    withdrawal_rate          NUMERIC(5, 4) NOT NULL DEFAULT 0.0400,
    expected_return          NUMERIC(5, 4) NOT NULL,
    inflation                NUMERIC(5, 4) NOT NULL,
    monthly_savings_override NUMERIC(14, 2),
    created_at               TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- Au plus un scénario par défaut (F3) : index unique partiel sur les seules
-- lignes is_default = true — toutes indexées avec la même valeur "true", donc
-- l'unicité n'admet qu'une seule ligne dans cet état.
CREATE UNIQUE INDEX IF NOT EXISTS uq_fire_scenarios_default ON fire_scenarios(is_default) WHERE is_default;

CREATE TABLE IF NOT EXISTS fx_rates (
    id        UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    rate_date DATE NOT NULL,
    base      CHAR(3) NOT NULL,
    quote     CHAR(3) NOT NULL DEFAULT 'EUR',
    rate      NUMERIC(16, 8) NOT NULL,
    source    TEXT NOT NULL DEFAULT 'ecb',
    CONSTRAINT uq_fx_rates_date_base_quote UNIQUE (rate_date, base, quote)
);

CREATE TABLE IF NOT EXISTS job_runs (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    job_name    TEXT NOT NULL,
    started_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ,
    status      TEXT NOT NULL,
    error       TEXT,
    stats       JSONB,
    CONSTRAINT chk_job_runs_status CHECK (status IN ('running', 'success', 'error'))
);
CREATE INDEX IF NOT EXISTS idx_job_runs_job_name_started_at ON job_runs(job_name, started_at DESC);

CREATE TABLE IF NOT EXISTS alerts (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    kind            TEXT NOT NULL,
    severity        TEXT NOT NULL,
    message         TEXT NOT NULL,
    payload         JSONB,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    acknowledged_at TIMESTAMPTZ,
    CONSTRAINT chk_alerts_severity CHECK (severity IN ('info', 'warning', 'critical'))
);

INSERT INTO entities (slug, name, kind) VALUES
    ('perso', 'Personnel', 'personal'),
    ('sasu', 'Société', 'company')
ON CONFLICT (slug) DO NOTHING;
