// tax_provisions.go implémente le CRUD de /api/v1/tax-provisions ET l'upsert
// protégé consommé par le job mensuel tax_provisions_estimate (jalon V3) —
// cf. migration 001 (table tax_provisions, posée depuis V0 mais inexploitée
// avant V3) et migration 006 (index unique entity/kind/période ajouté pour
// cet upsert).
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

// ErrTaxProvisionNotFound est renvoyée quand un id de provision ne correspond
// à aucune ligne tax_provisions.
var ErrTaxProvisionNotFound = errors.New("repository: provision fiscale introuvable")

const taxProvisionColumns = `id, entity_id, kind, period_start, period_end, amount, due_date, status, computed, paid_at, paid_amount, paid_transaction_id`

func scanTaxProvision(row pgx.Row) (*models.TaxProvision, error) {
	var p models.TaxProvision
	err := row.Scan(&p.ID, &p.EntityID, &p.Kind, &p.PeriodStart, &p.PeriodEnd, &p.Amount, &p.DueDate, &p.Status, &p.Computed, &p.PaidAt, &p.PaidAmount, &p.PaidTransactionID)
	return &p, err
}

// CreateTaxProvision insère une provision MANUELLE (computed=false — un
// override direct de l'utilisateur, jamais posé par le job estimé, cf.
// UpsertComputedTaxProvision pour le chemin automatique).
func (s *Store) CreateTaxProvision(ctx context.Context, p models.TaxProvision) (*models.TaxProvision, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO tax_provisions (entity_id, kind, period_start, period_end, amount, due_date, status, computed)
		VALUES ($1, $2, $3, $4, $5, $6, $7, FALSE)
		RETURNING `+taxProvisionColumns,
		p.EntityID, p.Kind, p.PeriodStart, p.PeriodEnd, p.Amount, p.DueDate, p.Status,
	)
	out, err := scanTaxProvision(row)
	if err != nil {
		return nil, fmt.Errorf("repository: création provision fiscale: %w", err)
	}
	return out, nil
}

// ListTaxProvisions liste les provisions, triées par échéance — entityID nil
// renvoie toutes entités confondues (vue /reglages globale).
func (s *Store) ListTaxProvisions(ctx context.Context, entityID *uuid.UUID) ([]models.TaxProvision, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+taxProvisionColumns+` FROM tax_provisions
		WHERE entity_id IS NOT DISTINCT FROM COALESCE($1, entity_id)
		ORDER BY due_date
	`, entityID)
	if err != nil {
		return nil, fmt.Errorf("repository: liste provisions fiscales: %w", err)
	}
	defer rows.Close()

	var out []models.TaxProvision
	for rows.Next() {
		p, err := scanTaxProvision(rows)
		if err != nil {
			return nil, fmt.Errorf("repository: scan provision fiscale: %w", err)
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// GetTaxProvision lit une provision par id.
func (s *Store) GetTaxProvision(ctx context.Context, id uuid.UUID) (*models.TaxProvision, error) {
	out, err := scanTaxProvision(s.pool.QueryRow(ctx, `SELECT `+taxProvisionColumns+` FROM tax_provisions WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTaxProvisionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture provision fiscale: %w", err)
	}
	return out, nil
}

// UpdateTaxProvision REMPLACE l'intégralité des champs éditables et pose
// TOUJOURS computed=false : dès qu'un humain modifie une provision (même
// initialement posée par le job estimé), elle devient un override — le job
// mensuel suivant (UpsertComputedTaxProvision) ne l'écrasera plus.
func (s *Store) UpdateTaxProvision(ctx context.Context, id uuid.UUID, p models.TaxProvision) error {
	ct, err := s.pool.Exec(ctx, `
		UPDATE tax_provisions
		SET kind = $2, period_start = $3, period_end = $4, amount = $5, due_date = $6, status = $7, computed = FALSE
		WHERE id = $1
	`, id, p.Kind, p.PeriodStart, p.PeriodEnd, p.Amount, p.DueDate, p.Status)
	if err != nil {
		return fmt.Errorf("repository: mise à jour provision fiscale: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrTaxProvisionNotFound
	}
	return nil
}

// DeleteTaxProvision supprime une provision.
func (s *Store) DeleteTaxProvision(ctx context.Context, id uuid.UUID) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM tax_provisions WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("repository: suppression provision fiscale: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrTaxProvisionNotFound
	}
	return nil
}

