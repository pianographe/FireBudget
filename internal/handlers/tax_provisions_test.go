package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pianographe/firebudget/internal/models"
)

func TestCreateTaxProvisionHandler_AlwaysComputedFalse(t *testing.T) {
	repo := newFakePatrimonyRepo()
	sasuID, _ := repo.GetEntityBySlug(context.Background(), "sasu")

	body := `{"entity_id":"` + sasuID.String() + `","kind":"vat","period_start":"2026-01-01","period_end":"2026-03-31","amount":"1200.00","due_date":"2026-04-30"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tax-provisions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	CreateTaxProvisionHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.TaxProvision](t, rec.Body.Bytes())
	if got.Computed {
		t.Error("Computed = true, want false (override manuel)")
	}
	if got.Amount != "1200.00" || got.Kind != "vat" {
		t.Errorf("got = %+v", got)
	}
}

func TestCreateTaxProvisionHandler_InvalidKind_400(t *testing.T) {
	repo := newFakePatrimonyRepo()
	sasuID, _ := repo.GetEntityBySlug(context.Background(), "sasu")
	body := `{"entity_id":"` + sasuID.String() + `","kind":"n_importe_quoi","period_start":"2026-01-01","period_end":"2026-03-31","amount":"100","due_date":"2026-04-30"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tax-provisions", strings.NewReader(body))
	rec := httptest.NewRecorder()
	CreateTaxProvisionHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestUpdateTaxProvisionHandler_ResetsComputedFalse(t *testing.T) {
	repo := newFakePatrimonyRepo()
	sasuID, _ := repo.GetEntityBySlug(context.Background(), "sasu")
	created, _ := repo.CreateTaxProvision(context.Background(), models.TaxProvision{
		EntityID: sasuID, Kind: "vat", Amount: "1000.00", Status: "open",
	})
	repo.mu.Lock()
	p := repo.taxProvisions[created.ID]
	p.Computed = true // simule une ligne posée par le job estimé
	repo.taxProvisions[created.ID] = p
	repo.mu.Unlock()

	body := `{"kind":"vat","period_start":"2026-01-01","period_end":"2026-03-31","amount":"1500.00","due_date":"2026-04-30","status":"open"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/tax-provisions/"+created.ID.String(), strings.NewReader(body))
	req.SetPathValue("id", created.ID.String())
	rec := httptest.NewRecorder()
	UpdateTaxProvisionHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.TaxProvision](t, rec.Body.Bytes())
	if got.Computed {
		t.Error("Computed = true après édition manuelle, want false (l'override doit bloquer le job estimé suivant)")
	}
}
