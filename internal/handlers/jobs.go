package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/services/scheduler"
)

// ListJobRunsHandler : GET /api/v1/admin/jobs?name=bank_sync&limit=5.
func ListJobRunsHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		name := r.URL.Query().Get("name")
		if name == "" {
			name = "bank_sync"
		}
		limit := atoiOr(r.URL.Query().Get("limit"), 5)

		runs, err := repo.ListJobRuns(r.Context(), name, limit)
		if err != nil {
			logger.Error("jobs: liste échouée", "name", name, "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if runs == nil {
			runs = []models.JobRun{}
		}
		writeData(w, runs)
	}
}

type runJobResponse struct {
	JobRunID string `json:"job_run_id"`
}

// RunJobHandler : POST /api/v1/admin/jobs/{name}/run → 202 {job_run_id}.
// 409 JOB_ALREADY_RUNNING si une exécution du même job est déjà en cours
// (single-flight, cf. internal/services/scheduler).
func RunJobHandler(trigger JobTrigger, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, trigger == nil) {
			return
		}

		name := r.PathValue("name")
		jobID, err := trigger.TriggerNow(r.Context(), name)
		if err != nil {
			if errors.Is(err, scheduler.ErrJobAlreadyRunning) {
				apperror.Write(w, apperror.New(apperror.KindConflict, "JOB_ALREADY_RUNNING",
					"une exécution de ce job est déjà en cours", nil), requestID)
				return
			}
			if errors.Is(err, scheduler.ErrJobUnknown) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "JOB_UNKNOWN", "job inconnu", nil), requestID)
				return
			}
			logger.Error("jobs: déclenchement manuel échoué", "name", name, "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		// F8 : enveloppe {data:{job_run_id}} standard — pas de réponse "nue",
		// cohérent avec tous les autres endpoints (cf. writeData) et avec ce
		// qu'attend le front (web/src/lib/api.ts, apiFetch déballe body.data).
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(dataEnvelope{Data: runJobResponse{JobRunID: jobID.String()}})
	}
}

// RunRulesReplayHandler : POST /api/v1/admin/rules/replay → 202
// {job_run_id} (spec V2). single-flight via ReplayTrigger (même mécanisme
// que SyncTrigger pour le post-callback bancaire, cf. cmd/server/main.go) —
// 409 JOB_ALREADY_RUNNING si un replay est déjà en cours.
func RunRulesReplayHandler(trigger ReplayTrigger, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, trigger == nil) {
			return
		}

		jobID, err := trigger.TriggerReplay(r.Context())
		if err != nil {
			if errors.Is(err, scheduler.ErrJobAlreadyRunning) {
				apperror.Write(w, apperror.New(apperror.KindConflict, "JOB_ALREADY_RUNNING",
					"un replay est déjà en cours", nil), requestID)
				return
			}
			logger.Error("rules: déclenchement replay échoué", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(dataEnvelope{Data: runJobResponse{JobRunID: jobID.String()}})
	}
}