// UpsertComputedTaxProvision pose une provision ESTIMÉE (job
// tax_provisions_estimate, internal/services/tax) pour (entity, kind,
// période) — SANS JAMAIS écraser une ligne déjà overridée à la main
// (computed=false, spec V3). La clause WHERE de ON CONFLICT DO UPDATE
// n'autorise la mise à jour QUE si la ligne existante est encore
// computed=true (ou n'existe pas encore, auquel cas c'est un INSERT normal) —
// un override humain (computed=false) bloque silencieusement la clause
// (aucune erreur : le job continue son mois suivant normalement, cf.
// internal/services/tax.Runner qui journalise ce cas via le bool renvoyé ici).
//
// applied indique si CET appel a effectivement (in)séré ou mis à jour la
// ligne (true) ou a été bloqué par un override humain préexistant (false) —
// consommé par le job pour ses statistiques job_runs.stats.
func (s *Store) UpsertComputedTaxProvision(ctx context.Context, entityID uuid.UUID, kind string, periodStart, periodEnd time.Time, amount string, dueDate time.Time) (applied bool, err error) {
	var id uuid.UUID
	err = s.pool.QueryRow(ctx, `
		INSERT INTO tax_provisions (entity_id, kind, period_start, period_end, amount, due_date, status, computed)
		VALUES ($1, $2, $3, $4, $5, $6, 'open', TRUE)
		ON CONFLICT (entity_id, kind, period_start, period_end) DO UPDATE
		    SET amount = EXCLUDED.amount, due_date = EXCLUDED.due_date, computed = TRUE
		    WHERE tax_provisions.computed AND tax_provisions.status <> 'paid'
		RETURNING id
	`, entityID, kind, periodStart, periodEnd, amount, dueDate).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// WHERE bloqué par un override humain (computed=false préexistant) :
		// comportement voulu, pas une erreur.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("repository: upsert provision fiscale estimée: %w", err)
	}
	return true, nil
}

func (s *Store) MarkTaxProvisionPaid(ctx context.Context, id uuid.UUID, paidAt time.Time, paidAmount string, txID uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `UPDATE tax_provisions SET status='paid',paid_at=$2,paid_amount=$3,paid_transaction_id=$4
 WHERE id=$1 AND status='open'`, id, paidAt, paidAmount, txID)
	return err
}

func (s *Store) DeleteComputedTaxProvisions(ctx context.Context, entityID uuid.UUID, kind string, onlyNonMonthly bool) (int64, error) {
	ct, err := s.pool.Exec(ctx, `DELETE FROM tax_provisions WHERE entity_id=$1 AND kind=$2 AND computed AND status<>'paid'
 AND (NOT $3 OR extract(day FROM period_start)<>1 OR period_end<>period_start+interval '1 month'-interval '1 day')`, entityID, kind, onlyNonMonthly)
	return ct.RowsAffected(), err
}

type VATPaymentCandidate struct {
	ID                  uuid.UUID
	BookingDate         time.Time
	Amount, Description string
}

func (s *Store) ListVATPaymentCandidates(ctx context.Context, entityID uuid.UUID, from, to time.Time) ([]VATPaymentCandidate, error) {
	rows, err := s.pool.Query(ctx, `SELECT t.id,t.booking_date,t.amount,t.description FROM transactions t
 JOIN accounts a ON a.id=t.account_id WHERE a.entity_id=$1 AND a.is_active
 AND t.status='booked' AND t.currency='EUR' AND t.amount<0 AND t.description ~* '\mTVA'
 AND t.booking_date BETWEEN $2 AND $3 ORDER BY t.booking_date,t.id`, entityID, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[VATPaymentCandidate])
}
