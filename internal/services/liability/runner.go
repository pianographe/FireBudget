// Package liability porte le job planifié qui snapshote mensuellement le
// capital restant dû de chaque crédit (jalon V3) — calcul par échéancier
// (internal/services/fire.RemainingPrincipalAt), jamais une valeur saisie à
// la main (cf. l'override manuel séparé, POST /api/v1/liabilities/{id}/snapshots,
// qui pose source='manual' et est protégé de tout écrasement par ce job,
// cf. repository.UpsertLiabilitySnapshot).
package liability

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/services/fire"
	"github.com/pianographe/firebudget/internal/services/scheduler"
)

// JobNameLiabilitySnapshot est le nom de job tracé dans job_runs (spec V3 :
// "job liability_snapshot le 1er du mois 04:30").
const JobNameLiabilitySnapshot = "liability_snapshot"

// Repository est le sous-ensemble de repository.Store dont Runner a besoin.
type Repository interface {
	ListLiabilities(ctx context.Context) ([]models.Liability, error)
	UpsertLiabilitySnapshot(ctx context.Context, liabilityID uuid.UUID, date time.Time, remainingPrincipal, source string) (*models.LiabilitySnapshot, error)
	StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error)
	FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error
}

// Runner exécute le job liability_snapshot — même partition
// Prepare/execute que les autres jobs planifiés (cf. internal/services/fx).
//
// Le scheduler interne (internal/services/scheduler) ne connaît qu'un
// horaire quotidien HH:MM, pas "le 1er du mois" : Runner est donc appelé
// TOUS les jours à l'horaire planifié (04:30, cf. cmd/server/main.go) et
// n'agit RÉELLEMENT que si le jour du mois est 1 — les autres jours,
// execute constate le non-jour et clôture le job_run en succès avec des
// stats "skipped" explicites, jamais un job_run silencieusement absent qui
// laisserait croire à une panne.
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
// closure qui exécute le travail réel. M3 (correctif review V3) : lit
// scheduler.IsForced(ctx) MAINTENANT (Prepare reçoit encore le ctx "vivant"
// de l'appelant, cf. commentaire de forceKey) et le capture dans la closure —
// un déclenchement manuel (TriggerNow) bypass la garde "1er du mois",
// jamais le ticker planifié.
func (r *Runner) PrepareScheduled(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
	forced := scheduler.IsForced(ctx)
	jobID, err := r.Repo.StartJobRun(ctx, JobNameLiabilitySnapshot)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("liability: démarrage job_run: %w", err)
	}
	exec := func(execCtx context.Context) error { return r.execute(execCtx, jobID, forced) }
	return jobID, exec, nil
}

// RunScheduled est l'équivalent SYNCHRONE de PrepareScheduled (tests), garde
// "1er du mois" active (jamais forcé) — cf. RunForced pour le contraire.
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
	jobID, err := r.Repo.StartJobRun(ctx, JobNameLiabilitySnapshot)
	if err != nil {
		return fmt.Errorf("liability: démarrage job_run: %w", err)
	}
	return r.execute(ctx, jobID, true)
}

type snapshotStats struct {
	Skipped         bool    `json:"skipped"`
	LiabilitiesDone int     `json:"liabilities_done"`
	DurationSeconds float64 `json:"duration_seconds"`
}

func (r *Runner) execute(ctx context.Context, jobID uuid.UUID, forced bool) error {
	start := r.now()
	today := start.Truncate(24 * time.Hour)

	if !forced && today.Day() != 1 {
		r.finish(ctx, jobID, start, snapshotStats{Skipped: true}, nil)
		return nil
	}

	liabilities, err := r.Repo.ListLiabilities(ctx)
	if err != nil {
		wrapped := fmt.Errorf("liability: liste passifs: %w", err)
		r.finish(ctx, jobID, start, snapshotStats{}, wrapped)
		return wrapped
	}

	stats := snapshotStats{}
	for _, l := range liabilities {
		remaining, err := fire.RemainingPrincipalAt(l.PrincipalInitial, l.AnnualRate, l.MonthlyPayment, l.StartDate, today)
		if err != nil {
			r.logger().Error("liability: échéancier illisible, snapshot sauté pour ce passif", "liability_id", l.ID, "err", err)
			continue
		}
		if _, err := r.Repo.UpsertLiabilitySnapshot(ctx, l.ID, today, remaining, "computed"); err != nil {
			wrapped := fmt.Errorf("liability: snapshot passif %s: %w", l.ID, err)
			r.finish(ctx, jobID, start, stats, wrapped)
			return wrapped
		}
		stats.LiabilitiesDone++
	}

	r.finish(ctx, jobID, start, stats, nil)
	r.logger().Info("liability: snapshot mensuel terminé", "job_id", jobID, "date", today, "liabilities_done", stats.LiabilitiesDone)
	return nil
}

func (r *Runner) finish(ctx context.Context, jobID uuid.UUID, start time.Time, stats snapshotStats, execErr error) {
	stats.DurationSeconds = r.now().Sub(start).Seconds()
	statsJSON, marshalErr := json.Marshal(stats)
	if marshalErr != nil {
		r.logger().Error("liability: encodage stats job_run échoué", "err", marshalErr)
	}
	status := "success"
	errMsg := ""
	if execErr != nil {
		status = "error"
		errMsg = execErr.Error()
		r.logger().Error("liability: snapshot échoué", "job_id", jobID, "err", execErr)
	}
	if err := r.Repo.FinishJobRun(ctx, jobID, status, errMsg, statsJSON); err != nil {
		r.logger().Error("liability: clôture job_run échouée", "job_id", jobID, "err", err)
	}
}
