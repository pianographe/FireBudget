// patrimony_deps.go déclare les interfaces étroites dont les handlers V3
// (patrimoine, actifs/passifs, FIRE, pro) ont besoin — DÉLIBÉRÉMENT séparées
// de BankingRepo (banking_deps.go) : le patrimoine/FIRE/pro est un domaine
// distinct du flow bancaire/catégorisation, cf. le commentaire de
// internal/repository/repository.go ("les packages appelants déclarent leurs
// PROPRES interfaces étroites"). *repository.Store satisfait les deux
// interfaces structurellement (duck-typing), sans avoir à choisir laquelle
// "posséder" — et les fakes de test existants (fakeV2Repo, fakeBankingRepo)
// n'ont pas besoin d'implémenter ces ~25 méthodes supplémentaires qu'ils
// n'exercent jamais.
package handlers

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/fire"
	"github.com/pianographe/firebudget/internal/services/networth"
)

// PatrimonyRepo est le sous-ensemble de repository.Store dont les handlers
// V3 ont besoin.
type PatrimonyRepo interface {
	GetSettings(context.Context) (map[string]string, error)
	UpsertSetting(context.Context, string, string) error
	UpsertAccountingSnapshot(context.Context, models.AccountingSnapshot) (string, error)
	LatestAccountingSnapshot(context.Context) (*models.AccountingSnapshot, error)
	GetEntityBySlug(ctx context.Context, slug string) (uuid.UUID, error)
	ListEntities(ctx context.Context) ([]models.Entity, error)

	// --- Actifs ---------------------------------------------------------------
	CreateAsset(ctx context.Context, entityID uuid.UUID, name, kind, currency string, isLiquid bool, notes string) (*models.Asset, error)
	ListAssets(ctx context.Context) ([]models.Asset, error)
	GetAsset(ctx context.Context, id uuid.UUID) (*models.Asset, error)
	UpdateAsset(ctx context.Context, id uuid.UUID, name, kind, currency string, isLiquid bool, notes string) error
	DeleteAsset(ctx context.Context, id uuid.UUID) error
	UpsertAssetValuation(ctx context.Context, assetID uuid.UUID, date time.Time, value, source string) (*models.AssetValuation, error)
	ListAssetValuations(ctx context.Context, assetID uuid.UUID) ([]models.AssetValuation, error)

	// --- Passifs ---------------------------------------------------------------
	CreateLiability(ctx context.Context, l models.Liability) (*models.Liability, error)
	ListLiabilities(ctx context.Context) ([]models.Liability, error)
	GetLiability(ctx context.Context, id uuid.UUID) (*models.Liability, error)
	UpdateLiability(ctx context.Context, id uuid.UUID, l models.Liability) error
	DeleteLiability(ctx context.Context, id uuid.UUID) error
	UpsertLiabilitySnapshot(ctx context.Context, liabilityID uuid.UUID, date time.Time, remainingPrincipal, source string) (*models.LiabilitySnapshot, error)
	ListLiabilitySnapshots(ctx context.Context, liabilityID uuid.UUID) ([]models.LiabilitySnapshot, error)

	// --- Patrimoine net ---------------------------------------------------------
	ListNetWorthSnapshots(ctx context.Context, entityID *uuid.UUID, from, to *time.Time) ([]models.NetWorthSnapshot, error)
	LatestBalanceSnapshotsAsOf(ctx context.Context, asOf time.Time) ([]repository.AccountBalance, error)

	// --- FIRE --------------------------------------------------------------------
	CreateFireScenario(ctx context.Context, sc models.FireScenario) (*models.FireScenario, error)
	ListFireScenarios(ctx context.Context) ([]models.FireScenario, error)
	GetFireScenario(ctx context.Context, id uuid.UUID) (*models.FireScenario, error)
	GetDefaultFireScenario(ctx context.Context) (*models.FireScenario, error)
	UpdateFireScenario(ctx context.Context, id uuid.UUID, sc models.FireScenario) error
	DeleteFireScenario(ctx context.Context, id uuid.UUID) error
	// ListSavingsTransactions renvoie aussi excludedCount (G1, correctif
	// review V3) : nombre de transactions non-EUR exclues du calcul dans la
	// même fenêtre — jamais un silence sur une exclusion qui fausserait le
	// taux d'épargne ou la projection FIRE.
	ListSavingsTransactions(ctx context.Context, entityID uuid.UUID, from time.Time) (txns []fire.SavingsTxn, excludedCount int, err error)

	// --- Pro ---------------------------------------------------------------------
	SumAmountByCategorySlug(ctx context.Context, entityID uuid.UUID, categorySlug string, from, to time.Time) (string, error)

	// --- Provisions fiscales -------------------------------------------------------
	CreateTaxProvision(ctx context.Context, p models.TaxProvision) (*models.TaxProvision, error)
	ListTaxProvisions(ctx context.Context, entityID *uuid.UUID) ([]models.TaxProvision, error)
	GetTaxProvision(ctx context.Context, id uuid.UUID) (*models.TaxProvision, error)
	UpdateTaxProvision(ctx context.Context, id uuid.UUID, p models.TaxProvision) error
	DeleteTaxProvision(ctx context.Context, id uuid.UUID) error
}

// NetWorthComputer est satisfaite par *networth.Service — le calcul du
// patrimoine net "à l'instant" (GET /api/v1/net-worth/current), distinct de
// la lecture des snapshots historiques (ListNetWorthSnapshots, ci-dessus,
// alimentée par le job planifié networth_snapshot).
type NetWorthComputer interface {
	Compute(ctx context.Context, at time.Time) (*networth.Result, error)
}
