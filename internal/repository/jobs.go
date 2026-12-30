package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pianographe/firebudget/internal/models"
)

// ErrJobRunNotFound est renvoyée quand un id de job_run est inconnu.
var ErrJobRunNotFound = errors.New("repository: exécution de job introuvable")

// StartJobRun trace le démarrage d'une exécution de job de fond (status
// "running"), renvoie son id pour la clôturer ensuite (FinishJobRun).
func (s *Store) StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `
		INSERT INTO job_runs (job_name, status) VALUES ($1, 'running') RETURNING id
	`, jobName).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("repository: démarrage job_run: %w", err)
	}
	return id, nil
}

// FinishJobRun clôture une exécution : status "success" ou "error",
// finished_at = maintenant, errMsg (vide = NULL) et stats (JSON brut, nil =
// NULL) enregistrés.
func (s *Store) FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error {
	var errArg any
	if errMsg != "" {
		errArg = errMsg
	}
	var statsArg any
	if len(stats) > 0 {
		statsArg = stats
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE job_runs SET finished_at = NOW(), status = $2, error = $3, stats = $4 WHERE id = $1
	`, id, status, errArg, statsArg)
	if err != nil {
		return fmt.Errorf("repository: clôture job_run: %w", err)
	}
	return nil
}

// ListJobRuns liste les dernières exécutions d'un job (plus récentes en
// premier), limit bornée à 100 par défenses (spec V1 : limit=5).
func (s *Store) ListJobRuns(ctx context.Context, jobName string, limit int) ([]models.JobRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 5
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, job_name, started_at, finished_at, status, COALESCE(error, ''), stats
		FROM job_runs WHERE job_name = $1 ORDER BY started_at DESC LIMIT $2
	`, jobName, limit)
	if err != nil {
		return nil, fmt.Errorf("repository: liste job_runs: %w", err)
	}
	defer rows.Close()

	var out []models.JobRun
	for rows.Next() {
		var j models.JobRun
		if err := rows.Scan(&j.ID, &j.JobName, &j.StartedAt, &j.FinishedAt, &j.Status, &j.Error, &j.Stats); err != nil {
			return nil, fmt.Errorf("repository: scan job_run: %w", err)
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// LastJobSuccess renvoie l'instant du dernier succès enregistré pour jobName
// (F4 : le scheduler s'en sert au démarrage pour éviter un rattrapage inutile
// si un succès date de moins de 24h). found=false si aucun succès n'existe
// encore pour ce job.
func (s *Store) LastJobSuccess(ctx context.Context, jobName string) (time.Time, bool, error) {
	var finishedAt *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT finished_at FROM job_runs
		WHERE job_name = $1 AND status = 'success'
		ORDER BY finished_at DESC NULLS LAST LIMIT 1
	`, jobName).Scan(&finishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("repository: lecture dernier succès %s: %w", jobName, err)
	}
	if finishedAt == nil {
		return time.Time{}, false, nil
	}
	return *finishedAt, true, nil
}

// MarkStaleRunningJobsAsError (F3, revue adversariale) marque en erreur toute
// ligne job_runs restée "running" — signe qu'un déploiement/redémarrage a
// interrompu l'exécution avant qu'elle ne se clôture normalement (FinishJobRun
// n'a jamais été appelé). À exécuter UNE FOIS au boot, avant que le scheduler
// ne démarre — sinon ces lignes fantômes polluent indéfiniment
// GET /api/v1/admin/jobs et donneraient l'impression qu'une sync est
// toujours en cours. Renvoie le nombre de lignes corrigées.
func (s *Store) MarkStaleRunningJobsAsError(ctx context.Context) (int64, error) {
	ct, err := s.pool.Exec(ctx, `
		UPDATE job_runs SET status = 'error', error = 'interrompu par redémarrage', finished_at = NOW()
		WHERE status = 'running'
	`)
	if err != nil {
		return 0, fmt.Errorf("repository: marquage job_runs orphelins: %w", err)
	}
	return ct.RowsAffected(), nil
}

// GetJobRun lit une exécution par id (utilisé par l'endpoint admin pour
// renvoyer job_run_id après un déclenchement manuel).
func (s *Store) GetJobRun(ctx context.Context, id uuid.UUID) (*models.JobRun, error) {
	var j models.JobRun
	err := s.pool.QueryRow(ctx, `
		SELECT id, job_name, started_at, finished_at, status, COALESCE(error, ''), stats
		FROM job_runs WHERE id = $1
	`, id).Scan(&j.ID, &j.JobName, &j.StartedAt, &j.FinishedAt, &j.Status, &j.Error, &j.Stats)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrJobRunNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture job_run: %w", err)
	}
	return &j, nil
}
