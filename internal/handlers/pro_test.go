package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

func TestProSummaryHandler_ReportsEstimationNotice(t *testing.T) {
	repo := newFakePatrimonyRepo()
	sasuID, _ := repo.GetEntityBySlug(context.Background(), "sasu")
	repo.categorySums[sasuID.String()+"|ca"] = "50000.00"
	repo.categorySums[sasuID.String()+"|frais-pro"] = "-8000.00"
	repo.categorySums[sasuID.String()+"|remuneration"] = "-20000.00"

	req := httptest.NewRequest(http.MethodGet, "/api/v1/pro/summary?year=2026", nil)
	rec := httptest.NewRecorder()
	ProSummaryHandler(repo, testLogger())(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	got := decodeData[proSummaryResponse](t, rec.Body.Bytes())
	if got.EstimationNotice == "" {
		t.Error("EstimationNotice vide — la mention comptable doit toujours être présente")
	}
	if got.RevenueCA != "50000.00" {
		t.Errorf("RevenueCA = %s, want 50000.00", got.RevenueCA)
	}
	if got.ExpensesPro != "8000.00" {
		t.Errorf("ExpensesPro = %s, want 8000.00 (valeur absolue)", got.ExpensesPro)
	}
	if got.Remunerations != "20000.00" {
		t.Errorf("Remunerations = %s, want 20000.00 (valeur absolue)", got.Remunerations)
	}
}

func (f *fakePatrimonyRepo) GetSettings(context.Context) (map[string]string, error) {
	return map[string]string{"tax_regime": "ir", "vat_rate": "0.20", "csg_rate": "0.097"}, nil
}
func (f *fakePatrimonyRepo) UpsertSetting(context.Context, string, string) error { return nil }
func (f *fakePatrimonyRepo) LatestAccountingSnapshot(context.Context) (*models.AccountingSnapshot, error) {
	return nil, nil
}
func (f *fakePatrimonyRepo) UpsertAccountingSnapshot(context.Context, models.AccountingSnapshot) (string, error) {
	return "created", nil
}

func TestProSummaryAccounting(t *testing.T) {
	repo := &importRepo{fakePatrimonyRepo: newFakePatrimonyRepo(), snap: parseAccounting(strings.NewReader(validImport))}
	id, _ := repo.GetEntityBySlug(context.Background(), "sasu")
	// Le dépôt simulé fournit les agrégats par catégorie, en euros.
	var bnc, ik int64
	for range 12 {
		bnc -= 400000 // Virement mensuel de 4 000 €, en centimes.
	}
	for _, cents := range map[string]int64{"IK janvier": 152345, "IK février": 193333} {
		ik -= cents
	}
	for slug, sum := range map[string]string{"ca": "96000.00", "remuneration": euros(bnc), "indemnites-km": euros(ik)} {
		repo.categorySums[id.String()+"|"+slug] = sum
	}
	for _, year := range []int{2025, 2026} {
		repo.taxProvisions[uuid.New()] = models.TaxProvision{EntityID: id, PeriodStart: time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC), Kind: "vat", Status: "open", Amount: "40.00"}
	}
	rec := httptest.NewRecorder()
	ProSummaryHandler(repo, testLogger())(rec, httptest.NewRequest("GET", "/?year=2026", nil))
	got := decodeData[proSummaryResponse](t, rec.Body.Bytes())
	if got.RevenueCAHT != "80000.00" || got.RevenueCATTC != "96000.00" || got.RemunerationBNC != "48000.00" || got.RemunerationIK != "3456.78" || got.Remunerations != "51456.78" || len(got.Provisions) != 1 || len(got.OpenProvisions) != 2 || len(got.Ecarts) < 3 || got.Ecarts[0].Delta != "79999.00" || (time.Now().Year() == 2026 && (len(got.Ecarts) != 5 || got.Ecarts[4].Delta != "79.00")) {
		t.Fatal(rec.Body)
	}
}

func (f *settingsRepo) UpsertSettings(_ context.Context, patch map[string]string) error {
	for k, v := range patch {
		f.settings[k] = v
	}
	return nil
}

func TestProDeltaYears(t *testing.T) {
	if decimal("incorrect").Sign() != 0 {
		t.Fatal("montant invalide")
	}
	now := time.Now().Year()
	repo := &importRepo{fakePatrimonyRepo: newFakePatrimonyRepo(), snap: parseAccounting(strings.NewReader(validImport))}
	repo.snap.ExtractedAt = strconv.Itoa(now-1) + "-01-01"
	for year, want := range map[int]string{now: "balance,vat_due", now - 1: "ca_ht,bnc,ik", now - 2: ""} {
		rec := httptest.NewRecorder()
		ProSummaryHandler(repo, testLogger())(rec, httptest.NewRequest("GET", "/?year="+strconv.Itoa(year), nil))
		var metrics []string
		for _, d := range decodeData[proSummaryResponse](t, rec.Body.Bytes()).Ecarts {
			metrics = append(metrics, d.Metric)
		}
		if strings.Join(metrics, ",") != want {
			t.Fatal(year, metrics)
		}
	}
}
