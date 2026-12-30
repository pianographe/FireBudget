-- fire — politique "révision par exception" (retour utilisateur du
-- 2026-08-06 : 1 900 transactions à revoir est inacceptable, l'outil doit
-- coûter ~zéro temps). Le pipeline de catégorisation (internal/services/rules)
-- catégorise désormais automatiquement en "divers"/"divers revenus" les
-- transactions booked non matchées par une règle qui sont soit petites
-- (montant absolu sous un seuil), soit anciennes (au-delà d'un âge maximal) —
-- seul un résidu de transactions significatives ET récentes reste à
-- l'attention humaine.

-- 'auto' distingue une catégorisation automatique "par défaut" (divers) d'une
-- catégorisation par règle explicite ('rule') — la distinction compte pour le
-- replay (une nouvelle règle doit toujours pouvoir reprendre la main sur une
-- transaction reléguée en divers) et pour ne jamais incrémenter hit_count
-- d'une règle pour un classement qui n'en vient pas.
ALTER TABLE transactions DROP CONSTRAINT chk_transactions_categorized_by;
ALTER TABLE transactions ADD CONSTRAINT chk_transactions_categorized_by
    CHECK (categorized_by IS NULL OR categorized_by IN ('rule', 'manual', 'auto'));

INSERT INTO categories (slug, name, kind) VALUES
    ('divers', 'Divers', 'expense'),
    ('divers-revenus', 'Divers revenus', 'income')
ON CONFLICT (slug) DO NOTHING;

-- Soulagement immédiat (pas d'attente du prochain sync) : les pending déjà en
-- base avec needs_review=true (posé par une version antérieure du pipeline)
-- repassent tout de suite à false — elles seront de toute façon remplacées en
-- bloc au prochain sync (ReplacePendingTransactions), mais rien n'oblige
-- l’utilisateur à attendre cette prochaine sync pour ne plus les voir dans "À
-- revoir". Idempotent, sans effet sur les booked.
UPDATE transactions SET needs_review = FALSE WHERE status = 'pending' AND needs_review = TRUE;
