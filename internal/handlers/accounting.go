package handlers

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sort"
	"time"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
)

func parseAccounting(reader io.Reader) *models.AccountingSnapshot {
	fields := readObject(reader)
	var h models.AccountingSnapshot
	var months []json.RawMessage
	required := map[string]any{
		"extracted_at": &h.ExtractedAt, "balance_cents": &h.BalanceCents, "vat_due_cents": &h.VATDueCents,
		"csg_n_cents": &h.CSGNCents, "csg_n1_cents": &h.CSGN1Cents, "bnc_cents": &h.BNCCents, "ik_cents": &h.IKCents,
		"monthly_revenue_ht": &months,
	}
	if len(fields) != len(required) {
		return nil
	}
	for key, dst := range required {
		if json.Unmarshal(fields[key], dst) != nil {
			return nil
		}
	}
	if date, err := time.Parse(time.DateOnly, h.ExtractedAt); err != nil || date.Year() == 0 {
		return nil
	}
	h.MonthlyRevenueHT = make([]models.AccountingMonth, len(months))
	seen := map[string]bool{}
	for i, raw := range months {
		m := &h.MonthlyRevenueHT[i]
		entry := readObject(bytes.NewReader(raw))
		if len(entry) != 2 || json.Unmarshal(entry["month"], &m.Month) != nil || json.Unmarshal(entry["cents"], &m.Cents) != nil || seen[m.Month] {
			return nil
		}
		if date, err := time.Parse("2006-01", m.Month); err != nil || date.Year() == 0 {
			return nil
		}
		seen[m.Month] = true
	}
	sort.Slice(h.MonthlyRevenueHT, func(i, j int) bool { return h.MonthlyRevenueHT[i].Month < h.MonthlyRevenueHT[j].Month })
	canonical, _ := json.Marshal(h)
	h.PayloadSHA256 = fmt.Sprintf("%x", sha256.Sum256(canonical))
	return &h
}

func ImportAccountingHandler(repo PatrimonyRepo) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		h := parseAccounting(r.Body)
		if h == nil {
			validationError(w, r, "Import comptable invalide. Vérifiez la date et les montants en centimes. Chaque mois doit apparaître une seule fois.")
			return
		}
		status, err := repo.UpsertAccountingSnapshot(r.Context(), *h)
		if err != nil {
			internalFailure(w, r, err)
			return
		}
		result := map[string]string{"status": status}
		if status == "created" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(dataEnvelope{Data: result})
			return
		}
		writeData(w, result)
	}
}

func LatestAccountingHandler(repo PatrimonyRepo) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		h, err := repo.LatestAccountingSnapshot(r.Context())
		if err != nil {
			internalFailure(w, r, err)
			return
		}
		writeData(w, accountingView(h))
	}
}

type accountingResponse struct {
	ExtractedAt      string                   `json:"extracted_at"`
	Balance          string                   `json:"balance"`
	VATDue           string                   `json:"vat_due"`
	CSGN             string                   `json:"csg_n"`
	CSGN1            string                   `json:"csg_n1"`
	BNC              string                   `json:"bnc"`
	IK               string                   `json:"ik"`
	MonthlyRevenueHT []repository.MonthAmount `json:"monthly_revenue_ht"`
}

func euros(cents int64) string { return big.NewRat(cents, 100).FloatString(2) }
func accountingView(h *models.AccountingSnapshot) *accountingResponse {
	if h == nil {
		return nil
	}
	out := &accountingResponse{
		ExtractedAt:      h.ExtractedAt,
		Balance:          euros(h.BalanceCents),
		VATDue:           euros(h.VATDueCents),
		CSGN:             euros(h.CSGNCents),
		CSGN1:            euros(h.CSGN1Cents),
		BNC:              euros(h.BNCCents),
		IK:               euros(h.IKCents),
		MonthlyRevenueHT: []repository.MonthAmount{},
	}
	for _, m := range h.MonthlyRevenueHT {
		out.MonthlyRevenueHT = append(out.MonthlyRevenueHT, repository.MonthAmount{Month: m.Month, Amount: euros(m.Cents)})
	}
	return out
}
