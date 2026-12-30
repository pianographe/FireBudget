package tax

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/scheduler"
)

// JobNameTaxProvisionsEstimate est le nom de job tracé dans job_runs (spec V3 :
// "job tax_provisions_estimate mensuel le 2 à 05:00").
const JobNameTaxProvisionsEstimate = "tax_provisions_estimate"

// sasuEntitySlug est le slug de l'entité SASU (posé par le seed 001) — la
// fiscalité pro (TVA, IS) ne concerne que cette entité, jamais "perso".
const sasuEntitySlug = "sasu"

// Catégories dont ce job additionne les montants signés : "ca"/"frais-pro"
// viennent du seed 002 (V0), "remuneration" du seed 007 (V3, correctif —
// catégorie créée à la main via l'API pendant le rodage V2, en PRODUCTION
// avant même d'être versionnée par une migration ; ~26 transactions SASU +
// 2 category_rules y pointent déjà — jamais "salaire", qui est la catégorie
// distincte utilisée côté PERSO pour le salaire reçu, sans rapport avec la
// rémunération versée par la SASU).
const (
	categoryCA           = "ca"
	categoryFraisPro     = "frais-pro"
	categoryRemuneration = "remuneration"
)

// isDueMonthsAfterYearEnd est le nombre de mois après la clôture de l'exercice
// civil (31/12) à partir duquel le solde d'IS est présumé dû — approximation
// documentée (le "15 mai suivant" usuel pour un exercice calendaire en France),
// PAS un calcul fiscal certifié (cf. package doc : ces provisions sont des
// ESTIMATIONS pour un tableau de bord personnel, "la comptabilité fait foi").
const isDueMonthsAfterYearEnd = 4 // + 15 jours, cf. isDueExtraDays
const isDueExtraDays = 15

// Repository est le sous-ensemble de repository.Store dont Runner a besoin.
type Repository interface {
	GetSettings(context.Context) (map[string]string, error)
	ListTaxProvisions(context.Context, *uuid.UUID) ([]models.TaxProvision, error)
	DeleteComputedTaxProvisions(context.Context, uuid.UUID, string, bool) (int64, error)
	ListVATPaymentCandidates(context.Context, uuid.UUID, time.Time, time.Time) ([]repository.VATPaymentCandidate, error)
	MarkTaxProvisionPaid(context.Context, uuid.UUID, time.Time, string, uuid.UUID) error
	GetEntityBySlug(ctx context.Context, slug string) (uuid.UUID, error)
	SumAmountByCategorySlug(ctx context.Context, entityID uuid.UUID, categorySlug string, from, to time.Time) (string, error)
	UpsertComputedTaxProvision(ctx context.Context, entityID uuid.UUID, kind string, periodStart, periodEnd time.Time, amount string, dueDate time.Time) (applied bool, err error)
	StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error)
	FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error
}

// Runner exécute le job tax_provisions_estimate — même partition
// Prepare/execute que les autres jobs, même garde "jour du mois" que
// internal/services/liability (le scheduler ne connaît qu'un horaire
// quotidien, pas "le 2 du mois") — SAUF déclenchement manuel forcé (M3,
// correctif review V3, cf. scheduler.IsForced).
//
// Le job reprend les deux mois précédents pour intégrer les écritures tardives.
// Les provisions payées ou ajustées à la main restent protégées par l'upsert.
type Runner struct {
	Repo   Repository
	Logger *slog.Logger
	Now    func() time.Time
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) logger() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

// PrepareScheduled crée immédiatement la ligne job_runs et renvoie une
// closure qui exécute le travail réel. M3 : lit scheduler.IsForced(ctx)
// MAINTENANT (Prepare reçoit encore le ctx "vivant" de l'appelant) et le
// capture dans la closure.
func (r *Runner) PrepareScheduled(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
	forced := scheduler.IsForced(ctx)
	jobID, err := r.Repo.StartJobRun(ctx, JobNameTaxProvisionsEstimate)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("tax: démarrage job_run: %w", err)
	}
	exec := func(execCtx context.Context) error { return r.execute(execCtx, jobID, forced) }
	return jobID, exec, nil
}

// RunScheduled est l'équivalent SYNCHRONE de PrepareScheduled (tests), garde
// "2 du mois" active (jamais forcé).
func (r *Runner) RunScheduled(ctx context.Context) error {
	_, exec, err := r.PrepareScheduled(ctx)
	if err != nil {
		return err
	}
	return exec(ctx)
}

