package networth

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
)

type fakeRepo struct {
	entities    []models.Entity
	balances    []repository.AccountBalance
	assetBals   []repository.AssetBalance
	liabilities []models.Liability
	fxRates     map[string]string
}

func (f *fakeRepo) ListEntities(ctx context.Context) ([]models.Entity, error) { return f.entities, nil }
func (f *fakeRepo) LatestBalanceSnapshotsAsOf(ctx context.Context, asOf time.Time) ([]repository.AccountBalance, error) {
	return f.balances, nil
}
func (f *fakeRepo) LatestAssetValuationsAsOf(ctx context.Context, asOf time.Time) ([]repository.AssetBalance, error) {
	return f.assetBals, nil
}
func (f *fakeRepo) ListLiabilities(ctx context.Context) ([]models.Liability, error) {
	return f.liabilities, nil
}
func (f *fakeRepo) FxRatesAsOf(ctx context.Context, asOf time.Time) (map[string]string, error) {
	return f.fxRates, nil
}

func mustDate(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		t.Fatalf("date invalide: %v", err)
	}
	return d
}

// TestCompute_UnconvertedCurrency_ExcludedButCounted — un compte en VND (sans
// taux BCE, cf. internal/services/fx) doit être EXCLU du total EUR mais
// COMPTÉ dans UnconvertedCount, jamais silencieusement absent des deux, et
// jamais converti à un taux inventé.
func TestCompute_UnconvertedCurrency_ExcludedButCounted(t *testing.T) {
	entityID := uuid.New()
	repo := &fakeRepo{
		entities: []models.Entity{{ID: entityID, Slug: "perso"}},
		balances: []repository.AccountBalance{
			{AccountID: uuid.New(), EntityID: entityID, Name: "Compte EUR", Currency: "EUR", Balance: "1000.00"},
			{AccountID: uuid.New(), EntityID: entityID, Name: "Compte VND", Currency: "VND", Balance: "50000000.00"},
		},
		fxRates: map[string]string{"USD": "0.90"}, // pas de VND — cf. fx/client.go
	}
	svc := &Service{Repo: repo}

	result, err := svc.Compute(context.Background(), mustDate(t, "2026-08-03"))
	if err != nil {
		t.Fatalf("Compute: %v", err)
	}

	b := result.ByEntity[entityID]
	if b.AssetsTotal != "1000.00" {
		t.Errorf("AssetsTotal = %s, want 1000.00 (le VND doit être exclu)", b.AssetsTotal)
	}
	if b.UnconvertedCount != 1 {
		t.Errorf("UnconvertedCount = %d, want 1", b.UnconvertedCount)
	}
	if len(b.Accounts) != 2 {
		t.Fatalf("len(Accounts) = %d, want 2 (le compte VND doit rester listé, juste marqué non converti)", len(b.Accounts))
	}
	var vndFound bool
	for _, acc := range b.Accounts {
		if acc.Currency == "VND" {
			vndFound = true
			if !acc.Unconverted {
				t.Error("compte VND : Unconverted = false, want true")
			}
			if acc.BalanceEUR != "" {
				t.Errorf("compte VND : BalanceEUR = %q, want vide (non converti)", acc.BalanceEUR)
			}
		}
	}
	if !vndFound {
		t.Fatal("compte VND absent de la liste")
	}

	// Consolidé : même comportement (un seul groupe d'entités ici).
	if result.Consolidated.UnconvertedCount != 1 {
		t.Errorf("Consolidated.UnconvertedCount = %d, want 1", result.Consolidated.UnconvertedCount)
	}
}

// TestCompute_ExposesLastBalanceDatePerAccount — F3 (correctif review V3) :
// la date du solde retenu doit être exposée par compte, pour que le front
// puisse afficher un badge "désynchronisé" si elle date de trop longtemps.
func TestCompute_ExposesLastBalanceDatePerAccount(t *testing.T) {
	entityID := uuid.New()
	repo := &fakeRepo{
		entities: []models.Entity{{ID: entityID, Slug: "perso"}},
		balances: []repository.AccountBalance{
			{AccountID: uuid.New(), EntityID: entityID, Name: "Compte", Currency: "EUR", Balance: "1000.00", SnapshotDate: mustDate(t, "2026-07-20")},
		},
	}
	svc := &Service{Repo: repo}

	result, err := svc.Compute(context.Background(), mustDate(t, "2026-08-03"))
	if err != nil {
		t.Fatalf("Compute: %v", err)
	}
	b := result.ByEntity[entityID]
	if len(b.Accounts) != 1 {
		t.Fatalf("len(Accounts) = %d, want 1", len(b.Accounts))
	}
	if b.Accounts[0].LastBalanceDate != "2026-07-20" {
		t.Errorf("LastBalanceDate = %s, want 2026-07-20", b.Accounts[0].LastBalanceDate)
	}
}

