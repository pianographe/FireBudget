package handlers

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pianographe/firebudget/internal/models"
)

type importRepo struct {
	*fakePatrimonyRepo
	snap *models.AccountingSnapshot
}

func (f *importRepo) LatestAccountingSnapshot(context.Context) (*models.AccountingSnapshot, error) {
	return f.snap, nil
}
func (f *importRepo) UpsertAccountingSnapshot(_ context.Context, h models.AccountingSnapshot) (string, error) {
	status := "created"
	if f.snap != nil {
		if f.snap.PayloadSHA256 == h.PayloadSHA256 {
			return "unchanged", nil
		}
		status = "replaced"
	}
	f.snap = &h
	return status, nil
}

const validImport = `{"extracted_at":"2026-12-30","balance_cents":-101,"vat_due_cents":100,"csg_n_cents":0,"csg_n1_cents":0,"bnc_cents":0,"ik_cents":0,"monthly_revenue_ht":[{"month":"2026-01","cents":100},{"month":"2025-01","cents":1}]}`

func TestAccountingImport(t *testing.T) {
	repo := &importRepo{fakePatrimonyRepo: newFakePatrimonyRepo()}
	for _, tc := range []struct {
		body   string
		code   int
		status string
	}{
		{validImport, 201, "created"},
		{strings.Replace(validImport, `"month":"2026-01","cents":100`, `"cents":100, "month":"2026-01"`, 1), 200, "unchanged"},
		{strings.Replace(validImport, "-101", "-102", 1), 200, "replaced"},
	} {
		rec := httptest.NewRecorder()
		ImportAccountingHandler(repo)(rec, httptest.NewRequest("POST", "/", strings.NewReader(tc.body)))
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.status) {
			t.Fatal(rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	LatestAccountingHandler(repo)(rec, httptest.NewRequest("GET", "/", nil))
	if decodeData[accountingResponse](t, rec.Body.Bytes()).Balance != "-1.02" {
		t.Fatal(rec.Body)
	}
	for _, body := range []string{"{}", validImport + "{}", strings.Replace(validImport, "2025-01", "2026-01", 1), strings.Replace(validImport, "-101", "null", 1), strings.Replace(validImport, "-101", "1.5", 1), strings.Replace(validImport, "2026-12-30", "2026-02-29", 1), strings.Replace(validImport, "{", `{"extra":1,`, 1)} {
		rec := httptest.NewRecorder()
		ImportAccountingHandler(repo)(rec, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "VALIDATION_ERROR") {
			t.Fatal(rec.Body)
		}
	}
}
