package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/services/rules"
)

// TransactionRow est la forme d'entrée utilisée par InsertBooked et
// ReplacePendingTransactions — indépendante du type Enable Banking d'origine
// (mapping fait par internal/services/sync), pour garder ce package sans
// dépendance vers le client EB.
type TransactionRow struct {
	AccountID uuid.UUID
	// BookingDate est nullable (migration 003) : nil pour un pending sans
	// date de comptabilisation connue (carte à débit différé, bug prod
	// 2026-08-03) — jamais nil pour une ligne booked (filtrée en amont par
	// internal/services/sync si la banque n'en fournit pas).
	BookingDate      *time.Time
	ValueDate        *time.Time
	Amount           string // décimal signé (débit négatif), jamais un float — cf. NUMERIC(14,2)
	Currency         string
	Counterparty     string
	Description      string
	EBEntryReference string
	DedupHash        string
	Raw              []byte // JSONB brut Enable Banking d'origine
}

// InsertBooked insère une transaction "booked". Le bool renvoyé indique si la
// ligne a effectivement été INSÉRÉE (true) ou si elle existait déjà — comme
// doublon reconnu, ou comme mise à jour d'un libellé enrichi (false) — utilisé
// par le sync pour ses statistiques job_runs.stats.
//
// Deux clés d'idempotence, choisies selon la donnée disponible (bug prod du
// 2026-08-06, LOT C) :
//
//   - eb_entry_reference NON VIDE (le cas normal — fourni sur 100% des booked
//     en prod, toutes banques) : clé (account_id, eb_entry_reference), la
//     vraie clé naturelle d'une transaction bancaire. Certains ASPSP (Bourso
//     confirmé) REFORMULENT le libellé d'une même transaction entre deux
//     synchronisations (forme tronquée puis longue) — l'ancien dédup par
//     dedup_hash (dérivé du texte normalisé) considérait alors la 2e version
//     comme une NOUVELLE transaction (22 doublons constatés en prod, 3 465 €
//     comptés en double). Ici, ON CONFLICT sur cette clé stable ENRICHIT la
//     ligne existante (description/counterparty pris à la version la plus
//     LONGUE des deux, jamais un doublon) plutôt que d'en créer une seconde.
//   - eb_entry_reference VIDE (repli défensif, aucun cas connu en prod
//     aujourd'hui) : comportement INCHANGÉ, ON CONFLICT (dedup_hash) DO NOTHING
//     (index partiel uq_transactions_dedup_hash_booked, migration 001).
func (s *Store) InsertBooked(ctx context.Context, row TransactionRow) (bool, error) {
	if row.EBEntryReference != "" {
		return s.insertBookedByEntryReference(ctx, row)
	}
	return s.insertBookedByDedupHash(ctx, row)
}

func (s *Store) insertBookedByEntryReference(ctx context.Context, row TransactionRow) (bool, error) {
	var inserted bool
	err := s.pool.QueryRow(ctx, `
		INSERT INTO transactions (account_id, status, booking_date, value_date, amount, currency,
		                           counterparty, description, eb_entry_reference, dedup_hash, raw)
		VALUES ($1, 'booked', $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (account_id, eb_entry_reference) WHERE status = 'booked' AND eb_entry_reference IS NOT NULL AND eb_entry_reference <> ''
		DO UPDATE SET
			description = CASE
				WHEN COALESCE(LENGTH(EXCLUDED.description), 0) > COALESCE(LENGTH(transactions.description), 0)
				THEN EXCLUDED.description ELSE transactions.description END,
			counterparty = CASE
				WHEN COALESCE(LENGTH(EXCLUDED.counterparty), 0) > COALESCE(LENGTH(transactions.counterparty), 0)
				THEN EXCLUDED.counterparty ELSE transactions.counterparty END,
			updated_at = NOW()
		RETURNING (xmax = 0)
	`,
		row.AccountID, row.BookingDate, row.ValueDate, row.Amount, row.Currency,
		nullIfEmpty(row.Counterparty), nullIfEmpty(row.Description), nullIfEmpty(row.EBEntryReference),
		row.DedupHash, row.Raw,
	).Scan(&inserted)
	if err != nil {
		return false, fmt.Errorf("repository: insertion transaction booked (eb_entry_reference): %w", err)
	}
	return inserted, nil
}

