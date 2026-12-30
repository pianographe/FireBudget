// pro.go implémente GET /api/v1/pro/summary (jalon V3) : CA encaissé,
// rémunérations versées, frais professionnels, trésorerie Swan actuelle,
// provisions fiscales ouvertes — TOUJOURS l'entité "sasu". Ce sont des
// estimations. La comptabilité fait foi.
package handlers

import (
	"log/slog"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pianographe/firebudget/internal/services/tax"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
)

// sasuEntitySlug est le périmètre patrimonial de l'écran pro (spec V3).
const sasuEntitySlug = "sasu"

// estimationNotice est la mention obligatoire de tout l'écran pro (spec V3).
const estimationNotice = "Estimations : la source de vérité reste votre comptabilité."

// Catégories dont ce handler additionne les montants (mêmes slugs que
// internal/services/tax.Runner — "remuneration" existe en PRODUCTION depuis
// le rodage V2, seedée par la migration 007 pour les environnements neufs ;
// cf. le commentaire de internal/services/tax.Runner pour le détail).
const (
	proCategoryCA           = "ca"
	proCategoryFraisPro     = "frais-pro"
	proCategoryRemuneration = "remuneration"
)

type proDelta struct {
	Metric     string `json:"metric"`
	Fire       string `json:"fire"`
	Accounting string `json:"accounting"`
	Delta      string `json:"delta"`
}

type proSummaryResponse struct {
	VATRate          string                `json:"vat_rate"`
	TaxRegime        string                `json:"tax_regime"`
	RevenueCAHT      string                `json:"revenue_ca_ht"`
	RevenueCATTC     string                `json:"revenue_ca_ttc"`
	RemunerationBNC  string                `json:"remuneration_bnc"`
	RemunerationIK   string                `json:"remuneration_ik"`
	Provisions       []models.TaxProvision `json:"provisions"`
	Accounting       *accountingResponse   `json:"accounting"`
	Ecarts           []proDelta            `json:"ecarts"`
	Year             int                   `json:"year"`
	RevenueCA        string                `json:"revenue_ca"`
	Remunerations    string                `json:"remunerations"` // valeur absolue versée
	ExpensesPro      string                `json:"expenses_pro"`  // valeur absolue
	SwanTreasury     string                `json:"swan_treasury"`
	OpenProvisions   []models.TaxProvision `json:"open_provisions"`
	EstimationNotice string                `json:"estimation_notice"`
}

