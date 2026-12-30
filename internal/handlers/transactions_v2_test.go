package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
)

func TestPatchTransactionHandler_SetCategory_MarksManual(t *testing.T) {
	repo := newFakeV2Repo()
	txID := uuid.New()
	repo.txns[txID] = &models.Transaction{ID: txID, NeedsReview: true}
	catID := uuid.New()

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/transactions/"+txID.String(), strings.NewReader(`{"category_id":"`+catID.String()+`"}`))
	req.SetPathValue("id", txID.String())
	rec := httptest.NewRecorder()

	PatchTransactionHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.Transaction](t, rec.Body.Bytes())
	if got.CategoryID == nil || *got.CategoryID != catID {
		t.Errorf("category_id = %v, want %v", got.CategoryID, catID)
	}
	if got.CategorizedBy != "manual" {
		t.Errorf("categorized_by = %q, want manual", got.CategorizedBy)
	}
	if got.NeedsReview {
		t.Error("needs_review = true, want false après catégorisation manuelle")
	}
}

func TestPatchTransactionHandler_NullCategory_ResetsNeedsReview(t *testing.T) {
	repo := newFakeV2Repo()
	txID := uuid.New()
	catID := uuid.New()
	repo.txns[txID] = &models.Transaction{ID: txID, CategoryID: &catID, CategorizedBy: "manual", NeedsReview: false}

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/transactions/"+txID.String(), strings.NewReader(`{"category_id":null}`))
	req.SetPathValue("id", txID.String())
	rec := httptest.NewRecorder()

	PatchTransactionHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.Transaction](t, rec.Body.Bytes())
	if got.CategoryID != nil {
		t.Errorf("category_id = %v, want nil", got.CategoryID)
	}
	if !got.NeedsReview {
		t.Error("needs_review = false, want true (spec V2 : category_id null remet needs_review=true)")
	}
	if got.CategorizedBy != "" {
		t.Errorf("categorized_by = %q, want vide", got.CategorizedBy)
	}
}

func TestPatchTransactionHandler_MissingField_400(t *testing.T) {
	repo := newFakeV2Repo()
	txID := uuid.New()
	repo.txns[txID] = &models.Transaction{ID: txID}

	// Corps JSON SANS la clé category_id du tout (ni valeur ni null) — doit
	// être rejeté, distinct d'un category_id explicitement null.
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/transactions/"+txID.String(), strings.NewReader(`{}`))
	req.SetPathValue("id", txID.String())
	rec := httptest.NewRecorder()

	PatchTransactionHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestPatchTransactionHandler_UnknownID_404(t *testing.T) {
	repo := newFakeV2Repo()
	id := uuid.New()
	catID := uuid.New()

	req := httptest.NewRequest(http.MethodPatch, "/api/v1/transactions/"+id.String(), strings.NewReader(`{"category_id":"`+catID.String()+`"}`))
	req.SetPathValue("id", id.String())
	rec := httptest.NewRecorder()

	PatchTransactionHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
	}
}

// TestUnpairTransactionHandler_Success (M3, revue adversariale) : dissocie
// une paire de virement interne — la ligne demandée redevient non
// catégorisée, l'autre jambe perd son lien.
func TestUnpairTransactionHandler_Success(t *testing.T) {
	repo := newFakeV2Repo()
	catID := uuid.New()
	txA, txB := uuid.New(), uuid.New()
	repo.txns[txA] = &models.Transaction{ID: txA, CategoryID: &catID, CategorizedBy: "rule", TransferPeerID: &txB}
	repo.txns[txB] = &models.Transaction{ID: txB, CategoryID: &catID, CategorizedBy: "rule", TransferPeerID: &txA}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/transactions/"+txA.String()+"/unpair", nil)
	req.SetPathValue("id", txA.String())
	rec := httptest.NewRecorder()

	UnpairTransactionHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.Transaction](t, rec.Body.Bytes())
	if got.TransferPeerID != nil || got.CategoryID != nil || !got.NeedsReview {
		t.Errorf("txA après dissociation = %+v", got)
	}
	if repo.txns[txB].TransferPeerID != nil {
		t.Errorf("txB.TransferPeerID = %v, want nil (lien coupé des deux côtés)", repo.txns[txB].TransferPeerID)
	}
}

func TestUnpairTransactionHandler_UnknownID_404(t *testing.T) {
	repo := newFakeV2Repo()
	id := uuid.New()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/transactions/"+id.String()+"/unpair", nil)
	req.SetPathValue("id", id.String())
	rec := httptest.NewRecorder()

	UnpairTransactionHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestUnpairTransactionHandler_Degraded503(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/transactions/"+uuid.New().String()+"/unpair", nil)
	rec := httptest.NewRecorder()
	UnpairTransactionHandler(nil, testLogger())(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (SERVICE_DEGRADED)", rec.Code)
	}
}

func TestPatchTransactionHandler_Degraded503(t *testing.T) {
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/transactions/"+uuid.New().String(), strings.NewReader(`{"category_id":null}`))
	rec := httptest.NewRecorder()
	PatchTransactionHandler(nil, testLogger())(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (SERVICE_DEGRADED)", rec.Code)
	}
}

func TestTransactionsStatsHandler_Success(t *testing.T) {
	repo := newFakeV2Repo()
	repo.stats = &repository.TransactionStats{Total: 100, Categorized: 80, NeedsReview: 5, ByCategory: []repository.CategoryStat{
		{CategoryID: uuid.New(), CategorySlug: "courses", CategoryName: "Courses", Count: 40, AmountSum: "-1234.56"},
	}}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/transactions/stats?from=2026-01-01&to=2026-12-31", nil)
	rec := httptest.NewRecorder()

	TransactionsStatsHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[repository.TransactionStats](t, rec.Body.Bytes())
	if got.Total != 100 || got.Categorized != 80 {
		t.Errorf("got = %+v", got)
	}
	if len(got.ByCategory) != 1 || got.ByCategory[0].CategorySlug != "courses" {
		t.Errorf("by_category = %+v", got.ByCategory)
	}
}

func TestTransactionsStatsHandler_InvalidFrom_400(t *testing.T) {
	repo := newFakeV2Repo()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/transactions/stats?from=not-a-date", nil)
	rec := httptest.NewRecorder()

	TransactionsStatsHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// TestTransactionsStatsHandler_InvalidEntity_400 (2026-08-07, cause 3) : même
// validation qu'entity sur GET /transactions.
func TestTransactionsStatsHandler_InvalidEntity_400(t *testing.T) {
	repo := newFakeV2Repo()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/transactions/stats?entity=bogus", nil)
	rec := httptest.NewRecorder()

	TransactionsStatsHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
}

// TestTransactionsStatsHandler_EntityPassedThrough (2026-08-07, cause 3) :
// ?entity=perso doit atteindre repo.TransactionStats tel quel — /budget en
// dépend pour ne montrer que les transactions perso par défaut.
func TestTransactionsStatsHandler_EntityPassedThrough(t *testing.T) {
	repo := newFakeV2Repo()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/transactions/stats?entity=perso", nil)
	rec := httptest.NewRecorder()

	TransactionsStatsHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if repo.lastStatsEntity != "perso" {
		t.Errorf("entity reçu par le repo = %q, want %q", repo.lastStatsEntity, "perso")
	}
}
