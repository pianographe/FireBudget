-- fire V3 — correctif review (M4) : arbitrage rendu, un remboursement (ex.
-- "remboursements") réduit une dépense, ce n'est JAMAIS un revenu — jusqu'ici
-- kind='income' (seed 002), ce qui gonflait artificiellement le taux
-- d'épargne d'un mois où une dépense était remboursée (compté comme un GAIN
-- au lieu d'une simple annulation partielle de dépense). Nouveau kind
-- 'reimbursement', traité spécifiquement par
-- internal/services/fire.SavingsRate/MonthlyNetFlow (soustrait des dépenses,
-- jamais ajouté aux revenus, plancher à 0 si le remboursement dépasse la
-- dépense du mois).
ALTER TABLE categories DROP CONSTRAINT chk_categories_kind;
ALTER TABLE categories ADD CONSTRAINT chk_categories_kind
    CHECK (kind IN ('expense', 'income', 'transfer', 'tax', 'internal', 'reimbursement'));

UPDATE categories SET kind = 'reimbursement' WHERE slug = 'remboursements';
