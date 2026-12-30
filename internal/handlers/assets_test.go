package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

func TestCreateAssetHandler_Success(t *testing.T) {
	repo := newFakePatrimonyRepo()
	entityID, _ := repo.GetEntityBySlug(context.Background(), "perso")
	body := `{"entity_id":"` + entityID.String() + `","name":"Assurance-vie","kind":"life_insurance","currency":"EUR","is_liquid":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/assets", strings.NewReader(body))
	rec := httptest.NewRecorder()

	CreateAssetHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.Asset](t, rec.Body.Bytes())
	if got.Name != "Assurance-vie" || got.Kind != "life_insurance" || !got.IsLiquid {
		t.Errorf("got = %+v", got)
	}
}

func TestCreateAssetHandler_InvalidKind_400(t *testing.T) {
	repo := newFakePatrimonyRepo()
	entityID, _ := repo.GetEntityBySlug(context.Background(), "perso")
	body := `{"entity_id":"` + entityID.String() + `","name":"Bidule","kind":"n_importe_quoi","currency":"EUR"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/assets", strings.NewReader(body))
	rec := httptest.NewRecorder()

	CreateAssetHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (kind invalide)", rec.Code)
	}
}

func TestDeleteAssetHandler_NotFound_404(t *testing.T) {
	repo := newFakePatrimonyRepo()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/assets/"+uuid.New().String(), nil)
	req.SetPathValue("id", uuid.New().String())
	rec := httptest.NewRecorder()

	DeleteAssetHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestCreateAssetValuationHandler_UpsertOnSameDate(t *testing.T) {
	repo := newFakePatrimonyRepo()
	entityID, _ := repo.GetEntityBySlug(context.Background(), "perso")
	asset, _ := repo.CreateAsset(context.Background(), entityID, "PEA", "pea", "EUR", true, "")

	body := `{"date":"2026-08-01","value":"10000.00"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/assets/"+asset.ID.String()+"/valuations", strings.NewReader(body))
	req.SetPathValue("id", asset.ID.String())
	rec := httptest.NewRecorder()
	CreateAssetValuationHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.AssetValuation](t, rec.Body.Bytes())
	if got.Value != "10000.00" {
		t.Errorf("Value = %s, want 10000.00", got.Value)
	}
}
