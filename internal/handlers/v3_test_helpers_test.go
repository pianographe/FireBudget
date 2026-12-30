package handlers

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/fire"
	"github.com/pianographe/firebudget/internal/services/networth"
)

// fakePatrimonyRepo est un PatrimonyRepo de test en mémoire (V3 : actifs,
// passifs, patrimoine, FIRE, pro, provisions fiscales) — séparé de
// fakeV2Repo/fakeBankingRepo, cf. le commentaire de patrimony_deps.go
// (domaine distinct, interface dédiée).
type fakePatrimonyRepo struct {
	mu sync.Mutex

	entities map[string]uuid.UUID

	assets      map[uuid.UUID]models.Asset
	valuations  map[uuid.UUID][]models.AssetValuation
	liabilities map[uuid.UUID]models.Liability
	snapshots   map[uuid.UUID][]models.LiabilitySnapshot

	netWorthSnapshots []models.NetWorthSnapshot
	balances          []repository.AccountBalance

	scenarios       map[uuid.UUID]models.FireScenario
	savingsTxns     []fire.SavingsTxn
	savingsExcluded int
	categorySums    map[string]string // clé "entityID|slug" -> montant
	taxProvisions   map[uuid.UUID]models.TaxProvision
}

func newFakePatrimonyRepo() *fakePatrimonyRepo {
	return &fakePatrimonyRepo{
		entities:      map[string]uuid.UUID{"perso": uuid.New(), "sasu": uuid.New()},
		assets:        map[uuid.UUID]models.Asset{},
		valuations:    map[uuid.UUID][]models.AssetValuation{},
		liabilities:   map[uuid.UUID]models.Liability{},
		snapshots:     map[uuid.UUID][]models.LiabilitySnapshot{},
		scenarios:     map[uuid.UUID]models.FireScenario{},
		categorySums:  map[string]string{},
		taxProvisions: map[uuid.UUID]models.TaxProvision{},
	}
}

func (f *fakePatrimonyRepo) GetEntityBySlug(ctx context.Context, slug string) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.entities[slug]
	if !ok {
		return uuid.Nil, repository.ErrEntityNotFound
	}
	return id, nil
}

func (f *fakePatrimonyRepo) ListEntities(ctx context.Context) ([]models.Entity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]models.Entity, 0, len(f.entities))
	for slug, id := range f.entities {
		out = append(out, models.Entity{ID: id, Slug: slug, Name: slug})
	}
	return out, nil
}

// --- Actifs ------------------------------------------------------------------

func (f *fakePatrimonyRepo) CreateAsset(ctx context.Context, entityID uuid.UUID, name, kind, currency string, isLiquid bool, notes string) (*models.Asset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := models.Asset{ID: uuid.New(), EntityID: entityID, Name: name, Kind: kind, Currency: currency, IsLiquid: isLiquid, Notes: notes}
	f.assets[a.ID] = a
	return &a, nil
}
func (f *fakePatrimonyRepo) ListAssets(ctx context.Context) ([]models.Asset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.Asset
	for _, a := range f.assets {
		out = append(out, a)
	}
	return out, nil
}
func (f *fakePatrimonyRepo) GetAsset(ctx context.Context, id uuid.UUID) (*models.Asset, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.assets[id]
	if !ok {
		return nil, repository.ErrAssetNotFound
	}
	return &a, nil
}
func (f *fakePatrimonyRepo) UpdateAsset(ctx context.Context, id uuid.UUID, name, kind, currency string, isLiquid bool, notes string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.assets[id]
	if !ok {
		return repository.ErrAssetNotFound
	}
	a.Name, a.Kind, a.Currency, a.IsLiquid, a.Notes = name, kind, currency, isLiquid, notes
	f.assets[id] = a
	return nil
}
func (f *fakePatrimonyRepo) DeleteAsset(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.assets[id]; !ok {
		return repository.ErrAssetNotFound
	}
	delete(f.assets, id)
	return nil
}
func (f *fakePatrimonyRepo) UpsertAssetValuation(ctx context.Context, assetID uuid.UUID, date time.Time, value, source string) (*models.AssetValuation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.assets[assetID]; !ok {
		return nil, repository.ErrAssetNotFound
	}
	v := models.AssetValuation{ID: uuid.New(), AssetID: assetID, ValuationDate: date, Value: value, Source: source}
	f.valuations[assetID] = append(f.valuations[assetID], v)
	return &v, nil
}
func (f *fakePatrimonyRepo) ListAssetValuations(ctx context.Context, assetID uuid.UUID) ([]models.AssetValuation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.valuations[assetID], nil
}

