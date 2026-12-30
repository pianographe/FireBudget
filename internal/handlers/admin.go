package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/pianographe/firebudget/internal/config"
)

type adminStatusData struct {
	Version           string          `json:"version"`
	GitSHA            string          `json:"git_sha"`
	BuildDate         string          `json:"build_date"`
	Env               string          `json:"env"`
	Degraded          config.Degraded `json:"degraded"`
	MigrationsApplied []string        `json:"migrations_applied"`
}

type dataEnvelope struct {
	Data any `json:"data"`
}

// AdminStatusHandler expose l'état interne de fire : version buildée, mode
// dégradé, migrations effectivement appliquées en base. Identité requise (pas
// dans les chemins exemptés du middleware d'identité).
//
// migrations_applied distingue volontairement deux états qu'un simple []
// confondrait (F4) :
//   - deps.DB == nil (mode dégradé, pas de base) : "[]" — état NORMAL, connu,
//     il n'y a évidemment aucune migration à rapporter.
//   - la requête échoue alors qu'une base EST connectée : "null" — état
//     INCONNU (erreur), signal explicitement différent de "aucune migration".
func AdminStatusHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		migrations := []string{}
		if deps.DB != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			applied, err := deps.DB.AppliedMigrations(ctx)
			if err != nil {
				if deps.Logger != nil {
					deps.Logger.Error("lecture des migrations appliquées échouée", "err", err)
				}
				migrations = nil // F4 : null (pas [] ) — distinct de "aucune migration appliquée"
			} else {
				migrations = applied
			}
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(dataEnvelope{Data: adminStatusData{
			Version:           deps.Version,
			GitSHA:            deps.GitSHA,
			BuildDate:         deps.BuildDate,
			Env:               deps.Config.Env,
			Degraded:          deps.Degraded,
			MigrationsApplied: migrations,
		}})
	}
}
