// Package handlers regroupe les handlers HTTP dynamiques de fire.
package handlers

import (
	"log/slog"
	"net/http"

	"github.com/pianographe/firebudget/internal/config"
	"github.com/pianographe/firebudget/internal/database"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/server"
)

// Deps rassemble les dépendances requises par les handlers.
type Deps struct {
	Config    *config.Config
	DB        *database.DB // nil si Degraded.Database == true
	Degraded  config.Degraded
	Version   string
	GitSHA    string
	BuildDate string
	Logger    *slog.Logger

	// V1 (banking) — nil en mode dégradé (Degraded.Database || Degraded.Banking) :
	// tous les handlers concernés vérifient leur non-nilité (degraded503) et
	// répondent 503 SERVICE_DEGRADED plutôt qu'un nil-deref.
	Repo       BankingRepo
	EBClient   BankingEBClient
	Secretbox  Secretbox
	SyncRunner SyncTrigger
	Scheduler  JobTrigger
	// ReplayTrigger (V2) : nil en mode dégradé, comme les autres — déclenche
	// POST /api/v1/admin/rules/replay.
	ReplayTrigger ReplayTrigger

	// Patrimony/NetWorth (V3) : nil en mode dégradé, comme Repo — patrimoine,
	// actifs/passifs, FIRE, pro. Interfaces DÉDIÉES (PatrimonyRepo,
	// NetWorthComputer), pas BankingRepo, cf. patrimony_deps.go.
	Patrimony PatrimonyRepo
	NetWorth  NetWorthComputer
}

