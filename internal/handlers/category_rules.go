// category_rules.go implémente le CRUD de /api/v1/category-rules et la
// preview (POST /api/v1/category-rules/preview, jalon V2).
package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/rules"
)

// amountPattern valide un décimal NUMERIC(14,2)-like POSITIF côté handler
// (400 explicite plutôt qu'une erreur SQL opaque en 500 sur un format
// invalide). Positif SEULEMENT — F2, revue adversariale du 2026-08-03 :
// amount_min/amount_max sont comparés à la VALEUR ABSOLUE du montant de la
// transaction (cf. internal/services/rules/rules.go), un signe négatif
// saisi ici n'aurait donc aucun sens ("montant absolu ≥ -10" est toujours
// vrai, la borne ne filtre plus rien — un piège silencieux plutôt qu'une
// erreur explicite).
var amountPattern = regexp.MustCompile(`^\d+(\.\d{1,2})?$`)

type categoryRuleRequest struct {
	Priority            int        `json:"priority"`
	CategoryID          uuid.UUID  `json:"category_id"`
	CounterpartyPattern string     `json:"counterparty_pattern,omitempty"`
	DescriptionPattern  string     `json:"description_pattern,omitempty"`
	AmountMin           *string    `json:"amount_min,omitempty"`
	AmountMax           *string    `json:"amount_max,omitempty"`
	AccountID           *uuid.UUID `json:"account_id,omitempty"`
	EntityID            *uuid.UUID `json:"entity_id,omitempty"`
	// IsActive : pointeur pour distinguer "absent" (défaut true, cf.
	// toModel) d'un "false" explicite — POST/PATCH partagent la même forme de
	// corps (PATCH remplace l'intégralité des critères, cf.
	// repository.UpdateCategoryRule), donc un front qui omet ce champ par
	// erreur active la règle plutôt que de la désactiver silencieusement.
	IsActive *bool `json:"is_active,omitempty"`
}

// validate vérifie la forme du corps (category_id requis, montants au format
// NUMERIC(14,2)-like) — écrit directement la réponse 400 et renvoie false si
// invalide, pour un usage en une ligne dans chaque handler.
func (req categoryRuleRequest) validate(w http.ResponseWriter, requestID string) bool {
	if req.CategoryID == uuid.Nil {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "category_id requis", nil), requestID)
		return false
	}
	if req.AmountMin != nil && !amountPattern.MatchString(*req.AmountMin) {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_AMOUNT_MIN", "amount_min invalide (décimal positif attendu, ex. 12.50 — comparé en valeur absolue)", nil), requestID)
		return false
	}
	if req.AmountMax != nil && !amountPattern.MatchString(*req.AmountMax) {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_AMOUNT_MAX", "amount_max invalide (décimal positif attendu, ex. 12.50 — comparé en valeur absolue)", nil), requestID)
		return false
	}
	return true
}

func (req categoryRuleRequest) toModel() models.CategoryRule {
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}
	return models.CategoryRule{
		Priority: req.Priority, CategoryID: req.CategoryID,
		CounterpartyPattern: req.CounterpartyPattern, DescriptionPattern: req.DescriptionPattern,
		AmountMin: req.AmountMin, AmountMax: req.AmountMax,
		AccountID: req.AccountID, EntityID: req.EntityID, IsActive: isActive,
	}
}

// ListCategoryRulesHandler : GET /api/v1/category-rules.
func ListCategoryRulesHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		list, err := repo.ListCategoryRules(r.Context())
		if err != nil {
			logger.Error("category_rules: liste échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if list == nil {
			list = []models.CategoryRule{}
		}
		writeData(w, list)
	}
}

// CreateCategoryRuleHandler : POST /api/v1/category-rules.
func CreateCategoryRuleHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		var req categoryRuleRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		if !req.validate(w, requestID) {
			return
		}
		rule, err := repo.CreateCategoryRule(r.Context(), req.toModel())
		if err != nil {
			logger.Error("category_rules: création échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne (category_id/account_id/entity_id valides ?)", err), requestID)
			return
		}
		writeData(w, rule)
	}
}

