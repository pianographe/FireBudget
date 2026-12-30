// liabilities.go implémente le CRUD de /api/v1/liabilities et de ses
// snapshots (jalon V3) — cf. migration 001 (tables liabilities,
// liability_snapshots, posées depuis V0 mais inexploitées avant V3).
package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pianographe/firebudget/internal/models"
)

// ErrLiabilityNotFound est renvoyée quand un id de passif ne correspond à
// aucune ligne liabilities.
var ErrLiabilityNotFound = errors.New("repository: passif introuvable")

const liabilityColumns = `id, entity_id, account_id, name, kind, principal_initial, annual_rate, monthly_payment, start_date, end_date`

func scanLiability(row pgx.Row) (*models.Liability, error) {
	var l models.Liability
	err := row.Scan(&l.ID, &l.EntityID, &l.AccountID, &l.Name, &l.Kind,
		&l.PrincipalInitial, &l.AnnualRate, &l.MonthlyPayment, &l.StartDate, &l.EndDate)
	return &l, err
}

// CreateLiability insère un nouveau passif (kind par défaut "mortgage" côté
// schéma — cf. migration 001 — mais toujours transmis explicitement ici, pas
// de valeur implicite côté Go qui pourrait diverger du défaut SQL).
func (s *Store) CreateLiability(ctx context.Context, l models.Liability) (*models.Liability, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO liabilities (entity_id, account_id, name, kind, principal_initial, annual_rate, monthly_payment, start_date, end_date)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+liabilityColumns,
		l.EntityID, l.AccountID, l.Name, l.Kind, l.PrincipalInitial, l.AnnualRate, l.MonthlyPayment, l.StartDate, l.EndDate,
	)
	out, err := scanLiability(row)
	if err != nil {
		return nil, fmt.Errorf("repository: création passif: %w", err)
	}
	return out, nil
}

// ListLiabilities liste tous les passifs, triés par nom.
func (s *Store) ListLiabilities(ctx context.Context) ([]models.Liability, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+liabilityColumns+` FROM liabilities ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste passifs: %w", err)
	}
	defer rows.Close()

	var out []models.Liability
	for rows.Next() {
		l, err := scanLiability(rows)
		if err != nil {
			return nil, fmt.Errorf("repository: scan passif: %w", err)
		}
		out = append(out, *l)
	}
	return out, rows.Err()
}

// GetLiability lit un passif par id.
func (s *Store) GetLiability(ctx context.Context, id uuid.UUID) (*models.Liability, error) {
	out, err := scanLiability(s.pool.QueryRow(ctx, `SELECT `+liabilityColumns+` FROM liabilities WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrLiabilityNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture passif: %w", err)
	}
	return out, nil
}

// UpdateLiability REMPLACE l'intégralité des champs éditables (entity_id
// IMMUABLE après création, même choix que UpdateAsset).
func (s *Store) UpdateLiability(ctx context.Context, id uuid.UUID, l models.Liability) error {
	ct, err := s.pool.Exec(ctx, `
		UPDATE liabilities
		SET account_id = $2, name = $3, kind = $4, principal_initial = $5, annual_rate = $6,
		    monthly_payment = $7, start_date = $8, end_date = $9
		WHERE id = $1
	`, id, l.AccountID, l.Name, l.Kind, l.PrincipalInitial, l.AnnualRate, l.MonthlyPayment, l.StartDate, l.EndDate)
	if err != nil {
		return fmt.Errorf("repository: mise à jour passif: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrLiabilityNotFound
	}
	return nil
}

// DeleteLiability supprime un passif ET ses snapshots (ON DELETE CASCADE sur
// liability_snapshots.liability_id, migration 001) — un crédit soldé/retiré
// n'a pas de raison de garder un historique orphelin.
func (s *Store) DeleteLiability(ctx context.Context, id uuid.UUID) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM liabilities WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("repository: suppression passif: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrLiabilityNotFound
	}
	return nil
}

