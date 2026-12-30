// assets.go implémente le CRUD de /api/v1/assets et de ses valorisations
// (jalon V3).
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

// assetValidKinds reflète chk_assets_kind (migration 001).
var assetValidKinds = map[string]bool{"real_estate": true, "life_insurance": true, "pea": true, "crypto": true, "other": true}

type assetRequest struct {
	EntityID uuid.UUID `json:"entity_id"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	Currency string    `json:"currency"`
	IsLiquid bool      `json:"is_liquid"`
	Notes    string    `json:"notes,omitempty"`
}

func (req assetRequest) validate(w http.ResponseWriter, requestID string, requireEntity bool) bool {
	if requireEntity && req.EntityID == uuid.Nil {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "entity_id requis", nil), requestID)
		return false
	}
	if req.Name == "" {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "name requis", nil), requestID)
		return false
	}
	if !assetValidKinds[req.Kind] {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_KIND", "kind doit être l'un de real_estate/life_insurance/pea/crypto/other", nil), requestID)
		return false
	}
	if req.Currency == "" {
		req.Currency = "EUR"
	}
	return true
}

// ListAssetsHandler : GET /api/v1/assets.
func ListAssetsHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		assets, err := repo.ListAssets(r.Context())
		if err != nil {
			logger.Error("assets: liste échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if assets == nil {
			assets = []models.Asset{}
		}
		writeData(w, assets)
	}
}

// CreateAssetHandler : POST /api/v1/assets.
func CreateAssetHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		var req assetRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		if !req.validate(w, requestID, true) {
			return
		}
		currency := req.Currency
		if currency == "" {
			currency = "EUR"
		}
		asset, err := repo.CreateAsset(r.Context(), req.EntityID, req.Name, req.Kind, currency, req.IsLiquid, req.Notes)
		if err != nil {
			logger.Error("assets: création échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne (entity_id valide ?)", err), requestID)
			return
		}
		writeData(w, asset)
	}
}

// UpdateAssetHandler : PATCH /api/v1/assets/{id} — entity_id immuable (cf.
// repository.UpdateAsset).
func UpdateAssetHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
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
		var req assetRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		if !req.validate(w, requestID, false) {
			return
		}
		currency := req.Currency
		if currency == "" {
			currency = "EUR"
		}
		if err := repo.UpdateAsset(r.Context(), id, req.Name, req.Kind, currency, req.IsLiquid, req.Notes); err != nil {
			if errors.Is(err, repository.ErrAssetNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "ASSET_NOT_FOUND", "actif introuvable", nil), requestID)
				return
			}
			logger.Error("assets: mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		asset, err := repo.GetAsset(r.Context(), id)
		if err != nil {
			logger.Error("assets: relecture après mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, asset)
	}
}

// DeleteAssetHandler : DELETE /api/v1/assets/{id}.
func DeleteAssetHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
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
		if err := repo.DeleteAsset(r.Context(), id); err != nil {
			if errors.Is(err, repository.ErrAssetNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "ASSET_NOT_FOUND", "actif introuvable", nil), requestID)
				return
			}
			logger.Error("assets: suppression échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, map[string]string{"status": "deleted"})
	}
}

type assetValuationRequest struct {
	Date   string `json:"date"` // "YYYY-MM-DD"
	Value  string `json:"value"`
	Source string `json:"source,omitempty"`
}

// CreateAssetValuationHandler : POST /api/v1/assets/{id}/valuations —
// upsert : une nouvelle saisie sur la même date REMPLACE la précédente
// (recalage), cf. repository.UpsertAssetValuation.
func CreateAssetValuationHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		assetID, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), requestID)
			return
		}
		var req assetValuationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Value == "" {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "value requis", nil), requestID)
			return
		}
		date := time.Now()
		if req.Date != "" {
			d, err := time.Parse("2006-01-02", req.Date)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_DATE", "date invalide (YYYY-MM-DD attendu)", nil), requestID)
				return
			}
			date = d
		}
		v, err := repo.UpsertAssetValuation(r.Context(), assetID, date, req.Value, req.Source)
		if err != nil {
			if errors.Is(err, repository.ErrAssetNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "ASSET_NOT_FOUND", "actif introuvable", nil), requestID)
				return
			}
			logger.Error("assets: valorisation échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, v)
	}
}

// ListAssetValuationsHandler : GET /api/v1/assets/{id}/valuations.
func ListAssetValuationsHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		assetID, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), middleware.RequestIDFrom(r.Context()))
			return
		}
		valuations, err := repo.ListAssetValuations(r.Context(), assetID)
		if err != nil {
			logger.Error("assets: liste valorisations échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if valuations == nil {
			valuations = []models.AssetValuation{}
		}
		writeData(w, valuations)
	}
}