// UpdateCategoryRuleHandler : PATCH /api/v1/category-rules/{id} — remplace
// l'intégralité des critères (cf. repository.UpdateCategoryRule).
func UpdateCategoryRuleHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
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
		var req categoryRuleRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		if !req.validate(w, requestID) {
			return
		}
		if err := repo.UpdateCategoryRule(r.Context(), id, req.toModel()); err != nil {
			if errors.Is(err, repository.ErrCategoryRuleNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "CATEGORY_RULE_NOT_FOUND", "règle introuvable", nil), requestID)
				return
			}
			logger.Error("category_rules: mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		rule, err := repo.GetCategoryRule(r.Context(), id)
		if err != nil {
			logger.Error("category_rules: relecture après mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, rule)
	}
}

// DeleteCategoryRuleHandler : DELETE /api/v1/category-rules/{id}.
func DeleteCategoryRuleHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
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
		if err := repo.DeleteCategoryRule(r.Context(), id); err != nil {
			if errors.Is(err, repository.ErrCategoryRuleNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "CATEGORY_RULE_NOT_FOUND", "règle introuvable", nil), requestID)
				return
			}
			logger.Error("category_rules: suppression échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, map[string]string{"status": "deleted"})
	}
}

const previewSampleSize = 10

type previewSample struct {
	ID           uuid.UUID `json:"id"`
	AccountID    uuid.UUID `json:"account_id"`
	Counterparty string    `json:"counterparty,omitempty"`
	Description  string    `json:"description,omitempty"`
	Amount       string    `json:"amount"`
}

type previewResponse struct {
	MatchedCount int             `json:"matched_count"`
	Sample       []previewSample `json:"sample"`
}

// PreviewCategoryRuleHandler : POST /api/v1/category-rules/preview — évalue
// une définition de règle (jamais enregistrée) contre TOUT l'historique de
// transactions, en réutilisant EXACTEMENT rules.Matches (même logique que le
// moteur réel appliqué en production) — sert l'UX "créer une règle depuis
// une transaction" (spec V2) : l'utilisateur voit l'impact avant de valider.
func PreviewCategoryRuleHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		var req categoryRuleRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		if !req.validate(w, requestID) {
			return
		}
		draft := req.toModel()

		candidates, err := repo.ListTransactionsForPreview(r.Context())
		if err != nil {
			logger.Error("category_rules: preview — liste transactions échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		resp := previewResponse{Sample: []previewSample{}}
		for _, c := range candidates {
			txn := rules.Transaction{AccountID: c.AccountID, EntityID: c.EntityID, Counterparty: c.Counterparty, Description: c.Description, Amount: c.Amount}
			if !rules.Matches(txn, draft) {
				continue
			}
			resp.MatchedCount++
			if len(resp.Sample) < previewSampleSize {
				resp.Sample = append(resp.Sample, previewSample{
					ID: c.ID, AccountID: c.AccountID, Counterparty: c.Counterparty, Description: c.Description, Amount: c.Amount,
				})
			}
		}
		writeData(w, resp)
	}
}

func ExportCategoryRulesHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		list, err := repo.ExportCategoryRules(r.Context())
		if err != nil {
			logger.Error("export des règles", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "export impossible", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if list == nil {
			list = []models.CategoryRuleTransfer{}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="rules.json"`)
		json.NewEncoder(w).Encode(list)
	}
}

// L'export peut contenir des bornes signées issues d'anciennes règles SQL.
var transferAmount = regexp.MustCompile(`^-?[0-9]{1,12}([.][0-9]{1,2})?$`)

func ImportCategoryRulesHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		var list []models.CategoryRuleTransfer
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&list) != nil || list == nil || dec.Decode(new(any)) != io.EOF {
			validationError(w, r, "Fichier de règles JSON invalide.")
			return
		}
		for _, item := range list {
			if item.CategorySlug == "" || item.Priority < -2147483648 || item.Priority > 2147483647 ||
				(item.AmountMin != nil && !transferAmount.MatchString(*item.AmountMin)) || (item.AmountMax != nil && !transferAmount.MatchString(*item.AmountMax)) {
				validationError(w, r, "Catégorie, priorité ou montant invalide.")
				return
			}
		}
		created, err := repo.ImportCategoryRules(r.Context(), list)
		if errors.Is(err, repository.ErrRuleReference) {
			validationError(w, r, err.Error())
			return
		}
		if err != nil {
			logger.Error("import des règles", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "import impossible", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]int{"created": created, "skipped": len(list) - created})
	}
}
