// Package middleware : instrumentation Prometheus de la surface HTTP de fire.
// Servie sur un serveur /metrics SÉPARÉ (FIRE_METRICS_ADDR), réseau Docker
// interne uniquement — jamais exposée sur le port public FIRE_HTTP_ADDR
// (cf. internal/handlers/router.go, qui répond explicitement 404 sur /metrics
// public plutôt que de laisser le fallback SPA la servir en 200).
package middleware

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// HTTPRequestsTotal compte les requêtes par méthode, chemin (pattern de
	// route, pas l'URL brute — anti-cardinalité) et code de statut.
	HTTPRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "fire_http_requests_total",
		Help: "Nombre de requêtes HTTP traitées par FireBudget, par méthode/chemin/statut.",
	}, []string{"path", "method", "status"})

	// HTTPRequestDuration mesure la latence par chemin.
	HTTPRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "fire_http_request_duration_seconds",
		Help:    "Latence des requêtes HTTP de FireBudget, par chemin.",
		Buckets: prometheus.DefBuckets,
	}, []string{"path"})

	// BuildInfo expose la version buildée en cours d'exécution (valeur 1,
	// convention Prometheus des métriques d'info).
	BuildInfo = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fire_build_info",
		Help: "Métrique d'info : toujours 1, portée par le label version.",
	}, []string{"version"})

	// JobLastSuccessTimestamp est un registre PLACEHOLDER pour le jalon V1 (jobs
	// d'import bancaire, calcul de snapshots...) : déclaré ici pour que le nom de
	// métrique existe dès V0 (dashboards/alertes peuvent être préparés à l'avance),
	// mais AUCUNE valeur n'est positionnée en V0 — la série n'apparaît donc pas
	// tant qu'aucun job n'appelle .WithLabelValues(job).Set(...).
	JobLastSuccessTimestamp = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fire_job_last_success_timestamp",
		Help: "Timestamp Unix du dernier succès de chaque job de fond (placeholder V0, alimenté en V1).",
	}, []string{"job"})

	// Degraded expose l'état dégradé par sous-système (1 = dégradé, 0 = sain),
	// label subsystem="database"|"banking". Positionnée une première fois au
	// démarrage (cf. main.go, depuis config.Degraded) puis mise à jour si
	// l'état constaté change en cours d'exécution (ex. perte de connexion à la
	// base — cf. monitorDatabaseDegraded dans cmd/server/main.go).
	Degraded = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fire_degraded",
		Help: "État dégradé par sous-système (1 = dégradé, 0 = sain), label subsystem=database|banking.",
	}, []string{"subsystem"})

	// JobDurationSeconds mesure la durée de chaque exécution de job de fond
	// (V1 : bank_sync), label job.
	JobDurationSeconds = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fire_job_duration_seconds",
		Help: "Durée (secondes) de la dernière exécution de chaque job de fond, par job.",
	}, []string{"job"})

	// EBConnectionsActive compte les connexions Enable Banking en statut "active".
	EBConnectionsActive = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "fire_eb_connections_active",
		Help: "Nombre de connexions Enable Banking actuellement actives.",
	})

	EBConnections = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fire_eb_connections", Help: "Nombre de connexions par statut.",
	}, []string{"status"})
	EBConsentValidUntilTimestamp = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "fire_eb_consent_valid_until_timestamp", Help: "Première échéance active en secondes Unix, zéro si absente.",
	})

	// TransactionsRows est le nombre total de lignes transactions, rafraîchi
	// après chaque synchronisation.
	TransactionsRows = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "fire_transactions_rows",
		Help: "Nombre total de lignes dans la table transactions (rafraîchi après chaque sync).",
	})

	// FxRatesCount (V2) : nombre de taux de change upsertés lors du dernier
	// job fx_refresh — cf. internal/services/fx.
	FxRatesCount = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "fire_fx_rates_count",
		Help: "Nombre de taux de change upsertés lors du dernier rafraîchissement fx_refresh.",
	})
)

// SetBuildInfo positionne la métrique d'info une fois au démarrage.
func SetBuildInfo(version string) {
	BuildInfo.WithLabelValues(version).Set(1)
}

// SetDegraded positionne fire_degraded{subsystem} à 1 (dégradé) ou 0 (sain).
func SetDegraded(subsystem string, degraded bool) {
	v := 0.0
	if degraded {
		v = 1
	}
	Degraded.WithLabelValues(subsystem).Set(v)
}

// statusRecorderMetrics réutilise le même besoin que statusRecorder (logging.go)
// mais reste local à ce fichier pour ne pas coupler les deux middlewares.
type statusRecorderMetrics struct {
	http.ResponseWriter
	status  int
	written bool
}

func (r *statusRecorderMetrics) WriteHeader(code int) {
	if !r.written {
		r.status = code
		r.written = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorderMetrics) Write(b []byte) (int, error) {
	if !r.written {
		r.status = http.StatusOK
		r.written = true
	}
	return r.ResponseWriter.Write(b)
}

// Metrics instrumente TOUTES les requêtes routées par mux, avec le pattern de
// route (via mux.Handler, cf. net/http.ServeMux depuis Go 1.22) comme label
// "path". À poser AUTOUR du mux final (après enregistrement de toutes les
// routes), avant toute écriture de réponse.
func Metrics(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		path := routeLabel(pattern)

		rec := &statusRecorderMetrics{ResponseWriter: w}
		start := time.Now()
		mux.ServeHTTP(rec, r)
		if !rec.written {
			rec.status = http.StatusOK
		}

		HTTPRequestsTotal.WithLabelValues(path, r.Method, strconv.Itoa(rec.status)).Inc()
		HTTPRequestDuration.WithLabelValues(path).Observe(time.Since(start).Seconds())
	})
}

// routeLabel dérive le libellé de chemin à partir du pattern renvoyé par
// (*http.ServeMux).Handler (ex. "GET /api/v1/admin/status") : le préfixe
// méthode est retiré (déjà porté par le label "method") ; un pattern vide
// (aucune route déclarée trouvée) devient "unmatched".
func routeLabel(pattern string) string {
	if pattern == "" {
		return "unmatched"
	}
	for i := 0; i < len(pattern); i++ {
		if pattern[i] == ' ' {
			return pattern[i+1:]
		}
	}
	return pattern
}