func (s *Store) insertBookedByDedupHash(ctx context.Context, row TransactionRow) (bool, error) {
	ct, err := s.pool.Exec(ctx, `
		INSERT INTO transactions (account_id, status, booking_date, value_date, amount, currency,
		                           counterparty, description, eb_entry_reference, dedup_hash, raw)
		VALUES ($1, 'booked', $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (dedup_hash) WHERE status = 'booked' DO NOTHING
	`,
		row.AccountID, row.BookingDate, row.ValueDate, row.Amount, row.Currency,
		nullIfEmpty(row.Counterparty), nullIfEmpty(row.Description), nullIfEmpty(row.EBEntryReference),
		row.DedupHash, row.Raw,
	)
	if err != nil {
		return false, fmt.Errorf("repository: insertion transaction booked (dedup_hash): %w", err)
	}
	return ct.RowsAffected() == 1, nil
}

// ReplacePendingTransactions remplace ATOMIQUEMENT l'état "pending" courant
// d'un compte : DELETE de tous les pending existants puis réinsertion du lot
// fourni, dans une seule transaction SQL (spec : "DELETE tous les pending du
// compte puis réinsertion de l'état courant" — jamais de fenêtre où le compte
// serait vu avec des pending obsolètes ET les nouveaux en même temps).
func (s *Store) ReplacePendingTransactions(ctx context.Context, accountID uuid.UUID, rows []TransactionRow) (err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("repository: begin replace pending: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if _, err = tx.Exec(ctx, `DELETE FROM transactions WHERE account_id = $1 AND status = 'pending'`, accountID); err != nil {
		return fmt.Errorf("repository: purge pending: %w", err)
	}

	for _, row := range rows {
		if _, err = tx.Exec(ctx, `
			INSERT INTO transactions (account_id, status, booking_date, value_date, amount, currency,
			                           counterparty, description, eb_entry_reference, dedup_hash, raw)
			VALUES ($1, 'pending', $2, $3, $4, $5, $6, $7, $8, $9, $10)
		`,
			accountID, row.BookingDate, row.ValueDate, row.Amount, row.Currency,
			nullIfEmpty(row.Counterparty), nullIfEmpty(row.Description), nullIfEmpty(row.EBEntryReference),
			row.DedupHash, row.Raw,
		); err != nil {
			return fmt.Errorf("repository: insertion pending: %w", err)
		}
	}

	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("repository: commit replace pending: %w", err)
	}
	return nil
}

// UpsertBalanceSnapshot upserte le solde du jour d'un compte
// (uq_balance_snapshots_account_date).
func (s *Store) UpsertBalanceSnapshot(ctx context.Context, accountID uuid.UUID, date time.Time, balance, currency string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO balance_snapshots (account_id, snapshot_date, balance, currency)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (account_id, snapshot_date) DO UPDATE SET balance = EXCLUDED.balance, currency = EXCLUDED.currency
	`, accountID, date, balance, currency)
	if err != nil {
		return fmt.Errorf("repository: upsert balance_snapshot: %w", err)
	}
	return nil
}

// CountTransactions sert fire_transactions_rows (gauge rafraîchie post-sync).
func (s *Store) CountTransactions(ctx context.Context) (int64, error) {
	var n int64
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM transactions`).Scan(&n); err != nil {
		return 0, fmt.Errorf("repository: comptage transactions: %w", err)
	}
	return n, nil
}

// TransactionFilter porte les filtres/pagination de GET /api/v1/transactions.
type TransactionFilter struct {
	AccountID *uuid.UUID
	From      *time.Time
	To        *time.Time
	Query     string // recherche texte (ILIKE) sur counterparty/description
	// NeedsReview (V2) : non nil pour filtrer explicitement sur cette colonne
	// (onglet "À revoir" du front /transactions, needs_review=true) — nil
	// laisse passer tous les statuts, comme avant V2.
	NeedsReview *bool
	// Entity (2026-08-06, LOT B) : "perso"|"sasu" — filtre sur entities.slug
	// via le compte de la transaction. Chaîne vide = pas de filtre (comme les
	// autres champs optionnels de ce struct).
	Entity  string
	Page    int // 1-indexé
	PerPage int
}

