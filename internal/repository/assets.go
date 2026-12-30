// assets.go implémente le CRUD de /api/v1/assets et de ses valorisations
// (jalon V3) — cf. internal/database/migrations/001_initial_schema.sql
// (tables assets, asset_valuations, posées depuis V0 mais inexploitées avant V3).
package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/pianographe/firebudget/internal/models"
)

// ErrAssetNotFound est renvoyée quand un id d'actif ne correspond à aucune
// ligne assets.
var ErrAssetNotFound = errors.New("repository: actif introuvable")

const assetColumns = `id, entity_id, name, kind, currency, is_liquid, COALESCE(notes, ''), created_at`

func scanAsset(row pgx.Row) (*models.Asset, error) {
	var a models.Asset
	err := row.Scan(&a.ID, &a.EntityID, &a.Name, &a.Kind, &a.Currency, &a.IsLiquid, &a.Notes, &a.CreatedAt)
	return &a, err
}

// CreateAsset insère un nouvel actif (real_estate|life_insurance|pea|crypto|other,
// cf. chk_assets_kind).
func (s *Store) CreateAsset(ctx context.Context, entityID uuid.UUID, name, kind, currency string, isLiquid bool, notes string) (*models.Asset, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO assets (entity_id, name, kind, currency, is_liquid, notes)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING `+assetColumns,
		entityID, name, kind, currency, isLiquid, nullIfEmpty(notes),
	)
	out, err := scanAsset(row)
	if err != nil {
		return nil, fmt.Errorf("repository: création actif: %w", err)
	}
	return out, nil
}

// ListAssets liste tous les actifs, triés par nom (vue /reglages).
func (s *Store) ListAssets(ctx context.Context) ([]models.Asset, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+assetColumns+` FROM assets ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste actifs: %w", err)
	}
	defer rows.Close()

	var out []models.Asset
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, fmt.Errorf("repository: scan actif: %w", err)
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// GetAsset lit un actif par id.
func (s *Store) GetAsset(ctx context.Context, id uuid.UUID) (*models.Asset, error) {
	out, err := scanAsset(s.pool.QueryRow(ctx, `SELECT `+assetColumns+` FROM assets WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAssetNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture actif: %w", err)
	}
	return out, nil
}

// UpdateAsset REMPLACE l'intégralité des champs éditables (entity_id
// IMMUABLE après création — un actif ne change jamais de titulaire, cohérent
// avec les comptes bancaires qui ne migrent d'entité qu'en cas exceptionnel
// documenté, cf. UpsertAccountByIBAN.entityChanged).
func (s *Store) UpdateAsset(ctx context.Context, id uuid.UUID, name, kind, currency string, isLiquid bool, notes string) error {
	ct, err := s.pool.Exec(ctx, `
		UPDATE assets SET name = $2, kind = $3, currency = $4, is_liquid = $5, notes = $6 WHERE id = $1
	`, id, name, kind, currency, isLiquid, nullIfEmpty(notes))
	if err != nil {
		return fmt.Errorf("repository: mise à jour actif: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrAssetNotFound
	}
	return nil
}

// DeleteAsset supprime un actif ET ses valorisations (ON DELETE CASCADE sur
// asset_valuations.asset_id, migration 001) — un actif retiré du patrimoine
// (bien vendu, compte clos) n'a pas de raison de garder un historique de
// valorisations orphelin consultable nulle part.
func (s *Store) DeleteAsset(ctx context.Context, id uuid.UUID) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM assets WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("repository: suppression actif: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrAssetNotFound
	}
	return nil
}

// UpsertAssetValuation pose la valorisation d'un actif à une date donnée
// (uq_asset_valuations_asset_date, migration 001) — une nouvelle saisie sur
// la même date REMPLACE la précédente (recalage), jamais une ligne dupliquée.
func (s *Store) UpsertAssetValuation(ctx context.Context, assetID uuid.UUID, date time.Time, value, source string) (*models.AssetValuation, error) {
	if source == "" {
		source = "manual"
	}
	var v models.AssetValuation
	err := s.pool.QueryRow(ctx, `
		INSERT INTO asset_valuations (asset_id, valuation_date, value, source)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (asset_id, valuation_date) DO UPDATE SET value = EXCLUDED.value, source = EXCLUDED.source
		RETURNING id, asset_id, valuation_date, value, source
	`, assetID, date, value, source).Scan(&v.ID, &v.AssetID, &v.ValuationDate, &v.Value, &v.Source)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgForeignKeyViolation {
			return nil, ErrAssetNotFound
		}
		return nil, fmt.Errorf("repository: valorisation actif: %w", err)
	}
	return &v, nil
}

// ListAssetValuations liste l'historique de valorisations d'un actif, du plus
// récent au plus ancien (déroulé /reglages).
func (s *Store) ListAssetValuations(ctx context.Context, assetID uuid.UUID) ([]models.AssetValuation, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, asset_id, valuation_date, value, source FROM asset_valuations
		WHERE asset_id = $1 ORDER BY valuation_date DESC
	`, assetID)
	if err != nil {
		return nil, fmt.Errorf("repository: liste valorisations actif: %w", err)
	}
	defer rows.Close()

	var out []models.AssetValuation
	for rows.Next() {
		var v models.AssetValuation
		if err := rows.Scan(&v.ID, &v.AssetID, &v.ValuationDate, &v.Value, &v.Source); err != nil {
			return nil, fmt.Errorf("repository: scan valorisation actif: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// AssetBalance est la dernière valorisation connue d'un actif à une date
// donnée, enrichie de son entité/liquidité/devise — consommé par
// internal/services/networth.Compute.
type AssetBalance struct {
	AssetID  uuid.UUID
	EntityID uuid.UUID
	Name     string
	Currency string
	IsLiquid bool
	Value    string
	// Kind (correctif 2026-08-06, drill-down patrimoine) : real_estate|
	// life_insurance|pea|crypto|other (chk_assets_kind) — exposé jusqu'à
	// /api/v1/net-worth/current pour que le front groupe les actifs en
	// grandes masses (Placements = pea+crypto, Immobilier = real_estate…).
	Kind string
}

// LatestAssetValuationsAsOf renvoie, pour chaque actif, sa DERNIÈRE
// valorisation dont valuation_date <= asOf (spec V3 : "dernière valorisation
// de chaque asset") — un actif sans aucune valorisation antérieure ou égale à
// asOf est absent du résultat (rien à valoriser, jamais une valeur inventée à
// 0€ qui fausserait le patrimoine net).
func (s *Store) LatestAssetValuationsAsOf(ctx context.Context, asOf time.Time) ([]AssetBalance, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (av.asset_id) a.id, a.entity_id, a.name, a.currency, a.is_liquid, av.value, a.kind
		FROM asset_valuations av
		JOIN assets a ON a.id = av.asset_id
		WHERE av.valuation_date <= $1
		ORDER BY av.asset_id, av.valuation_date DESC
	`, asOf)
	if err != nil {
		return nil, fmt.Errorf("repository: dernières valorisations actifs: %w", err)
	}
	defer rows.Close()

	var out []AssetBalance
	for rows.Next() {
		var b AssetBalance
		if err := rows.Scan(&b.AssetID, &b.EntityID, &b.Name, &b.Currency, &b.IsLiquid, &b.Value, &b.Kind); err != nil {
			return nil, fmt.Errorf("repository: scan dernière valorisation actif: %w", err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
