package middleware

import (
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/pianographe/firebudget/apperror"
)

// Recover intercepte toute panique d'un handler en aval et renvoie une réponse
// 500 JSON propre (enveloppe apperror standard), en journalisant la stack.
// Si l'en-tête a déjà été envoyé, on se contente de journaliser (impossible de
// réécrire le statut).
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				slog.Error("panic recovered in handler",
					"err", rec, "method", r.Method, "path", r.URL.Path,
					"stack", string(debug.Stack()))
				apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "internal error", nil),
					RequestIDFrom(r.Context()))
			}
		}()
		next.ServeHTTP(w, r)
	})
}
