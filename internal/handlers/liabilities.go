// liabilities.go implémente le CRUD de /api/v1/liabilities, son échéancier
// calculé (GET .../schedule, fonction PURE internal/services/fire.Schedule)
// et le recalage manuel (POST .../snapshots, jalon V3).
package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/fire"
)

const dateLayout = "2006-01-02"

type liabilityRequest struct {
	EntityID         uuid.UUID  `json:"entity_id"`
	AccountID        *uuid.UUID `json:"account_id,omitempty"`
	Name             string     `json:"name"`
	Kind             string     `json:"kind,omitempty"`
	PrincipalInitial string     `json:"principal_initial"`
	AnnualRate       string     `json:"annual_rate"`
	MonthlyPayment   string     `json:"monthly_payment"`
	StartDate        string     `json:"start_date"` // "YYYY-MM-DD"
	EndDate          *string    `json:"end_date,omitempty"`
}

func (req liabilityRequest) toModel(w http.ResponseWriter, requestID string, requireEntity bool) (models.Liability, bool) {
	var l models.Liability
	if requireEntity && req.EntityID == uuid.Nil {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "entity_id requis", nil), requestID)
		return l, false
	}
	if req.Name == "" || req.PrincipalInitial == "" || req.AnnualRate == "" || req.MonthlyPayment == "" || req.StartDate == "" {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "name, principal_initial, annual_rate, monthly_payment, start_date requis", nil), requestID)
		return l, false
	}
	start, err := time.Parse(dateLayout, req.StartDate)
	if err != nil {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_DATE", "start_date invalide (YYYY-MM-DD attendu)", nil), requestID)
		return l, false
	}
	kind := req.Kind
	if kind == "" {
		kind = "mortgage"
	}
	l = models.Liability{
		EntityID: req.EntityID, AccountID: req.AccountID, Name: req.Name, Kind: kind,
		PrincipalInitial: req.PrincipalInitial, AnnualRate: req.AnnualRate, MonthlyPayment: req.MonthlyPayment,
		StartDate: start,
	}
	if req.EndDate != nil && *req.EndDate != "" {
		end, err := time.Parse(dateLayout, *req.EndDate)
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_DATE", "end_date invalide (YYYY-MM-DD attendu)", nil), requestID)
			return l, false
		}
		l.EndDate = &end
	}
	return l, true
}

// ListLiabilitiesHandler : GET /api/v1/liabilities.
func ListLiabilitiesHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		list, err := repo.ListLiabilities(r.Context())
		if err != nil {
			logger.Error("liabilities: liste échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if list == nil {
			list = []models.Liability{}
		}
		writeData(w, list)
	}
}

// CreateLiabilityHandler : POST /api/v1/liabilities.
func CreateLiabilityHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		var req liabilityRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		l, ok := req.toModel(w, requestID, true)
		if !ok {
			return
		}
		out, err := repo.CreateLiability(r.Context(), l)
		if err != nil {
			logger.Error("liabilities: création échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne (entity_id/account_id valides ?)", err), requestID)
			return
		}
		writeData(w, out)
	}
}

// UpdateLiabilityHandler : PATCH /api/v1/liabilities/{id} — entity_id
// immuable.
func UpdateLiabilityHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		id, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), requestID)
			return
		}
		var req liabilityRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		l, ok := req.toModel(w, requestID, false)
		if !ok {
			return
		}
		if err := repo.UpdateLiability(r.Context(), id, l); err != nil {
			if errors.Is(err, repository.ErrLiabilityNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "LIABILITY_NOT_FOUND", "passif introuvable", nil), requestID)
				return
			}
			logger.Error("liabilities: mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		out, err := repo.GetLiability(r.Context(), id)
		if err != nil {
			logger.Error("liabilities: relecture après mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, out)
	}
}

// DeleteLiabilityHandler : DELETE /api/v1/liabilities/{id}.
func DeleteLiabilityHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		id, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), requestID)
			return
		}
		if err := repo.DeleteLiability(r.Context(), id); err != nil {
			if errors.Is(err, repository.ErrLiabilityNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "LIABILITY_NOT_FOUND", "passif introuvable", nil), requestID)
				return
			}
			logger.Error("liabilities: suppression échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, map[string]string{"status": "deleted"})
	}
}

// LiabilityScheduleHandler : GET /api/v1/liabilities/{id}/schedule — calculé
// à la volée par internal/services/fire.Schedule (fonction PURE, jamais lu
// depuis liability_snapshots), 400 explicite (pas un 500) si la mensualité
// enregistrée ne couvre pas l'intérêt du premier mois (ErrPaymentTooLow).
func LiabilityScheduleHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		id, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), requestID)
			return
		}
		l, err := repo.GetLiability(r.Context(), id)
		if err != nil {
			if errors.Is(err, repository.ErrLiabilityNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "LIABILITY_NOT_FOUND", "passif introuvable", nil), requestID)
				return
			}
			logger.Error("liabilities: lecture échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		rows, err := fire.Schedule(l.PrincipalInitial, l.AnnualRate, l.MonthlyPayment, l.StartDate)
		if err != nil {
			if errors.Is(err, fire.ErrPaymentTooLow) {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "PAYMENT_TOO_LOW", "la mensualité enregistrée ne couvre pas les intérêts : le capital ne diminuerait jamais", err), requestID)
				return
			}
			logger.Error("liabilities: calcul échéancier échoué", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		if rows == nil {
			rows = []fire.ScheduleRow{}
		}
		writeData(w, rows)
	}
}

type liabilitySnapshotRequest struct {
	Date               string `json:"date"` // "YYYY-MM-DD"
	RemainingPrincipal string `json:"remaining_principal"`
}

// CreateLiabilitySnapshotHandler : POST /api/v1/liabilities/{id}/snapshots —
// recalage MANUEL (source='manual', spec V3 : "pour recaler sur le tableau
// réel de la banque") — protégé de tout écrasement ultérieur par le job
// automatique liability_snapshot, cf. repository.UpsertLiabilitySnapshot.
func CreateLiabilitySnapshotHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		liabilityID, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), requestID)
			return
		}
		var req liabilitySnapshotRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RemainingPrincipal == "" {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "remaining_principal requis", nil), requestID)
			return
		}
		date := time.Now()
		if req.Date != "" {
			d, err := time.Parse(dateLayout, req.Date)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_DATE", "date invalide (YYYY-MM-DD attendu)", nil), requestID)
				return
			}
			date = d
		}
		snap, err := repo.UpsertLiabilitySnapshot(r.Context(), liabilityID, date, req.RemainingPrincipal, "manual")
		if err != nil {
			logger.Error("liabilities: recalage manuel échoué", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne (liability_id valide ?)", err), requestID)
			return
		}
		writeData(w, snap)
	}
}

// ListLiabilitySnapshotsHandler : GET /api/v1/liabilities/{id}/snapshots.
func ListLiabilitySnapshotsHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		liabilityID, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), middleware.RequestIDFrom(r.Context()))
			return
		}
		snaps, err := repo.ListLiabilitySnapshots(r.Context(), liabilityID)
		if err != nil {
			logger.Error("liabilities: liste snapshots échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if snaps == nil {
			snaps = []models.LiabilitySnapshot{}
		}
		writeData(w, snaps)
	}
}
