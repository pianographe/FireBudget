CREATE TABLE IF NOT EXISTS app_settings (
    key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO app_settings(key,value) VALUES ('tax_regime','ir'), ('csg_rate','0.097'), ('vat_rate','0.20')
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS accounting_snapshots (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    extracted_at DATE NOT NULL UNIQUE,
    balance_cents BIGINT, vat_due_cents BIGINT, csg_n_cents BIGINT,
    csg_n1_cents BIGINT, bnc_cents BIGINT, ik_cents BIGINT,
    monthly_revenue_ht JSONB NOT NULL DEFAULT '[]',
    payload_sha256 TEXT NOT NULL,
    imported_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE tax_provisions DROP CONSTRAINT IF EXISTS chk_tax_provisions_kind;
ALTER TABLE tax_provisions
    ADD CONSTRAINT chk_tax_provisions_kind CHECK (kind IN ('vat','is','urssaf','cfe','other','csg')),
    ADD COLUMN IF NOT EXISTS paid_at DATE,
    ADD COLUMN IF NOT EXISTS paid_amount NUMERIC(14,2),
    ADD COLUMN IF NOT EXISTS paid_transaction_id UUID REFERENCES transactions(id) ON DELETE SET NULL;

INSERT INTO categories(slug,name,kind,inter_entity)
VALUES ('indemnites-km','Indemnités kilométriques','expense',TRUE)
ON CONFLICT (slug) DO NOTHING;

-- Conserver l'historique du compte technique.
UPDATE accounts a SET is_mirror=TRUE, is_active=FALSE
FROM eb_connections b WHERE b.id=a.connection_id AND b.aspsp_name ILIKE '%bourso%'
AND a.name ILIKE 'carte visa ultim%';
