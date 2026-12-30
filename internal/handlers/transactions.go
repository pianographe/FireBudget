package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
)

// dateOnlyLayout est le format attendu pour les query params from/to (spec :
// filtres de période sur GET /api/v1/transactions).
const dateOnlyLayout = "2006-01-02"

type listMeta struct {
	Total   int64 `json:"total"`
	Page    int   `json:"page"`
	PerPage int   `json:"per_page"`
}

type transactionsEnvelope struct {
	Data any      `json:"data"`
	Meta listMeta `json:"meta"`
}

// ListTransactionsHandler : GET /api/v1/transactions?page&per_page=50&account_id&from&to&q.
func ListTransactionsHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}

		q := r.URL.Query()
		filter := repository.TransactionFilter{
			Query:   q.Get("q"),
			Page:    atoiOr(q.Get("page"), 1),
			PerPage: atoiOr(q.Get("per_page"), 50),
		}
		if v := q.Get("account_id"); v != "" {
			id, err := uuid.Parse(v)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ACCOUNT_ID", "account_id invalide", nil), requestID)
				return
			}
			filter.AccountID = &id
		}
		if v := q.Get("from"); v != "" {
			t, err := time.Parse(dateOnlyLayout, v)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_FROM", "from invalide (YYYY-MM-DD)", nil), requestID)
				return
			}
			filter.From = &t
		}
		if v := q.Get("to"); v != "" {
			t, err := time.Parse(dateOnlyLayout, v)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_TO", "to invalide (YYYY-MM-DD)", nil), requestID)
				return
			}
			filter.To = &t
		}
		// needs_review (V2) : onglet "À revoir" du front /transactions.
		if v := q.Get("needs_review"); v != "" {
			nr, err := strconv.ParseBool(v)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_NEEDS_REVIEW", "needs_review invalide (true/false)", nil), requestID)
				return
			}
			filter.NeedsReview = &nr
		}
		// entity (2026-08-06, LOT B) : segmented control Tous/Perso/Pro du front.
		if v := q.Get("entity"); v != "" {
			if v != "perso" && v != "sasu" {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ENTITY", "entity invalide (perso|sasu)", nil), requestID)
				return
			}
			filter.Entity = v
		}

		page, err := repo.ListTransactions(r.Context(), filter)
		if err != nil {
			logger.Error("transactions: liste échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		data := page.Data
		if data == nil {
			data = []repository.TransactionSummary{} // jamais null en JSON, cf. convention front (voir aussi F4 dans admin.go)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(transactionsEnvelope{
			Data: data,
			// F2 : Page/PerPage viennent du repository (valeurs RÉELLEMENT
			// appliquées après bornage), jamais des valeurs brutes de filter —
			// un per_page hors bornes en entrée doit se refléter borné en meta.
			Meta: listMeta{Total: page.Total, Page: page.Page, PerPage: page.PerPage},
		})
	}
}

// ListAccountsHandler : GET /api/v1/accounts.
func ListAccountsHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		accounts, err := repo.ListAccounts(r.Context())
		if err != nil {
			logger.Error("accounts: liste échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if accounts == nil {
			accounts = []models.Account{}
		}
		writeData(w, accounts)
	}
}