// RunForced est l'équivalent SYNCHRONE d'un déclenchement manuel (tests
// unitaires de execute(forced=true) sans passer par le Scheduler).
func (r *Runner) RunForced(ctx context.Context) error {
	jobID, err := r.Repo.StartJobRun(ctx, JobNameTaxProvisionsEstimate)
	if err != nil {
		return fmt.Errorf("tax: démarrage job_run: %w", err)
	}
	return r.execute(ctx, jobID, true)
}

type estimateStats struct {
	Skipped         bool    `json:"skipped"`
	VATApplied      bool    `json:"vat_applied"`
	CSGApplied      bool    `json:"csg_applied"`
	ISApplied       bool    `json:"is_applied"`
	DurationSeconds float64 `json:"duration_seconds"`
}

func (r *Runner) execute(ctx context.Context, jobID uuid.UUID, forced bool) error {
	start := r.now()
	today := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)

	if !forced && today.Day() != 2 {
		r.finish(ctx, jobID, start, estimateStats{Skipped: true}, nil)
		return nil
	}

	sasuID, err := r.Repo.GetEntityBySlug(ctx, sasuEntitySlug)
	if err != nil {
		wrapped := fmt.Errorf("tax: résolution entité %q: %w", sasuEntitySlug, err)
		r.finish(ctx, jobID, start, estimateStats{}, wrapped)
		return wrapped
	}

	stats := estimateStats{}

	settings, err := r.Repo.GetSettings(ctx)
	if err == nil {
		regime, csg, vat := Rates(settings)
		stats.VATApplied, err = r.estimateVATProvision(ctx, sasuID, today, vat)
		if err == nil {
			obsolete := "is"
			if regime == "is" {
				obsolete = "csg"
			}
			_, err = r.Repo.DeleteComputedTaxProvisions(ctx, sasuID, obsolete, false)
		}
		if err == nil {
			if regime == "is" {
				stats.ISApplied, err = r.estimateISProvision(ctx, sasuID, today)
			} else {
				stats.CSGApplied, err = r.estimateCSGProvision(ctx, sasuID, today, csg)
			}
		}
	}
	r.finish(ctx, jobID, start, stats, err)
	return err
}

