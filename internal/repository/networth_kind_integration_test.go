//go:build integration

// networth_kind_integration_test.go teste le correctif du 2026-08-06
// (drill-down du patrimoine, "/" — exposition du kind des comptes/actifs
// jusqu'à GET /api/v1/net-worth/current) : LatestBalanceSnapshotsAsOf et
// LatestAssetValuationsAsOf doivent renvoyer le kind réel de la table, pas
// une valeur vide silencieuse (le SELECT ajoute une colonne, une erreur
// d'ordre entre SELECT et Scan casserait silencieusement TOUT le mapping
// suivant — c'est exactement le genre de bug qu'un test sur fake ne peut pas
// voir). Même harnais que categorization_integration_test.go
// (newIntegrationStore, seedAccountOnly).
package repository

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestIntegration_LatestBalanceSnapshotsAsOf_ExposesAccountKind(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}

	var checkingID, savingsID uuid.UUID
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO accounts (entity_id, name, currency, kind) VALUES ($1, 'Compte courant', 'EUR', 'checking') RETURNING id
	`, entityID).Scan(&checkingID); err != nil {
		t.Fatalf("insertion compte checking: %v", err)
	}
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO accounts (entity_id, name, currency, kind) VALUES ($1, 'Livret', 'EUR', 'savings') RETURNING id
	`, entityID).Scan(&savingsID); err != nil {
		t.Fatalf("insertion compte savings: %v", err)
	}

	today := time.Now().Truncate(24 * time.Hour)
	for _, accID := range []uuid.UUID{checkingID, savingsID} {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO balance_snapshots (account_id, snapshot_date, balance, currency) VALUES ($1, $2, 1000.00, 'EUR')
		`, accID, today); err != nil {
			t.Fatalf("insertion snapshot: %v", err)
		}
	}

	balances, err := s.LatestBalanceSnapshotsAsOf(ctx, today)
	if err != nil {
		t.Fatalf("LatestBalanceSnapshotsAsOf: %v", err)
	}
	kindByAccount := make(map[uuid.UUID]string)
	for _, b := range balances {
		kindByAccount[b.AccountID] = b.Kind
	}
	if kindByAccount[checkingID] != "checking" {
		t.Errorf("kind du compte checking = %q, want checking", kindByAccount[checkingID])
	}
	if kindByAccount[savingsID] != "savings" {
		t.Errorf("kind du compte savings = %q, want savings", kindByAccount[savingsID])
	}
}

func TestIntegration_LatestAssetValuationsAsOf_ExposesAssetKind(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}

	var realEstateID, peaID uuid.UUID
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO assets (entity_id, name, kind, currency) VALUES ($1, 'Appartement', 'real_estate', 'EUR') RETURNING id
	`, entityID).Scan(&realEstateID); err != nil {
		t.Fatalf("insertion actif real_estate: %v", err)
	}
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO assets (entity_id, name, kind, currency, is_liquid) VALUES ($1, 'PEA', 'pea', 'EUR', true) RETURNING id
	`, entityID).Scan(&peaID); err != nil {
		t.Fatalf("insertion actif pea: %v", err)
	}

	today := time.Now().Truncate(24 * time.Hour)
	for _, assetID := range []uuid.UUID{realEstateID, peaID} {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO asset_valuations (asset_id, valuation_date, value) VALUES ($1, $2, 10000.00)
		`, assetID, today); err != nil {
			t.Fatalf("insertion valorisation: %v", err)
		}
	}

	assetBals, err := s.LatestAssetValuationsAsOf(ctx, today)
	if err != nil {
		t.Fatalf("LatestAssetValuationsAsOf: %v", err)
	}
	kindByAsset := make(map[uuid.UUID]string)
	for _, b := range assetBals {
		kindByAsset[b.AssetID] = b.Kind
	}
	if kindByAsset[realEstateID] != "real_estate" {
		t.Errorf("kind de l'appartement = %q, want real_estate", kindByAsset[realEstateID])
	}
	if kindByAsset[peaID] != "pea" {
		t.Errorf("kind du PEA = %q, want pea", kindByAsset[peaID])
	}
}
