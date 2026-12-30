-- fire — correctif "compte-miroir Bourso" (bug prod confirmé par autopsie,
-- 2026-08-07). Boursorama livre CHAQUE opération carte sur DEUX comptes de
-- la même connexion : le compte courant (référence banque X) ET un compte
-- technique "Carte Visa Ultim" (référence banque Y) — même montant, même
-- booking_date, libellés différents, les deux ILIKE 'CARTE%'. Mesuré : 1 708
-- paires miroirs, tout l'historique carte compté DEUX FOIS dans les stats et
-- le budget depuis V1.
--
-- Pas d'heuristique automatique fragile ("solde constamment ~0" + "réplique
-- un autre compte") pour ce jalon : le marquage est MANUEL, posé ici par
-- nom+banque. Un futur onglet réglages pourra l'exposer/le déplacer vers une
-- détection assistée — accounts.is_mirror existe déjà pour ça.
--
-- CORRECTIF 2026-08-07 (post-déploiement) : la version initiale de cette
-- migration ajoutait AUSSI `a.kind = 'card'` au marquage — elle n'a RIEN
-- attrapé en prod. Le compte "Carte Visa Ultim" réel est kind='checking'
-- (l'heuristique d'upsert IBAN→checking par défaut, cf.
-- UpsertAccountByIBAN/UpsertAccountByConnUID, ne connaît pas la notion de
-- "compte technique carte" — un nom ne suffit pas à en déduire kind='card').
-- La chirurgie a été faite À LA MAIN en prod (marquage sans le critère kind,
-- recouvrement vérifié 98,1 %, purge de 1 756 lignes) — CETTE MIGRATION EST
-- DÉJÀ ENREGISTRÉE en prod (schema_migrations) et ne s'y ré-exécutera JAMAIS ;
-- l'éditer ici ne change donc RIEN pour la prod actuelle, seulement pour
-- toute installation FRAÎCHE future (nouveau déploiement, environnement de
-- test/dev). Clause kind retirée ci-dessous en conséquence.
--
-- Leçon : seeder les tests avec la forme RÉELLE des données observées en
-- prod, jamais une forme supposée/pratique pour le test — cf. le commentaire
-- de seedTxnCurrencyDated/kind dans mirror_account_integration_test.go.

-- 1) Nouveau champ : un compte miroir n'est jamais une source de vérité
--    patrimoniale ni de dépense — is_active=FALSE (déjà filtré par
--    networth.LatestBalanceSnapshotsAsOf, et par ListAccountsByConnection
--    côté sync depuis ce correctif) porte l'exclusion opérationnelle,
--    is_mirror documente POURQUOI (traçabilité, jamais un simple compte
--    fermé/détaché comme DeleteConnectionCascade).
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS is_mirror BOOLEAN NOT NULL DEFAULT FALSE;

-- 2) Marquage manuel du compte technique Bourso connu : nom "Carte Visa
--    Ultim" (ILIKE — les banques suffixent souvent d'un masque de chiffres,
--    ex. "Carte Visa Ultim ****1234"), connexion dont l'aspsp_name évoque
--    Bourso ("Boursorama" et "BoursoBank" coexistent selon la période
--    d'ouverture du compte). PAS de critère kind (retiré 2026-08-07 — le
--    compte réel est kind='checking', cf. commentaire d'en-tête) : le
--    nom+banque suffisent, et c'est justement tout ce qui distingue
--    fiablement ce compte technique en pratique. No-op silencieux si aucun
--    compte ne correspond (base fraîche, environnement de test).
UPDATE accounts a
SET is_mirror = TRUE, is_active = FALSE
FROM eb_connections c
WHERE a.connection_id = c.id
  AND c.aspsp_name ILIKE '%bourso%'
  AND a.name ILIKE '%carte visa ultim%';

-- 3) Vérification AVANT purge : le compte miroir marqué ci-dessus doit
--    effectivement répliquer un autre compte de la MÊME connexion (même
--    montant + même booking_date, comptes différents) sur au moins 95 % de
--    ses transactions booked — sinon on purgerait potentiellement des
--    lignes réelles. Ne bloque PAS la migration (RAISE WARNING, pas
--    EXCEPTION : une purge légitimement en dessous de 95% sur un petit
--    échantillon ne doit pas bloquer un déploiement), mais le chiffre est
--    tracé en clair dans le log de migration pour revue humaine.
DO $$
DECLARE
    mirror_total   INTEGER;
    mirror_paired  INTEGER;
    coverage_pct   NUMERIC;