// TestCompute_MultiEntity_SeparatesAndConsolidates — deux entités (perso,
// sasu) : chaque entité a son propre total, ET le consolidé additionne les
// deux — jamais un mélange qui ferait apparaître les comptes SASU dans le
// patrimoine perso ou inversement.
func TestCompute_MultiEntity_SeparatesAndConsolidates(t *testing.T) {
	persoID := uuid.New()
	sasuID := uuid.New()
	repo := &fakeRepo{
		entities: []models.Entity{{ID: persoID, Slug: "perso"}, {ID: sasuID, Slug: "sasu"}},
		balances: []repository.AccountBalance{
			{AccountID: uuid.New(), EntityID: persoID, Name: "Perso", Currency: "EUR", Balance: "10000.00"},
			{AccountID: uuid.New(), EntityID: sasuID, Name: "Swan", Currency: "EUR", Balance: "5000.00"},
		},
		fxRates: map[string]string{},
	}
	svc := &Service{Repo: repo}

	result, err := svc.Compute(context.Background(), mustDate(t, "2026-08-03"))
	if err != nil {
		t.Fatalf("Compute: %v", err)
	}

	if result.ByEntity[persoID].AssetsTotal != "10000.00" {
		t.Errorf("perso AssetsTotal = %s, want 10000.00", result.ByEntity[persoID].AssetsTotal)
	}
	if result.ByEntity[sasuID].AssetsTotal != "5000.00" {
		t.Errorf("sasu AssetsTotal = %s, want 5000.00", result.ByEntity[sasuID].AssetsTotal)
	}
	if result.Consolidated.AssetsTotal != "15000.00" {
		t.Errorf("Consolidated.AssetsTotal = %s, want 15000.00", result.Consolidated.AssetsTotal)
	}
}

// TestCompute_ExposesAccountAndAssetKind — correctif 2026-08-06 (drill-down
// patrimoine, "/") : AccountDetail.Kind et AssetDetail.Kind doivent
// transporter tels quels les kinds de repository.AccountBalance/AssetBalance
// (checking/savings/... et real_estate/life_insurance/pea/crypto/other), sans
// quoi le front ne peut pas grouper les postes en grandes masses
// (Liquidités/Épargne/Placements/Immobilier/Autres actifs).
func TestCompute_ExposesAccountAndAssetKind(t *testing.T) {
	entityID := uuid.New()
	repo := &fakeRepo{
		entities: []models.Entity{{ID: entityID, Slug: "perso"}},
		balances: []repository.AccountBalance{
			{AccountID: uuid.New(), EntityID: entityID, Name: "Compte courant", Currency: "EUR", Balance: "1000.00", Kind: "checking"},
			{AccountID: uuid.New(), EntityID: entityID, Name: "Livret", Currency: "EUR", Balance: "5000.00", Kind: "savings"},
		},
		assetBals: []repository.AssetBalance{
			{AssetID: uuid.New(), EntityID: entityID, Name: "Appartement", Currency: "EUR", Value: "200000.00", Kind: "real_estate"},
			{AssetID: uuid.New(), EntityID: entityID, Name: "PEA", Currency: "EUR", IsLiquid: true, Value: "8000.00", Kind: "pea"},
		},
	}
	svc := &Service{Repo: repo}

	result, err := svc.Compute(context.Background(), mustDate(t, "2026-08-06"))
	if err != nil {
		t.Fatalf("Compute: %v", err)
	}
	b := result.ByEntity[entityID]

	kindByAccountName := make(map[string]string)
	for _, acc := range b.Accounts {
		kindByAccountName[acc.Name] = acc.Kind
	}
	if kindByAccountName["Compte courant"] != "checking" {
		t.Errorf("kind du compte courant = %q, want checking", kindByAccountName["Compte courant"])
	}
	if kindByAccountName["Livret"] != "savings" {
		t.Errorf("kind du livret = %q, want savings", kindByAccountName["Livret"])
	}

	kindByAssetName := make(map[string]string)
	for _, a := range b.Assets {
		kindByAssetName[a.Name] = a.Kind
	}
	if kindByAssetName["Appartement"] != "real_estate" {
		t.Errorf("kind de l'appartement = %q, want real_estate", kindByAssetName["Appartement"])
	}
	if kindByAssetName["PEA"] != "pea" {
		t.Errorf("kind du PEA = %q, want pea", kindByAssetName["PEA"])
	}
}

