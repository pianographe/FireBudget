package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/models"
)

func decodeData[T any](t *testing.T, body []byte) T {
	t.Helper()
	var env struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("décodage réponse: %v (body=%s)", err, body)
	}
	return env.Data
}

func decodeError(t *testing.T, body []byte) apperror.AppError {
	t.Helper()
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("décodage erreur: %v (body=%s)", err, body)
	}
	return apperror.AppError{Message: e.Error, Code: e.Code}
}

func TestCreateCategoryHandler_Success(t *testing.T) {
	repo := newFakeV2Repo()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/categories", strings.NewReader(`{"slug":"cadeaux","name":"Cadeaux","kind":"expense"}`))
	rec := httptest.NewRecorder()

	CreateCategoryHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.Category](t, rec.Body.Bytes())
	if got.Slug != "cadeaux" || got.Kind != "expense" {
		t.Errorf("got = %+v", got)
	}
}

func TestCreateCategoryHandler_InvalidKind_400(t *testing.T) {
	repo := newFakeV2Repo()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/categories", strings.NewReader(`{"slug":"x","name":"X","kind":"bogus"}`))
	rec := httptest.NewRecorder()

	CreateCategoryHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestDeleteCategoryHandler_InUse_409(t *testing.T) {
	repo := newFakeV2Repo()
	cat, err := repo.CreateCategory(t.Context(), nil, "loyer", "Loyer", "expense")
	if err != nil {
		t.Fatal(err)
	}
	txID := uuid.New()
	repo.txns[txID] = &models.Transaction{ID: txID, CategoryID: &cat.ID}

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/categories/"+cat.ID.String(), nil)
	req.SetPathValue("id", cat.ID.String())
	rec := httptest.NewRecorder()

	DeleteCategoryHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeError(t, rec.Body.Bytes())
	if got.Code != "CATEGORY_IN_USE" {
		t.Errorf("code = %q, want CATEGORY_IN_USE", got.Code)
	}
}

func TestDeleteCategoryHandler_NotInUse_Succeeds(t *testing.T) {
	repo := newFakeV2Repo()
	cat, err := repo.CreateCategory(t.Context(), nil, "loyer", "Loyer", "expense")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/categories/"+cat.ID.String(), nil)
	req.SetPathValue("id", cat.ID.String())
	rec := httptest.NewRecorder()

	DeleteCategoryHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if _, err := repo.GetCategory(t.Context(), cat.ID); err == nil {
		t.Error("catégorie encore présente après suppression")
	}
}

func TestDeleteCategoryHandler_UnknownID_404(t *testing.T) {
	repo := newFakeV2Repo()
	id := uuid.New()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/categories/"+id.String(), nil)
	req.SetPathValue("id", id.String())
	rec := httptest.NewRecorder()

	DeleteCategoryHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestUpdateCategoryHandler_Success(t *testing.T) {
	repo := newFakeV2Repo()
	cat, _ := repo.CreateCategory(t.Context(), nil, "loyer", "Loyer", "expense")

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/categories/"+cat.ID.String(), strings.NewReader(`{"name":"Loyer & charges","kind":"expense"}`))
	req.SetPathValue("id", cat.ID.String())
	rec := httptest.NewRecorder()

	UpdateCategoryHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.Category](t, rec.Body.Bytes())
	if got.Name != "Loyer & charges" {
		t.Errorf("name = %q, want %q", got.Name, "Loyer & charges")
	}
	if got.Slug != "loyer" {
		t.Errorf("slug = %q, want inchangé (loyer) — immuable via PATCH", got.Slug)
	}
}

// TestUpdateCategoryHandler_ExposesInterEntity (migration 013, correctif
// 2026-08-07 "rémunération gonfle le consolidé") : inter_entity est exposé
// en LECTURE dans les réponses categories (GET/POST/PATCH) — pas encore
// éditable via PATCH (repository.UpdateCategory ne touche que name/kind),
// donc une catégorie déjà inter_entity=true (ex. "remuneration", posée par
// la migration 013, jamais par l'API) le reste après un PATCH name/kind.
func TestUpdateCategoryHandler_ExposesInterEntity(t *testing.T) {
	repo := newFakeV2Repo()
	cat, _ := repo.CreateCategory(t.Context(), nil, "remuneration", "Rémunération", "expense")
	// Simule l'état posé par la migration 013 (jamais via CreateCategory,
	// qui laisse toujours inter_entity=false — cf. son commentaire).
	repo.mu.Lock()
	c := repo.categories[cat.ID]
	c.InterEntity = true
	repo.categories[cat.ID] = c
	repo.mu.Unlock()

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/categories/"+cat.ID.String(), strings.NewReader(`{"name":"Rémunération dirigeant","kind":"expense"}`))
	req.SetPathValue("id", cat.ID.String())
	rec := httptest.NewRecorder()

	UpdateCategoryHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.Category](t, rec.Body.Bytes())
	if !got.InterEntity {
		t.Error("inter_entity absent/false dans la réponse PATCH, want true (préservé, pas touché par l'édition name/kind)")
	}
	if got.Name != "Rémunération dirigeant" {
		t.Errorf("name = %q, want mis à jour", got.Name)
	}
}

func TestListCategoriesHandler_Degraded503(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/categories", nil)
	rec := httptest.NewRecorder()

	ListCategoriesHandler(nil, testLogger())(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d (SERVICE_DEGRADED)", rec.Code, http.StatusInternalServerError)
	}
	got := decodeError(t, rec.Body.Bytes())
	if got.Code != "SERVICE_DEGRADED" {
		t.Errorf("code = %q, want SERVICE_DEGRADED", got.Code)
	}
}
