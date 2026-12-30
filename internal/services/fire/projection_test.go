package fire

import (
	"math"
	"strconv"
	"testing"
)

// --- SavingsRate -------------------------------------------------------------

func TestSavingsRate_ExcludesInternalAndTransfers(t *testing.T) {
	txns := []SavingsTxn{
		{Month: "2026-01", CategoryKind: "income", Amount: "3000.00"},
		{Month: "2026-01", CategoryKind: "expense", Amount: "-2000.00"},
		{Month: "2026-01", CategoryKind: "tax", Amount: "-100.00"},
		// EXCLUS : kind=internal (virement interne détecté, jamais un revenu/dépense réel).
		{Month: "2026-01", CategoryKind: "internal", Amount: "-500.00"},
		// EXCLU : virement apparié même si kind="income" par erreur de saisie —
		// IsTransfer prime toujours sur CategoryKind (spec V3 : "ET les
		// transferts appariés", pas un OU exclusif avec kind=internal).
		{Month: "2026-01", CategoryKind: "income", IsTransfer: true, Amount: "1000.00"},
	}
	points := SavingsRate(txns)
	if len(points) != 1 {
		t.Fatalf("len(points) = %d, want 1", len(points))
	}
	p := points[0]
	if p.Rate == nil {
		t.Fatal("Rate = nil, want une valeur (revenu non nul)")
	}
	// (3000 − 2000 − 100) / 3000 = 900/3000 = 0.30 — les lignes internal/virement
	// exclues ne doivent PAS entrer dans ce calcul (sinon le revenu inclurait
	// à tort les 1000€ de virement, et le calcul ne serait plus 0.30).
	want := 900.0 / 3000.0
	if math.Abs(*p.Rate-want) > 1e-9 {
		t.Errorf("Rate = %v, want %v", *p.Rate, want)
	}
}

func TestSavingsRate_ZeroIncome_RateNil(t *testing.T) {
	txns := []SavingsTxn{
		{Month: "2026-02", CategoryKind: "expense", Amount: "-500.00"},
	}
	points := SavingsRate(txns)
	if len(points) != 1 {
		t.Fatalf("len(points) = %d, want 1", len(points))
	}
	if points[0].Rate != nil {
		t.Errorf("Rate = %v, want nil (revenu nul, ratio non défini)", *points[0].Rate)
	}
}

func TestSavingsRate_RollingAverage12_IncludesExpensesWithoutIncome(t *testing.T) {
	txns := []SavingsTxn{
		{Month: "2026-01", CategoryKind: "income", Amount: "1000.00"},
		{Month: "2026-01", CategoryKind: "expense", Amount: "-500.00"},
		{Month: "2026-02", CategoryKind: "expense", Amount: "-200.00"}, // pas de revenu ce mois-ci
		{Month: "2026-03", CategoryKind: "income", Amount: "1000.00"},
		{Month: "2026-03", CategoryKind: "expense", Amount: "-500.00"},
	}
	points := SavingsRate(txns)
	if len(points) != 3 {
		t.Fatalf("len(points) = %d, want 3", len(points))
	}
	if points[1].Rate != nil {
		t.Errorf("mois 2 Rate = %v, want nil", *points[1].Rate)
	}
	if points[2].Avg12 == nil || math.Abs(*points[2].Avg12-0.4) > 1e-9 {
		t.Errorf("mois 3 Avg12 = %v, want 0.4", points[2].Avg12)
	}
}

// --- M4 (correctif review V3) : remboursements = réduction de dépense ---------

// TestSavingsRate_Reimbursement_ReducesExpense_NeverIncome — cas la conjointe de la
// review : 100€ de dépense + 50€ de remboursement le même mois -> 50€ de
// dépense NETTE, revenu INCHANGÉ (jamais compté comme un gain de 50€).
func TestSavingsRate_Reimbursement_ReducesExpense_NeverIncome(t *testing.T) {
	txns := []SavingsTxn{
		{Month: "2026-04", CategoryKind: "income", Amount: "3000.00"},
		{Month: "2026-04", CategoryKind: "expense", Amount: "-100.00"},
		{Month: "2026-04", CategoryKind: "reimbursement", Amount: "50.00"},
	}
	points := SavingsRate(txns)
	if len(points) != 1 {
		t.Fatalf("len(points) = %d, want 1", len(points))
	}
	p := points[0]
	if p.ReimbursementClamped {
		t.Error("ReimbursementClamped = true, want false (remboursement < dépense)")
	}
	if p.Rate == nil {
		t.Fatal("Rate = nil, want une valeur")
	}
	// dépense nette = -100+50 = -50 (50€ de dépense réelle) ; revenu = 3000
	// inchangé (le remboursement n'y contribue jamais) :
	// rate = (3000 - 50) / 3000.
	want := (3000.0 - 50.0) / 3000.0
	if math.Abs(*p.Rate-want) > 1e-9 {
		t.Errorf("Rate = %v, want %v (dépense nette 50€, revenu inchangé à 3000€)", *p.Rate, want)
	}

	flow := MonthlyNetFlow(txns)
	if len(flow) != 1 {
		t.Fatalf("len(flow) = %d, want 1", len(flow))
	}
	// Net = income + netExpense + tax = 3000 + (-50) + 0 = 2950.
	if math.Abs(flow[0].Net-2950.0) > 1e-9 {
		t.Errorf("MonthlyNetFlow.Net = %v, want 2950 (revenu 3000 - dépense nette 50)", flow[0].Net)
	}
}

