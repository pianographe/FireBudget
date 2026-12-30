// networth.go implémente GET /api/v1/net-worth (séries historiques) et
// GET /api/v1/net-worth/current (détail par poste, calculé à l'instant) —
// jalon V3.
package handlers

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
)

// NetWorthSeriesHandler : GET /api/v1/net-worth?from&to&entity — entity vaut
// "perso", "sasu" ou "consolidated" (défaut consolidated si omis).
func NetWorthSeriesHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}

		entityParam := r.URL.Query().Get("entity")
		var entityID *uuid.UUID
		if entityParam != "" && entityParam != "consolidated" {
			id, err := repo.GetEntityBySlug(r.Context(), entityParam)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ENTITY", "entity doit être perso, sasu, ou consolidated", nil), requestID)
				return
			}
			entityID = &id
		}

		from, to, ok := parseFromTo(w, r, requestID)
		if !ok {
			return
		}

		series, err := repo.ListNetWorthSnapshots(r.Context(), entityID, from, to)
		if err != nil {
			logger.Error("net-worth: liste snapshots échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		if series == nil {
			series = []models.NetWorthSnapshot{}
		}
		writeData(w, series)
	}
}

// NetWorthCurrentHandler : GET /api/v1/net-worth/current — patrimoine calculé
// à l'instant (comptes, actifs, passifs, non-converti par entité et
// consolidé), cf. internal/services/networth.Service.Compute.
func NetWorthCurrentHandler(computer NetWorthComputer, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, computer == nil) {
			return
		}
		result, err := computer.Compute(r.Context(), time.Now())
		if err != nil {
			logger.Error("net-worth: calcul courant échoué", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, result)
	}
}

// parseFromTo parse les paramètres ?from&to (YYYY-MM-DD, optionnels) — 400
// explicite si présents mais illisibles.
func parseFromTo(w http.ResponseWriter, r *http.Request, requestID string) (from, to *time.Time, ok bool) {
	if v := r.URL.Query().Get("from"); v != "" {
		d, err := time.Parse(dateLayout, v)
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_DATE", "from invalide (YYYY-MM-DD attendu)", nil), requestID)
			return nil, nil, false
		}
		from = &d
	}
	if v := r.URL.Query().Get("to"); v != "" {
		d, err := time.Parse(dateLayout, v)
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_DATE", "to invalide (YYYY-MM-DD attendu)", nil), requestID)
			return nil, nil, false
		}
		to = &d
	}
	return from, to, true
}