// --- Passifs -----------------------------------------------------------------

func (f *fakePatrimonyRepo) CreateLiability(ctx context.Context, l models.Liability) (*models.Liability, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l.ID = uuid.New()
	f.liabilities[l.ID] = l
	cp := l
	return &cp, nil
}
func (f *fakePatrimonyRepo) ListLiabilities(ctx context.Context) ([]models.Liability, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.Liability
	for _, l := range f.liabilities {
		out = append(out, l)
	}
	return out, nil
}
func (f *fakePatrimonyRepo) GetLiability(ctx context.Context, id uuid.UUID) (*models.Liability, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.liabilities[id]
	if !ok {
		return nil, repository.ErrLiabilityNotFound
	}
	return &l, nil
}
func (f *fakePatrimonyRepo) UpdateLiability(ctx context.Context, id uuid.UUID, l models.Liability) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.liabilities[id]; !ok {
		return repository.ErrLiabilityNotFound
	}
	l.ID = id
	f.liabilities[id] = l
	return nil
}
func (f *fakePatrimonyRepo) DeleteLiability(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.liabilities[id]; !ok {
		return repository.ErrLiabilityNotFound
	}
	delete(f.liabilities, id)
	return nil
}
func (f *fakePatrimonyRepo) UpsertLiabilitySnapshot(ctx context.Context, liabilityID uuid.UUID, date time.Time, remainingPrincipal, source string) (*models.LiabilitySnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap := models.LiabilitySnapshot{ID: uuid.New(), LiabilityID: liabilityID, SnapshotDate: date, RemainingPrincipal: remainingPrincipal, Source: source}
	f.snapshots[liabilityID] = append(f.snapshots[liabilityID], snap)
	return &snap, nil
}
func (f *fakePatrimonyRepo) ListLiabilitySnapshots(ctx context.Context, liabilityID uuid.UUID) ([]models.LiabilitySnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapshots[liabilityID], nil
}

// --- Patrimoine net ------------------------------------------------------------

func (f *fakePatrimonyRepo) ListNetWorthSnapshots(ctx context.Context, entityID *uuid.UUID, from, to *time.Time) ([]models.NetWorthSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.netWorthSnapshots, nil
}
func (f *fakePatrimonyRepo) LatestBalanceSnapshotsAsOf(ctx context.Context, asOf time.Time) ([]repository.AccountBalance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.balances, nil
}

// --- FIRE ----------------------------------------------------------------------

