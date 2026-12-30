package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pianographe/firebudget/internal/services/fire"
)

func TestLiabilityScheduleHandler_Success(t *testing.T) {
	repo := newFakePatrimonyRepo()
	entityID, _ := repo.GetEntityBySlug(context.Background(), "perso")
	l, _ := repo.CreateLiability(context.Background(), liabilityFixture(entityID))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/liabilities/"+l.ID.String()+"/schedule", nil)
	req.SetPathValue("id", l.ID.String())
	rec := httptest.NewRecorder()

	LiabilityScheduleHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	rows := decodeData[[]fire.ScheduleRow](t, rec.Body.Bytes())
	if len(rows) == 0 {
		t.Fatal("échéancier vide")
	}
	if rows[0].InterestPaid != "100.00" || rows[0].PrincipalPaid != "200.00" {
		t.Errorf("mois 1 = %+v, want interest=100.00 principal=200.00 (mêmes valeurs que le golden test loan_test.go)", rows[0])
	}
}

// TestLiabilityScheduleHandler_PaymentTooLow_400 — une mensualité
// insuffisante (ErrPaymentTooLow, cf. internal/services/fire/loan.go) doit
// renvoyer un 400 explicite, JAMAIS un 500 générique.
func TestLiabilityScheduleHandler_PaymentTooLow_400(t *testing.T) {
	repo := newFakePatrimonyRepo()
	entityID, _ := repo.GetEntityBySlug(context.Background(), "perso")
	badLiability := liabilityFixture(entityID)
	badLiability.MonthlyPayment = "50.00" // < intérêt du 1er mois (100.00)
	l, _ := repo.CreateLiability(context.Background(), badLiability)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/liabilities/"+l.ID.String()+"/schedule", nil)
	req.SetPathValue("id", l.ID.String())
	rec := httptest.NewRecorder()

	LiabilityScheduleHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (ErrPaymentTooLow, body=%s)", rec.Code, rec.Body.String())
	}
}

func TestCreateLiabilitySnapshotHandler_Manual(t *testing.T) {
	repo := newFakePatrimonyRepo()
	entityID, _ := repo.GetEntityBySlug(context.Background(), "perso")
	l, _ := repo.CreateLiability(context.Background(), liabilityFixture(entityID))

	body := `{"date":"2026-08-01","remaining_principal":"9500.00"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/liabilities/"+l.ID.String()+"/snapshots", strings.NewReader(body))
	req.SetPathValue("id", l.ID.String())
	rec := httptest.NewRecorder()

	CreateLiabilitySnapshotHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	snaps := repo.snapshots[l.ID]
	if len(snaps) != 1 || snaps[0].Source != "manual" || snaps[0].RemainingPrincipal != "9500.00" {
		t.Errorf("snapshots = %+v, want 1 ligne source=manual remaining=9500.00", snaps)
	}
}
