-- fire V2 — moteur de règles + détecteur de virements internes.
--
-- transfer_peer_id relie les deux jambes d'un même virement interne détecté
-- automatiquement (compte A -> compte B, tous deux connus de cette base) :
-- auto-référence sur transactions, NULL pour toute transaction qui n'est pas
-- une jambe de virement interne appariée. Pas de contrainte d'unicité stricte
-- (ex. UNIQUE) sur cette colonne : la paire est symétrique
-- (A.transfer_peer_id = B.id ET B.transfer_peer_id = A.id), donc la valeur se
-- répète naturellement une fois par jambe — une UNIQUE classique l'interdirait.
ALTER TABLE transactions ADD COLUMN IF NOT EXISTS transfer_peer_id UUID REFERENCES transactions(id);
CREATE INDEX IF NOT EXISTS idx_transactions_transfer_peer_id ON transactions(transfer_peer_id) WHERE transfer_peer_id IS NOT NULL;

-- Le détecteur/moteur de règles interroge fréquemment "les transactions non
-- catégorisées" (category_id IS NULL) pour construire son lot de candidats
-- (post-sync ET replay) — index partiel dédié plutôt que de scanner toute la table.
CREATE INDEX IF NOT EXISTS idx_transactions_uncategorized ON transactions(account_id) WHERE category_id IS NULL;
