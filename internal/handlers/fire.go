// fire.go implémente le CRUD de /api/v1/fire/scenarios, la projection
// (GET /api/v1/fire/projection) et le taux d'épargne
// (GET /api/v1/fire/savings-rate) — jalon V3. Le périmètre FIRE est TOUJOURS
// l'entité "perso" (spec V3 : "le taux d'épargne FIRE = entité perso"),
// jamais un paramètre exposé au client.
package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/fire"
	"github.com/pianographe/firebudget/internal/services/networth"
)

// personalEntitySlug est le périmètre patrimonial du moteur FIRE (spec V3).
const personalEntitySlug = "perso"

// defaultSavingsRateMonths est la fenêtre par défaut de
// GET /api/v1/fire/savings-rate (spec V3 : "?months=24").
const defaultSavingsRateMonths = 24

type fireScenarioRequest struct {
	Name                   string  `json:"name"`
	IsDefault              bool    `json:"is_default"`
	AnnualExpenses         string  `json:"annual_expenses"`
	WithdrawalRate         string  `json:"withdrawal_rate"`
	ExpectedReturn         string  `json:"expected_return"`
	Inflation              string  `json:"inflation"`
	MonthlySavingsOverride *string `json:"monthly_savings_override,omitempty"`
}

func (req fireScenarioRequest) validate(w http.ResponseWriter, requestID string) bool {
	if req.Name == "" || req.AnnualExpenses == "" || req.WithdrawalRate == "" || req.ExpectedReturn == "" || req.Inflation == "" {
		apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY",
			"name, annual_expenses, withdrawal_rate, expected_return, inflation requis", nil), requestID)
		return false
	}
	return true
}

func (req fireScenarioRequest) toModel() models.FireScenario {
	return models.FireScenario{
		Name: req.Name, IsDefault: req.IsDefault, AnnualExpenses: req.AnnualExpenses,
		WithdrawalRate: req.WithdrawalRate, ExpectedReturn: req.ExpectedReturn, Inflation: req.Inflation,
		MonthlySavingsOverride: req.MonthlySavingsOverride,
	}
}

// ListFireScenariosHandler : GET /api/v1/fire/scenarios.
func ListFireScenariosHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		list, err := repo.ListFireScenarios(r.Context())
		if err != nil {
			logger.Error("fire: liste scénarios échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if list == nil {
			list = []models.FireScenario{}
		}
		writeData(w, list)
	}
}

// CreateFireScenarioHandler : POST /api/v1/fire/scenarios.
func CreateFireScenarioHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		var req fireScenarioRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		if !req.validate(w, requestID) {
			return
		}
		sc, err := repo.CreateFireScenario(r.Context(), req.toModel())
		if err != nil {
			logger.Error("fire: création scénario échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, sc)
	}
}

// UpdateFireScenarioHandler : PATCH /api/v1/fire/scenarios/{id}.
func UpdateFireScenarioHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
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
		var req fireScenarioRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY", "corps JSON invalide", nil), requestID)
			return
		}
		if !req.validate(w, requestID) {
			return
		}
		if err := repo.UpdateFireScenario(r.Context(), id, req.toModel()); err != nil {
			if errors.Is(err, repository.ErrFireScenarioNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "FIRE_SCENARIO_NOT_FOUND", "scénario introuvable", nil), requestID)
				return
			}
			logger.Error("fire: mise à jour scénario échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		sc, err := repo.GetFireScenario(r.Context(), id)
		if err != nil {
			logger.Error("fire: relecture après mise à jour échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, sc)
	}
}

// DeleteFireScenarioHandler : DELETE /api/v1/fire/scenarios/{id}.
func DeleteFireScenarioHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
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
		if err := repo.DeleteFireScenario(r.Context(), id); err != nil {
			if errors.Is(err, repository.ErrFireScenarioNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "FIRE_SCENARIO_NOT_FOUND", "scénario introuvable", nil), requestID)
				return
			}
			logger.Error("fire: suppression scénario échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		writeData(w, map[string]string{"status": "deleted"})
	}
}

// projectionResponse enveloppe fire.ProjectionResult des informations
// nécessaires à l'affichage (spec V3 : "nombre FIRE + progression (jauge)")
// sans les faire porter par le type PUR fire.ProjectionResult (qui n'a pas
// accès au patrimoine ni au scénario).
type projectionResponse struct {
	fire.ProjectionResult
	Scenario       models.FireScenario `json:"scenario"`
	CurrentCapital string              `json:"current_capital"`
	Progression    float64             `json:"progression"`
	// SavingsExcludedCount (G1, correctif review V3) : nombre de transactions
	// non-EUR exclues du calcul de l'épargne mensuelle moyenne observée
	// (uniquement pertinent quand le scénario N'A PAS de
	// monthly_savings_override — sinon toujours 0, aucune transaction n'est
	// même consultée) — affiché en petit sur /fire, jamais silencieux.
	SavingsExcludedCount int `json:"savings_excluded_count"`
}