BEGIN
    SELECT COUNT(*) INTO mirror_total
    FROM transactions t
    JOIN accounts a ON a.id = t.account_id
    WHERE a.is_mirror AND t.status = 'booked';

    SELECT COUNT(DISTINCT m.id) INTO mirror_paired
    FROM transactions m
    JOIN accounts am ON am.id = m.account_id AND am.is_mirror
    JOIN transactions o ON o.amount = m.amount AND o.booking_date = m.booking_date AND o.account_id <> m.account_id
    JOIN accounts ao ON ao.id = o.account_id AND ao.connection_id = am.connection_id AND NOT ao.is_mirror
    WHERE m.status = 'booked' AND o.status = 'booked';

    IF mirror_total > 0 THEN
        coverage_pct := ROUND(100.0 * mirror_paired / mirror_total, 1);
    ELSE
        coverage_pct := NULL;
    END IF;

    RAISE NOTICE 'compte-miroir Bourso : % transactions booked sur le(s) compte(s) miroir, % appariées (même montant+date) avec un autre compte de la même connexion (% %% de recouvrement)',
        mirror_total, mirror_paired, COALESCE(coverage_pct::text, 'n/a');

    IF mirror_total > 0 AND coverage_pct < 95 THEN
        RAISE WARNING 'compte-miroir Bourso : recouvrement %% en dessous du seuil de confiance de 95%% — vérifier manuellement avant de considérer la purge fiable';
    END IF;
END $$;

-- 4) Avant suppression : reporte sur la jumelle (compte non-miroir de la
--    même connexion, même montant+date) toute catégorisation MANUELLE posée
--    côté miroir — un choix humain ne doit jamais être perdu par cette
--    purge. La jumelle ne reçoit ce report QUE si elle n'a pas déjà elle-même
--    une catégorisation manuelle (jamais écrasée).
WITH twin_pairs AS (
    SELECT DISTINCT ON (m.id)
           m.id AS mirror_id, o.id AS twin_id, m.category_id
    FROM transactions m
    JOIN accounts am ON am.id = m.account_id AND am.is_mirror
    JOIN transactions o ON o.amount = m.amount AND o.booking_date = m.booking_date AND o.account_id <> m.account_id
    JOIN accounts ao ON ao.id = o.account_id AND ao.connection_id = am.connection_id AND NOT ao.is_mirror
    WHERE m.status = 'booked' AND o.status = 'booked'
      AND m.categorized_by = 'manual'
      AND o.categorized_by IS DISTINCT FROM 'manual'
    ORDER BY m.id, o.id
)
UPDATE transactions t
SET category_id = tp.category_id, categorized_by = 'manual', rule_id = NULL, needs_review = FALSE, updated_at = NOW()
FROM twin_pairs tp
WHERE t.id = tp.twin_id;

-- 5) Purge des transactions du/des compte(s) miroir — ce sont des répliques,
--    jamais une source de vérité. transfer_peer_id : la FK ON DELETE SET
--    NULL (migration 005) protège toute jambe distante qui aurait pointé
--    vers une ligne supprimée ici ; si une telle jambe existait (improbable
--    — le détecteur de virements internes exige un montant EXACTEMENT
--    OPPOSÉ, jamais le cas pour deux postages en miroir de même signe), elle
--    redevient simplement non appariée et rentre dans le lot du prochain
--    replay (categorized_by='rule' reste éligible à ListReplayCandidates).
DELETE FROM transactions
WHERE account_id IN (SELECT id FROM accounts WHERE is_mirror);

-- 6) Balayage diagnostique des AUTRES connexions (N26, Revolut, toute autre
--    banque) par la MÊME requête de paires — corrige SEULEMENT Bourso dans
--    cette migration (marquage manuel, cf. point 2), mais rapporte tout
--    volume comparable ailleurs pour investigation humaine ultérieure.
--    NOT is_mirror des deux côtés : Bourso, déjà corrigé ci-dessus, doit
--    ressortir proche de 0 ici (confirmation que le fix a fonctionné) ;
--    toute autre connexion qui ressortirait avec un volume significatif
--    signale un pattern à investiguer, PAS à corriger automatiquement ici.
DO $$
DECLARE
    conn RECORD;
    pair_count INTEGER;
BEGIN
    FOR conn IN SELECT id, aspsp_name FROM eb_connections ORDER BY aspsp_name LOOP
        SELECT COUNT(DISTINCT t1.id) INTO pair_count
        FROM transactions t1
        JOIN accounts a1 ON a1.id = t1.account_id AND a1.connection_id = conn.id AND NOT a1.is_mirror
        JOIN transactions t2 ON t2.amount = t1.amount AND t2.booking_date = t1.booking_date AND t2.account_id <> t1.account_id
        JOIN accounts a2 ON a2.id = t2.account_id AND a2.connection_id = conn.id AND NOT a2.is_mirror
        WHERE t1.status = 'booked' AND t2.status = 'booked' AND t1.id < t2.id;

        IF pair_count > 0 THEN
            RAISE NOTICE 'balayage comptes-miroirs : connexion % (%) — % paire(s) potentielle(s) (même montant+date, comptes distincts, hors compte(s) déjà marqué(s) miroir)',
                conn.id, conn.aspsp_name, pair_count;
        END IF;
    END LOOP;
END $$;
