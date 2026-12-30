// categories.go implémente le CRUD de /api/v1/categories (jalon V2).
package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
)

// categoryValidKinds reflète chk_categories_kind (migration 001, étendue par
// la migration 008 — "reimbursement", correctif review V3 M4).
var categoryValidKinds = map[string]bool{"expense": true, "income": true, "transfer": true, "tax": true, "internal": true, "reimbursement": true}

type categoryRequest struct {
	ParentID *uuid.UUID `json:"parent_id,omitempty"`
	Slug     string     `json:"slug"`
	Name     string     `json:"name"`
	Kind     string     `json:"kind"`
}

func validateCategoryKind(w http.ResponseWriter, requestID, kind string) bool {
	if categoryValidKinds[kind] {
		return true
	}
	apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_KIND",
		"kind doit être l'un de expense/income/transfer/tax/internal/reimbursement", nil), requestID)
	return false
}

// ListCategoriesHandler : GET /api/v1/categories.
func ListCategoriesHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		cats, err := repo.ListCategories(r.Context())
		if err != nil {
			logger.Error("categories: liste échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if cats == nil {
			cats = []models.Category{}
		}
		writeData(w, cats)
	}
}

// CreateCategoryHandler : POST /api/v1/categories.
func CreateCategoryHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		var req categoryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Slug == "" || req.Name == "" {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "slug et name requis", nil), requestID)
			return
		}
		if !validateCategoryKind(w, requestID, req.Kind) {
			return
		}
		cat, err := repo.CreateCategory(r.Context(), req.ParentID, req.Slug, req.Name, req.Kind)
		if err != nil {
			logger.Error("categories: création échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne (slug déjà utilisé ?)", err), requestID)
			return
		}
		writeData(w, cat)
	}
}

// UpdateCategoryHandler : PATCH /api/v1/categories/{id} — name/kind
// uniquement (slug et parent_id immuables en V2, cf. repository.UpdateCategory).
func UpdateCategoryHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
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
		var req categoryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "name requis", nil), requestID)
			return
		}
		if !validateCategoryKind(w, requestID, req.Kind) {
			return
		}
		if err := repo.UpdateCategory(r.Context(), id, req.Name, req.Kind); err != nil {
			if errors.Is(err, repository.ErrCategoryNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "CATEGORY_NOT_FOUND", "catégorie introuvable", nil), requestID)
				return
			}
			logger.Error("categories: mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		cat, err := repo.GetCategory(r.Context(), id)
		if err != nil {
			logger.Error("categories: relecture après mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, cat)
	}
}

// DeleteCategoryHandler : DELETE /api/v1/categories/{id} — 409 CATEGORY_IN_USE
// si des transactions/règles/sous-catégories référencent encore cette catégorie.
func DeleteCategoryHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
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
		if err := repo.DeleteCategory(r.Context(), id); err != nil {
			if errors.Is(err, repository.ErrCategoryNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "CATEGORY_NOT_FOUND", "catégorie introuvable", nil), requestID)
				return
			}
			if errors.Is(err, repository.ErrCategoryInUse) {
				apperror.Write(w, apperror.New(apperror.KindConflict, "CATEGORY_IN_USE",
					"catégorie utilisée par des transactions, des règles ou des sous-catégories", nil), requestID)
				return
			}
			logger.Error("categories: suppression échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, map[string]string{"status": "deleted"})
	}
}