func (r *Runner) estimateCSGProvision(ctx context.Context, id uuid.UUID, today time.Time, rate float64) (bool, error) {
	start := time.Date(today.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	total, err := r.Repo.SumAmountByCategorySlug(ctx, id, categoryRemuneration, start, today)
	if err != nil {
		return false, err
	}
	amount, err := strconv.ParseFloat(total, 64)
	if err != nil {
		return false, err
	}
	return r.Repo.UpsertComputedTaxProvision(ctx, id, "csg", start, start.AddDate(1, 0, -1), formatAmount(EstimateCSG(math.Abs(amount), rate)), time.Date(today.Year()+1, 11, 30, 0, 0, 0, 0, time.UTC))
}

func isCalendarMonth(p models.TaxProvision) bool {
	return p.PeriodStart.Day() == 1 && p.PeriodEnd.Format(time.DateOnly) == p.PeriodStart.AddDate(0, 1, -1).Format(time.DateOnly)
}

func (r *Runner) estimateVATProvision(ctx context.Context, id uuid.UUID, today time.Time, rate float64) (bool, error) {
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	// Éviter de recalculer une TVA déjà réglée. La condition SQL protège
	// aussi contre un paiement enregistré pendant le calcul.
	existing, err := r.Repo.ListTaxProvisions(ctx, &id)
	if err != nil {
		return false, err
	}
	paid := map[string]bool{}
	for _, p := range existing {
		if p.Kind == "vat" && p.Status == "paid" && isCalendarMonth(p) {
			paid[p.PeriodStart.Format(time.DateOnly)] = true
		}
	}
	var applied bool
	for i := 0; i < 3; i++ {
		start := month.AddDate(0, -i, 0)
		if paid[start.Format(time.DateOnly)] {
			continue
		}
		end := start.AddDate(0, 1, -1)
		until := end
		if i == 0 {
			until = today
		}
		ca, err := r.Repo.SumAmountByCategorySlug(ctx, id, categoryCA, start, until)
		if err != nil {
			return applied, err
		}
		ttc, err := strconv.ParseFloat(ca, 64)
		if err != nil {
			return applied, err
		}
		ok, err := r.Repo.UpsertComputedTaxProvision(ctx, id, "vat", start, end, formatAmount(EstimateVAT(ttc, rate)), start.AddDate(0, 1, 23))
		if err != nil {
			return applied, err
		}
		applied = applied || ok
	}
	if _, err := r.Repo.DeleteComputedTaxProvisions(ctx, id, "vat", true); err != nil {
		return applied, err
	}
	provisions, err := r.Repo.ListTaxProvisions(ctx, &id)
	if err != nil {
		return applied, err
	}
	for _, p := range provisions {
		if p.Kind != "vat" || p.Status != "open" || !isCalendarMonth(p) {
			continue
		}
		candidates, err := r.Repo.ListVATPaymentCandidates(ctx, id, p.PeriodStart, p.PeriodStart.AddDate(0, 3, 0))
		if err != nil {
			return applied, err
		}
		for _, tx := range candidates {
			period, ok := VATPaymentPeriod(tx.Description)
			if !ok || period.Format(time.DateOnly) != p.PeriodStart.Format(time.DateOnly) {
				continue
			}
			if err := r.Repo.MarkTaxProvisionPaid(ctx, p.ID, tx.BookingDate, strings.TrimPrefix(tx.Amount, "-"), tx.ID); err != nil {
				return applied, err
			}
			break
		}
	}
	return applied, nil
}

func (r *Runner) estimateISProvision(ctx context.Context, sasuID uuid.UUID, today time.Time) (bool, error) {
	yearStart := time.Date(today.Year(), time.January, 1, 0, 0, 0, 0, today.Location())
	yearEnd := time.Date(today.Year(), time.December, 31, 0, 0, 0, 0, today.Location())

	curApplied, err := r.upsertISForPeriod(ctx, sasuID, yearStart, yearEnd, today)
	if err != nil {
		return false, fmt.Errorf("exercice courant: %w", err)
	}

	if today.Month() == time.January {
		prevStart := yearStart.AddDate(-1, 0, 0)
		prevEnd := yearEnd.AddDate(-1, 0, 0)
		if _, err := r.upsertISForPeriod(ctx, sasuID, prevStart, prevEnd, prevEnd); err != nil {
			return curApplied, fmt.Errorf("exercice précédent (clôturé): %w", err)
		}
	}
	return curApplied, nil
}

func (r *Runner) upsertISForPeriod(ctx context.Context, sasuID uuid.UUID, periodStart, periodEnd, sumTo time.Time) (bool, error) {
	ca, err := r.Repo.SumAmountByCategorySlug(ctx, sasuID, categoryCA, periodStart, sumTo)
	if err != nil {
		return false, fmt.Errorf("CA exercice: %w", err)
	}
	frais, err := r.Repo.SumAmountByCategorySlug(ctx, sasuID, categoryFraisPro, periodStart, sumTo)
	if err != nil {
		return false, fmt.Errorf("frais pro exercice: %w", err)
	}
	remuneration, err := r.Repo.SumAmountByCategorySlug(ctx, sasuID, categoryRemuneration, periodStart, sumTo)
	if err != nil {
		return false, fmt.Errorf("rémunérations exercice: %w", err)
	}

	caFloat, err1 := strconv.ParseFloat(ca, 64)
	fraisFloat, err2 := strconv.ParseFloat(frais, 64)
	remunerationFloat, err3 := strconv.ParseFloat(remuneration, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return false, fmt.Errorf("montant illisible (ca=%q frais=%q remuneration=%q)", ca, frais, remuneration)
	}

	// G2 (correctif review V3) : CA/frais sont TTC, ramenés en HT avant
	// combinaison ; la rémunération est nette, soustraite après — cf.
	// EstimateISBase.
	resultat := EstimateISBase(caFloat, fraisFloat, remunerationFloat)
	amount := EstimateIS(resultat)
	dueDate := periodEnd.AddDate(0, isDueMonthsAfterYearEnd, isDueExtraDays)

	applied, err := r.Repo.UpsertComputedTaxProvision(ctx, sasuID, "is", periodStart, periodEnd, formatAmount(amount), dueDate)
	if err != nil {
		return false, err
	}
	if !applied {
		r.logger().Info("tax: provision IS non mise à jour (override humain existant)", "period_start", periodStart, "period_end", periodEnd)
	}
	return applied, nil
}

func formatAmount(v float64) string {
	return strconv.FormatFloat(v, 'f', 2, 64)
}

func (r *Runner) finish(ctx context.Context, jobID uuid.UUID, start time.Time, stats estimateStats, execErr error) {
	stats.DurationSeconds = r.now().Sub(start).Seconds()
	statsJSON, marshalErr := json.Marshal(stats)
	if marshalErr != nil {
		r.logger().Error("tax: encodage stats job_run échoué", "err", marshalErr)
	}
	status := "success"
	errMsg := ""
	if execErr != nil {
		status = "error"
		errMsg = execErr.Error()
		r.logger().Error("tax: estimation échouée", "job_id", jobID, "err", execErr)
	}
	if err := r.Repo.FinishJobRun(ctx, jobID, status, errMsg, statsJSON); err != nil {
		r.logger().Error("tax: clôture job_run échouée", "job_id", jobID, "err", err)
	}
}
