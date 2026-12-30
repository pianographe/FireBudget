package networth

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

// JobNameNetWorthSnapshot est le nom de job tracé dans job_runs (spec V3 :
// "job scheduler networth_snapshot quotidien 04:15, après bank_sync").
const JobNameNetWorthSnapshot = "networth_snapshot"

// RunnerRepository est le sous-ensemble de repository.Store dont Runner a
// besoin, EN PLUS de Repository (Service) — persistance des snapshots et
// suivi job_runs.
type RunnerRepository interface {
	UpsertNetWorthSnapshot(ctx context.Context, date time.Time, entityID *uuid.UUID, assetsTotal, liabilitiesTotal, net string) error
	StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error)
	FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error
}

// Runner enveloppe Service.Compute pour le scheduler (job planifié) — même
// partition Prepare(synchrone, rapide)/execute(potentiellement lent) que
// internal/services/{fx,sync}.Runner.
//
// Backfill (spec V3 : "au premier run, si la table est vide, snapshot du jour
// seulement — pas d'historique fantasmé") : ce Runner ne calcule JAMAIS que
// la date "aujourd'hui" passée à execute, qu'il s'agisse du tout premier run
// (table vide) ou du centième — aucun code de reconstruction d'un historique
// passé n'existe ici, la garde n'a donc pas besoin d'un cas spécial explicite,
// elle est structurelle.
type Runner struct {
	Service *Service
	Repo    RunnerRepository
	Logger  *slog.Logger
	Now     func() time.Time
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
// closure qui exécute le calcul + la persistance.
func (r *Runner) PrepareScheduled(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
	jobID, err := r.Repo.StartJobRun(ctx, JobNameNetWorthSnapshot)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("networth: démarrage job_run: %w", err)
	}
	exec := func(execCtx context.Context) error { return r.execute(execCtx, jobID) }
	return jobID, exec, nil
}

// RunScheduled est l'équivalent SYNCHRONE de PrepareScheduled (tests).
func (r *Runner) RunScheduled(ctx context.Context) error {
	_, exec, err := r.PrepareScheduled(ctx)
	if err != nil {
		return err
	}
	return exec(ctx)
}

type snapshotStats struct {
	EntitiesSnapshotted int     `json:"entities_snapshotted"`
	UnconvertedAccounts int     `json:"unconverted_accounts"`
	DurationSeconds     float64 `json:"duration_seconds"`
}

func (r *Runner) execute(ctx context.Context, jobID uuid.UUID) error {
	start := r.now()
	today := start.Truncate(24 * time.Hour)

	result, err := r.Service.Compute(ctx, today)
	if err != nil {
		r.finish(ctx, jobID, start, snapshotStats{}, err)
		return err
	}

	stats := snapshotStats{UnconvertedAccounts: result.Consolidated.UnconvertedCount}
	for entityID, b := range result.ByEntity {
		if err := r.Repo.UpsertNetWorthSnapshot(ctx, today, &entityID, b.AssetsTotal, b.LiabilitiesTotal, b.Net); err != nil {
			wrapped := fmt.Errorf("networth: upsert snapshot entité %s: %w", entityID, err)
			r.finish(ctx, jobID, start, stats, wrapped)
			return wrapped
		}
		stats.EntitiesSnapshotted++
	}
	if err := r.Repo.UpsertNetWorthSnapshot(ctx, today, nil, result.Consolidated.AssetsTotal, result.Consolidated.LiabilitiesTotal, result.Consolidated.Net); err != nil {
		wrapped := fmt.Errorf("networth: upsert snapshot consolidé: %w", err)
		r.finish(ctx, jobID, start, stats, wrapped)
		return wrapped
	}

	r.finish(ctx, jobID, start, stats, nil)
	r.logger().Info("networth: snapshot terminé", "job_id", jobID, "date", today, "entities", stats.EntitiesSnapshotted, "unconverted", stats.UnconvertedAccounts)
	return nil
}

func (r *Runner) finish(ctx context.Context, jobID uuid.UUID, start time.Time, stats snapshotStats, execErr error) {
	stats.DurationSeconds = r.now().Sub(start).Seconds()
	statsJSON, marshalErr := json.Marshal(stats)
	if marshalErr != nil {
		r.logger().Error("networth: encodage stats job_run échoué", "err", marshalErr)
	}
	status := "success"
	errMsg := ""
	if execErr != nil {
		status = "error"
		errMsg = execErr.Error()
		r.logger().Error("networth: snapshot échoué", "job_id", jobID, "err", execErr)
	}
	if err := r.Repo.FinishJobRun(ctx, jobID, status, errMsg, statsJSON); err != nil {
		r.logger().Error("networth: clôture job_run échouée", "job_id", jobID, "err", err)
	}
}