// NewHandler assemble le handler HTTP complet de fire :
//   - GET  /api/health                          — exempté d'identité (sonde Docker/Prometheus)
//   - GET  /api/v1/admin/status                  — identité requise
//   - GET  /api/v1/banking/aspsps                — liste des banques (consentement)
//   - POST /api/v1/connections                   — démarre un consentement
//   - GET  /api/v1/banking/callback               — retour OAuth Enable Banking (redirige vers /reglages)
//   - GET  /api/v1/connections                    — liste des connexions
//   - POST /api/v1/connections/{id}/revoke        — révoque (session EB + statut, ligne conservée)
//   - DELETE /api/v1/connections/{id}             — suppression définitive (ligne + comptes vides, historique préservé)
//   - GET  /api/v1/accounts                       — liste des comptes
//   - PATCH /api/v1/accounts/{id}                 — renommage convivial (2026-08-06)
//   - GET  /api/v1/transactions                   — liste paginée/filtrée (V2 : ?needs_review=true ; 2026-08-06 : ?entity=perso|sasu)
//   - GET  /api/v1/transactions/stats             — agrégats (V2)
//   - PATCH /api/v1/transactions/{id}             — catégorisation manuelle (V2)
//   - POST /api/v1/transactions/{id}/unpair       — dissocie un virement interne (V2, M3)
//   - GET  /api/v1/admin/jobs                     — historique des jobs de fond
//   - POST /api/v1/admin/jobs/{name}/run          — déclenchement manuel (202)
//   - POST /api/v1/admin/rules/replay             — rejeu détecteur+règles (202, V2)
//   - GET|POST/PATCH/DELETE /api/v1/categories[/{id}]      — CRUD catégories (V2)
//   - GET|POST/PATCH/DELETE /api/v1/category-rules[/{id}]  — CRUD règles (V2)
//   - POST /api/v1/category-rules/preview         — preview d'une règle non enregistrée (V2)
//   - GET  /api/v1/fx/latest                      — derniers taux de change (V2)
//   - GET  /api/v1/entities                                 — liste des entités (id/slug/name — V3)
//   - GET|POST/PATCH/DELETE /api/v1/assets[/{id}]           — CRUD actifs (V3)
//   - GET|POST /api/v1/assets/{id}/valuations               — historique + saisie de valorisation (V3)
//   - GET|POST/PATCH/DELETE /api/v1/liabilities[/{id}]      — CRUD passifs (V3)
//   - GET  /api/v1/liabilities/{id}/schedule                — échéancier calculé (V3)
//   - GET|POST /api/v1/liabilities/{id}/snapshots           — historique + recalage manuel (V3)
//   - GET  /api/v1/net-worth                                — séries de patrimoine net (V3)
//   - GET  /api/v1/net-worth/current                        — patrimoine calculé à l'instant (V3)
//   - GET|POST/PATCH/DELETE /api/v1/fire/scenarios[/{id}]   — CRUD scénarios FIRE (V3)
//   - GET  /api/v1/fire/projection                          — projection multi-scénarios (V3)
//   - GET  /api/v1/fire/savings-rate                        — taux d'épargne mensuel (V3)
//   - GET  /api/v1/pro/summary                              — synthèse pro (CA, trésorerie, provisions — V3)
//   - GET|POST/PATCH/DELETE /api/v1/tax-provisions[/{id}]   — CRUD provisions fiscales (override manuel — V3)
//   - GET|*  /metrics                             — 404 explicite (la métrologie vit sur FIRE_METRICS_ADDR)
//   - /                                           — front statique SvelteKit (SPA), identité requise
//
// Chaîne de middlewares (extérieur → intérieur) : RequestID, Logging, Recover,
// RequireIdentity (exempte /api/health),
// OriginCheck (F2, défense CSRF sur les méthodes mutantes), Metrics,
// SecurityHeaders (API ET statique — F1 : l'en-tête posé par SecurityHeaders
// est réduit à des directives sans impact sur les scripts, cf.
// internal/server/static.go, donc aucun risque de réintroduire le blocage CSP
// en l'appliquant à l'API).
func NewHandler(deps Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", HealthHandler(deps))
	mux.HandleFunc("GET /api/v1/admin/status", AdminStatusHandler(deps))

	mux.HandleFunc("GET /api/v1/banking/aspsps", ListASPSPsHandler(deps.EBClient, deps.Logger))
	mux.HandleFunc("GET /api/v1/banking/callback", CallbackHandler(deps.Repo, deps.EBClient, deps.Secretbox, deps.SyncRunner, deps.Logger))
	mux.HandleFunc("POST /api/v1/connections", CreateConnectionHandler(deps.Repo, deps.EBClient, deps.Config, deps.Logger))
	mux.HandleFunc("GET /api/v1/connections", ListConnectionsHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("POST /api/v1/connections/{id}/revoke", RevokeConnectionHandler(deps.Repo, deps.EBClient, deps.Secretbox, deps.Logger))
	mux.HandleFunc("DELETE /api/v1/connections/{id}", DeleteConnectionHandler(deps.Repo, deps.EBClient, deps.Secretbox, deps.Logger))
	mux.HandleFunc("GET /api/v1/accounts", ListAccountsHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("PATCH /api/v1/accounts/{id}", UpdateAccountHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("GET /api/v1/transactions", ListTransactionsHandler(deps.Repo, deps.Logger))
	// V2 : /transactions/stats AVANT /transactions/{id} — net/http.ServeMux
	// choisit le pattern le plus SPÉCIFIQUE, mais garder l'ordre de
	// déclaration lisible dans le sens le plus précis d'abord évite toute
	// ambiguïté à la relecture (le routage réel n'en dépend pas, Go 1.22+).
	mux.HandleFunc("GET /api/v1/transactions/stats", TransactionsStatsHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("PATCH /api/v1/transactions/{id}", PatchTransactionHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("POST /api/v1/transactions/{id}/unpair", UnpairTransactionHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("GET /api/v1/admin/jobs", ListJobRunsHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("POST /api/v1/admin/jobs/{name}/run", RunJobHandler(deps.Scheduler, deps.Logger))
	mux.HandleFunc("POST /api/v1/admin/rules/replay", RunRulesReplayHandler(deps.ReplayTrigger, deps.Logger))

	// V2 : catégories, règles, FX.
	mux.HandleFunc("GET /api/v1/categories", ListCategoriesHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("POST /api/v1/categories", CreateCategoryHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("PATCH /api/v1/categories/{id}", UpdateCategoryHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("DELETE /api/v1/categories/{id}", DeleteCategoryHandler(deps.Repo, deps.Logger))

	mux.HandleFunc("GET /api/v1/category-rules", ListCategoryRulesHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("POST /api/v1/category-rules", CreateCategoryRuleHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("PATCH /api/v1/category-rules/{id}", UpdateCategoryRuleHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("DELETE /api/v1/category-rules/{id}", DeleteCategoryRuleHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("GET /api/v1/category-rules/export", ExportCategoryRulesHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("POST /api/v1/category-rules/import", ImportCategoryRulesHandler(deps.Repo, deps.Logger))
	mux.HandleFunc("POST /api/v1/category-rules/preview", PreviewCategoryRuleHandler(deps.Repo, deps.Logger))

	mux.HandleFunc("GET /api/v1/fx/latest", FxLatestHandler(deps.Repo, deps.Logger))

	// V3 : patrimoine, actifs/passifs, FIRE, pro.
	mux.HandleFunc("GET /api/v1/entities", ListEntitiesHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("GET /api/v1/assets", ListAssetsHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("POST /api/v1/assets", CreateAssetHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("PATCH /api/v1/assets/{id}", UpdateAssetHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("DELETE /api/v1/assets/{id}", DeleteAssetHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("GET /api/v1/assets/{id}/valuations", ListAssetValuationsHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("POST /api/v1/assets/{id}/valuations", CreateAssetValuationHandler(deps.Patrimony, deps.Logger))

	mux.HandleFunc("GET /api/v1/liabilities", ListLiabilitiesHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("POST /api/v1/liabilities", CreateLiabilityHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("PATCH /api/v1/liabilities/{id}", UpdateLiabilityHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("DELETE /api/v1/liabilities/{id}", DeleteLiabilityHandler(deps.Patrimony, deps.Logger))
	// /schedule et /snapshots AVANT toute route générique {id} plus large :
	// même précaution de lisibilité que /transactions/stats plus haut (le
	// routage réel de net/http.ServeMux n'en dépend pas, Go 1.22+ choisit
	// déjà le pattern le plus spécifique).
	mux.HandleFunc("GET /api/v1/liabilities/{id}/schedule", LiabilityScheduleHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("GET /api/v1/liabilities/{id}/snapshots", ListLiabilitySnapshotsHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("POST /api/v1/liabilities/{id}/snapshots", CreateLiabilitySnapshotHandler(deps.Patrimony, deps.Logger))

	mux.HandleFunc("GET /api/v1/net-worth", NetWorthSeriesHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("GET /api/v1/net-worth/current", NetWorthCurrentHandler(deps.NetWorth, deps.Logger))

	mux.HandleFunc("GET /api/v1/fire/scenarios", ListFireScenariosHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("POST /api/v1/fire/scenarios", CreateFireScenarioHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("PATCH /api/v1/fire/scenarios/{id}", UpdateFireScenarioHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("DELETE /api/v1/fire/scenarios/{id}", DeleteFireScenarioHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("GET /api/v1/fire/projection", FireProjectionHandler(deps.Patrimony, deps.NetWorth, deps.Logger))
	mux.HandleFunc("GET /api/v1/fire/savings-rate", FireSavingsRateHandler(deps.Patrimony, deps.Logger))

	mux.HandleFunc("GET /api/v1/pro/summary", ProSummaryHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("POST /api/v1/connections/{id}/retry", RetryConnectionHandler(deps.Repo, deps.SyncRunner))
	mux.HandleFunc("GET /api/v1/settings", SettingsHandler(deps.Patrimony))
	mux.HandleFunc("PATCH /api/v1/settings", SettingsHandler(deps.Patrimony))
	mux.HandleFunc("POST /api/v1/accounting/import", ImportAccountingHandler(deps.Patrimony))
	mux.HandleFunc("GET /api/v1/accounting/latest", LatestAccountingHandler(deps.Patrimony))

	mux.HandleFunc("GET /api/v1/tax-provisions", ListTaxProvisionsHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("POST /api/v1/tax-provisions", CreateTaxProvisionHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("PATCH /api/v1/tax-provisions/{id}", UpdateTaxProvisionHandler(deps.Patrimony, deps.Logger))
	mux.HandleFunc("DELETE /api/v1/tax-provisions/{id}", DeleteTaxProvisionHandler(deps.Patrimony, deps.Logger))

	// /metrics n'est JAMAIS servi sur le port public : la métrologie Prometheus vit
	// exclusivement sur FIRE_METRICS_ADDR (réseau Docker interne, aucune règle
	// Traefik ne le référence). Route explicite pour renvoyer un vrai 404 ici
	// plutôt que de laisser le repli SPA de StaticHandler répondre 200.
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.Handle("/", server.StaticHandler(deps.Config.StaticDir, deps.Logger))

	// Metrics a besoin du *http.ServeMux directement (résolution du pattern de
	// route via mux.Handler) : il doit envelopper mux AVANT SecurityHeaders.
	instrumented := middleware.Metrics(mux)
	withHeaders := server.SecurityHeaders(instrumented)
	originChecked := middleware.OriginCheck(deps.Config.PublicBaseURL)(withHeaders)
	identity := middleware.RequireIdentity(deps.Config.AllowedUser, deps.Config.AllowedEmail, deps.Config.Env, deps.Config.DevUser)
	protected := identity(originChecked)
	h := middleware.Recover(protected)
	h = middleware.Logging(h)
	h = middleware.RequestID(h)
	return h
}
