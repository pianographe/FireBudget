package middleware

import (
	"net/http"

	"github.com/pianographe/firebudget/apperror"
)

// exemptPaths ne requièrent AUCUNE identité : le healthcheck doit répondre même
// sans session Authelia (sondé par Docker et par Prometheus depuis l'intérieur
// du réseau, jamais authentifié).
var exemptPaths = map[string]bool{
	"/api/health": true,
}

// RequireIdentity exige que la requête porte les en-têtes Remote-User et
// Remote-Email posés par Authelia derrière Traefik (forward-auth), et qu'ils
// correspondent EXACTEMENT à allowedUser/allowedEmail : fire est un usage
// strictement personnel, aucun autre compte n'a droit d'accès.
//
//   - en-tête absent (l'un des deux, ou les deux)                -> 401 IDENTITY_REQUIRED
//   - en-tête présent mais valeur différente de celle attendue   -> 403 IDENTITY_MISMATCH
//
// En développement (env == "development") UNIQUEMENT, si devUser est non vide
// et qu'aucun en-tête Remote-User/Remote-Email n'est fourni, la requête est
// acceptée sans identité Authelia (tests locaux). Ce repli est catégoriquement
// ignoré si env != "development", même si devUser est positionnée par erreur.
//
// Les en-têtes d'identité sont fiables parce que le serveur HTTP écoute
// uniquement sur l'adresse fire-edge, réseau réservé à Traefik et fire.
// FIRE_README.md §Sécurité décrit cette isolation réseau.
//
// TODO (F2, prérequis bloquant avant le premier endpoint mutateur) : V0
// n'expose que des GET, donc aucune défense CSRF n'existe. Avant de brancher
// un premier POST/PUT/PATCH/DELETE, ajouter au minimum une vérification
// stricte de l'en-tête Origin sur les méthodes mutantes (fail-closed si
// absent/différent, pattern academie internal/middleware.OriginCheck), voire
// un jeton anti-CSRF si des cookies de session s'ajoutent un jour. Détail :
// FIRE_README.md §Sécurité.
func RequireIdentity(allowedUser, allowedEmail, env, devUser string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if exemptPaths[r.URL.Path] {
				next.ServeHTTP(w, r)
				return
			}

			user := r.Header.Get("Remote-User")
			email := r.Header.Get("Remote-Email")

			if user == "" && email == "" && env == "development" && devUser != "" {
				next.ServeHTTP(w, r)
				return
			}

			requestID := RequestIDFrom(r.Context())

			if user == "" || email == "" {
				apperror.Write(w, apperror.New(apperror.KindUnauthorized, "IDENTITY_REQUIRED",
					"identité requise (Remote-User/Remote-Email absents)", nil), requestID)
				return
			}

			if user != allowedUser || email != allowedEmail {
				apperror.Write(w, apperror.New(apperror.KindForbidden, "IDENTITY_MISMATCH",
					"identité non autorisée", nil), requestID)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
