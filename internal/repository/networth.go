// networth.go porte les requêtes de lecture consommées par
// internal/services/networth.Compute (soldes de comptes actifs à une date,
// taux de change à une date) et la persistance des snapshots
// (jalon V3, table net_worth_snapshots posée depuis V0 mais inexploitée avant V3).
//
// Vérifié 2026-08-07 (correctif "rémunération gonfle le consolidé",
// categories.inter_entity) : NON CONCERNÉ — le patrimoine net consolidé
// additionne des SOLDES de comptes (un état, LatestBalanceSnapshotsAsOf), pas
// des flux de transactions catégorisées. Le virement de rémunération
// SASU→perso déplace de l'argent d'un compte à l'autre sans changer le total
// des soldes consolidés (ce qui sort d'un compte entre dans l'autre) — rien
// à neutraliser ici, contrairement à TransactionStats qui somme des MONTANTS
// de transactions par catégorie sur une fenêtre, où la même somme apparaît
// deux fois (une dépense ET un revenu) sous deux catégories différentes.
package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

// AccountBalance est le dernier solde connu d'un compte ACTIF à une date
// donnée, enrichi de son entité — consommé par internal/services/networth.Compute.
type AccountBalance struct {
	AccountID uuid.UUID
	EntityID  uuid.UUID
	Name      string
	Currency  string
	Balance   string
	// SnapshotDate (F3, correctif review V3) : date du solde retenu — exposée
	// jusqu'à /api/v1/net-worth/current pour que le dashboard puisse signaler
	// un compte désynchronisé (dernier solde connu vieux de plus de 7 jours),
	// jamais un solde présenté comme "à jour" sans preuve de fraîcheur.
	SnapshotDate time.Time
	// Kind (correctif 2026-08-06, drill-down patrimoine) : checking|savings|
	// loan|card|investment|other (chk_accounts_kind, migration 001) — exposé
	// jusqu'à /api/v1/net-worth/current pour que le front groupe les comptes
	// en grandes masses (Liquidités = checking, Épargne = savings, etc.).
	Kind string
}

// LatestBalanceSnapshotsAsOf renvoie, pour chaque compte ACTIF, son DERNIER
// solde connu dont snapshot_date <= asOf (spec V3 : "derniers balance_snapshots
// par compte actif") — un compte actif sans aucun snapshot antérieur ou égal
// à asOf est absent du résultat (rien à additionner, jamais un solde à 0€
// halluciné).
func (s *Store) LatestBalanceSnapshotsAsOf(ctx context.Context, asOf time.Time) ([]AccountBalance, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (bs.account_id) a.id, a.entity_id, a.name, bs.currency, bs.balance, bs.snapshot_date, a.kind
		FROM balance_snapshots bs
		JOIN accounts a ON a.id = bs.account_id
		WHERE bs.snapshot_date <= $1 AND a.is_active
		ORDER BY bs.account_id, bs.snapshot_date DESC
	`, asOf)
	if err != nil {
		return nil, fmt.Errorf("repository: derniers soldes comptes: %w", err)
	}
	defer rows.Close()

	var out []AccountBalance
	for rows.Next() {
		var b AccountBalance
		if err := rows.Scan(&b.AccountID, &b.EntityID, &b.Name, &b.Currency, &b.Balance, &b.SnapshotDate, &b.Kind); err != nil {
			return nil, fmt.Errorf("repository: scan dernier solde compte: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// FxRatesAsOf renvoie, pour chaque devise connue de fx_rates, le taux (base
// -> combien d'EUR pour 1 unité de base, cf. internal/services/fx) le plus
// RÉCENT dont rate_date <= asOf — jamais une date calendaire fixe (la BCE ne
// publie pas le week-end/jours fériés, cf. ListLatestFxRates). Une devise
// absente de la carte renvoyée (ex. VND, aucun taux BCE — cf.
// internal/services/fx/client.go) doit être traitée comme NON CONVERTIBLE par
// l'appelant, jamais comme un taux de 0 ou 1 implicite.
func (s *Store) FxRatesAsOf(ctx context.Context, asOf time.Time) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (base) base, rate
		FROM fx_rates
		WHERE quote = 'EUR' AND rate_date <= $1
		ORDER BY base, rate_date DESC
	`, asOf)
	if err != nil {
		return nil, fmt.Errorf("repository: taux de change à date: %w", err)
	}
	defer rows.Close()

	out := make(map[string]string)
	for rows.Next() {
		var base, rate string
		if err := rows.Scan(&base, &rate); err != nil {
			return nil, fmt.Errorf("repository: scan taux de change à date: %w", err)
		}
		out[base] = rate
	}
	return out, rows.Err()
}

