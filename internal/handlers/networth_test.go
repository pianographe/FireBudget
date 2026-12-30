package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/services/networth"
)

func TestNetWorthCurrentHandler_Success(t *testing.T) {
	computer := &fakeNetWorthComputer{result: &networth.Result{
		Consolidated: networth.EntityBreakdown{AssetsTotal: "10000.00", LiabilitiesTotal: "0.00", Net: "10000.00"},
	}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/net-worth/current", nil)
	rec := httptest.NewRecorder()

	NetWorthCurrentHandler(computer, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[networth.Result](t, rec.Body.Bytes())
	if got.Consolidated.Net != "10000.00" {
		t.Errorf("Net = %s, want 10000.00", got.Consolidated.Net)
	}
}

// TestNetWorthCurrentHandler_Degraded503 — nommage aligné sur le reste du
// handlers package (ex. TestUnpairTransactionHandler_Degraded503) : le code
// SERVICE_DEGRADED est en réalité mappé sur 500 (apperror.KindInternal, pas
// un KindServiceUnavailable dédié — cf. apperror.Kind), pas litéralement 503.
func TestNetWorthCurrentHandler_Degraded503(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/net-worth/current", nil)
	rec := httptest.NewRecorder()
	NetWorthCurrentHandler(nil, testLogger())(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (SERVICE_DEGRADED)", rec.Code)
	}
}

func TestNetWorthSeriesHandler_InvalidEntity_400(t *testing.T) {
	repo := newFakePatrimonyRepo()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/net-worth?entity=n_importe_quoi", nil)
	rec := httptest.NewRecorder()
	NetWorthSeriesHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestNetWorthSeriesHandler_ConsolidatedDefault(t *testing.T) {
	repo := newFakePatrimonyRepo()
	repo.netWorthSnapshots = []models.NetWorthSnapshot{
		{ID: uuid.New(), AssetsTotal: "1000.00", LiabilitiesTotal: "0.00", Net: "1000.00"},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/net-worth", nil)
	rec := httptest.NewRecorder()
	NetWorthSeriesHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[[]models.NetWorthSnapshot](t, rec.Body.Bytes())
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
}

// TestFireProjectionHandler_UsesDefaultScenario_ComputesGauge vérifie le
// câblage bout en bout du handler (scénario par défaut, capital liquide via
// networth, épargne moyenne 12 mois) — la justesse numérique de Project()
// elle-même est déjà couverte par les golden tests de
// internal/services/fire/projection_test.go.
func TestFireProjectionHandler_UsesDefaultScenario_ComputesGauge(t *testing.T) {
	repo := newFakePatrimonyRepo()
	_, err := repo.CreateFireScenario(context.Background(), models.FireScenario{
		Name: "Défaut", IsDefault: true, AnnualExpenses: "30000", WithdrawalRate: "0.04",
		ExpectedReturn: "0.05", Inflation: "0.02", MonthlySavingsOverride: strPtr("2000.00"),
	})
	if err != nil {
		t.Fatalf("setup scénario: %v", err)
	}
	persoID, _ := repo.GetEntityBySlug(context.Background(), "perso")
	computer := &fakeNetWorthComputer{result: &networth.Result{
		ByEntity: map[uuid.UUID]networth.EntityBreakdown{
			persoID: {Accounts: []networth.AccountDetail{{BalanceEUR: "100000.00"}}},
		},
	}}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/fire/projection", nil)
	rec := httptest.NewRecorder()
	FireProjectionHandler(repo, computer, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[projectionResponse](t, rec.Body.Bytes())
	if got.FireNumber != "750000.00" {
		t.Errorf("FireNumber = %s, want 750000.00", got.FireNumber)
	}
	if got.CurrentCapital != "100000.00" {
		t.Errorf("CurrentCapital = %s, want 100000.00", got.CurrentCapital)
	}
	// progression = 100000/750000 ≈ 0.1333
	if got.Progression < 0.13 || got.Progression > 0.134 {
		t.Errorf("Progression = %v, want ≈0.1333", got.Progression)
	}
}

func strPtr(s string) *string { return &s }
