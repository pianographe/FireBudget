package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/services/fire"
	"github.com/pianographe/firebudget/internal/services/networth"
)

// TestCreateFireScenarioHandler_SecondDefault_UnsetsFirst — poser un second
// scénario par défaut doit désactiver le précédent (cohérent avec
// uq_fire_scenarios_default, migration 001 : au plus un défaut).
func TestCreateFireScenarioHandler_SecondDefault_UnsetsFirst(t *testing.T) {
	repo := newFakePatrimonyRepo()
	first, err := repo.CreateFireScenario(context.Background(), models.FireScenario{
		Name: "Scénario A", IsDefault: true, AnnualExpenses: "30000", WithdrawalRate: "0.04",
		ExpectedReturn: "0.05", Inflation: "0.02",
	})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	body := `{"name":"Scénario B","is_default":true,"annual_expenses":"30000","withdrawal_rate":"0.04","expected_return":"0.05","inflation":"0.02"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/fire/scenarios", strings.NewReader(body))
	rec := httptest.NewRecorder()
	CreateFireScenarioHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	updatedFirst, err := repo.GetFireScenario(context.Background(), first.ID)
	if err != nil {
		t.Fatalf("relecture premier scénario: %v", err)
	}
	if updatedFirst.IsDefault {
		t.Error("le premier scénario devrait avoir perdu son statut par défaut")
	}

	def, err := repo.GetDefaultFireScenario(context.Background())
	if err != nil {
		t.Fatalf("GetDefaultFireScenario: %v", err)
	}
	if def.Name != "Scénario B" {
		t.Errorf("scénario par défaut = %s, want Scénario B", def.Name)
	}
}

func TestFireSavingsRateHandler_Success(t *testing.T) {
	repo := newFakePatrimonyRepo()
	repo.savingsTxns = []fire.SavingsTxn{
		{Month: "2026-07", CategoryKind: "income", Amount: "3000.00"},
		{Month: "2026-07", CategoryKind: "expense", Amount: "-2000.00"},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/fire/savings-rate?months=6", nil)
	rec := httptest.NewRecorder()
	FireSavingsRateHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
}

// TestFireSavingsRateHandler_ExposesExcludedCount — G1 (correctif review V3) :
// le compteur de transactions non-EUR exclues (posé par le repository, ici
// simulé) doit apparaître dans la réponse, jamais silencieusement absent.
func TestFireSavingsRateHandler_ExposesExcludedCount(t *testing.T) {
	repo := newFakePatrimonyRepo()
	repo.savingsTxns = []fire.SavingsTxn{
		{Month: "2026-07", CategoryKind: "income", Amount: "3000.00"},
	}
	repo.savingsExcluded = 3

	req := httptest.NewRequest(http.MethodGet, "/api/v1/fire/savings-rate?months=6", nil)
	rec := httptest.NewRecorder()
	FireSavingsRateHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[savingsRateResponse](t, rec.Body.Bytes())
	if got.ExcludedCount != 3 {
		t.Errorf("ExcludedCount = %d, want 3", got.ExcludedCount)
	}
}

// TestFireProjectionHandler_ExposesSavingsExcludedCount — même exigence côté
// projection (résolution de l'épargne mensuelle moyenne observée).
func TestFireProjectionHandler_ExposesSavingsExcludedCount(t *testing.T) {
	repo := newFakePatrimonyRepo()
	_, err := repo.CreateFireScenario(context.Background(), models.FireScenario{
		Name: "Défaut", IsDefault: true, AnnualExpenses: "30000", WithdrawalRate: "0.04",
		ExpectedReturn: "0.05", Inflation: "0.02", // pas d'override -> repo.ListSavingsTransactions consultée
	})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	repo.savingsTxns = []fire.SavingsTxn{{Month: "2026-07", CategoryKind: "income", Amount: "1000.00"}}
	repo.savingsExcluded = 2
	computer := &fakeNetWorthComputer{result: &networth.Result{ByEntity: map[uuid.UUID]networth.EntityBreakdown{}}}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/fire/projection", nil)
	rec := httptest.NewRecorder()
	FireProjectionHandler(repo, computer, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[projectionResponse](t, rec.Body.Bytes())
	if got.SavingsExcludedCount != 2 {
		t.Errorf("SavingsExcludedCount = %d, want 2", got.SavingsExcludedCount)
	}
}

// TestStartOfMonth_TruncatesToFirstDay — F2 (correctif review V3) : la
// fenêtre du taux d'épargne ne doit jamais démarrer en milieu de mois.
func TestStartOfMonth_TruncatesToFirstDay(t *testing.T) {
	mid, err := time.Parse("2006-01-02", "2026-08-15")
	if err != nil {
		t.Fatalf("date invalide: %v", err)
	}
	got := startOfMonth(mid)
	want, err := time.Parse("2006-01-02", "2026-08-01")
	if err != nil {
		t.Fatalf("date invalide: %v", err)
	}
	if !got.Equal(want) {
		t.Errorf("startOfMonth(%v) = %v, want %v", mid, got, want)
	}
}