// UpsertLiabilitySnapshot pose le capital restant dû d'un passif à une date
// donnée (uq_liability_snapshots_liability_date, migration 001).
//
// Protection de l'override humain (spec V3 : "override manuel — pour recaler
// sur le tableau réel de la banque") : si une ligne EXISTE DÉJÀ pour
// (liability_id, snapshot_date) avec source='manual', un appel avec
// source='computed' (job mensuel automatique) NE L'ÉCRASE PAS — la clause
// WHERE de ON CONFLICT DO UPDATE n'est évaluée à vrai que si le nouvel appel
// est LUI-MÊME 'manual' (l'utilisateur peut toujours recorriger sa propre
// saisie), ou si la ligne existante n'est pas déjà 'manual' (un recalcul
// 'computed' peut réécraser un ancien 'computed', jamais un 'manual').
func (s *Store) UpsertLiabilitySnapshot(ctx context.Context, liabilityID uuid.UUID, date time.Time, remainingPrincipal, source string) (*models.LiabilitySnapshot, error) {
	if source == "" {
		source = "computed"
	}
	var snap models.LiabilitySnapshot
	err := s.pool.QueryRow(ctx, `
		INSERT INTO liability_snapshots (liability_id, snapshot_date, remaining_principal, source)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (liability_id, snapshot_date) DO UPDATE
		    SET remaining_principal = EXCLUDED.remaining_principal, source = EXCLUDED.source
		    WHERE EXCLUDED.source = 'manual' OR liability_snapshots.source != 'manual'
		RETURNING id, liability_id, snapshot_date, remaining_principal, source
	`, liabilityID, date, remainingPrincipal, source).Scan(
		&snap.ID, &snap.LiabilityID, &snap.SnapshotDate, &snap.RemainingPrincipal, &snap.Source,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		// La clause WHERE a bloqué la mise à jour ('manual' existant, appel
		// 'computed') : la ligne existante n'est PAS renvoyée par RETURNING
		// dans ce cas (Postgres ne renvoie rien pour un ON CONFLICT DO UPDATE
		// dont le WHERE échoue) — relecture explicite pour renvoyer l'état
		// réel (celui qui a été CONSERVÉ), plutôt qu'une erreur qui ferait
		// croire à un échec alors que le comportement est le comportement
		// voulu (protection de l'override humain).
		existing, getErr := s.getLiabilitySnapshot(ctx, liabilityID, date)
		if getErr != nil {
			return nil, fmt.Errorf("repository: relecture snapshot passif protégé: %w", getErr)
		}
		return existing, nil
	}
	if err != nil {
		return nil, fmt.Errorf("repository: upsert snapshot passif: %w", err)
	}
	return &snap, nil
}

func (s *Store) getLiabilitySnapshot(ctx context.Context, liabilityID uuid.UUID, date time.Time) (*models.LiabilitySnapshot, error) {
	var snap models.LiabilitySnapshot
	err := s.pool.QueryRow(ctx, `
		SELECT id, liability_id, snapshot_date, remaining_principal, source
		FROM liability_snapshots WHERE liability_id = $1 AND snapshot_date = $2
	`, liabilityID, date).Scan(&snap.ID, &snap.LiabilityID, &snap.SnapshotDate, &snap.RemainingPrincipal, &snap.Source)
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

// ListLiabilitySnapshots liste l'historique de snapshots d'un passif, du plus
// récent au plus ancien (déroulé /reglages).
func (s *Store) ListLiabilitySnapshots(ctx context.Context, liabilityID uuid.UUID) ([]models.LiabilitySnapshot, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, liability_id, snapshot_date, remaining_principal, source FROM liability_snapshots
		WHERE liability_id = $1 ORDER BY snapshot_date DESC
	`, liabilityID)
	if err != nil {
		return nil, fmt.Errorf("repository: liste snapshots passif: %w", err)
	}
	defer rows.Close()

	var out []models.LiabilitySnapshot
	for rows.Next() {
		var snap models.LiabilitySnapshot
		if err := rows.Scan(&snap.ID, &snap.LiabilityID, &snap.SnapshotDate, &snap.RemainingPrincipal, &snap.Source); err != nil {
			return nil, fmt.Errorf("repository: scan snapshot passif: %w", err)
		}
		out = append(out, snap)
	}
	return out, rows.Err()
}
