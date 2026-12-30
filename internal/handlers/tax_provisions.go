// tax_provisions.go implémente le CRUD de /api/v1/tax-provisions (jalon V3) —
// override humain des provisions estimées par le job tax_provisions_estimate
// (internal/services/tax). Toute création/modification via ce handler pose
// computed=false (cf. repository.CreateTaxProvision/UpdateTaxProvision) :
// le job mensuel suivant ne l'écrasera plus.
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
)

// taxProvisionValidKinds reflète chk_tax_provisions_kind (migration 001).
var taxProvisionValidKinds = map[string]bool{"vat": true, "is": true, "urssaf": true, "cfe": true, "other": true, "csg": true}

type taxProvisionRequest struct {
	EntityID    uuid.UUID `json:"entity_id"`
	Kind        string    `json:"kind"`
	PeriodStart string    `json:"period_start"` // "YYYY-MM-DD"
	PeriodEnd   string    `json:"period_end"`
	Amount      string    `json:"amount"`
	DueDate     string    `json:"due_date"`
	Status      string    `json:"status,omitempty"` // défaut "open"
}

func (req taxProvisionRequest) toModel(w http.ResponseWriter, requestID string, requireEntity bool) (models.TaxProvision, bool) {
	var p models.TaxProvision
	if requireEntity && req.EntityID == uuid.Nil {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "entity_id requis", nil), requestID)
		return p, false
	}
	if !taxProvisionValidKinds[req.Kind] {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_KIND", "kind doit être l'un de vat/is/csg/urssaf/cfe/other", nil), requestID)
		return p, false
	}
	if req.Amount == "" {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "amount requis", nil), requestID)
		return p, false
	}
	periodStart, err := time.Parse(dateLayout, req.PeriodStart)
	if err != nil {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_DATE", "period_start invalide (YYYY-MM-DD attendu)", nil), requestID)
		return p, false
	}
	periodEnd, err := time.Parse(dateLayout, req.PeriodEnd)
	if err != nil {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_DATE", "period_end invalide (YYYY-MM-DD attendu)", nil), requestID)
		return p, false
	}
	dueDate, err := time.Parse(dateLayout, req.DueDate)
	if err != nil {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_DATE", "due_date invalide (YYYY-MM-DD attendu)", nil), requestID)
		return p, false
	}
	status := req.Status
	if status == "" {
		status = "open"
	}
	p = models.TaxProvision{
		EntityID: req.EntityID, Kind: req.Kind, PeriodStart: periodStart, PeriodEnd: periodEnd,
		Amount: req.Amount, DueDate: dueDate, Status: status,
	}
	return p, true
}

// ListTaxProvisionsHandler : GET /api/v1/tax-provisions?entity=perso|sasu
// (omis = toutes entités).
func ListTaxProvisionsHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		var entityID *uuid.UUID
		if entityParam := r.URL.Query().Get("entity"); entityParam != "" {
			id, err := repo.GetEntityBySlug(r.Context(), entityParam)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ENTITY", "entity doit être perso ou sasu", nil), requestID)
				return
			}
			entityID = &id
		}
		list, err := repo.ListTaxProvisions(r.Context(), entityID)
		if err != nil {
			logger.Error("tax-provisions: liste échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		if list == nil {
			list = []models.TaxProvision{}
		}
		writeData(w, list)
	}
}

// CreateTaxProvisionHandler : POST /api/v1/tax-provisions (override manuel,
// computed=false).
func CreateTaxProvisionHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		var req taxProvisionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		p, ok := req.toModel(w, requestID, true)
		if !ok {
			return
		}
		out, err := repo.CreateTaxProvision(r.Context(), p)
		if err != nil {
			logger.Error("tax-provisions: création échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne (entity_id valide ? période déjà utilisée par cette entité/nature ?)", err), requestID)
			return
		}
		writeData(w, out)
	}
}

// UpdateTaxProvisionHandler : PATCH /api/v1/tax-provisions/{id} — pose
// TOUJOURS computed=false (cf. repository.UpdateTaxProvision).
func UpdateTaxProvisionHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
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
		var req taxProvisionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		p, ok := req.toModel(w, requestID, false)
		if !ok {
			return
		}
		if err := repo.UpdateTaxProvision(r.Context(), id, p); err != nil {
			if errors.Is(err, repository.ErrTaxProvisionNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "TAX_PROVISION_NOT_FOUND", "provision introuvable", nil), requestID)
				return
			}
			logger.Error("tax-provisions: mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		out, err := repo.GetTaxProvision(r.Context(), id)
		if err != nil {
			logger.Error("tax-provisions: relecture après mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, out)
	}
}

// DeleteTaxProvisionHandler : DELETE /api/v1/tax-provisions/{id}.
func DeleteTaxProvisionHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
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
		if err := repo.DeleteTaxProvision(r.Context(), id); err != nil {
			if errors.Is(err, repository.ErrTaxProvisionNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "TAX_PROVISION_NOT_FOUND", "provision introuvable", nil), requestID)
				return
			}
			logger.Error("tax-provisions: suppression échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, map[string]string{"status": "deleted"})
	}
}
