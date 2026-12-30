// categorization.go porte les accès PostgreSQL consommés par
// internal/services/rules.Processor (détecteur de virements internes +
// moteur de règles, jalon V2). Les types de charge utile (rules.Candidate,
// rules.AccountIBAN, rules.CategorizationUpdate, rules.TransferPairUpdate)
// sont définis dans le package rules — CE package (repository) les importe,
// plutôt que l'inverse : rules.Processor n'a qu'un seul consommateur de
// cette forme exacte de données, et le vocabulaire (candidat de
// catégorisation, paire de virement) appartient au domaine "pipeline de
// catégorisation" porté par rules, pas à la couche d'accès aux données —
// contrairement à repository.TransactionRow (partagé par sync ET les tests
// d'intégration), qui reste, lui, défini côté repository. Import
// unidirectionnel repository -> rules (rules n'importe jamais repository),
// donc aucun cycle.
package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/services/rules"
)

// candidateColumns : COALESCE(booking_date, value_date, created_at::date)
// garantit une Date effective JAMAIS nulle pour le détecteur de virements
// internes (fenêtre d'appariement ≤3 jours) — repli ultime sur created_at
// pour l'anomalie théorique d'une transaction sans AUCUNE date connue (ne
// devrait jamais arriver en pratique, cf. internal/services/sync/mapping.go,
// qui filtre déjà ce cas à l'insertion). t.status (G1, revue adversariale) :
// permet à rules.Processor d'EXCLURE les candidats pending du détecteur de
// virements internes (une jambe éphémère n'a pas de sens durable à
// apparier), sans pour autant les exclure du moteur de règles.
const candidateColumns = `
	t.id, t.account_id, a.entity_id, t.status,
	COALESCE(t.booking_date, t.value_date, t.created_at::date),
	t.amount, COALESCE(t.counterparty, ''), COALESCE(t.description, '')
`

// scanCandidate centralise l'ordre de scan des colonnes candidateColumns —
// jamais dupliqué à la main (cf. bug rule_id trouvé pendant le
// développement V2 : une liste de colonnes dupliquée avait divergé de son
// scan sans que rien ne le détecte à la compilation).
func scanCandidate(row pgx.Row) (rules.Candidate, error) {
	var c rules.Candidate
	err := row.Scan(&c.ID, &c.AccountID, &c.EntityID, &c.Status, &c.Date, &c.Amount, &c.Counterparty, &c.Description)
	return c, err
}

