// accounts_v2_test.go teste UpdateAccountHandler (LOT B, 2026-08-06,
// renommage convivial de compte) et le filtre entity de ListTransactionsHandler.
package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

func TestUpdateAccountHandler_Success(t *testing.T) {
	repo := newFakeV2Repo()
	accID := uuid.New()
	repo.accounts[accID] = &models.Account{ID: accID, Name: "Ancien nom", Kind: "checking"}

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/accounts/"+accID.String(), strings.NewReader(`{"name":"Livret A"}`))
	req.SetPathValue("id", accID.String())
	rec := httptest.NewRecorder()

	UpdateAccountHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.Account](t, rec.Body.Bytes())
	if got.Name != "Livret A" {
		t.Errorf("Name = %q, want Livret A", got.Name)
	}
}

func TestUpdateAccountHandler_EmptyName_400(t *testing.T) {
	repo := newFakeV2Repo()
	accID := uuid.New()
	repo.accounts[accID] = &models.Account{ID: accID, Name: "X"}

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/accounts/"+accID.String(), strings.NewReader(`{"name":"   "}`))
	req.SetPathValue("id", accID.String())
	rec := httptest.NewRecorder()

	UpdateAccountHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestUpdateAccountHandler_UnknownID_404(t *testing.T) {
	repo := newFakeV2Repo()
	id := uuid.New()
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/accounts/"+id.String(), strings.NewReader(`{"name":"X"}`))
	req.SetPathValue("id", id.String())
	rec := httptest.NewRecorder()

	UpdateAccountHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestUpdateAccountHandler_Degraded503(t *testing.T) {
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/accounts/"+uuid.New().String(), strings.NewReader(`{"name":"X"}`))
	rec := httptest.NewRecorder()
	UpdateAccountHandler(nil, testLogger())(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (SERVICE_DEGRADED)", rec.Code)
	}
}

func TestListTransactionsHandler_InvalidEntity_400(t *testing.T) {
	repo := newFakeV2Repo()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/transactions?entity=bogus", nil)
	rec := httptest.NewRecorder()

	ListTransactionsHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeError(t, rec.Body.Bytes())
	if got.Code != "INVALID_ENTITY" {
		t.Errorf("code = %q, want INVALID_ENTITY", got.Code)
	}
}

func TestListTransactionsHandler_ValidEntity_PassesThrough(t *testing.T) {
	repo := newFakeV2Repo()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/transactions?entity=sasu", nil)
	rec := httptest.NewRecorder()

	ListTransactionsHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
}