// TestSavingsRate_OverReimbursement_ClampedToZero_NeverBecomesIncome —
// remboursement (150€) SUPÉRIEUR à la dépense (100€) le même mois : la
// dépense nette ne doit JAMAIS devenir positive (ce qui la ferait compter
// comme un gain artificiel) — plafonnée à 0, ReimbursementClamped=true.
func TestSavingsRate_OverReimbursement_ClampedToZero_NeverBecomesIncome(t *testing.T) {
	txns := []SavingsTxn{
		{Month: "2026-05", CategoryKind: "income", Amount: "3000.00"},
		{Month: "2026-05", CategoryKind: "expense", Amount: "-100.00"},
		{Month: "2026-05", CategoryKind: "reimbursement", Amount: "150.00"},
	}
	points := SavingsRate(txns)
	if len(points) != 1 {
		t.Fatalf("len(points) = %d, want 1", len(points))
	}
	if !points[0].ReimbursementClamped {
		t.Error("ReimbursementClamped = false, want true (remboursement > dépense)")
	}
	// dépense nette plafonnée à 0 (PAS +50) : rate = (3000 + 0) / 3000 = 1.0,
	// jamais > 1 (ce que donnerait un "gain" de 50€ compté à tort).
	want := 1.0
	if points[0].Rate == nil || math.Abs(*points[0].Rate-want) > 1e-9 {
		t.Errorf("Rate = %v, want %v (dépense nette plafonnée à 0, jamais négative en valeur absolue)", points[0].Rate, want)
	}

	flow := MonthlyNetFlow(txns)
	if len(flow) != 1 || !flow[0].ReimbursementClamped {
		t.Fatalf("flow = %+v, want ReimbursementClamped=true", flow)
	}
	if math.Abs(flow[0].Net-3000.0) > 1e-9 {
		t.Errorf("MonthlyNetFlow.Net = %v, want 3000 (dépense nette plafonnée à 0, jamais de gain artificiel)", flow[0].Net)
	}
}

// --- FireNumber / Progression -------------------------------------------------

func TestFireNumber(t *testing.T) {
	got, err := FireNumber("30000", "0.04")
	if err != nil {
		t.Fatalf("FireNumber: %v", err)
	}
	if got != 750000 {
		t.Errorf("got = %v, want 750000", got)
	}
}

func TestProgression(t *testing.T) {
	got, err := Progression(375000, 750000)
	if err != nil {
		t.Fatalf("Progression: %v", err)
	}
	if got != 0.5 {
		t.Errorf("got = %v, want 0.5", got)
	}
}

// --- Project ------------------------------------------------------------------