// UpdateAccountHandler : PATCH /api/v1/accounts/{id} — renommage convivial
// (2026-08-06, LOT B). N'existait pas avant ce jalon malgré la mention
// "existe déjà" dans l'énoncé (vérifié par grep sur le dépôt avant d'écrire
// ce handler, même divergence que PATCH /transactions/{id} en V2) — créé
// avec le comportement attendu : {name} requis et non vide.
func UpdateAccountHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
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
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "name requis (non vide)", nil), requestID)
			return
		}
		if err := repo.UpdateAccountName(r.Context(), id, strings.TrimSpace(req.Name)); err != nil {
			if errors.Is(err, repository.ErrAccountNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "ACCOUNT_NOT_FOUND", "compte introuvable", nil), requestID)
				return
			}
			logger.Error("accounts: renommage échoué", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		account, err := repo.GetAccount(r.Context(), id)
		if err != nil {
			logger.Error("accounts: relecture après renommage échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, account)
	}
}

// PatchTransactionHandler : PATCH /api/v1/transactions/{id} — catégorisation
// MANUELLE (spec V2). N'existait pas avant V2 malgré la mention "existe déjà"
// dans l'énoncé du jalon — vérifié par grep sur le dépôt avant d'écrire ce
// fichier, créé ici avec le comportement décrit : categorized_by='manual' et
// needs_review=false si category_id est fourni (non nil) ; categorized_by
// repasse à NULL et needs_review=true si category_id est explicitement `null`.
// rule_id est toujours remis à NULL (un choix manuel écrase un classement
// automatique antérieur, cf. repository.UpdateTransactionManualCategory).
//
// Décodage en deux temps (map[string]json.RawMessage puis unmarshal ciblé) :
// un simple `**uuid.UUID` ne suffit PAS à distinguer "clé absente" de "clé
// présente avec la valeur JSON `null`" — encoding/json positionne le pointeur
// de plus haut niveau du champ à nil dans LES DEUX cas (règle documentée :
// "Unmarshal sets the pointer to nil" dès que le littéral JSON est `null`,
// sans jamais allouer l'indirection intermédiaire). Vérifier la présence de
// la clé dans la map brute est la seule façon fiable de faire cette
// distinction, nécessaire ici (spec V2 explicite sur le comportement de
// `category_id: null`).
func PatchTransactionHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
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
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		rawCategoryID, present := raw["category_id"]
		if !present {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "category_id requis (valeur ou null)", nil), requestID)
			return
		}
		var categoryID *uuid.UUID
		if string(rawCategoryID) != "null" {
			var catUUID uuid.UUID
			if err := json.Unmarshal(rawCategoryID, &catUUID); err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "category_id invalide", nil), requestID)
				return
			}
			categoryID = &catUUID
		}

		tx, err := repo.UpdateTransactionManualCategory(r.Context(), id, categoryID)
		if err != nil {
			if errors.Is(err, repository.ErrTransactionNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "TRANSACTION_NOT_FOUND", "transaction introuvable", nil), requestID)
				return
			}
			logger.Error("transactions: catégorisation manuelle échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne (category_id valide ?)", err), requestID)
			return
		}
		writeData(w, tx)
	}
}

// UnpairTransactionHandler : POST /api/v1/transactions/{id}/unpair (M3, revue
// adversariale) — dissocie une paire de virement interne détectée à tort.
// NULLe transfer_peer_id sur les DEUX jambes ; la transaction {id} repasse
// non catégorisée (needs_review=true) ; l'AUTRE jambe garde sa catégorie
// "virement interne" mais perd son lien (recatégorisable normalement dès que
// le lien est coupé). Un faux positif ne doit jamais être irréparable depuis
// l'UI.
func UnpairTransactionHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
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
		tx, err := repo.UnpairTransaction(r.Context(), id)
		if err != nil {
			if errors.Is(err, repository.ErrTransactionNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "TRANSACTION_NOT_FOUND", "transaction introuvable", nil), requestID)
				return
			}
			logger.Error("transactions: dissociation échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, tx)
	}
}

// TransactionsStatsHandler : GET /api/v1/transactions/stats?from&to&entity.
func TransactionsStatsHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		q := r.URL.Query()
		var from, to *time.Time
		if v := q.Get("from"); v != "" {
			t, err := time.Parse(dateOnlyLayout, v)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_FROM", "from invalide (YYYY-MM-DD)", nil), requestID)
				return
			}
			from = &t
		}
		if v := q.Get("to"); v != "" {
			t, err := time.Parse(dateOnlyLayout, v)
			if err != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_TO", "to invalide (YYYY-MM-DD)", nil), requestID)
				return
			}
			to = &t
		}
		// entity (2026-08-07, cause 3) : même mécanique qu'entity sur
		// GET /transactions (ListTransactionsHandler).
		entity := q.Get("entity")
		if entity != "" && entity != "perso" && entity != "sasu" {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ENTITY", "entity invalide (perso|sasu)", nil), requestID)
			return
		}

		stats, err := repo.TransactionStats(r.Context(), from, to, entity)
		if err != nil {
			logger.Error("transactions: stats échouées", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		if stats.ByCategory == nil {
			stats.ByCategory = []repository.CategoryStat{}
		}
		writeData(w, stats)
	}
}

// atoiOr parse s en int, ou renvoie fallback si vide/invalide (jamais d'erreur
// 400 pour un paramètre de pagination optionnel — juste le défaut).
func atoiOr(s string, fallback int) int {
	if s == "" {
		return fallback
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return n
}
