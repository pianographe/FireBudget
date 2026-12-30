-- fire — correctif dédup prod (bug constaté le 2026-08-06) : certains ASPSP
-- (Bourso confirmé) reformulent le libellé d'une même transaction entre deux
-- synchronisations (forme tronquée puis longue) — le dedup_hash actuel, qui
-- dérive de la description NORMALISÉE (cf. internal/services/sync/dedup.go),
-- change alors entre les deux passages et la transaction booked rentre EN
-- DOUBLE. Mesuré en prod : 22 lignes en trop, 3 465 € comptés deux fois.
-- eb_entry_reference, lui, est STABLE d'une sync à l'autre et fourni sur
-- 5028/5028 transactions booked en prod (toutes banques confondues) : c'est
-- la vraie clé naturelle d'une transaction bancaire, contrairement au hash
-- dérivé du texte affiché (qui n'est qu'un repli pour les booked sans
-- référence — aucune en prod aujourd'hui, mais gardé pour les ASPSP qui n'en
-- fourniraient pas).

-- 1) Nettoyage ONE-SHOT des doublons déjà en base, AVANT la pose de l'index
--    unique (sinon la contrainte échoue immédiatement sur les doublons
--    existants). Pour chaque groupe (account_id, eb_entry_reference) parmi
--    les booked à référence non vide, on ne garde qu'UNE ligne : priorité à
--    celle déjà catégorisée manuellement (categorized_by='manual' — un choix
--    humain ne doit jamais être perdu par ce nettoyage automatique), sinon à
--    la description la plus longue (la forme la plus riche renvoyée par la
--    banque), sinon à la plus ancienne (created_at ASC, déterministe).
DO $$
BEGIN
    -- Repointe la jambe distante d'un virement interne (transfer_peer_id)
    -- qui visait une perdante, vers la survivante de son groupe — AVANT toute
    -- suppression, pour ne jamais perdre un appariement déjà posé par le
    -- détecteur sur une des lignes en double.
    WITH ranked AS (
        SELECT id, account_id, eb_entry_reference,
               ROW_NUMBER() OVER (
                   PARTITION BY account_id, eb_entry_reference
                   ORDER BY (categorized_by = 'manual') DESC,
                            LENGTH(COALESCE(description, '')) DESC,
                            created_at ASC
               ) AS rn
        FROM transactions
        WHERE status = 'booked' AND eb_entry_reference IS NOT NULL AND eb_entry_reference <> ''
    ),
    survivors AS (
        SELECT id AS survivor_id, account_id, eb_entry_reference FROM ranked WHERE rn = 1
    ),
    losers AS (
        SELECT r.id AS loser_id, s.survivor_id
        FROM ranked r
        JOIN survivors s ON s.account_id = r.account_id AND s.eb_entry_reference = r.eb_entry_reference
        WHERE r.rn > 1
    )
    UPDATE transactions t
    SET transfer_peer_id = l.survivor_id, updated_at = NOW()
    FROM losers l
    WHERE t.transfer_peer_id = l.loser_id;

    -- La survivante hérite de l'appariement de la perdante si elle n'en a pas
    -- déjà un elle-même (une survivante déjà appariée garde SON appariement,
    -- jamais écrasé par celui d'une perdante).
    WITH ranked AS (
        SELECT id, account_id, eb_entry_reference,
               ROW_NUMBER() OVER (
                   PARTITION BY account_id, eb_entry_reference
                   ORDER BY (categorized_by = 'manual') DESC,
                            LENGTH(COALESCE(description, '')) DESC,
                            created_at ASC
               ) AS rn
        FROM transactions
        WHERE status = 'booked' AND eb_entry_reference IS NOT NULL AND eb_entry_reference <> ''
    ),
    survivors AS (
        SELECT id AS survivor_id, account_id, eb_entry_reference FROM ranked WHERE rn = 1
    ),
    losers AS (
        SELECT r.id AS loser_id, s.survivor_id
        FROM ranked r
        JOIN survivors s ON s.account_id = r.account_id AND s.eb_entry_reference = r.eb_entry_reference
        WHERE r.rn > 1
    )
    UPDATE transactions t
    SET transfer_peer_id = l_tx.transfer_peer_id, updated_at = NOW()
    FROM losers l
    JOIN transactions l_tx ON l_tx.id = l.loser_id
    WHERE t.id = l.survivor_id AND l_tx.transfer_peer_id IS NOT NULL AND t.transfer_peer_id IS NULL;

    -- Supprime les perdantes (la FK ON DELETE SET NULL de la migration 005
    -- protège tout lien résiduel qui aurait échappé aux deux étapes ci-dessus).
    WITH ranked AS (
        SELECT id, account_id, eb_entry_reference,
               ROW_NUMBER() OVER (
                   PARTITION BY account_id, eb_entry_reference
                   ORDER BY (categorized_by = 'manual') DESC,
                            LENGTH(COALESCE(description, '')) DESC,
                            created_at ASC
               ) AS rn
        FROM transactions
        WHERE status = 'booked' AND eb_entry_reference IS NOT NULL AND eb_entry_reference <> ''
    )
    DELETE FROM transactions WHERE id IN (SELECT id FROM ranked WHERE rn > 1);
END $$;

-- 2) Nouvelle clé d'unicité des booked : (account_id, eb_entry_reference)
--    quand la référence est renseignée — remplace en pratique
--    uq_transactions_dedup_hash_booked (migration 001), CONSERVÉ tel quel
--    comme repli pour les booked SANS référence (aucune en prod aujourd'hui,
--    mais un ASPSP qui n'en fournirait pas doit rester couvert) et pour les
--    pending (jamais concernés par cette clé, inchangés).
CREATE UNIQUE INDEX IF NOT EXISTS uq_transactions_account_entry_ref_booked
    ON transactions(account_id, eb_entry_reference)
    WHERE status = 'booked' AND eb_entry_reference IS NOT NULL AND eb_entry_reference <> '';
