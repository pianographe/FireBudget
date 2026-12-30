package handlers

import (
	"encoding/json"
	"net/http"
)

type healthResponse struct {
	Status string       `json:"status"` // "ok" | "degraded"
	Checks healthChecks `json:"checks"`
}

type healthChecks struct {
	Database bool `json:"database"` // true = base disponible
	Banking  bool `json:"banking"`  // true = intégration Enable Banking configurée
}

// HealthHandler répond TOUJOURS 200 (liveness — le process est vivant et sert
// le front même en mode dégradé) ; le champ "status" du corps porte le détail
// ("ok" ou "degraded"). Exempté d'identité par middleware.RequireIdentity.
// N'exige jamais d'en-tête Remote-User/Remote-Email : c'est la sonde utilisée
// par le HEALTHCHECK Docker (non authentifié) et par Prometheus.
func HealthHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		databaseOK := !deps.Degraded.Database
		bankingOK := !deps.Degraded.Banking

		status := "ok"
		if !databaseOK || !bankingOK {
			status = "degraded"
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(healthResponse{
			Status: status,
			Checks: healthChecks{Database: databaseOK, Banking: bankingOK},
		})
	}
}
