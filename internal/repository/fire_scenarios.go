// fire_scenarios.go implémente le CRUD de /api/v1/fire/scenarios (jalon V3) —
// cf. migration 001 (table fire_scenarios, index partiel unique
// uq_fire_scenarios_default posé depuis V0 mais inexploité avant V3).
package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pianographe/firebudget/internal/models"
)

// ErrFireScenarioNotFound est renvoyée quand un id de scénario ne correspond
// à aucune ligne fire_scenarios.
var ErrFireScenarioNotFound = errors.New("repository: scénario FIRE introuvable")

const fireScenarioColumns = `id, name, is_default, annual_expenses, withdrawal_rate, expected_return, inflation, monthly_savings_override, created_at`

func scanFireScenario(row pgx.Row) (*models.FireScenario, error) {
	var sc models.FireScenario
	err := row.Scan(&sc.ID, &sc.Name, &sc.IsDefault, &sc.AnnualExpenses, &sc.WithdrawalRate,
		&sc.ExpectedReturn, &sc.Inflation, &sc.MonthlySavingsOverride, &sc.CreatedAt)
	return &sc, err
}

// CreateFireScenario insère un scénario. Si sc.IsDefault, TOUT autre scénario
// déjà par défaut est d'abord désigné non-défaut, DANS LA MÊME transaction
// que l'insertion — sinon l'index partiel unique uq_fire_scenarios_default
// (migration 001, "au plus un scénario par défaut") ferait échouer l'insertion
// avec une violation de contrainte brute plutôt que le comportement attendu
// ("le nouveau scénario devient LE défaut, l'ancien redevient normal").
func (s *Store) CreateFireScenario(ctx context.Context, sc models.FireScenario) (out *models.FireScenario, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("repository: begin création scénario FIRE: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if sc.IsDefault {
		if _, err = tx.Exec(ctx, `UPDATE fire_scenarios SET is_default = FALSE WHERE is_default`); err != nil {
			err = fmt.Errorf("repository: désactivation ancien défaut: %w", err)
			return nil, err
		}
	}

	row := tx.QueryRow(ctx, `
		INSERT INTO fire_scenarios (name, is_default, annual_expenses, withdrawal_rate, expected_return, inflation, monthly_savings_override)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING `+fireScenarioColumns,
		sc.Name, sc.IsDefault, sc.AnnualExpenses, sc.WithdrawalRate, sc.ExpectedReturn, sc.Inflation, sc.MonthlySavingsOverride,
	)
	out, err = scanFireScenario(row)
	if err != nil {
		err = fmt.Errorf("repository: création scénario FIRE: %w", err)
		return nil, err
	}

	if err = tx.Commit(ctx); err != nil {
		err = fmt.Errorf("repository: commit création scénario FIRE: %w", err)
		return nil, err
	}
	return out, nil
}

// ListFireScenarios liste tous les scénarios, triés par nom.
func (s *Store) ListFireScenarios(ctx context.Context) ([]models.FireScenario, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+fireScenarioColumns+` FROM fire_scenarios ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste scénarios FIRE: %w", err)
	}
	defer rows.Close()

	var out []models.FireScenario
	for rows.Next() {
		sc, err := scanFireScenario(rows)
		if err != nil {
			return nil, fmt.Errorf("repository: scan scénario FIRE: %w", err)
		}
		out = append(out, *sc)
	}
	return out, rows.Err()
}

// GetFireScenario lit un scénario par id.
func (s *Store) GetFireScenario(ctx context.Context, id uuid.UUID) (*models.FireScenario, error) {
	out, err := scanFireScenario(s.pool.QueryRow(ctx, `SELECT `+fireScenarioColumns+` FROM fire_scenarios WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrFireScenarioNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture scénario FIRE: %w", err)
	}
	return out, nil
}

// GetDefaultFireScenario lit le scénario actuellement désigné par défaut —
// GET /api/v1/fire/projection sans ?scenario_id (spec V3).
func (s *Store) GetDefaultFireScenario(ctx context.Context) (*models.FireScenario, error) {
	out, err := scanFireScenario(s.pool.QueryRow(ctx, `SELECT `+fireScenarioColumns+` FROM fire_scenarios WHERE is_default LIMIT 1`))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrFireScenarioNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture scénario FIRE par défaut: %w", err)
	}
	return out, nil
}

// UpdateFireScenario REMPLACE l'intégralité des champs éditables, avec la
// même bascule transactionnelle de l'ancien défaut que CreateFireScenario si
// sc.IsDefault devient true.
func (s *Store) UpdateFireScenario(ctx context.Context, id uuid.UUID, sc models.FireScenario) (err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("repository: begin mise à jour scénario FIRE: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if sc.IsDefault {
		if _, err = tx.Exec(ctx, `UPDATE fire_scenarios SET is_default = FALSE WHERE is_default AND id != $1`, id); err != nil {
			err = fmt.Errorf("repository: désactivation ancien défaut: %w", err)
			return err
		}
	}

	ct, execErr := tx.Exec(ctx, `
		UPDATE fire_scenarios
		SET name = $2, is_default = $3, annual_expenses = $4, withdrawal_rate = $5,
		    expected_return = $6, inflation = $7, monthly_savings_override = $8
		WHERE id = $1
	`, id, sc.Name, sc.IsDefault, sc.AnnualExpenses, sc.WithdrawalRate, sc.ExpectedReturn, sc.Inflation, sc.MonthlySavingsOverride)
	if execErr != nil {
		err = fmt.Errorf("repository: mise à jour scénario FIRE: %w", execErr)
		return err
	}
	if ct.RowsAffected() == 0 {
		err = ErrFireScenarioNotFound
		return err
	}

	if err = tx.Commit(ctx); err != nil {
		err = fmt.Errorf("repository: commit mise à jour scénario FIRE: %w", err)
		return err
	}
	return nil
}

// DeleteFireScenario supprime un scénario.
func (s *Store) DeleteFireScenario(ctx context.Context, id uuid.UUID) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM fire_scenarios WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("repository: suppression scénario FIRE: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrFireScenarioNotFound
	}
	return nil
}