// ProSummaryHandler : GET /api/v1/pro/summary?year=2026 (défaut : année
// civile courante).
func ProSummaryHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil) {
			return
		}

		now := time.Now()
		year := atoiOr(r.URL.Query().Get("year"), now.Year())
		yearStart := time.Date(year, time.January, 1, 0, 0, 0, 0, now.Location())
		yearEnd := time.Date(year, time.December, 31, 0, 0, 0, 0, now.Location())

		sasuID, err := repo.GetEntityBySlug(r.Context(), sasuEntitySlug)
		if err != nil {
			logger.Error("pro: résolution entité sasu échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		ca, err := repo.SumAmountByCategorySlug(r.Context(), sasuID, proCategoryCA, yearStart, yearEnd)
		if err != nil {
			logger.Error("pro: somme CA échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		frais, err := repo.SumAmountByCategorySlug(r.Context(), sasuID, proCategoryFraisPro, yearStart, yearEnd)
		if err != nil {
			logger.Error("pro: somme frais pro échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		remuneration, err := repo.SumAmountByCategorySlug(r.Context(), sasuID, proCategoryRemuneration, yearStart, yearEnd)
		if err != nil {
			logger.Error("pro: somme rémunérations échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		ik, err := repo.SumAmountByCategorySlug(r.Context(), sasuID, "indemnites-km", yearStart, yearEnd)
		if err != nil {
			internalFailure(w, r, err)
			return
		}
		settings, err := repo.GetSettings(r.Context())
		if err != nil {
			internalFailure(w, r, err)
			return
		}
		regime, _, vat := tax.Rates(settings)
		rate := settings["vat_rate"]
		if !validRate.MatchString(rate) {
			rate = "0.20"
		}
		snap, err := repo.LatestAccountingSnapshot(r.Context())
		if err != nil {
			internalFailure(w, r, err)
			return
		}
		balances, err := repo.LatestBalanceSnapshotsAsOf(r.Context(), now)
		if err != nil {
			logger.Error("pro: derniers soldes échoués", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		treasury := new(big.Rat)
		for _, b := range balances {
			if b.EntityID != sasuID || b.Currency != "EUR" {
				continue // Swan est EUR uniquement en pratique ; une devise imprévue est ignorée plutôt que mal additionnée
			}
			if v, ok := new(big.Rat).SetString(b.Balance); ok {
				treasury.Add(treasury, v)
			}
		}

		provisions, err := repo.ListTaxProvisions(r.Context(), &sasuID)
		if err != nil {
			logger.Error("pro: liste provisions échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		ttc, err := strconv.ParseFloat(ca, 64)
		if err != nil {
			internalFailure(w, r, err)
			return
		}
		bnc := decimal(remuneration)
		bnc.Abs(bnc)
		km := decimal(ik)
		km.Abs(km)
		out := proSummaryResponse{
			Year:             year,
			TaxRegime:        regime,
			VATRate:          rate,
			RevenueCA:        ca, // Compatibilité avec la page Pro existante.
			RevenueCATTC:     ca,
			RevenueCAHT:      strconv.FormatFloat(tax.HTFromTTC(ttc, vat), 'f', 2, 64),
			RemunerationBNC:  bnc.FloatString(2),
			RemunerationIK:   km.FloatString(2),
			Remunerations:    new(big.Rat).Add(bnc, km).FloatString(2),
			ExpensesPro:      absDecimalString(frais),
			SwanTreasury:     treasury.FloatString(2),
			Provisions:       []models.TaxProvision{},
			OpenProvisions:   []models.TaxProvision{},
			Accounting:       accountingView(snap),
			Ecarts:           []proDelta{},
			EstimationNotice: estimationNotice,
		}
		vatDue := new(big.Rat)
		for _, p := range provisions {
			if p.PeriodStart.Year() == year {
				out.Provisions = append(out.Provisions, p)
			}
			if p.Status == "open" {
				out.OpenProvisions = append(out.OpenProvisions, p)
				if p.Kind == "vat" {
					vatDue.Add(vatDue, decimal(p.Amount))
				}
			}
		}
		if h := out.Accounting; h != nil {
			revenue := new(big.Rat)
			for _, m := range h.MonthlyRevenueHT {
				if strings.HasPrefix(m.Month, strconv.Itoa(year)+"-") {
					revenue.Add(revenue, decimal(m.Amount))
				}
			}
			compare := func(metric, fire, accounting string) {
				delta := new(big.Rat).Sub(decimal(fire), decimal(accounting))
				out.Ecarts = append(out.Ecarts, proDelta{metric, fire, accounting, delta.FloatString(2)})
			}
			if strings.HasPrefix(h.ExtractedAt, strconv.Itoa(year)+"-") {
				compare("ca_ht", out.RevenueCAHT, revenue.FloatString(2))
				compare("bnc", out.RemunerationBNC, h.BNC)
				compare("ik", out.RemunerationIK, h.IK)
			}
			if year == now.Year() {
				compare("balance", out.SwanTreasury, h.Balance)
				compare("vat_due", vatDue.FloatString(2), h.VATDue)
			}
		}
		writeData(w, out)
	}
}

// Les valeurs proviennent des colonnes NUMERIC ou des conversions de centimes.
func decimal(value string) *big.Rat {
	v, ok := new(big.Rat).SetString(value)
	if !ok {
		slog.Warn("pro: montant décimal invalide, remplacé par zéro")
		return new(big.Rat)
	}
	return v
}

// absDecimalString renvoie la valeur absolue d'un décimal signé représenté en
// string (frais/rémunérations sont enregistrés en négatif, cf. convention
// débit/crédit du reste de fire — affichés en positif pour l'utilisateur,
// "montant dépensé"/"montant versé", pas un signe comptable brut).
func absDecimalString(s string) string {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return s
	}
	if v < 0 {
		v = -v
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}