// TransactionSummary enrichit models.Transaction des informations "où/qui"
// que l'UI affiche systématiquement (2026-08-06, LOT B — visibilité
// banque/compte/entité) : nom du compte, banque (aspsp_name de la connexion,
// "Manuel" si le compte est détaché — cf. DeleteConnectionCascade, un compte
// avec historique survit à la suppression de sa connexion) et slug d'entité
// (perso/sasu). Même pattern que ConnectionSummary (embedding + JOIN unique,
// jamais de N+1 : les trois informations viennent d'UNE SEULE requête SQL,
// cf. ListTransactions).
type TransactionSummary struct {
	models.Transaction
	AccountName string `json:"account_name"`
	Bank        string `json:"bank"`
	EntitySlug  string `json:"entity_slug"`
}

// TransactionsPage est la page de résultats renvoyée par ListTransactions.
// Page/PerPage (F2, revue adversariale) sont les valeurs RÉELLEMENT
// appliquées après bornage (jamais la valeur brute demandée par le client :
// un per_page=99999 en entrée doit se refléter en meta comme 200, la borne
// haute réellement utilisée dans le LIMIT SQL — sinon le front calcule une
// pagination fausse).
type TransactionsPage struct {
	Data    []TransactionSummary
	Total   int64
	Page    int
	PerPage int
}

// transactionListJoin est partagé par le comptage et la liste (mêmes filtres,
// même périmètre) — accounts/entities sont NOT NULL sur transactions/accounts
// (INNER JOIN sans risque de perdre une ligne) ; eb_connections est LEFT JOIN
// : un compte détaché ou saisi manuellement (connection_id NULL) doit rester
// visible, avec bank="Manuel".
const transactionListJoin = `
	FROM transactions t
	JOIN accounts a ON a.id = t.account_id
	JOIN entities e ON e.id = a.entity_id
	LEFT JOIN eb_connections c ON c.id = a.connection_id
`

// ListTransactions applique les filtres de TransactionFilter et pagine. Tri
// (bug prod 2026-08-03, booking_date désormais nullable) : les pending
// d'abord (généralement plus récentes/actionnables), triées par value_date
// DESC ; puis les booked, triées par booking_date DESC ; NULLS LAST dans les
// deux cas (une transaction sans date connue ne doit jamais remonter en
// tête) ; created_at DESC en dernier recours pour une pagination stable.
//
// EXCEPTION (2026-08-06, politique "révision par exception") : dans l'onglet
// "À revoir" (NeedsReview=true), le tri devient ABS(amount) DESC — le plus
// significatif d'abord, "le plus utile en premier" (spec). Sans risque de
// mélanger avec le tri pending-d'abord habituel : une pending n'est plus
// JAMAIS needs_review=true (cf. internal/services/rules.Processor.categorize),
// ce sous-ensemble ne contient donc que des booked.
func (s *Store) ListTransactions(ctx context.Context, filter TransactionFilter) (*TransactionsPage, error) {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	perPage := filter.PerPage
	if perPage < 1 || perPage > 200 {
		perPage = 50
	}

	var where []string
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if filter.AccountID != nil {
		where = append(where, "t.account_id = "+arg(*filter.AccountID))
	}
	if filter.From != nil {
		where = append(where, "t.booking_date >= "+arg(*filter.From))
	}
	if filter.To != nil {
		where = append(where, "t.booking_date <= "+arg(*filter.To))
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		p := arg("%" + q + "%")
		where = append(where, fmt.Sprintf("(t.counterparty ILIKE %s OR t.description ILIKE %s)", p, p))
	}
	if filter.NeedsReview != nil {
		where = append(where, "t.needs_review = "+arg(*filter.NeedsReview))
	}
	if filter.Entity != "" {
		where = append(where, "e.slug = "+arg(filter.Entity))
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = "WHERE " + strings.Join(where, " AND ")
	}

	var total int64
	countSQL := "SELECT COUNT(*) " + transactionListJoin + whereSQL
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("repository: comptage transactions filtrées: %w", err)
	}

	limitArg := arg(perPage)
	offsetArg := arg((page - 1) * perPage)
	orderSQL := `ORDER BY
		  CASE WHEN t.status = 'pending' THEN 0 ELSE 1 END,
		  CASE WHEN t.status = 'pending' THEN t.value_date ELSE t.booking_date END DESC NULLS LAST,
		  t.created_at DESC`
	if filter.NeedsReview != nil && *filter.NeedsReview {
		// "À revoir" (2026-08-06) : le plus significatif d'abord — jamais de
		// pending dans ce sous-ensemble (cf. commentaire de ListTransactions),
		// donc ABS(amount) seul comme critère, created_at en repli déterministe.
		orderSQL = `ORDER BY ABS(t.amount) DESC, t.created_at DESC`
	}
	// t.* qualifié (pas transactionColumns, partagée avec les endpoints
	// mono-transaction qui n'ont pas ce JOIN) + 3 colonnes enrichies
	// (account_name/bank/entity_slug, LOT B) — UN SEUL aller-retour SQL,
	// jamais de N+1 par ligne pour résoudre ces informations.
	listSQL := fmt.Sprintf(`
		SELECT t.id, t.account_id, t.status, t.booking_date, t.value_date, t.amount, t.currency,
		       COALESCE(t.counterparty, ''), COALESCE(t.description, ''), COALESCE(t.eb_entry_reference, ''),
		       t.category_id, COALESCE(t.categorized_by, ''), t.rule_id, t.needs_review, t.transfer_peer_id,
		       t.created_at, t.updated_at,
		       a.name, COALESCE(c.aspsp_name, 'Manuel'), e.slug
		%s %s
		%s
		LIMIT %s OFFSET %s
	`, transactionListJoin, whereSQL, orderSQL, limitArg, offsetArg)

	rows, err := s.pool.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("repository: liste transactions: %w", err)
	}
	defer rows.Close()

	var data []TransactionSummary
	for rows.Next() {
		var ts TransactionSummary
		if err := rows.Scan(
			&ts.ID, &ts.AccountID, &ts.Status, &ts.BookingDate, &ts.ValueDate, &ts.Amount, &ts.Currency,
			&ts.Counterparty, &ts.Description, &ts.EBEntryReference,
			&ts.CategoryID, &ts.CategorizedBy, &ts.RuleID, &ts.NeedsReview, &ts.TransferPeerID,
			&ts.CreatedAt, &ts.UpdatedAt,
			&ts.AccountName, &ts.Bank, &ts.EntitySlug,
		); err != nil {
			return nil, fmt.Errorf("repository: scan transaction enrichie: %w", err)
		}
		data = append(data, ts)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &TransactionsPage{Data: data, Total: total, Page: page, PerPage: perPage}, nil
}

