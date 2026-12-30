// fx.go implémente GET /api/v1/fx/latest (jalon V2).
package handlers

import (
	"log/slog"
	"net/http"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
)

// FxLatestHandler : GET /api/v1/fx/latest — liste des taux de change de la
// date la plus récente connue en base (jamais "aujourd'hui" au sens
// calendaire, cf. repository.Store.ListLatestFxRates).
func FxLatestHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		rates, err := repo.ListLatestFxRates(r.Context())
		if err != nil {
			logger.Error("fx: liste des derniers taux échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if rates == nil {
			rates = []models.FxRate{}
		}
		writeData(w, rates)
	}
}
