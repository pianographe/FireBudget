//go:build integration

// Tests d'intégration V3 (patrimoine, FIRE, provisions fiscales) contre
// PostgreSQL réel — même harnais que repository_integration_test.go
// (newIntegrationStore), voir son en-tête pour la commande de lancement.
// Ce fichier se concentre sur les comportements que seule une vraie base
// prouve : l'index unique NULLS NOT DISTINCT de net_worth_snapshots,
// l'upsert protégé de tax_provisions (migration 006) et
// liability_snapshots (protection 'manual'), et l'unicité de
// fire_scenarios.is_default (index partiel).
package repository

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

// TestIntegration_RemunerationCategory_SeededAndSummable est la
// re-vérification du correctif signalé par l’utilisateur avant déploiement :
// "remuneration" (et les 5 autres catégories créées à la main via l'API
// pendant le rodage V2 — shopping, credits, especes, allocations,
// frais-juridiques) doit exister sur une base FRAÎCHE (migration 007,
// idempotente vis-à-vis de la prod où ces lignes existent déjà), et
// SumAmountByCategorySlug(sasuID, "remuneration", ...) doit effectivement
// voir les transactions catégorisées dessus — le bug initial (slug "salaire"
// utilisé à tort par internal/services/tax et internal/handlers/pro.go)
// aurait fait renvoyer "0" ici, silencieusement, jamais une erreur.
func TestIntegration_RemunerationCategory_SeededAndSummable(t *testing.T) {
	s := newIntegrationStore(t)
	truncatePatrimonyTables(t, s)
	ctx := context.Background()

	for _, slug := range []string{"remuneration", "shopping", "credits", "especes", "allocations", "frais-juridiques"} {
		cat, err := s.GetCategoryBySlug(ctx, slug)
		if err != nil {
			t.Fatalf("catégorie %q absente (migration 007 non appliquée ou cassée) : %v", slug, err)
		}
		if slug == "remuneration" && cat.Kind != "expense" {
			t.Errorf("catégorie remuneration : kind = %s, want expense", cat.Kind)
		}
	}

	sasuID, err := s.GetEntityBySlug(ctx, "sasu")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	remunerationCat, err := s.GetCategoryBySlug(ctx, "remuneration")
	if err != nil {
		t.Fatalf("GetCategoryBySlug remuneration: %v", err)
	}

	accountID := seedAccountOnly(t, s, ctx, sasuID, "")
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)

	txID := seedTxn(t, s, ctx, accountID, "-2000.00", time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC), "Client Test", "REMUNERATION MARS")
	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id = $2, categorized_by = 'manual' WHERE id = $1`, txID, remunerationCat.ID); err != nil {
		t.Fatalf("catégorisation transaction: %v", err)
	}

	sum, err := s.SumAmountByCategorySlug(ctx, sasuID, "remuneration", from, to)
	if err != nil {
		t.Fatalf("SumAmountByCategorySlug: %v", err)
	}
	if sum != "-2000.00" {
		t.Errorf("sum = %s, want -2000.00 (la transaction catégorisée 'remuneration' doit être vue)", sum)
	}

	// Filet de sécurité anti-régression : "salaire" (catégorie DIFFÉRENTE,
	// utilisée côté perso) ne doit RIEN voir de cette transaction SASU.
	sumWrongSlug, err := s.SumAmountByCategorySlug(ctx, sasuID, "salaire", from, to)
	if err != nil {
		t.Fatalf("SumAmountByCategorySlug (salaire): %v", err)
	}
	if sumWrongSlug != "0" {
		t.Errorf("sum (salaire) = %s, want 0 (la transaction est catégorisée 'remuneration', pas 'salaire')", sumWrongSlug)
	}
}

// TestIntegration_SumAmountByCategorySlug_ExcludesPending est le test du
// correctif M1 : une transaction SASU encore "pending" ne doit JAMAIS être
// comptée par SumAmountByCategorySlug (risque de double comptage : une fois
// pending, puis une seconde fois une fois "booked" sans que la somme du mois
// précédent, déjà calculée avec le pending inclus, ne soit jamais corrigée).
func TestIntegration_SumAmountByCategorySlug_ExcludesPending(t *testing.T) {
	s := newIntegrationStore(t)
	truncatePatrimonyTables(t, s)
	ctx := context.Background()

	sasuID, err := s.GetEntityBySlug(ctx, "sasu")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	caCat, err := s.GetCategoryBySlug(ctx, "ca")
	if err != nil {
		t.Fatalf("GetCategoryBySlug ca: %v", err)
	}
	accountID := seedAccountOnly(t, s, ctx, sasuID, "")
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)

	// Transaction BOOKED (doit être comptée).
	bookedID := seedTxn(t, s, ctx, accountID, "5000.00", time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), "Client A", "FACTURE A")
	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id = $2 WHERE id = $1`, bookedID, caCat.ID); err != nil {
		t.Fatalf("catégorisation transaction booked: %v", err)
	}

	// Transaction PENDING catégorisée (ne doit JAMAIS être comptée) — insérée
	// directement, seedTxn impose status='booked'.
	var pendingID uuid.UUID
	err = s.pool.QueryRow(ctx, `
		INSERT INTO transactions (account_id, status, value_date, amount, currency, description, category_id, dedup_hash)
		VALUES ($1, 'pending', $2, '8000.00', 'EUR', 'FACTURE B (pending)', $3, $4)
		RETURNING id
	`, accountID, time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC), caCat.ID, "hash-pending-"+uuid.NewString()).Scan(&pendingID)
	if err != nil {
		t.Fatalf("insertion transaction pending: %v", err)
	}

	sum, err := s.SumAmountByCategorySlug(ctx, sasuID, "ca", from, to)
	if err != nil {
		t.Fatalf("SumAmountByCategorySlug: %v", err)
	}
	if sum != "5000.00" {
		t.Errorf("sum = %s, want 5000.00 (la transaction pending de 8000€ ne doit JAMAIS être comptée)", sum)
	}
}