// ErrTransactionNotFound est renvoyée quand un id de transaction ne
// correspond à aucune ligne transactions.
var ErrTransactionNotFound = errors.New("repository: transaction introuvable")

// transactionColumns : liste de colonnes partagée par GetTransaction et
// UpdateTransactionManualCategory (RETURNING) — même forme que ListTransactions.
const transactionColumns = `
	id, account_id, status, booking_date, value_date, amount, currency,
	COALESCE(counterparty, ''), COALESCE(description, ''), COALESCE(eb_entry_reference, ''),
	category_id, COALESCE(categorized_by, ''), rule_id, needs_review, transfer_peer_id, created_at, updated_at
`

func scanTransaction(row pgx.Row) (*models.Transaction, error) {
	var t models.Transaction
	err := row.Scan(
		&t.ID, &t.AccountID, &t.Status, &t.BookingDate, &t.ValueDate, &t.Amount, &t.Currency,
		&t.Counterparty, &t.Description, &t.EBEntryReference,
		&t.CategoryID, &t.CategorizedBy, &t.RuleID, &t.NeedsReview, &t.TransferPeerID, &t.CreatedAt, &t.UpdatedAt,
	)
	return &t, err
}

// GetTransaction lit une transaction par id.
func (s *Store) GetTransaction(ctx context.Context, id uuid.UUID) (*models.Transaction, error) {
	t, err := scanTransaction(s.pool.QueryRow(ctx, `SELECT `+transactionColumns+` FROM transactions WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTransactionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture transaction: %w", err)
	}
	return t, nil
}

// UpdateTransactionManualCategory implémente la catégorisation MANUELLE
// (PATCH /api/v1/transactions/{id}, spec V2) : categoryID non nil ->
// categorized_by='manual', rule_id=NULL (un choix manuel écrase toujours un
// classement automatique antérieur), needs_review=false. categoryID nil (le
// client "décatégorise" explicitement) -> category_id/categorized_by/rule_id
// tous NULL, needs_review=TRUE (spec : "un PATCH avec category_id null remet
// needs_review=true") — categorized_by repart à NULL plutôt que de rester
// 'manual' sans catégorie, incohérent avec categories.category_id absent.
// transfer_peer_id n'est PAS touché ici : une jambe de virement interne
// recatégorisée manuellement reste ratachée à son autre jambe (le lien
// factuel entre les deux transactions bancaires ne dépend pas du choix de
// catégorie affiché).
func (s *Store) UpdateTransactionManualCategory(ctx context.Context, id uuid.UUID, categoryID *uuid.UUID) (*models.Transaction, error) {
	var categorizedBy any
	needsReview := categoryID == nil
	if categoryID != nil {
		categorizedBy = "manual"
	}
	t, err := scanTransaction(s.pool.QueryRow(ctx, `
		UPDATE transactions
		SET category_id = $2, categorized_by = $3, rule_id = NULL, needs_review = $4, updated_at = NOW()
		WHERE id = $1
		RETURNING `+transactionColumns,
		id, categoryID, categorizedBy, needsReview,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTransactionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: catégorisation manuelle transaction: %w", err)
	}
	return t, nil
}

// ListTransactionsForPreview renvoie TOUTES les transactions (tout statut de
// catégorisation confondu — la preview d'une nouvelle règle doit montrer son
// impact potentiel sur l'historique complet, pas seulement sur les
// non-catégorisées), avec l'entity_id de leur compte (nécessaire à
// rules.Apply, critère entity_id). Utilisée UNIQUEMENT par
// POST /api/v1/category-rules/preview — le lot est ensuite filtré côté Go
// par rules.Matches (cf. internal/handlers/category_rules.go), jamais par
// une réplique SQL des critères (le point de /preview est justement de
// réutiliser la MÊME logique de matching que le moteur réel).
func (s *Store) ListTransactionsForPreview(ctx context.Context) ([]rules.Candidate, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+candidateColumns+`
		FROM transactions t JOIN accounts a ON a.id = t.account_id
		ORDER BY COALESCE(t.booking_date, t.value_date) DESC NULLS LAST, t.created_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste transactions pour preview: %w", err)
	}
	defer rows.Close()

	var out []rules.Candidate
	for rows.Next() {
		var c rules.Candidate
		if err := rows.Scan(&c.ID, &c.AccountID, &c.EntityID, &c.Date, &c.Amount, &c.Counterparty, &c.Description); err != nil {
			return nil, fmt.Errorf("repository: scan transaction preview: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// TransactionStats est le résultat de GET /api/v1/transactions/stats.
type TransactionStats struct {
	Total       int64          `json:"total"`
	Categorized int64          `json:"categorized"`
	NeedsReview int64          `json:"needs_review"`
	ByCategory  []CategoryStat `json:"by_category"`
	// ExcludedCount (correctif 2026-08-07, cause 1) : nombre de transactions
	// BOOKED catégorisées de devise NON-EUR sur la même fenêtre [from,to]/
	// entity — donc EXCLUES de ByCategory (t.currency = 'EUR', cf.
	// TransactionStats) — même convention que
	// ListSavingsTransactions/LiquidTotal : jamais un silence qui laisserait
	// croire l'agrégat complet.
	ExcludedCount int64 `json:"excluded_count"`
	// InterEntityExcludedCount (correctif 2026-08-07, "rémunération gonfle le
	// consolidé") : nombre de transactions EUR catégorisées sur une catégorie
	// inter_entity (ex. remuneration/remuneration-recue) EXCLUES de ByCategory
	// UNIQUEMENT en scope "Tous" (entity == "") — la jambe dépense SASU et la
	// jambe revenu perso d'un même flux intra-foyer (rémunération dirigeant)
	// disparaissent ENSEMBLE du consolidé, jamais l'une sans l'autre, pour ne
	// pas gonfler à la fois les dépenses ET les revenus d'un mouvement qui
	// n'est qu'un déplacement interne. Toujours 0 quand un filtre entity est
	// posé (perso/sasu comptent alors ces catégories normalement — une vraie
	// dépense/un vrai revenu du point de vue de CETTE entité).
	InterEntityExcludedCount int64 `json:"inter_entity_excluded_count"`
}

// CategoryStat est l'agrégat d'une catégorie au sein de TransactionStats.
type CategoryStat struct {
	CategoryID   uuid.UUID `json:"category_id"`
	CategorySlug string    `json:"category_slug"`
	CategoryName string    `json:"category_name"`
	Count        int64     `json:"count"`
	AmountSum    string    `json:"amount_sum"`
}

// transactionStatsJoin est partagé par les trois requêtes de TransactionStats
// (comptages globaux, agrégat par catégorie, comptage des exclusions devise)
// — toujours joint à accounts/entities (même garantie NOT NULL que
// transactionListJoin, aucun risque de perdre une ligne) pour permettre le
// filtre ?entity=perso|sasu sur les TROIS, pas seulement sur la liste
// (correctif 2026-08-07, cause 3).
const transactionStatsJoin = `
	FROM transactions t
	JOIN accounts a ON a.id = t.account_id
	JOIN entities e ON e.id = a.entity_id
`

// TransactionStats agrège les transactions sur [from, to] (bornes
// optionnelles, mêmes filtres que ListTransactions : booking_date >=/<=) et
// entity ("perso"|"sasu", "" = pas de filtre — correctif 2026-08-07, cause 3,
// même mécanique qu'entity sur ListTransactions) — sert la revue de
// catégorisation ET le budget V3.
//
// Correctif 2026-08-07 (bug prod signalé : /budget "12 mois glissants"
// affichait des dépenses nettes de 9 430 926 €, cause 1) : l'agrégat
// MONÉTAIRE par catégorie (ByCategory — donc aussi tout ce qui en dérive
// côté /budget : barres par catégorie, dépenses nettes/brut/remboursé) est
// désormais borné à t.currency = 'EUR', aligné sur
// ListSavingsTransactions/SumAmountByCategorySlug (G1 V3). Racine du bug :
// 19 transactions VND (9 158 820 VND) additionnées telles quelles comme si
// leur montant brut était en euros. Total/Categorized/NeedsReview restent EUX
// currency-agnostiques : ce sont des COMPTAGES d'enregistrements (une
// transaction VND est un enregistrement bien réel, "à revoir" ou "à
// catégoriser" comme une autre), jamais une somme monétaire mélangeable — le
// bug ne les concernait pas, aucune raison de les amputer. ExcludedCount
// expose le nombre de transactions non-EUR qui auraient sinon compté dans
// ByCategory, pour un affichage explicite côté front (même convention que
// ListSavingsTransactions).
//
// Correctif 2026-08-07 (rectificatif utilisateur : la rémunération
// SASU→l’utilisateur est une sortie pour la société ET une recette pour le
// perso — correct par entité, mais le CONSOLIDÉ "Tous" gonflait à la fois
// dépenses et revenus d'un flux qui n'est qu'un déplacement interne au foyer
// économique) : en scope "Tous" (entity == ""), les catégories marquées
// categories.inter_entity (migration 013 : remuneration/remuneration-recue)
// sont retirées de ByCategory — les DEUX jambes du même flux disparaissent
// ENSEMBLE du consolidé, jamais l'une sans l'autre. Avec un filtre entity
// posé (perso ou sasu), elles comptent normalement : une vraie dépense du
// point de vue SASU, un vrai revenu du point de vue perso.
// InterEntityExcludedCount expose le nombre de transactions ainsi neutralisées.
func (s *Store) TransactionStats(ctx context.Context, from, to *time.Time, entity string) (*TransactionStats, error) {
	var where []string
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if from != nil {
		where = append(where, "t.booking_date >= "+arg(*from))
	}
	if to != nil {
		where = append(where, "t.booking_date <= "+arg(*to))
	}
	if entity != "" {
		where = append(where, "e.slug = "+arg(entity))
	}
	// a.is_active (correctif 2026-08-07, "compte-miroir Bourso") : jamais
	// paramétrable côté client, TOUJOURS appliqué — un compte inactif
	// (détaché via DeleteConnectionCascade, ou miroir via migration 012)
	// n'a sa place dans AUCUN agrégat courant, comptages inclus (à la
	// différence du filtre devise ci-dessous, qui ne borne QUE la somme
	// monétaire : un compte inactif n'est pas juste "à ne pas sommer", il
	// est complètement hors du périmètre budgétaire actuel — même logique
	// que networth.LatestBalanceSnapshotsAsOf, qui exclut déjà is_active).
	where = append(where, "a.is_active")
	// where contient toujours au moins a.is_active : whereSQL n'est donc
	// jamais vide, contrairement à avant ce correctif (d'où la disparition
	// des branches "if whereSQL == vide" plus bas, devenues mortes).
	whereSQL := "WHERE " + strings.Join(where, " AND ")

	var stats TransactionStats
	totalSQL := fmt.Sprintf(`
		SELECT COUNT(*), COUNT(*) FILTER (WHERE t.category_id IS NOT NULL), COUNT(*) FILTER (WHERE t.needs_review)
		%s %s
	`, transactionStatsJoin, whereSQL)
	if err := s.pool.QueryRow(ctx, totalSQL, args...).Scan(&stats.Total, &stats.Categorized, &stats.NeedsReview); err != nil {
		return nil, fmt.Errorf("repository: agrégats transactions: %w", err)
	}

	// byCatWhere : t.category_id IS NOT NULL AND t.currency = 'EUR' comme
	// avant (cause 1) ; AND c.inter_entity = FALSE UNIQUEMENT en scope "Tous"
	// (entity == "" — correctif "rémunération gonfle le consolidé") : avec un
	// filtre entity posé, ces catégories comptent normalement (une vraie
	// dépense côté SASU, un vrai revenu côté perso), seul le consolidé les
	// neutralise.
	byCatWhere := whereSQL + " AND t.category_id IS NOT NULL AND t.currency = 'EUR'"
	if entity == "" {
		byCatWhere += " AND c.inter_entity = FALSE"
	}
	byCatSQL := fmt.Sprintf(`
		SELECT c.id, c.slug, c.name, COUNT(t.id), COALESCE(SUM(t.amount), 0)
		%s JOIN categories c ON c.id = t.category_id
		%s
		GROUP BY c.id, c.slug, c.name
		ORDER BY COUNT(t.id) DESC
	`, transactionStatsJoin, byCatWhere)
	rows, err := s.pool.Query(ctx, byCatSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("repository: agrégats transactions par catégorie: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var cs CategoryStat
		if err := rows.Scan(&cs.CategoryID, &cs.CategorySlug, &cs.CategoryName, &cs.Count, &cs.AmountSum); err != nil {
			return nil, fmt.Errorf("repository: scan agrégat catégorie: %w", err)
		}
		stats.ByCategory = append(stats.ByCategory, cs)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	excludedWhere := whereSQL + " AND t.category_id IS NOT NULL AND t.currency != 'EUR'"
	excludedSQL := fmt.Sprintf(`SELECT COUNT(*) %s %s`, transactionStatsJoin, excludedWhere)
	if err := s.pool.QueryRow(ctx, excludedSQL, args...).Scan(&stats.ExcludedCount); err != nil {
		return nil, fmt.Errorf("repository: comptage transactions non-EUR exclues: %w", err)
	}

	// InterEntityExcludedCount : UNIQUEMENT en scope "Tous" (sinon 0,
	// zero-value Go — pas de sens hors consolidé). Borné à t.currency = 'EUR'
	// comme byCatWhere : une transaction non-EUR est déjà comptée dans
	// ExcludedCount ci-dessus, jamais dans les deux compteurs à la fois.
	if entity == "" {
		interEntityWhere := whereSQL + " AND t.category_id IS NOT NULL AND t.currency = 'EUR' AND c.inter_entity = TRUE"
		interEntitySQL := fmt.Sprintf(`SELECT COUNT(*) %s JOIN categories c ON c.id = t.category_id %s`, transactionStatsJoin, interEntityWhere)
		if err := s.pool.QueryRow(ctx, interEntitySQL, args...).Scan(&stats.InterEntityExcludedCount); err != nil {
			return nil, fmt.Errorf("repository: comptage transactions inter-entités exclues: %w", err)
		}
	}

	return &stats, nil
}

// nullIfEmpty convertit une chaîne vide en NULL SQL (colonnes TEXT nullable :
// counterparty, description, eb_entry_reference) — évite de stocker une
// chaîne vide là où le schéma distingue "absent" (NULL) de "vide".
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