// TestCompute_NeverNilSlices — correctif 2026-08-06 (drill-down patrimoine) :
// une entité sans aucun compte/actif/passif (ex. la SASU avant tout
// investissement) doit renvoyer des slices VIDES, jamais nil — un nil slice
// sérialise en JSON "null", ce que lib/netWorthMasses.ts (qui itère
// directement breakdown.assets/liabilities) ne peut pas parcourir
// ("TypeError: ... is not iterable" reproduit en vérification manuelle sur
// une entité SASU sans actifs).
func TestCompute_NeverNilSlices(t *testing.T) {
	persoID := uuid.New()
	sasuID := uuid.New()
	repo := &fakeRepo{
		entities: []models.Entity{{ID: persoID, Slug: "perso"}, {ID: sasuID, Slug: "sasu"}},
		balances: []repository.AccountBalance{
			{AccountID: uuid.New(), EntityID: persoID, Name: "Compte", Currency: "EUR", Balance: "1000.00", Kind: "checking"},
		},
		// Aucun asset, aucun liability, et sasuID n'a même aucun compte.
	}
	svc := &Service{Repo: repo}

	result, err := svc.Compute(context.Background(), mustDate(t, "2026-08-06"))
	if err != nil {
		t.Fatalf("Compute: %v", err)
	}

	sasu := result.ByEntity[sasuID]
	if sasu.Accounts == nil {
		t.Error("sasu.Accounts est nil, want slice vide (jamais null en JSON)")
	}
	if sasu.Assets == nil {
		t.Error("sasu.Assets est nil, want slice vide")
	}
	if sasu.Liabilities == nil {
		t.Error("sasu.Liabilities est nil, want slice vide")
	}

	perso := result.ByEntity[persoID]
	if perso.Assets == nil {
		t.Error("perso.Assets est nil (aucun asset seedé), want slice vide")
	}
	if perso.Liabilities == nil {
		t.Error("perso.Liabilities est nil (aucun liability seedé), want slice vide")
	}

	if result.Consolidated.Assets == nil || result.Consolidated.Liabilities == nil {
		t.Error("Consolidated.Assets/Liabilities est nil, want slices vides")
	}
}

// TestCompute_LiabilityReducesNet_ViaSchedule — un passif fait baisser le
// patrimoine net, calculé PAR ÉCHÉANCIER (jamais lu depuis liability_snapshots,
// qui n'existe même pas dans ce fake — la seule source est
// fire.RemainingPrincipalAt appliqué aux champs du modèle Liability).
func TestCompute_LiabilityReducesNet_ViaSchedule(t *testing.T) {
	entityID := uuid.New()
	repo := &fakeRepo{
		entities: []models.Entity{{ID: entityID, Slug: "perso"}},
		balances: []repository.AccountBalance{
			{AccountID: uuid.New(), EntityID: entityID, Name: "Compte", Currency: "EUR", Balance: "20000.00"},
		},
		liabilities: []models.Liability{
			{
				ID: uuid.New(), EntityID: entityID, Name: "Prêt",
				PrincipalInitial: "10000.00", AnnualRate: "0.12", MonthlyPayment: "300.00",
				StartDate: mustDate(t, "2026-01-01"),
			},
		},
	}
	svc := &Service{Repo: repo}

	// À la date de départ du prêt (aucune échéance encore passée) : capital
	// restant = capital initial = 10000.00 (cf. fire.RemainingPrincipalAt).
	result, err := svc.Compute(context.Background(), mustDate(t, "2026-01-01"))
	if err != nil {
		t.Fatalf("Compute: %v", err)
	}
	b := result.ByEntity[entityID]
	if b.LiabilitiesTotal != "10000.00" {
		t.Errorf("LiabilitiesTotal = %s, want 10000.00", b.LiabilitiesTotal)
	}
	if b.Net != "10000.00" { // 20000 actifs - 10000 passifs
		t.Errorf("Net = %s, want 10000.00", b.Net)
	}
}
