package fx

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/middleware"
)

// JobNameFxRefresh est le nom de job tracé dans job_runs (spec V2 : "job
// scheduler fx_refresh 07:00 quotidien + au boot si table vide").
const JobNameFxRefresh = "fx_refresh"

// referenceBase est la devise de référence interrogée auprès de Frankfurter
// (spec V2 : "base=devise, quote=EUR" en base — fire ne convertit que
// vers/depuis l'euro en V2).
const referenceBase = "EUR"

// dateLayout est le format ISO renvoyé par Frankfurter pour "date".
const dateLayout = "2006-01-02"

// APIClient est le sous-ensemble de *Client dont Runner a besoin — interface
// étroite, injectable dans les tests (pattern sync.EBClient).
type APIClient interface {
	Latest(ctx context.Context, base string) (*LatestResponse, error)
}

// Repository est le sous-ensemble de repository.Store dont Runner a besoin.
type Repository interface {
	UpsertFxRate(ctx context.Context, rateDate time.Time, base, quote, rate, source string) error
	CountFxRates(ctx context.Context) (int64, error)
	StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error)
	FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error
}

// Runner orchestre le rafraîchissement des taux de change — même partition
// Prepare(synchrone, rapide)/execute(potentiellement lent) que
// internal/services/sync.Runner, pour s'intégrer identiquement au scheduler.
type Runner struct {
	Repo   Repository
	Client APIClient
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
// closure qui exécute le travail réel (appel réseau Frankfurter).
func (r *Runner) PrepareScheduled(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
	jobID, err := r.Repo.StartJobRun(ctx, JobNameFxRefresh)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("fx: démarrage job_run: %w", err)
	}
	exec := func(execCtx context.Context) error { return r.execute(execCtx, jobID) }
	return jobID, exec, nil
}

// RunScheduled est l'équivalent SYNCHRONE de PrepareScheduled (tests, boot
// si la table fx_rates est vide — cf. cmd/server/main.go).
func (r *Runner) RunScheduled(ctx context.Context) error {
	_, exec, err := r.PrepareScheduled(ctx)
	if err != nil {
		return err
	}
	return exec(ctx)
}

// refreshStats est le contenu JSON de job_runs.stats pour le job fx_refresh.
type refreshStats struct {
	RateDate       string  `json:"rate_date"`
	RatesUpserted  int     `json:"rates_upserted"`
	DurationSecond float64 `json:"duration_seconds"`
}

func (r *Runner) execute(ctx context.Context, jobID uuid.UUID) error {
	start := r.now()

	resp, err := r.Client.Latest(ctx, referenceBase)
	if err != nil {
		r.finish(ctx, jobID, start, refreshStats{}, err)
		return err
	}

	rateDate, err := time.Parse(dateLayout, resp.Date)
	if err != nil {
		wrapped := fmt.Errorf("fx: date de taux illisible %q: %w", resp.Date, err)
		r.finish(ctx, jobID, start, refreshStats{}, wrapped)
		return wrapped
	}

	upserted := 0
	for currency, apiRate := range resp.Rates {
		if apiRate <= 0 {
			// Défensif : Frankfurter n'a jamais renvoyé une valeur <= 0 en
			// pratique, mais diviser par une telle valeur produirait un taux
			// aberrant (ou une division par zéro) — sauté, jamais une panique.
			r.logger().Warn("fx: taux Frankfurter non exploitable, ignoré", "currency", currency, "rate", apiRate)
			continue
		}
		// Frankfurter (base=EUR) renvoie "combien d'unités de currency pour 1
		// EUR" (ex. USD:1.1485 -> 1 EUR = 1.1485 USD). fx_rates stocke
		// (base=devise, quote=EUR, rate) au sens "1 unité de base vaut `rate`
		// unités de quote" (spec V2 : "base=devise, quote=EUR") — donc l'inverse
		// de la valeur Frankfurter : rate = 1 / apiRate (1 USD = 1/1.1485 EUR).
		rate := 1 / apiRate
		rateStr := strconv.FormatFloat(rate, 'f', 8, 64) // NUMERIC(16,8)

		if err := r.Repo.UpsertFxRate(ctx, rateDate, currency, referenceBase, rateStr, "ecb"); err != nil {
			wrapped := fmt.Errorf("fx: upsert taux %s: %w", currency, err)
			r.finish(ctx, jobID, start, refreshStats{RateDate: resp.Date, RatesUpserted: upserted}, wrapped)
			return wrapped
		}
		upserted++
	}

	stats := refreshStats{RateDate: resp.Date, RatesUpserted: upserted}
	r.finish(ctx, jobID, start, stats, nil)

	middleware.FxRatesCount.Set(float64(upserted))
	r.logger().Info("fx: rafraîchissement terminé", "job_id", jobID, "rate_date", resp.Date, "rates_upserted", upserted)
	return nil
}

func (r *Runner) finish(ctx context.Context, jobID uuid.UUID, start time.Time, stats refreshStats, execErr error) {
	stats.DurationSecond = r.now().Sub(start).Seconds()
	statsJSON, marshalErr := json.Marshal(stats)
	if marshalErr != nil {
		r.logger().Error("fx: encodage stats job_run échoué", "err", marshalErr)
	}
	status := "success"
	errMsg := ""
	if execErr != nil {
		status = "error"
		errMsg = execErr.Error()
		r.logger().Error("fx: rafraîchissement échoué", "job_id", jobID, "err", execErr)
	}
	if err := r.Repo.FinishJobRun(ctx, jobID, status, errMsg, statsJSON); err != nil {
		r.logger().Error("fx: clôture job_run échouée", "job_id", jobID, "err", err)
	}
}
