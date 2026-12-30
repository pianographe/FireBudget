// Package middleware regroupe les middlewares HTTP transverses de fire :
// identité (Authelia), request-id, logging d'accès, recover, métriques.
package middleware

import (
	"context"
	"net/http"

	"github.com/google/uuid"
)

type ctxKey string

const requestIDKey ctxKey = "request_id"

// RequestID pose un identifiant de requête unique (en-tête X-Request-Id, repris
// s'il est déjà fourni par un proxy amont — sinon généré) dans le contexte et
// dans la réponse, pour la traçabilité (cf. conventions API §2.3).
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" {
			id = uuid.NewString()
		}
		w.Header().Set("X-Request-Id", id)
		ctx := context.WithValue(r.Context(), requestIDKey, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequestIDFrom extrait le request-id du contexte, chaîne vide si absent.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey).(string)
	return id
}