// FireProjectionHandler : GET /api/v1/fire/projection?scenario_id=... — sans
// scenario_id, utilise le scénario par défaut (GetDefaultFireScenario).
// Capital initial = actifs liquides consolidés perso (comptes + assets
// is_liquid, spec V3) ; épargne mensuelle = MonthlySavingsOverride du
// scénario si posé, sinon moyenne des 12 derniers mois observés
// (fire.AverageLast12 sur fire.MonthlyNetFlow).
func FireProjectionHandler(repo PatrimonyRepo, netWorth NetWorthComputer, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil || netWorth == nil) {
			return
		}

		var scenario *models.FireScenario
		var err error
		if idParam := r.URL.Query().Get("scenario_id"); idParam != "" {
			id, parseErr := uuid.Parse(idParam)
			if parseErr != nil {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "scenario_id invalide", nil), requestID)
				return
			}
			scenario, err = repo.GetFireScenario(r.Context(), id)
		} else {
			scenario, err = repo.GetDefaultFireScenario(r.Context())
		}
		if err != nil {
			if errors.Is(err, repository.ErrFireScenarioNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "FIRE_SCENARIO_NOT_FOUND", "scénario introuvable (aucun scénario par défaut posé ?)", nil), requestID)
				return
			}
			logger.Error("fire: lecture scénario échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		persoID, err := repo.GetEntityBySlug(r.Context(), personalEntitySlug)
		if err != nil {
			logger.Error("fire: résolution entité perso échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		now := time.Now()
		netWorthResult, err := netWorth.Compute(r.Context(), now)
		if err != nil {
			logger.Error("fire: calcul patrimoine échoué", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		liquidCapital := networth.LiquidTotal(netWorthResult.ByEntity[persoID])

		monthlySavings, excludedCount, err := resolveMonthlySavings(r, repo, scenario, persoID, now)
		if err != nil {
			logger.Error("fire: calcul épargne mensuelle observée échoué", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		annualExpenses, err1 := strconv.ParseFloat(scenario.AnnualExpenses, 64)
		withdrawalRate, err2 := strconv.ParseFloat(scenario.WithdrawalRate, 64)
		expectedReturn, err3 := strconv.ParseFloat(scenario.ExpectedReturn, 64)
		inflation, err4 := strconv.ParseFloat(scenario.Inflation, 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "paramètres de scénario illisibles", nil), requestID)
			return
		}

		result, err := fire.Project(liquidCapital, monthlySavings, expectedReturn, inflation, withdrawalRate, annualExpenses, now)
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_SCENARIO", err.Error(), err), requestID)
			return
		}

		fireNumber, _ := strconv.ParseFloat(result.FireNumber, 64)
		progression, _ := fire.Progression(liquidCapital, fireNumber)

		writeData(w, projectionResponse{
			ProjectionResult:     result,
			Scenario:             *scenario,
			CurrentCapital:       strconv.FormatFloat(liquidCapital, 'f', 2, 64),
			Progression:          progression,
			SavingsExcludedCount: excludedCount,
		})
	}
}

// resolveMonthlySavings applique l'override du scénario s'il est posé, sinon
// calcule la moyenne des 12 derniers mois observés (spec V3). excludedCount
// (G1) est toujours 0 quand un override est posé (aucune transaction
// consultée dans ce cas).
func resolveMonthlySavings(r *http.Request, repo PatrimonyRepo, scenario *models.FireScenario, persoID uuid.UUID, now time.Time) (savings float64, excludedCount int, err error) {
	if scenario.MonthlySavingsOverride != nil {
		v, err := strconv.ParseFloat(*scenario.MonthlySavingsOverride, 64)
		if err != nil {
			return 0, 0, err
		}
		return v, 0, nil
	}
	// F2 (correctif review V3) : fenêtre bornée au 1er du mois — sans ça, le
	// premier mois de la fenêtre serait TRONQUÉ (ex. "aujourd'hui" le 15,
	// -12 mois -> le 15 du mois N-12, les transactions du 1er au 14 de ce
	// mois-là seraient exclues alors qu'il s'agit d'un mois par ailleurs
	// complet), sous-estimant sa contribution à la moyenne observée.
	from := startOfMonth(now.AddDate(0, -12, 0))
	txns, excluded, err := repo.ListSavingsTransactions(r.Context(), persoID, from)
	if err != nil {
		return 0, 0, err
	}
	return fire.AverageLast12(fire.MonthlyNetFlow(txns)), excluded, nil
}

// startOfMonth renvoie le 1er jour du mois de t, à minuit (F2, correctif
// review V3) — jamais un mois de fenêtre tronqué en milieu de mois.
func startOfMonth(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}

// savingsRateResponse enveloppe la série de taux d'épargne du compteur de
// transactions non-EUR exclues (G1, correctif review V3) — jamais un tableau
// nu qui masquerait silencieusement des transactions ignorées.
type savingsRateResponse struct {
	Points        []fire.SavingsRatePoint `json:"points"`
	ExcludedCount int                     `json:"excluded_count"`
}

// FireSavingsRateHandler : GET /api/v1/fire/savings-rate?months=24.
func FireSavingsRateHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}
		months := atoiOr(r.URL.Query().Get("months"), defaultSavingsRateMonths)
		if months <= 0 {
			months = defaultSavingsRateMonths
		}

		persoID, err := repo.GetEntityBySlug(r.Context(), personalEntitySlug)
		if err != nil {
			logger.Error("fire: résolution entité perso échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		// F2 : fenêtre bornée au 1er du mois — cf. commentaire de startOfMonth.
		from := startOfMonth(time.Now().AddDate(0, -months, 0))
		txns, excluded, err := repo.ListSavingsTransactions(r.Context(), persoID, from)
		if err != nil {
			logger.Error("fire: liste transactions taux d'épargne échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		points := fire.SavingsRate(txns)
		for _, p := range points {
			if p.ReimbursementClamped {
				logger.Warn("fire: dépense nette plafonnée à 0 (remboursements > dépenses ce mois-ci)", "month", p.Month)
			}
		}
		writeData(w, savingsRateResponse{Points: points, ExcludedCount: excluded})
	}
}