// listCandidates factorise le scan commun à ListUncategorizedCandidates et
// ListReplayCandidates.
func (s *Store) listCandidates(ctx context.Context, whereSQL string) ([]rules.Candidate, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+candidateColumns+`
		FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE `+whereSQL+`
		ORDER BY t.id
	`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste candidats catégorisation: %w", err)
	}
	defer rows.Close()

	var out []rules.Candidate
	for rows.Next() {
		c, err := scanCandidate(rows)
		if err != nil {
			return nil, fmt.Errorf("repository: scan candidat catégorisation: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListUncategorizedCandidates renvoie les transactions category_id IS NULL —
// typiquement fraîchement insérées (booked) ou réinsérées (pending, cf.
// ReplacePendingTransactions qui repart toujours de category_id NULL).
// Tri par id (ordre stable et déterministe, cf. rules.DetectInternalTransfers).
func (s *Store) ListUncategorizedCandidates(ctx context.Context) ([]rules.Candidate, error) {
	return s.listCandidates(ctx, "t.category_id IS NULL")
}

// ListReplayCandidates renvoie les transactions éligibles à un replay complet
// (categorized_by='rule' OU category_id IS NULL — JAMAIS 'manual', spec V2)
// PUIS remet immédiatement à zéro leur catégorisation dans la MÊME
// transaction SQL (SELECT ... FOR UPDATE, verrouillage optimiste inutile ici
// : le job "rules_replay" est single-flight côté scheduler — cf. M2, revue
// adversariale, PARTAGÉ avec bank_sync/le post-sync — aucune exécution
// concurrente possible) — un candidat renvoyé par cette méthode a donc déjà
// transitionné côté base vers l'état "non catégorisé" (category_id/
// categorized_by/rule_id NULL, needs_review=true, transfer_peer_id NULL) au
// moment où Processor le retraite.
//
// M3 (revue adversariale) : le lien INVERSE est aussi nettoyé — si une
// transaction B (categorized_by='manual', donc PAS dans le lot resetée
// ci-dessus) a son transfer_peer_id pointant vers une transaction A qui,
// elle, EST resetée par ce replay, B.transfer_peer_id doit repasser à NULL
// lui aussi (sinon B afficherait encore un badge "virement interne" pointant
// vers une transaction qui n'en est plus une, un lien fantôme). Scénario
// réel : A+B appariées automatiquement (categorized_by='rule' sur les deux),
// puis B recatégorisée manuellement par l'utilisateur (PATCH, categorized_by
// devient 'manual' — B sort alors du lot éligible au replay) ; sans ce
// second UPDATE, un replay qui reset A laisserait B avec un
// transfer_peer_id orphelin.
func (s *Store) ListReplayCandidates(ctx context.Context) (out []rules.Candidate, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("repository: begin replay candidats: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	// Éligible : categorized_by IN ('rule','auto') (à réévaluer — la logique de
	// règles a pu changer, ou une nouvelle règle doit pouvoir reprendre la main
	// sur un classement "divers" automatique, cf. politique "révision par
	// exception" 2026-08-06) OU non catégorisée (category_id IS NULL) — JAMAIS
	// 'manual' (spec V2). Le garde IS DISTINCT FROM 'manual' sur la branche
	// category_id IS NULL est défensif : l'invariant actuel (PATCH manuel, cf.
	// internal/handlers/transactions.go) fait que category_id NULL implique
	// toujours categorized_by NULL, mais ne pas en dépendre silencieusement ici
	// évite qu'une évolution future de ce PATCH ne fasse fuiter une ligne
	// manuelle dans un replay.
	const eligible = `t.categorized_by IN ('rule', 'auto') OR (t.category_id IS NULL AND t.categorized_by IS DISTINCT FROM 'manual')`

	rows, queryErr := tx.Query(ctx, `
		SELECT `+candidateColumns+`
		FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE `+eligible+`
		ORDER BY t.id
		FOR UPDATE OF t
	`)
	if queryErr != nil {
		err = fmt.Errorf("repository: liste candidats replay: %w", queryErr)
		return nil, err
	}
	var ids []uuid.UUID
	for rows.Next() {
		c, scanErr := scanCandidate(rows)
		if scanErr != nil {
			rows.Close()
			err = fmt.Errorf("repository: scan candidat replay: %w", scanErr)
			return nil, err
		}
		out = append(out, c)
		ids = append(ids, c.ID)
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		err = rowsErr
		return nil, err
	}

	if len(ids) > 0 {
		// M3 : nettoie D'ABORD le lien inverse porté par des lignes HORS du
		// lot resetée (ex. une jambe déjà passée 'manual') — avant de
		// remettre à zéro le lot lui-même, pour que les deux UPDATE restent
		// indépendants et faciles à auditer (l'ordre entre les deux n'a pas
		// d'incidence fonctionnelle, les deux WHERE sont disjoints en pratique
		// sauf pour les lignes qui sont dans les deux lots, où le résultat
		// final est identique quel que soit l'ordre).
		if _, execErr := tx.Exec(ctx, `
			UPDATE transactions SET transfer_peer_id = NULL, updated_at = NOW()
			WHERE transfer_peer_id = ANY($1::uuid[])
		`, ids); execErr != nil {
			err = fmt.Errorf("repository: nettoyage lien inverse replay: %w", execErr)
			return nil, err
		}
		if _, execErr := tx.Exec(ctx, `
			UPDATE transactions
			SET category_id = NULL, categorized_by = NULL, rule_id = NULL, needs_review = TRUE,
			    transfer_peer_id = NULL, updated_at = NOW()
			WHERE id = ANY($1::uuid[])
		`, ids); execErr != nil {
			err = fmt.Errorf("repository: remise à zéro candidats replay: %w", execErr)
			return nil, err
		}
	}

	if err = tx.Commit(ctx); err != nil {
		err = fmt.Errorf("repository: commit replay candidats: %w", err)
		return nil, err
	}
	return out, nil
}

// ListAccountIBANs liste tous les comptes avec leur IBAN (chaîne vide si
// inconnu) — utilisé par le détecteur de virements internes (heuristique a).
func (s *Store) ListAccountIBANs(ctx context.Context) ([]rules.AccountIBAN, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, COALESCE(iban, '') FROM accounts`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste IBAN comptes: %w", err)
	}
	defer rows.Close()

	var out []rules.AccountIBAN
	for rows.Next() {
		var a rules.AccountIBAN
		if err := rows.Scan(&a.AccountID, &a.IBAN); err != nil {
			return nil, fmt.Errorf("repository: scan IBAN compte: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ApplyCategorizations applique EN LOT (unnest, une seule requête SQL) le
// résultat du pipeline sur un ensemble de transactions : categorized_by suit
// DÉSORMAIS explicitement rules.CategorizationUpdate.CategorizedBy (2026-08-06)
// — PLUS dérivé de CategoryID!=nil comme avant (qui aurait à tort étiqueté
// 'rule' un classement automatique "divers", cf. politique "révision par
// exception") : rule/auto/"" (non catégorisée) sont trois issues bien
// distinctes qui partagent la même forme CategoryID+NeedsReview mais pas la
// même origine.
//
// M1 (revue adversariale) : `AND t.categorized_by IS DISTINCT FROM 'manual'`
// dans le WHERE — course possible entre la lecture des candidats
// (ListUncategorizedCandidates/ListReplayCandidates, un snapshot à un
// instant T) et cet UPDATE (exécuté quelques instants plus tard) : si
// l'utilisateur catégorise MANUELLEMENT une de ces transactions entre-temps
// (PATCH /transactions/{id}, cf. internal/handlers/transactions.go), ce
// garde protège son choix — la ligne concernée n'est PAS écrasée par le
// pipeline automatique, même si elle faisait partie du lot au moment de la
// lecture.
func (s *Store) ApplyCategorizations(ctx context.Context, updates []rules.CategorizationUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(updates))
	categoryIDs := make([]*uuid.UUID, len(updates))
	categorizedBys := make([]*string, len(updates))
	ruleIDs := make([]*uuid.UUID, len(updates))
	needsReviews := make([]bool, len(updates))
	for i, u := range updates {
		ids[i] = u.TransactionID
		categoryIDs[i] = u.CategoryID
		ruleIDs[i] = u.RuleID
		needsReviews[i] = u.NeedsReview
		if u.CategorizedBy != "" {
			by := u.CategorizedBy
			categorizedBys[i] = &by
		}
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE transactions AS t
		SET category_id = u.category_id, categorized_by = u.categorized_by, rule_id = u.rule_id,
		    needs_review = u.needs_review, updated_at = NOW()
		FROM (
			SELECT * FROM unnest($1::uuid[], $2::uuid[], $3::text[], $4::uuid[], $5::bool[])
				AS t(id, category_id, categorized_by, rule_id, needs_review)
		) AS u
		WHERE t.id = u.id AND t.categorized_by IS DISTINCT FROM 'manual'
	`, ids, categoryIDs, categorizedBys, ruleIDs, needsReviews)
	if err != nil {
		return fmt.Errorf("repository: application catégorisations en lot: %w", err)
	}
	return nil
}

// ApplyTransferPairs applique EN LOT (unnest) le résultat du détecteur de
// virements internes : les deux jambes de chaque paire reçoivent categoryID
// (la catégorie "virement-interne"), categorized_by='rule', rule_id=NULL, et
// transfer_peer_id pointant l'une vers l'autre. needs_review dépend de
// l'heuristique qui a produit la paire (G3, revue adversariale) : false pour
// l'heuristique IBAN (confiance haute), true pour l'heuristique montant/date
// (confiance plus faible, confirmation humaine attendue) — porté par chaque
// rules.TransferPairUpdate, jamais une valeur unique pour tout le lot.
//
// M1 : même garde `IS DISTINCT FROM 'manual'` qu'ApplyCategorizations.
func (s *Store) ApplyTransferPairs(ctx context.Context, pairs []rules.TransferPairUpdate, categoryID uuid.UUID) error {
	if len(pairs) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(pairs)*2)
	peers := make([]uuid.UUID, 0, len(pairs)*2)
	needsReviews := make([]bool, 0, len(pairs)*2)
	for _, p := range pairs {
		ids = append(ids, p.LegA, p.LegB)
		peers = append(peers, p.LegB, p.LegA)
		needsReviews = append(needsReviews, p.NeedsReview, p.NeedsReview)
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE transactions AS t
		SET category_id = $1, categorized_by = 'rule', rule_id = NULL, needs_review = u.needs_review,
		    transfer_peer_id = u.peer_id, updated_at = NOW()
		FROM (SELECT * FROM unnest($2::uuid[], $3::uuid[], $4::bool[]) AS t(id, peer_id, needs_review)) AS u
		WHERE t.id = u.id AND t.categorized_by IS DISTINCT FROM 'manual'
	`, categoryID, ids, peers, needsReviews)
	if err != nil {
		return fmt.Errorf("repository: application paires de virement interne en lot: %w", err)
	}
	return nil
}

// UnpairTransaction (M3, revue adversariale) DISSOCIE une paire de virement
// interne détectée à tort (faux positif) : NULLe transfer_peer_id sur LES
// DEUX jambes et remet la transaction demandée (id) à l'état non catégorisé
// (category_id/categorized_by/rule_id NULL, needs_review=true) — l'AUTRE
// jambe, elle, garde sa catégorie "virement interne" actuelle mais perd son
// lien (elle redevient une transaction "virement interne" orpheline, que
// l'utilisateur peut alors recatégoriser normalement via le select réactivé
// une fois le lien coupé). Un faux positif ne doit jamais être irréparable
// depuis l'UI (spec V2 M3) : l'utilisateur retrouve toujours la main.
// ErrTransactionNotFound si id est inconnu ; no-op (renvoie la transaction
// telle quelle) si elle n'est pas actuellement appariée.
func (s *Store) UnpairTransaction(ctx context.Context, id uuid.UUID) (out *models.Transaction, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("repository: begin dissociation: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	var peerID *uuid.UUID
	if err = tx.QueryRow(ctx, `SELECT transfer_peer_id FROM transactions WHERE id = $1`, id).Scan(&peerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrTransactionNotFound
		} else {
			err = fmt.Errorf("repository: lecture transfer_peer_id: %w", err)
		}
		return nil, err
	}

	if peerID != nil {
		if _, execErr := tx.Exec(ctx, `UPDATE transactions SET transfer_peer_id = NULL, updated_at = NOW() WHERE id = $1`, *peerID); execErr != nil {
			err = fmt.Errorf("repository: nullification jambe distante: %w", execErr)
			return nil, err
		}
	}

	row := tx.QueryRow(ctx, `
		UPDATE transactions
		SET transfer_peer_id = NULL, category_id = NULL, categorized_by = NULL, needs_review = TRUE, updated_at = NOW()
		WHERE id = $1
		RETURNING `+transactionColumns, id)
	t, scanErr := scanTransaction(row)
	if scanErr != nil {
		err = fmt.Errorf("repository: dissociation transaction: %w", scanErr)
		return nil, err
	}
	out = t

	if err = tx.Commit(ctx); err != nil {
		err = fmt.Errorf("repository: commit dissociation: %w", err)
		return nil, err
	}
	return out, nil
}
