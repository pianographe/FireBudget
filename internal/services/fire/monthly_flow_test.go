package fire

import (
	"math"
	"testing"
)

func TestMonthlyNetFlow_ExcludesInternalAndTransfers(t *testing.T) {
	txns := []SavingsTxn{
		{Month: "2026-01", CategoryKind: "income", Amount: "3000.00"},
		{Month: "2026-01", CategoryKind: "expense", Amount: "-2000.00"},
		{Month: "2026-01", CategoryKind: "internal", Amount: "-500.00"},
	}
	points := MonthlyNetFlow(txns)
	if len(points) != 1 {
		t.Fatalf("len(points) = %d, want 1", len(points))
	}
	if math.Abs(points[0].Net-1000.0) > 1e-9 {
		t.Errorf("Net = %v, want 1000.00 (le virement interne doit être exclu)", points[0].Net)
	}
}

func TestAverageLast12_UsesOnlyLast12(t *testing.T) {
	// 13 mois : le 1er mois (valeur très différente) doit être IGNORÉ par la
	// moyenne des 12 DERNIERS.
	points := make([]MonthlyFlowPoint, 13)
	points[0] = MonthlyFlowPoint{Month: "2025-01", Net: 100000} // hors fenêtre
	for i := 1; i < 13; i++ {
		points[i] = MonthlyFlowPoint{Month: "x", Net: 1000}
	}
	got := AverageLast12(points)
	if math.Abs(got-1000) > 1e-9 {
		t.Errorf("AverageLast12 = %v, want 1000 (le mois hors fenêtre ne doit pas peser)", got)
	}
}

func TestAverageLast12_Empty_Zero(t *testing.T) {
	if got := AverageLast12(nil); got != 0 {
		t.Errorf("AverageLast12(nil) = %v, want 0", got)
	}
}
