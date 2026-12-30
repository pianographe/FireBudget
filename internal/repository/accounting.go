package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/pianographe/firebudget/internal/models"
)

// Le conflit sur la date sérialise les imports concurrents. Une empreinte
// identique conserve aussi la date d'import d'origine.
func (s *Store) UpsertAccountingSnapshot(ctx context.Context, h models.AccountingSnapshot) (string, error) {
	var inserted bool
	err := s.pool.QueryRow(ctx, `INSERT INTO accounting_snapshots
 (extracted_at,balance_cents,vat_due_cents,csg_n_cents,csg_n1_cents,bnc_cents,ik_cents,monthly_revenue_ht,payload_sha256)
 VALUES($1::text::date,$2,$3,$4,$5,$6,$7,$8,$9)
 ON CONFLICT(extracted_at) DO UPDATE SET
 balance_cents=EXCLUDED.balance_cents,vat_due_cents=EXCLUDED.vat_due_cents,
 csg_n_cents=EXCLUDED.csg_n_cents,csg_n1_cents=EXCLUDED.csg_n1_cents,
 bnc_cents=EXCLUDED.bnc_cents,ik_cents=EXCLUDED.ik_cents,monthly_revenue_ht=EXCLUDED.monthly_revenue_ht,
 payload_sha256=EXCLUDED.payload_sha256,imported_at=NOW()
 WHERE accounting_snapshots.payload_sha256<>EXCLUDED.payload_sha256 RETURNING xmax=0`,
		h.ExtractedAt, h.BalanceCents, h.VATDueCents, h.CSGNCents, h.CSGN1Cents, h.BNCCents, h.IKCents, h.MonthlyRevenueHT, h.PayloadSHA256).Scan(&inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		return "unchanged", nil
	}
	if err != nil {
		return "", err
	}
	if inserted {
		return "created", nil
	}
	return "replaced", nil
}

func (s *Store) LatestAccountingSnapshot(ctx context.Context) (*models.AccountingSnapshot, error) {
	var h models.AccountingSnapshot
	err := s.pool.QueryRow(ctx, `SELECT to_char(extracted_at,'YYYY-MM-DD'),balance_cents,vat_due_cents,csg_n_cents,csg_n1_cents,bnc_cents,ik_cents,monthly_revenue_ht,payload_sha256
 FROM accounting_snapshots ORDER BY extracted_at DESC LIMIT 1`).Scan(&h.ExtractedAt, &h.BalanceCents, &h.VATDueCents, &h.CSGNCents, &h.CSGN1Cents, &h.BNCCents, &h.IKCents, &h.MonthlyRevenueHT, &h.PayloadSHA256)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &h, nil
}