// CountNetWorthSnapshots sert de garde "pas d'historique fantasmé" (spec V3 :
// "au premier run, si la table est vide, snapshot du jour seulement") —
// consommée par internal/services/networth.Runner à titre informatif/log
// (le job ne calcule de toute façon jamais que la date du jour, cf. son
// commentaire : aucun code de rattrapage historique n'existe).
func (s *Store) CountNetWorthSnapshots(ctx context.Context) (int64, error) {
	var n int64
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM net_worth_snapshots`).Scan(&n); err != nil {
		return 0, fmt.Errorf("repository: comptage snapshots patrimoine: %w", err)
	}
	return n, nil
}

// UpsertNetWorthSnapshot upserte le patrimoine net d'une entité (ou consolidé
// si entityID est nil) à une date donnée
// (uq_net_worth_snapshots_date_entity, NULLS NOT DISTINCT — migration 001).
func (s *Store) UpsertNetWorthSnapshot(ctx context.Context, date time.Time, entityID *uuid.UUID, assetsTotal, liabilitiesTotal, net string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO net_worth_snapshots (snapshot_date, entity_id, assets_total, liabilities_total, net)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (snapshot_date, entity_id) DO UPDATE
		    SET assets_total = EXCLUDED.assets_total, liabilities_total = EXCLUDED.liabilities_total, net = EXCLUDED.net
	`, date, entityID, assetsTotal, liabilitiesTotal, net)
	if err != nil {
		return fmt.Errorf("repository: upsert snapshot patrimoine: %w", err)
	}
	return nil
}

// ListNetWorthSnapshots renvoie la série de snapshots pour une entité (nil =
// consolidé), bornée par from/to (bornes optionnelles), triée
// chronologiquement — GET /api/v1/net-worth.
func (s *Store) ListNetWorthSnapshots(ctx context.Context, entityID *uuid.UUID, from, to *time.Time) ([]models.NetWorthSnapshot, error) {
	where := []string{"entity_id IS NOT DISTINCT FROM $1"}
	args := []any{entityID}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if from != nil {
		where = append(where, "snapshot_date >= "+arg(*from))
	}
	if to != nil {
		where = append(where, "snapshot_date <= "+arg(*to))
	}
	whereSQL := ""
	for i, w := range where {
		if i == 0 {
			whereSQL = "WHERE " + w
		} else {
			whereSQL += " AND " + w
		}
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, snapshot_date, entity_id, assets_total, liabilities_total, net
		FROM net_worth_snapshots `+whereSQL+`
		ORDER BY snapshot_date
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("repository: liste snapshots patrimoine: %w", err)
	}
	defer rows.Close()

	var out []models.NetWorthSnapshot
	for rows.Next() {
		var snap models.NetWorthSnapshot
		if err := rows.Scan(&snap.ID, &snap.SnapshotDate, &snap.EntityID, &snap.AssetsTotal, &snap.LiabilitiesTotal, &snap.Net); err != nil {
			return nil, fmt.Errorf("repository: scan snapshot patrimoine: %w", err)
		}
		out = append(out, snap)
	}
	return out, rows.Err()
}
