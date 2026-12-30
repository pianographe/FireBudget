package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/services/rules"
)

func TestCreateCategoryRuleHandler_Success(t *testing.T) {
	repo := newFakeV2Repo()
	catID := uuid.New()
	body := `{"priority":10,"category_id":"` + catID.String() + `","counterparty_pattern":"NETFLIX","amount_min":"5.00","amount_max":"50.00"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/category-rules", strings.NewReader(body))
	rec := httptest.NewRecorder()

	CreateCategoryRuleHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.CategoryRule](t, rec.Body.Bytes())
	if got.Priority != 10 || got.CategoryID != catID || !got.IsActive {
		t.Errorf("got = %+v, want priority=10 is_active=true", got)
	}
}

func TestCreateCategoryRuleHandler_MissingCategoryID_400(t *testing.T) {
	repo := newFakeV2Repo()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/category-rules", strings.NewReader(`{"priority":1}`))
	rec := httptest.NewRecorder()

	CreateCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestCreateCategoryRuleHandler_InvalidAmount_400(t *testing.T) {
	repo := newFakeV2Repo()
	body := `{"priority":1,"category_id":"` + uuid.New().String() + `","amount_min":"pas-un-nombre"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/category-rules", strings.NewReader(body))
	rec := httptest.NewRecorder()

	CreateCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	got := decodeError(t, rec.Body.Bytes())
	if got.Code != "INVALID_AMOUNT_MIN" {
		t.Errorf("code = %q, want INVALID_AMOUNT_MIN", got.Code)
	}
}

// TestCreateCategoryRuleHandler_NegativeAmount_400 (F2, revue adversariale) :
// amount_min/amount_max sont comparés à la VALEUR ABSOLUE du montant (cf.
// rules.go) — un signe négatif ici ne filtrerait plus rien (piège silencieux),
// donc refusé explicitement en 400.
func TestCreateCategoryRuleHandler_NegativeAmount_400(t *testing.T) {
	repo := newFakeV2Repo()
	body := `{"priority":1,"category_id":"` + uuid.New().String() + `","amount_min":"-10.00"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/category-rules", strings.NewReader(body))
	rec := httptest.NewRecorder()

	CreateCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	got := decodeError(t, rec.Body.Bytes())
	if got.Code != "INVALID_AMOUNT_MIN" {
		t.Errorf("code = %q, want INVALID_AMOUNT_MIN", got.Code)
	}
}

func TestCreateCategoryRuleHandler_NegativeAmountMax_400(t *testing.T) {
	repo := newFakeV2Repo()
	body := `{"priority":1,"category_id":"` + uuid.New().String() + `","amount_max":"-5.00"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/category-rules", strings.NewReader(body))
	rec := httptest.NewRecorder()

	CreateCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	got := decodeError(t, rec.Body.Bytes())
	if got.Code != "INVALID_AMOUNT_MAX" {
		t.Errorf("code = %q, want INVALID_AMOUNT_MAX", got.Code)
	}
}

func TestCreateCategoryRuleHandler_PositiveAmount_Accepted(t *testing.T) {
	repo := newFakeV2Repo()
	body := `{"priority":1,"category_id":"` + uuid.New().String() + `","amount_min":"10.00","amount_max":"200.00"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/category-rules", strings.NewReader(body))
	rec := httptest.NewRecorder()

	CreateCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestUpdateCategoryRuleHandler_FullReplace(t *testing.T) {
	repo := newFakeV2Repo()
	catID := uuid.New()
	rule, _ := repo.CreateCategoryRule(t.Context(), models.CategoryRule{Priority: 1, CategoryID: catID, CounterpartyPattern: "OLD", IsActive: true})
	rule.HitCount = 42
	repo.rules[rule.ID] = *rule

	newCatID := uuid.New()
	body := `{"priority":5,"category_id":"` + newCatID.String() + `","description_pattern":"NEW"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/category-rules/"+rule.ID.String(), strings.NewReader(body))
	req.SetPathValue("id", rule.ID.String())
	rec := httptest.NewRecorder()

	UpdateCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[models.CategoryRule](t, rec.Body.Bytes())
	if got.Priority != 5 || got.CategoryID != newCatID || got.CounterpartyPattern != "" || got.DescriptionPattern != "NEW" {
		t.Errorf("got = %+v, want remplacement intégral", got)
	}
	if got.HitCount != 42 {
		t.Errorf("hit_count = %d, want 42 (jamais réinitialisé par une édition)", got.HitCount)
	}
}

func TestUpdateCategoryRuleHandler_UnknownID_404(t *testing.T) {
	repo := newFakeV2Repo()
	id := uuid.New()
	body := `{"priority":1,"category_id":"` + uuid.New().String() + `"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/category-rules/"+id.String(), strings.NewReader(body))
	req.SetPathValue("id", id.String())
	rec := httptest.NewRecorder()

	UpdateCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestDeleteCategoryRuleHandler_Success(t *testing.T) {
	repo := newFakeV2Repo()
	rule, _ := repo.CreateCategoryRule(t.Context(), models.CategoryRule{Priority: 1, CategoryID: uuid.New(), IsActive: true})

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/category-rules/"+rule.ID.String(), nil)
	req.SetPathValue("id", rule.ID.String())
	rec := httptest.NewRecorder()

	DeleteCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if _, err := repo.GetCategoryRule(t.Context(), rule.ID); err == nil {
		t.Error("règle encore présente après suppression")
	}
}

func TestPreviewCategoryRuleHandler_MatchesAndSamples(t *testing.T) {
	repo := newFakeV2Repo()
	accountID := uuid.New()
	entityID := uuid.New()

	// 12 transactions "NETFLIX" (au-delà de la taille d'échantillon 10) + 1
	// transaction sans rapport — matched_count doit compter les 12, sample
	// doit être plafonné à 10.
	for i := 0; i < 12; i++ {
		id := uuid.New()
		repo.previewCandidates = append(repo.previewCandidates, rules.Candidate{
			ID: id, AccountID: accountID, EntityID: entityID, Counterparty: "NETFLIX.COM", Amount: "-15.99",
		})
	}
	repo.previewCandidates = append(repo.previewCandidates, rules.Candidate{
		ID: uuid.New(), AccountID: accountID, EntityID: entityID, Counterparty: "SPOTIFY", Amount: "-9.99",
	})

	body := `{"category_id":"` + uuid.New().String() + `","counterparty_pattern":"NETFLIX"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/category-rules/preview", strings.NewReader(body))
	rec := httptest.NewRecorder()

	PreviewCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[previewResponse](t, rec.Body.Bytes())
	if got.MatchedCount != 12 {
		t.Errorf("matched_count = %d, want 12", got.MatchedCount)
	}
	if len(got.Sample) != 10 {
		t.Errorf("len(sample) = %d, want 10 (plafonné)", len(got.Sample))
	}
}

func TestPreviewCategoryRuleHandler_NoRulesSaved(t *testing.T) {
	repo := newFakeV2Repo()
	// La preview ne doit JAMAIS enregistrer la règle draft.
	body := `{"category_id":"` + uuid.New().String() + `","counterparty_pattern":"EDF"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/category-rules/preview", strings.NewReader(body))
	rec := httptest.NewRecorder()

	PreviewCategoryRuleHandler(repo, testLogger())(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(repo.rules) != 0 {
		t.Errorf("len(repo.rules) = %d, want 0 (preview n'enregistre rien)", len(repo.rules))
	}
}

type ruleTransferFake struct{ items []models.CategoryRuleTransfer }

func (f *ruleTransferFake) ExportCategoryRules(context.Context) ([]models.CategoryRuleTransfer, error) {
	return f.items, nil
}
func (f *ruleTransferFake) ImportCategoryRules(_ context.Context, items []models.CategoryRuleTransfer) (int, error) {
	f.items = items
	return 1, nil
}

func TestRuleTransfer(t *testing.T) {
	repo := newFakeV2Repo()
	for _, body := range []string{"null", "{}", "[] []", `[{"category_slug":"tva","amount_min":"abc"}]`, `[{}]`, `[{"category_slug":"tva","extra":1}]`} {
		w := httptest.NewRecorder()
		ImportCategoryRulesHandler(repo, testLogger())(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if w.Code != 400 {
			t.Fatalf("%s: %d", body, w.Code)
		}
	}
	w := httptest.NewRecorder()
	ImportCategoryRulesHandler(repo, testLogger())(w, httptest.NewRequest("POST", "/", strings.NewReader(`[{"priority":2,"category_slug":"tva"},{"priority":2,"category_slug":"tva"}]`)))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"created":1,"skipped":1}` {
		t.Fatal(w.Body)
	}
	w = httptest.NewRecorder()
	ExportCategoryRulesHandler(repo, testLogger())(w, httptest.NewRequest("GET", "/", nil))
	var out []models.CategoryRuleTransfer
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out) != 2 || out[0].CategorySlug != "tva" || out[0].Priority != 2 {
		t.Fatal(w.Body)
	}
}
