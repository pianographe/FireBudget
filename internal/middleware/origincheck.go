package middleware

import (
	"net/http"

	"github.com/pianographe/firebudget/apperror"
)

// mutatingMethods sont les méthodes soumises à la vérification d'Origin.
var mutatingMethods = map[string]bool{
	http.MethodPost:   true,
	http.MethodPut:    true,
	http.MethodPatch:  true,
	http.MethodDelete: true,
}

// OriginCheck rejette (403) toute requête MUTANTE (POST/PUT/PATCH/DELETE)
// dont l'en-tête Origin ne correspond pas exactement à baseURL — défense CSRF
// minimale (pattern academie, cf. FIRE_README.md §CSRF/F2), prérequis
// bloquant posé en V0 avant le premier endpoint mutateur (V1 : POST
// /api/v1/connections, DELETE /api/v1/connections/{id}, POST
// /api/v1/admin/jobs/{name}/run).
//
// Fail-closed : baseURL vide REJETTE ces méthodes plutôt que de désactiver
// silencieusement la vérification. Les méthodes sûres (GET/HEAD/OPTIONS)
// passent sans condition.
func OriginCheck(baseURL string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if mutatingMethods[r.Method] {
				if baseURL == "" || r.Header.Get("Origin") != baseURL {
					requestID := RequestIDFrom(r.Context())
					apperror.Write(w, apperror.New(apperror.KindForbidden, "FORBIDDEN_ORIGIN",
						"origine non autorisée", nil), requestID)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