// TestProject_GoldenCase — scénario de l'énoncé V3 : capital initial 100 000€,
// épargne 2 000€/mois, rendement attendu 5%/an, inflation 2%/an, taux de
// retrait 4%, dépenses annuelles 30 000€.
//
// Calcul INDÉPENDANT (script Python, hors de ce dépôt, formule reprise
// EXACTEMENT de Project — itération mensuelle capital = capital×(1+r_réel)^(1/12)
// + épargne, r_réel = (1+rendement)/(1+inflation)−1) :
//
//	fire_number = 30000 / 0.04 = 750000
//	r_réel = 1.05/1.02 − 1 ≈ 0.0294117647
//	facteur mensuel = (1+r_réel)^(1/12) ≈ 1.0024185481
//	capital après 219 mois ≈ 746 331,46€ (< 750 000)
//	capital après 220 mois ≈ 750 136,50€ (>= 750 000 : mois d'atteinte)
//
// 220 mois = 18 ans et 4 mois après le 1er janvier 2026 → 1er mai 2044.
// Marge confortable (750 136 contre le seuil 750 000, et 746 331 le mois
// précédent) : aucun risque qu'un écart de dernière décimale entre
// l'implémentation Python de référence et math.Pow en Go déplace le mois
// d'atteinte.
func TestProject_GoldenCase(t *testing.T) {
	start := mustDate(t, "2026-01-01")
	result, err := Project(100000, 2000, 0.05, 0.02, 0.04, 30000, start)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}

	if result.FireNumber != "750000.00" {
		t.Errorf("FireNumber = %s, want 750000.00", result.FireNumber)
	}

	if result.ReachedDate == nil {
		t.Fatal("ReachedDate = nil, want 2044-05-01")
	}
	if *result.ReachedDate != "2044-05-01" {
		t.Errorf("ReachedDate = %s, want 2044-05-01 (220 mois après le départ, cf. calcul indépendant en commentaire)", *result.ReachedDate)
	}

	if len(result.Years) != 31 { // année 0 (départ) + 30 années
		t.Fatalf("len(Years) = %d, want 31", len(result.Years))
	}
	if result.Years[0].Capital != "100000.00" {
		t.Errorf("Years[0].Capital = %s, want 100000.00", result.Years[0].Capital)
	}

	// Tolérance 0.01€ sur les instantanés annuels intermédiaires (arithmétique
	// flottante — la valeur exacte peut différer de moins d'un centime entre
	// implémentations, cf. commentaire ci-dessus ; la DATE d'atteinte, elle,
	// est vérifiée au centime près via une marge large).
	wantYearly := map[int]float64{1: 127263.01, 2: 155327.88, 5: 244572.92}
	for _, y := range result.Years {
		if want, ok := wantYearly[y.Year]; ok {
			got, err := strconv.ParseFloat(y.Capital, 64)
			if err != nil {
				t.Fatalf("capital illisible année %d: %v", y.Year, err)
			}
			if math.Abs(got-want) > 0.01 {
				t.Errorf("année %d : capital = %s, want ≈ %.2f (calcul indépendant)", y.Year, y.Capital, want)
			}
		}
	}
}

// TestProject_AlreadyReached_ImmediateDate — capital initial déjà au-dessus
// du nombre FIRE : la date d'atteinte est le jour même du départ (Year 0),
// jamais nil ni une recherche qui commence seulement au mois 1.
func TestProject_AlreadyReached_ImmediateDate(t *testing.T) {
	start := mustDate(t, "2026-01-01")
	result, err := Project(800000, 0, 0.05, 0.02, 0.04, 30000, start)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if result.ReachedDate == nil || *result.ReachedDate != "2026-01-01" {
		t.Errorf("ReachedDate = %v, want 2026-01-01", result.ReachedDate)
	}
}

// TestProject_NeverReached_NilDate — épargne nulle, capital initial très
// inférieur au nombre FIRE et rendement réel négatif (inflation > rendement) :
// le capital ne peut jamais atteindre 750 000€ en 30 ans -> ReachedDate nil,
// jamais une date fantaisiste au-delà de l'horizon simulé.
func TestProject_NeverReached_NilDate(t *testing.T) {
	start := mustDate(t, "2026-01-01")
	result, err := Project(1000, 0, 0.01, 0.03, 0.04, 30000, start)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if result.ReachedDate != nil {
		t.Errorf("ReachedDate = %v, want nil (jamais atteint sous 30 ans)", *result.ReachedDate)
	}
}

func TestProject_InvalidWithdrawalRate_Error(t *testing.T) {
	_, err := Project(100000, 2000, 0.05, 0.02, 0, 30000, mustDate(t, "2026-01-01"))
	if err == nil {
		t.Fatal("err = nil, want une erreur (taux de retrait nul)")
	}
}

func TestSavingsRateWeighted(t *testing.T) {
	p := SavingsRate([]SavingsTxn{
		{Month: "2026-08", CategoryKind: "income", Amount: "117"},
		{Month: "2026-08", CategoryKind: "expense", Amount: "-4000"},
		{Month: "2026-09", CategoryKind: "income", Amount: "14000"},
		{Month: "2026-09", CategoryKind: "expense", Amount: "-4000"},
	})
	if p[0].Rate != nil || p[0].Avg12 == nil || p[1].Avg12 == nil || math.Abs(*p[1].Avg12-6117.0/14117) > 1e-9 {
		t.Fatal(p)
	}
}
