package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/pianographe/firebudget/internal/models"
)

// UpsertFxRate upserte un taux de change quotidien (source BCE via
// Frankfurter par défaut, cf. internal/services/fx) — clé
// uq_fx_rates_date_base_quote (migration 001, déjà en place depuis V0).
func (s *Store) UpsertFxRate(ctx context.Context, rateDate time.Time, base, quote, rate, source string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO fx_rates (rate_date, base, quote, rate, source)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (rate_date, base, quote) DO UPDATE SET rate = EXCLUDED.rate, source = EXCLUDED.source
	`, rateDate, base, quote, rate, source)
	if err != nil {
		return fmt.Errorf("repository: upsert taux de change: %w", err)
	}
	return nil
}

// CountFxRates sert de garde "au boot si table vide" (spec V2 : job
// fx_refresh déclenché au démarrage si aucun taux n'est encore connu).
func (s *Store) CountFxRates(ctx context.Context) (int64, error) {
	var n int64
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM fx_rates`).Scan(&n); err != nil {
		return 0, fmt.Errorf("repository: comptage taux de change: %w", err)
	}
	return n, nil
}

// ListLatestFxRates renvoie les taux de la date la plus récente connue en
// base (GET /api/v1/fx/latest) — PAS nécessairement "aujourd'hui" au sens
// calendaire : Frankfurter/la BCE ne publie pas le week-end/jours fériés,
// donc "le plus récent disponible" est le bon repère, jamais une date fixe
// qui renverrait une liste vide un lundi matin avant le refresh du jour.
func (s *Store) ListLatestFxRates(ctx context.Context) ([]models.FxRate, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, rate_date, base, quote, rate, source
		FROM fx_rates
		WHERE rate_date = (SELECT MAX(rate_date) FROM fx_rates)
		ORDER BY base
	`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste derniers taux de change: %w", err)
	}
	defer rows.Close()

	var out []models.FxRate
	for rows.Next() {
		var f models.FxRate
		if err := rows.Scan(&f.ID, &f.RateDate, &f.Base, &f.Quote, &f.Rate, &f.Source); err != nil {
			return nil, fmt.Errorf("repository: scan taux de change: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
