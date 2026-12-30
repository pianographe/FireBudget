package server

import (
	"net/http"
	"time"

	"github.com/pianographe/firebudget/internal/config"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// New construit le serveur HTTP public de fire (FIRE_HTTP_ADDR), qui sert à la
// fois l'API dynamique (/api/*) et le front statique (handler déjà assemblé
// par internal/handlers.NewHandler).
func New(cfg *config.Config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// NewMetricsServer construit le serveur /metrics Prometheus SÉPARÉ (FIRE_METRICS_ADDR).
// Réseau Docker interne uniquement : aucune règle Traefik ne référence ce port.
// Le port public (New, ci-dessus) répond explicitement 404 sur /metrics — voir
// internal/handlers.NewHandler.
func NewMetricsServer(cfg *config.Config) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())
	return &http.Server{
		Addr:              cfg.MetricsAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
}