// TestIntegration_ListSavingsTransactions_ExcludesNonEUR est LE test du
// correctif G1 : un mix de transactions EUR et VND catégorisées sur le même
// compte perso — SEULES les EUR doivent entrer dans le calcul du taux
// d'épargne, la VND doit être EXCLUE (jamais additionnée comme si son
// montant brut était en euros) ET COMPTÉE dans excludedCount.
func TestIntegration_ListSavingsTransactions_ExcludesNonEUR(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	salaireCat, err := s.GetCategoryBySlug(ctx, "salaire")
	if err != nil {
		t.Fatalf("GetCategoryBySlug salaire: %v", err)
	}
	accountID := seedAccountOnly(t, s, ctx, entityID, "")

	// Transaction EUR (doit être comptée).
	eurTxnID := seedTxn(t, s, ctx, accountID, "3000.00", time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC), "Employeur", "SALAIRE JUILLET")
	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id = $2 WHERE id = $1`, eurTxnID, salaireCat.ID); err != nil {
		t.Fatalf("catégorisation transaction EUR: %v", err)
	}

	// Transaction VND (−600 000 VND, ne doit jamais
	// être additionnée comme −600 000 €) — insérée directement en SQL, les
	// helpers partagés seedAccountOnly/seedTxn imposent 'EUR'.
	var vndTxnID uuid.UUID
	err = s.pool.QueryRow(ctx, `
		INSERT INTO transactions (account_id, status, booking_date, amount, currency, description, category_id, dedup_hash)
		VALUES ($1, 'booked', $2, '-600000.00', 'VND', 'RETRAIT VND', $3, $4)
		RETURNING id
	`, accountID, time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC), salaireCat.ID, "hash-vnd-"+uuid.NewString()).Scan(&vndTxnID)
	if err != nil {
		t.Fatalf("insertion transaction VND: %v", err)
	}

	txns, excluded, err := s.ListSavingsTransactions(ctx, entityID, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ListSavingsTransactions: %v", err)
	}

	if excluded < 1 {
		t.Errorf("excluded = %d, want >= 1 (la transaction VND doit être comptée comme exclue)", excluded)
	}
	for _, tx := range txns {
		if tx.Amount == "-600000.00" {
			t.Fatalf("la transaction VND est présente dans les transactions retenues : %+v — elle doit être EXCLUE, jamais comptée comme des euros", tx)
		}
	}
	var foundEUR bool
	for _, tx := range txns {
		if tx.Amount == "3000.00" {
			foundEUR = true
		}
	}
	if !foundEUR {
		t.Error("la transaction EUR (3000.00) est absente des transactions retenues")
	}
}

func truncatePatrimonyTables(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.pool.Exec(context.Background(), `
		TRUNCATE net_worth_snapshots, tax_provisions, liability_snapshots, liabilities,
		         asset_valuations, assets, fire_scenarios CASCADE
	`); err != nil {
		t.Fatalf("truncate tables patrimoine: %v", err)
	}
}

func TestIntegration_UpsertNetWorthSnapshot_ConsolidatedAndPerEntity(t *testing.T) {
	s := newIntegrationStore(t)
	truncatePatrimonyTables(t, s)
	ctx := context.Background()

	persoID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	date := time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC)

	// Snapshot consolidé (entity_id NULL) ET snapshot perso à la MÊME date :
	// l'index NULLS NOT DISTINCT (migration 001) doit laisser les deux coexister.
	if err := s.UpsertNetWorthSnapshot(ctx, date, nil, "100000.00", "20000.00", "80000.00"); err != nil {
		t.Fatalf("upsert consolidé: %v", err)
	}
	if err := s.UpsertNetWorthSnapshot(ctx, date, &persoID, "60000.00", "10000.00", "50000.00"); err != nil {
		t.Fatalf("upsert perso: %v", err)
	}

	consolidated, err := s.ListNetWorthSnapshots(ctx, nil, nil, nil)
	if err != nil {
		t.Fatalf("liste consolidé: %v", err)
	}
	if len(consolidated) != 1 || consolidated[0].Net != "80000.00" {
		t.Fatalf("consolidated = %+v, want 1 ligne Net=80000.00", consolidated)
	}

	perso, err := s.ListNetWorthSnapshots(ctx, &persoID, nil, nil)
	if err != nil {
		t.Fatalf("liste perso: %v", err)
	}
	if len(perso) != 1 || perso[0].Net != "50000.00" {
		t.Fatalf("perso = %+v, want 1 ligne Net=50000.00", perso)
	}

	// Re-upsert à la même date/entité : REMPLACE, ne duplique pas (idempotence
	// du job planifié networth_snapshot en cas de double exécution le même jour).
	if err := s.UpsertNetWorthSnapshot(ctx, date, nil, "110000.00", "20000.00", "90000.00"); err != nil {
		t.Fatalf("re-upsert consolidé: %v", err)
	}
	consolidated2, err := s.ListNetWorthSnapshots(ctx, nil, nil, nil)
	if err != nil {
		t.Fatalf("liste consolidé après re-upsert: %v", err)
	}
	if len(consolidated2) != 1 || consolidated2[0].Net != "90000.00" {
		t.Fatalf("consolidated après re-upsert = %+v, want 1 ligne Net=90000.00 (jamais un doublon)", consolidated2)
	}
}

// TestIntegration_UpsertComputedTaxProvision_NeverOverwritesManualOverride
// est LE test critique de la migration 006 : un override humain
// (computed=false) ne doit JAMAIS être écrasé par le job estimé suivant,
// même si celui-ci recalcule un montant différent pour la même période.
func TestIntegration_UpsertComputedTaxProvision_NeverOverwritesManualOverride(t *testing.T) {
	s := newIntegrationStore(t)
	truncatePatrimonyTables(t, s)
	ctx := context.Background()

	sasuID, err := s.GetEntityBySlug(ctx, "sasu")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	periodStart := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := time.Date(2026, 3, 31, 0, 0, 0, 0, time.UTC)
	dueDate := time.Date(2026, 4, 30, 0, 0, 0, 0, time.UTC)

	// 1) Le job estimé pose une première valeur (computed=true).
	applied, err := s.UpsertComputedTaxProvision(ctx, sasuID, "vat", periodStart, periodEnd, "1000.00", dueDate)
	if err != nil {
		t.Fatalf("premier upsert: %v", err)
	}
	if !applied {
		t.Fatal("applied = false, want true (aucune ligne préexistante)")
	}

	// 2) Un mois plus tard, le job estimé recalcule un montant plus élevé
	// (CA du trimestre en cours plus important) : la ligne étant encore
	// computed=true, l'upsert DOIT s'appliquer (c'est le "biberonnage").
	applied, err = s.UpsertComputedTaxProvision(ctx, sasuID, "vat", periodStart, periodEnd, "1500.00", dueDate)
	if err != nil {
		t.Fatalf("deuxième upsert (biberonnage): %v", err)
	}
	if !applied {
		t.Fatal("applied = false, want true (ligne encore computed=true)")
	}

	provisions, err := s.ListTaxProvisions(ctx, &sasuID)
	if err != nil {
		t.Fatalf("liste provisions: %v", err)
	}
	if len(provisions) != 1 || provisions[0].Amount != "1500.00" || !provisions[0].Computed {
		t.Fatalf("provisions = %+v, want 1 ligne amount=1500.00 computed=true", provisions)
	}

	// 3) l’utilisateur corrige la provision à la main (override humain) — pose
	// computed=false via UpdateTaxProvision, EXACTEMENT comme le ferait le
	// handler PATCH /api/v1/tax-provisions/{id}.
	if err := s.UpdateTaxProvision(ctx, provisions[0].ID, models.TaxProvision{
		Kind: "vat", PeriodStart: periodStart, PeriodEnd: periodEnd,
		Amount: "1800.00", DueDate: dueDate, Status: "open",
	}); err != nil {
		t.Fatalf("override manuel: %v", err)
	}

	// 4) Le mois suivant, le job estimé tente de recalculer (CA final du
	// trimestre) : NE DOIT PAS écraser l'override humain.
	applied, err = s.UpsertComputedTaxProvision(ctx, sasuID, "vat", periodStart, periodEnd, "1650.00", dueDate)
	if err != nil {
		t.Fatalf("troisième upsert (après override): %v", err)
	}
	if applied {
		t.Fatal("applied = true, want false (un override humain computed=false ne doit JAMAIS être écrasé)")
	}

	final, err := s.ListTaxProvisions(ctx, &sasuID)
	if err != nil {
		t.Fatalf("liste provisions finale: %v", err)
	}
	if len(final) != 1 || final[0].Amount != "1800.00" || final[0].Computed {
		t.Fatalf("provisions finales = %+v, want 1 ligne amount=1800.00 computed=false (préservé)", final)
	}
}

// TestIntegration_UpsertLiabilitySnapshot_ManualProtectedFromComputed vérifie
// que le job automatique liability_snapshot ne peut jamais écraser un
// recalage manuel posé à la même date (POST .../snapshots).
func TestIntegration_UpsertLiabilitySnapshot_ManualProtectedFromComputed(t *testing.T) {
	s := newIntegrationStore(t)
	truncatePatrimonyTables(t, s)
	ctx := context.Background()

	persoID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	l, err := s.CreateLiability(ctx, models.Liability{
		EntityID: persoID, Name: "Prêt test", Kind: "mortgage",
		PrincipalInitial: "10000.00", AnnualRate: "0.12", MonthlyPayment: "300.00",
		StartDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("CreateLiability: %v", err)
	}
	date := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)

	// Le job automatique pose d'abord une valeur "computed".
	snap, err := s.UpsertLiabilitySnapshot(ctx, l.ID, date, "9400.00", "computed")
	if err != nil {
		t.Fatalf("upsert computed: %v", err)
	}
	if snap.Source != "computed" || snap.RemainingPrincipal != "9400.00" {
		t.Fatalf("snap = %+v, want source=computed remaining=9400.00", snap)
	}

	// l’utilisateur recale à la main sur le vrai tableau de la banque (la banque a
	// prélevé un remboursement anticipé partiel, le restant dû réel diverge).
	snap, err = s.UpsertLiabilitySnapshot(ctx, l.ID, date, "9350.00", "manual")
	if err != nil {
		t.Fatalf("upsert manual: %v", err)
	}
	if snap.Source != "manual" || snap.RemainingPrincipal != "9350.00" {
		t.Fatalf("snap après recalage manuel = %+v, want source=manual remaining=9350.00", snap)
	}

	// Le job automatique retourne (rejeu mensuel, ou double déclenchement) :
	// NE DOIT PAS écraser le recalage manuel.
	snap, err = s.UpsertLiabilitySnapshot(ctx, l.ID, date, "9400.00", "computed")
	if err != nil {
		t.Fatalf("upsert computed après manual: %v", err)
	}
	if snap.Source != "manual" || snap.RemainingPrincipal != "9350.00" {
		t.Fatalf("snap après tentative d'écrasement automatique = %+v, want conservé source=manual remaining=9350.00", snap)
	}

	list, err := s.ListLiabilitySnapshots(ctx, l.ID)
	if err != nil {
		t.Fatalf("ListLiabilitySnapshots: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("len(list) = %d, want 1 (jamais de doublon pour la même date)", len(list))
	}
}

// TestIntegration_FireScenarios_IsDefaultUniqueAcrossCreateAndUpdate prouve
// l'unicité is_default CÔTÉ BASE (index partiel uq_fire_scenarios_default,
// migration 001) — CreateFireScenario/UpdateFireScenario doivent réussir
// sans jamais heurter une violation de contrainte, quel que soit l'ordre des
// opérations.
func TestIntegration_FireScenarios_IsDefaultUniqueAcrossCreateAndUpdate(t *testing.T) {
	s := newIntegrationStore(t)
	truncatePatrimonyTables(t, s)
	ctx := context.Background()

	base := models.FireScenario{AnnualExpenses: "30000.00", WithdrawalRate: "0.04", ExpectedReturn: "0.05", Inflation: "0.02"}

	a := base
	a.Name, a.IsDefault = "A", true
	scA, err := s.CreateFireScenario(ctx, a)
	if err != nil {
		t.Fatalf("création A: %v", err)
	}
	if !scA.IsDefault {
		t.Fatal("A devrait être par défaut")
	}

	b := base
	b.Name, b.IsDefault = "B", true
	scB, err := s.CreateFireScenario(ctx, b)
	if err != nil {
		t.Fatalf("création B (deuxième défaut) — l'index unique ne doit JAMAIS faire échouer un appel applicatif légitime: %v", err)
	}

	refreshedA, err := s.GetFireScenario(ctx, scA.ID)
	if err != nil {
		t.Fatalf("relecture A: %v", err)
	}
	if refreshedA.IsDefault {
		t.Error("A devrait avoir perdu son statut par défaut au profit de B")
	}
	if !scB.IsDefault {
		t.Error("B devrait être par défaut")
	}

	// UpdateFireScenario(A, is_default=true) doit reprendre le défaut à B.
	if err := s.UpdateFireScenario(ctx, scA.ID, models.FireScenario{
		Name: "A", IsDefault: true, AnnualExpenses: "30000.00", WithdrawalRate: "0.04", ExpectedReturn: "0.05", Inflation: "0.02",
	}); err != nil {
		t.Fatalf("mise à jour A vers défaut: %v", err)
	}
	def, err := s.GetDefaultFireScenario(ctx)
	if err != nil {
		t.Fatalf("GetDefaultFireScenario: %v", err)
	}
	if def.ID != scA.ID {
		t.Errorf("scénario par défaut = %s, want %s (A)", def.Name, "A")
	}

	var count int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM fire_scenarios WHERE is_default`).Scan(&count); err != nil {
		t.Fatalf("comptage défauts: %v", err)
	}
	if count != 1 {
		t.Fatalf("count is_default = %d, want 1 (contrainte base respectée)", count)
	}
}
