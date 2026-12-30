package tax

import (
	"math"
	"testing"
)

// TestEstimateVAT_45000TTC_Gives7500NotOldWrong9000 — correctif review V3
// (G2), golden test chiffré exact de la demande : un CA encaissé de 45 000€
// TTC donne 7 500€ de TVA (45000 × 20/120), PAS 9 000€ (45000 × 0,20, l'ancien
// calcul erroné qui confondait TVA et 20% du TTC).
func TestEstimateVAT_45000TTC_Gives7500NotOldWrong9000(t *testing.T) {
	got := EstimateVAT(45000, 0.2)
	want := 7500.0
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("EstimateVAT(45000) = %v, want %v (20/120 du TTC)", got, want)
	}
	wrongOldValue := 9000.0
	if math.Abs(got-wrongOldValue) < 1e-9 {
		t.Fatal("EstimateVAT a régressé vers l'ancien calcul erroné (20% direct du TTC)")
	}
}

func TestEstimateVAT(t *testing.T) {
	if got := EstimateVAT(0, 0.2); got != 0 {
		t.Errorf("EstimateVAT(0) = %v, want 0", got)
	}
	if got := EstimateVAT(-500, 0.2); got != 0 {
		t.Errorf("EstimateVAT(-500) = %v, want 0 (jamais négatif)", got)
	}
}

// TestEstimateISBase_TTCConvertedToHT_RemunerationStaysNet — correctif review
// V3 (G2) : CA et frais sont ramenés en HT (/1,2) AVANT combinaison, la
// rémunération (nette, sans TVA) est soustraite APRÈS, telle quelle. CA
// 45 000€ TTC, frais -1 200€ TTC, rémunération -10 000€ (nette) :
// résultat = (45000 − 1200)/1.2 − 10000 = 43800/1.2 − 10000 = 36500 − 10000 = 26500.
func TestEstimateISBase_TTCConvertedToHT_RemunerationStaysNet(t *testing.T) {
	got := EstimateISBase(45000, -1200, -10000)
	want := 26500.0
	if math.Abs(got-want) > 1e-6 {
		t.Errorf("EstimateISBase(45000, -1200, -10000) = %v, want %v", got, want)
	}
}

// TestEstimateIS_AtThreshold_ExactBoundary — 42 500€ de résultat pile au
// seuil : entièrement au taux réduit, 42500×0.15 = 6375,00€.
func TestEstimateIS_AtThreshold_ExactBoundary(t *testing.T) {
	got := EstimateIS(42500)
	want := 6375.0
	if got != want {
		t.Errorf("EstimateIS(42500) = %v, want %v", got, want)
	}
}

// TestEstimateIS_AboveThreshold_TwoBrackets — 50 000€ de résultat : 15% sur
// les 42 500 premiers (6375,00€) + 25% sur les 7 500 restants (1875,00€) =
// 8250,00€ — PAS 25%×50000=12500€ (piège d'un barème à taux marginal unique
// appliqué à tort sur tout le résultat).
func TestEstimateIS_AboveThreshold_TwoBrackets(t *testing.T) {
	got := EstimateIS(50000)
	want := 6375.0 + 1875.0
	if got != want {
		t.Errorf("EstimateIS(50000) = %v, want %v", got, want)
	}
}

func TestEstimateIS_BelowThreshold_ReducedRateOnly(t *testing.T) {
	got := EstimateIS(20000)
	want := 3000.0
	if got != want {
		t.Errorf("EstimateIS(20000) = %v, want %v", got, want)
	}
}

func TestEstimateIS_Deficit_Zero(t *testing.T) {
	if got := EstimateIS(-1000); got != 0 {
		t.Errorf("EstimateIS(-1000) = %v, want 0 (déficit, jamais un impôt négatif)", got)
	}
	if got := EstimateIS(0); got != 0 {
		t.Errorf("EstimateIS(0) = %v, want 0", got)
	}
}

func TestHTFromTTC(t *testing.T) {
	for ttc, want := range map[float64]float64{96000: 80000, 108000: 90000} {
		if got := HTFromTTC(ttc, .2); math.Abs(got-want) > .005 {
			t.Errorf("%v TTC donne %v HT", ttc, got)
		}
	}
}
func TestVATPaymentPeriod(t *testing.T) {
	for desc, want := range map[string]string{
		"100000000000000000001 TVA1-032026-3310CA3": "2026-02-01",
		"100000000000000000002 TVA-122025-3514":     "2025-11-01",
		"TVA-012026":                                "2025-12-01",
		"100000003ab4cdefghijklmnopqrstuv12 TLR SEPA DGFIP IMPOT-PAS-DSN-16022026-012026-": "",
		"1P000000000001P000000000002 1000000000000000000003 ECH00004":                      "",
		"TVA-132026": "", "TVA-0120267": "",
	} {
		got, ok := VATPaymentPeriod(desc)
		if ok != (want != "") || ok && got.Format("2006-01-02") != want {
			t.Errorf("%s donne %v %v", desc, got, ok)
		}
	}
}