func (f *fakePatrimonyRepo) CreateFireScenario(ctx context.Context, sc models.FireScenario) (*models.FireScenario, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sc.ID = uuid.New()
	if sc.IsDefault {
		for id, existing := range f.scenarios {
			existing.IsDefault = false
			f.scenarios[id] = existing
		}
	}
	f.scenarios[sc.ID] = sc
	cp := sc
	return &cp, nil
}
func (f *fakePatrimonyRepo) ListFireScenarios(ctx context.Context) ([]models.FireScenario, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.FireScenario
	for _, sc := range f.scenarios {
		out = append(out, sc)
	}
	return out, nil
}
func (f *fakePatrimonyRepo) GetFireScenario(ctx context.Context, id uuid.UUID) (*models.FireScenario, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sc, ok := f.scenarios[id]
	if !ok {
		return nil, repository.ErrFireScenarioNotFound
	}
	return &sc, nil
}
func (f *fakePatrimonyRepo) GetDefaultFireScenario(ctx context.Context) (*models.FireScenario, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, sc := range f.scenarios {
		if sc.IsDefault {
			cp := sc
			return &cp, nil
		}
	}
	return nil, repository.ErrFireScenarioNotFound
}
func (f *fakePatrimonyRepo) UpdateFireScenario(ctx context.Context, id uuid.UUID, sc models.FireScenario) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.scenarios[id]; !ok {
		return repository.ErrFireScenarioNotFound
	}
	if sc.IsDefault {
		for otherID, existing := range f.scenarios {
			if otherID != id {
				existing.IsDefault = false
				f.scenarios[otherID] = existing
			}
		}
	}
	sc.ID = id
	f.scenarios[id] = sc
	return nil
}
func (f *fakePatrimonyRepo) DeleteFireScenario(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.scenarios[id]; !ok {
		return repository.ErrFireScenarioNotFound
	}
	delete(f.scenarios, id)
	return nil
}
func (f *fakePatrimonyRepo) ListSavingsTransactions(ctx context.Context, entityID uuid.UUID, from time.Time) ([]fire.SavingsTxn, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.savingsTxns, f.savingsExcluded, nil
}

// --- Pro -------------------------------------------------------------------------

func (f *fakePatrimonyRepo) SumAmountByCategorySlug(ctx context.Context, entityID uuid.UUID, categorySlug string, from, to time.Time) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.categorySums[entityID.String()+"|"+categorySlug]; ok {
		return v, nil
	}
	return "0", nil
}

// --- Provisions fiscales ----------------------------------------------------------

func (f *fakePatrimonyRepo) CreateTaxProvision(ctx context.Context, p models.TaxProvision) (*models.TaxProvision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p.ID = uuid.New()
	p.Computed = false
	f.taxProvisions[p.ID] = p
	cp := p
	return &cp, nil
}
func (f *fakePatrimonyRepo) ListTaxProvisions(ctx context.Context, entityID *uuid.UUID) ([]models.TaxProvision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.TaxProvision
	for _, p := range f.taxProvisions {
		if entityID == nil || p.EntityID == *entityID {
			out = append(out, p)
		}
	}
	return out, nil
}
func (f *fakePatrimonyRepo) GetTaxProvision(ctx context.Context, id uuid.UUID) (*models.TaxProvision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.taxProvisions[id]
	if !ok {
		return nil, repository.ErrTaxProvisionNotFound
	}
	return &p, nil
}
func (f *fakePatrimonyRepo) UpdateTaxProvision(ctx context.Context, id uuid.UUID, p models.TaxProvision) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	existing, ok := f.taxProvisions[id]
	if !ok {
		return repository.ErrTaxProvisionNotFound
	}
	p.ID = id
	p.EntityID = existing.EntityID
	p.Computed = false
	f.taxProvisions[id] = p
	return nil
}
func (f *fakePatrimonyRepo) DeleteTaxProvision(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.taxProvisions[id]; !ok {
		return repository.ErrTaxProvisionNotFound
	}
	delete(f.taxProvisions, id)
	return nil
}

// fakeNetWorthComputer implémente handlers.NetWorthComputer pour les tests
// (FireProjectionHandler, NetWorthCurrentHandler).
type fakeNetWorthComputer struct {
	result *networth.Result
	err    error
}

func (f *fakeNetWorthComputer) Compute(ctx context.Context, at time.Time) (*networth.Result, error) {
	return f.result, f.err
}

// liabilityFixture est le même jeu de paramètres que les golden tests de
// internal/services/fire/loan_test.go (10000,00€, 12%/an, 300,00€/mois,
// départ 2026-01-01) — réutilisé ici pour vérifier que le handler expose bien
// l'échéancier calculé par la même fonction pure.
func liabilityFixture(entityID uuid.UUID) models.Liability {
	start, _ := time.Parse("2006-01-02", "2026-01-01")
	return models.Liability{
		EntityID: entityID, Name: "Prêt immobilier", Kind: "mortgage",
		PrincipalInitial: "10000.00", AnnualRate: "0.12", MonthlyPayment: "300.00",
		StartDate: start,
	}
}
