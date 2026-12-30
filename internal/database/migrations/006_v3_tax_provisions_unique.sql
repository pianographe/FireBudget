-- fire V3 — patrimoine, FIRE, pro.
--
-- Le job mensuel tax_provisions_estimate (internal/services/tax) upserte une
-- provision par (entité, nature, période) SANS jamais écraser une ligne déjà
-- overridée à la main (computed=false) — cf. repository.UpsertComputedTaxProvision,
-- qui s'appuie sur cet index UNIQUE pour poser un ON CONFLICT ... WHERE computed.
CREATE UNIQUE INDEX IF NOT EXISTS uq_tax_provisions_entity_kind_period
    ON tax_provisions(entity_id, kind, period_start, period_end);
