// entities.go implémente GET /api/v1/entities (jalon V3) — liste minimale
// (id, slug, name) consommée par le front pour peupler les sélecteurs
// d'entité des formulaires actifs/passifs (/reglages), qui ont besoin de
// l'UUID réel (pas seulement du slug, contrairement à POST /connections qui
// accepte déjà entity_slug directement).
package handlers

import (
	"log/slog"
	"net/http"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
)

// ListEntitiesHandler : GET /api/v1/entities.
func ListEntitiesHandler(repo PatrimonyRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		entities, err := repo.ListEntities(r.Context())
		if err != nil {
			logger.Error("entities: liste échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if entities == nil {
			entities = []models.Entity{}
		}
		writeData(w, entities)
	}
}
