// Command server sert le tableau de bord financier/FIRE personnel de
// l’utilisateur : le front statique SvelteKit et une fine API dynamique (/api/*).
//
// FAIL-OPEN : si la base de données est indisponible au démarrage (après
// retry), ou si les secrets Enable Banking sont absents, le serveur démarre
// quand même en mode dégradé (cf. internal/config.Degraded) — il continue de
// servir le front, et /api/health rapporte le détail au lieu de refuser de
// répondre.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/config"
	"github.com/pianographe/firebudget/internal/database"
	"github.com/pianographe/firebudget/internal/handlers"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/secretbox"
	"github.com/pianographe/firebudget/internal/server"
	"github.com/pianographe/firebudget/internal/services/enablebanking"
	"github.com/pianographe/firebudget/internal/services/fx"
	"github.com/pianographe/firebudget/internal/services/liability"
	"github.com/pianographe/firebudget/internal/services/networth"
	"github.com/pianographe/firebudget/internal/services/rules"
	"github.com/pianographe/firebudget/internal/services/scheduler"
	"github.com/pianographe/firebudget/internal/services/sync"
	"github.com/pianographe/firebudget/internal/services/tax"
)

// bankSyncSchedule est l'horaire quotidien (Europe/Paris) du job bank_sync (spec V1).
const bankSyncSchedule = "03:30"

// fxRefreshSchedule est l'horaire quotidien (Europe/Paris) du job fx_refresh
// (spec V2 : "07:00 quotidien + au boot si table vide").
const fxRefreshSchedule = "07:00"

// Horaires quotidiens (Europe/Paris) des jobs V3 — "après bank_sync" pour le
// patrimoine (spec), le jour exact du mois (1er, 2) est vérifié par chaque
// Runner lui-même (le scheduler ne connaît qu'un horaire HH:MM quotidien).
const (
	networthSnapshotSchedule      = "04:15"
	liabilitySnapshotSchedule     = "04:30"
	taxProvisionsEstimateSchedule = "05:00"
)

// syncTriggerAdapter implémente handlers.SyncTrigger en faisant passer la
// sync post-callback par le verrou single-flight du scheduler (M3, revue
// adversariale) : TriggerScoped réutilise la même entrée running["bank_sync"]
// que le job planifié/le déclenchement manuel admin, donc les trois chemins
// (planifié, manuel, post-callback) ne peuvent jamais s'exécuter en parallèle.
type syncTriggerAdapter struct {
	scheduler *scheduler.Scheduler
	runner    *sync.Runner
}

func (a *syncTriggerAdapter) TriggerForConnection(ctx context.Context, connectionID uuid.UUID) (uuid.UUID, error) {
	return a.scheduler.TriggerScoped(ctx, sync.JobNameBankSync, func(pctx context.Context) (uuid.UUID, func(context.Context) error, error) {
		return a.runner.PrepareForConnection(pctx, connectionID)
	})
}

// replayTriggerAdapter implémente handlers.ReplayTrigger : le replay
// administratif (POST /api/v1/admin/rules/replay) passe par
// scheduler.TriggerScoped sous le verrou single-flight PARTAGÉ avec
// sync.JobNameBankSync — CORRECTIF M2 (revue adversariale du 2026-08-03) :
// la version initiale de ce commentaire affirmait à tort une exclusion déjà
// en place ("jamais partagé avec bank_sync"), alors que le code utilisait
// rules.JobNameRulesReplay comme clé de verrou, DISTINCTE de
// sync.JobNameBankSync — rien n'empêchait donc, en pratique, un replay de
// tourner PENDANT une sync bancaire, alors que sync.Runner.execute appelle
// rules.Processor.ProcessUncategorized (le même pipeline de catégorisation,
// sur les mêmes tables category_rules/transactions) EN FIN de chaque sync.
// Les deux se disputaient alors hit_count et les mêmes lignes transactions
// sans coordination. Réutiliser sync.JobNameBankSync ici ferme cette
// fenêtre : un replay et une sync (planifiée, manuelle, ou post-callback,
// qui partage déjà ce même verrou via syncTriggerAdapter ci-dessus) ne
// peuvent plus jamais s'exécuter en même temps. job_runs continue de tracer
// le replay sous son propre nom ("rules_replay", posé par
// rules.Processor.PrepareReplay via StartJobRun) — seul le VERROU
// d'exécution est partagé, pas l'historique/l'observabilité.
type replayTriggerAdapter struct {
	scheduler *scheduler.Scheduler
	processor *rules.Processor
}

func (a *replayTriggerAdapter) TriggerReplay(ctx context.Context) (uuid.UUID, error) {
	return a.scheduler.TriggerScoped(ctx, sync.JobNameBankSync, a.processor.PrepareReplay)
}

// Positionnées par -ldflags au build (cf. Dockerfile.app) ; "dev"/"unknown" en local.
var (
	version   = "dev"
	gitSHA    = "unknown"
	buildDate = "unknown"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "effectue une sonde de santé locale (GET /api/health) puis quitte")
	showVersion := flag.Bool("version", false, "affiche la version buildée puis quitte")
	flag.Parse()

	cfg := config.Load()

	if *showVersion {
		fmt.Printf("FireBudget %s (git %s, built %s)\n", version, gitSHA, buildDate)
		return
	}

	if *healthcheck {
		os.Exit(runHealthcheck(cfg.HTTPAddr))
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)
	logger.Info("démarrage de FireBudget", "version", version, "git_sha", gitSHA, "env", cfg.Env)

	if _, err := os.Stat(filepath.Join(cfg.StaticDir, "index.html")); err != nil {
		logger.Error("répertoire statique invalide", "dir", cfg.StaticDir, "err", err)
		os.Exit(1)
	}

	rootCtx, cancelRoot := context.WithCancel(context.Background())
	defer cancelRoot()

	var degraded config.Degraded

	if !cfg.BankingConfigured() {
		degraded.Banking = true
		logger.Warn("secrets Enable Banking absents (FIRE_EB_APP_ID/FIRE_EB_PRIVATE_KEY) — intégration bancaire désactivée, mode dégradé")
	}

	var db *database.DB
	conn, err := database.ConnectWithRetry(rootCtx, cfg.DatabaseDSN, logger)
	if err != nil {
		logger.Error("base de données indisponible après toutes les tentatives — démarrage en mode dégradé (front servi, /api/health rapporte le détail)", "err", err)
		degraded.Database = true
	} else {
		migrateCtx, mcancel := context.WithTimeout(rootCtx, 30*time.Second)
		merr := conn.Migrate(migrateCtx)
		mcancel()
		if merr != nil {
			logger.Error("migrations échouées — démarrage en mode dégradé", "err", merr)
			conn.Close()
			degraded.Database = true
		} else {
			db = conn
			logger.Info("base de données connectée et migrée")
		}
	}
	if db != nil {
		defer db.Close()
	}

	middleware.SetBuildInfo(version)
	// fire_degraded{subsystem} (M4) : positionnée une première fois ici depuis
	// le mode dégradé constaté au démarrage. "banking" ne peut pas changer sans
	// redémarrage (les secrets EB ne sont pas rechargés à chaud) ; "database"
	// est ensuite réévaluée en continu par monitorDatabaseDegraded ci-dessous.
	middleware.SetDegraded("banking", degraded.Banking)
	middleware.SetDegraded("database", degraded.Database)
	if db != nil {
		go monitorDatabaseDegraded(rootCtx, db, logger)
	}

	// F3 (revue adversariale) : toute ligne job_runs restée "running" ne peut
	// provenir que d'un process précédent interrompu avant d'avoir clôturé
	// son exécution (crash, redéploiement) — jamais d'un job légitimement en
	// cours puisqu'on est encore au boot, avant que le scheduler ne démarre.
	// À faire AVANT de démarrer le scheduler, sinon GET /api/v1/admin/jobs
	// afficherait indéfiniment un job "running" fantôme.
	if db != nil {
		staleCtx, staleCancel := context.WithTimeout(rootCtx, 10*time.Second)
		n, err := repository.New(db.Pool).MarkStaleRunningJobsAsError(staleCtx)
		staleCancel()
		if err != nil {
			logger.Error("marquage des job_runs orphelins échoué", "err", err)
		} else if n > 0 {
			logger.Warn("job_runs orphelins marqués en erreur (interrompus par un redémarrage précédent)", "count", n)
		}
	}

	// Câblage V1 (banking) : repo/EB client/secretbox/sync/scheduler restent
	// nil si la base OU un secret requis manque — les handlers concernés
	// répondent alors 503 SERVICE_DEGRADED (cf. internal/handlers/banking.go
	// degraded503) plutôt qu'un nil-deref. cfg.BankingWireable() ajoute la
	// vérification de FIRE_SECRETBOX_KEY_FILE à cfg.BankingConfigured()
	// (EB_APP_ID/EB_PRIVATE_KEY, seule condition de Degraded.Banking en V0).
	var (
		repo          handlers.BankingRepo
		ebClient      *enablebanking.Client
		box           *secretbox.Box
		syncRunner    *sync.Runner
		jobScheduler  *scheduler.Scheduler
		syncTrigger   handlers.SyncTrigger
		replayTrigger handlers.ReplayTrigger
		// V3 (patrimoine, FIRE, pro) : câblées dans le MÊME bloc que le flow
		// bancaire ci-dessous, avec le même repository.Store — ce couplage à
		// cfg.BankingWireable() est un choix HÉRITÉ de V2 (categories/rules/fx y
		// sont déjà soumis alors qu'elles ne dépendent pas non plus des secrets
		// Enable Banking) plutôt qu'une redécision d'architecture pour ce jalon.
		patrimonyRepo handlers.PatrimonyRepo
		netWorth      handlers.NetWorthComputer
	)
	if db != nil && cfg.BankingWireable() {
		store := repository.New(db.Pool)
		repo = store
		refreshBanking := func() {
			ctx, cancel := context.WithTimeout(rootCtx, 5*time.Second)
			defer cancel()
			counts, expiry, err := store.BankingStats(ctx)
			if err != nil {
				logger.Warn("Comptage bancaire indisponible")
				return
			}
			for _, status := range []string{"active", "expiring", "expired", "error", "pending", "revoked"} {
				middleware.EBConnections.WithLabelValues(status).Set(float64(counts[status]))
			}
			middleware.EBConnectionsActive.Set(float64(counts["active"]))
			middleware.EBConsentValidUntilTimestamp.Set(float64(expiry))
		}
		refreshBanking()
		bootCtx, bootCancel := context.WithTimeout(rootCtx, 5*time.Second)
		if last, found, err := store.LastJobSuccess(bootCtx, sync.JobNameBankSync); err == nil && found {
			middleware.JobLastSuccessTimestamp.WithLabelValues(sync.JobNameBankSync).Set(float64(last.Unix()))
		}
		bootCancel()

		client, err := enablebanking.NewClient(cfg.EBAppID, cfg.EBPrivateKey, version, logger)
		if err != nil {
			logger.Error("client Enable Banking non construit — fonctionnalités bancaires indisponibles", "err", err)
		} else {
			ebClient = client
		}

		b, err := secretbox.NewFromHex(cfg.SecretboxKey)
		if err != nil {
			logger.Error("clé secretbox invalide — fonctionnalités bancaires indisponibles", "err", err)
			ebClient = nil // pas de chiffrement possible : mieux vaut tout dégrader que stocker en clair
		} else {
			box = b
		}

		if ebClient != nil && box != nil {
			// V2 : le pipeline de catégorisation (détecteur de virements
			// internes + moteur de règles) tourne en fin de chaque sync — câblé
			// AVANT syncRunner pour l'assigner à son champ Categorizer juste après.
			// ReviewMinAmountCents/ReviewMaxAgeDays (2026-08-06, politique
			// "révision par exception") : un FIRE_REVIEW_MIN_AMOUNT illisible
			// (défensif, ne devrait pas arriver — config.Load applique déjà un
			// défaut "20") retombe sur 0 ici, ce qui fait retomber Processor sur
			// SES PROPRES défauts (20€/120j, cf. minAmountCents()/maxAgeDays())
			// plutôt que de désactiver silencieusement le seuil.
			reviewMinAmountCents, ok := rules.ParseAmountCents(cfg.ReviewMinAmount)
			if !ok {
				logger.Error("FIRE_REVIEW_MIN_AMOUNT illisible, repli sur le défaut du moteur de règles", "value", cfg.ReviewMinAmount)
			}
			// ReviewMajorAmountCents (correctif 2026-08-07) : même repli
			// défensif qu'au-dessus si FIRE_REVIEW_MAJOR_AMOUNT est illisible —
			// 0 fait retomber Processor sur SON propre défaut (500€, cf.
			// majorAmountCents()), jamais un seuil désactivé silencieusement.
			reviewMajorAmountCents, ok := rules.ParseAmountCents(cfg.ReviewMajorAmount)
			if !ok {
				logger.Error("FIRE_REVIEW_MAJOR_AMOUNT illisible, repli sur le défaut du moteur de règles", "value", cfg.ReviewMajorAmount)
			}
			rulesProcessor := &rules.Processor{
				Repo: store, Logger: logger,
				ReviewMinAmountCents:   reviewMinAmountCents,
				ReviewMaxAgeDays:       cfg.ReviewMaxAgeDays,
				ReviewMajorAmountCents: reviewMajorAmountCents,
			}

			syncRunner = &sync.Runner{RefreshBanking: refreshBanking, Repo: store, Client: ebClient, Logger: logger, Categorizer: rulesProcessor}

			fxRunner := &fx.Runner{Repo: store, Client: fx.NewClient(), Logger: logger}

			// V3 : patrimoine (networth), échéancier de crédits (liability),
			// provisions fiscales estimées (tax) — tous les trois lisent/écrivent
			// via le même store, câblés ici pour partager le scheduler unique.
			networthService := &networth.Service{Repo: store, Logger: logger}
			networthRunner := &networth.Runner{Service: networthService, Repo: store, Logger: logger}
			liabilityRunner := &liability.Runner{Repo: store, Logger: logger}
			taxRunner := &tax.Runner{Repo: store, Logger: logger}
			patrimonyRepo = store
			netWorth = networthService

			js, err := scheduler.New(logger,
				scheduler.Job{
					Name:    sync.JobNameBankSync,
					At:      bankSyncSchedule,
					Prepare: syncRunner.PrepareScheduled,
					// F4 : pas de rattrapage au boot si bank_sync a déjà réussi il y a
					// moins de 24h (quota DSP2 4 accès/jour/compte, redéploiements
					// itératifs fréquents en dev).
					RecentSuccess: func(ctx context.Context) (time.Time, bool, error) {
						return store.LastJobSuccess(ctx, sync.JobNameBankSync)
					},
				},
				// V2 : fx_refresh 07:00 quotidien — pas de RecentSuccess (contrairement
				// à bank_sync, aucun quota externe à ménager sur Frankfurter, gratuit
				// et sans clé) : le rattrapage immédiat au boot ne coûte rien.
				scheduler.Job{
					Name:    fx.JobNameFxRefresh,
					At:      fxRefreshSchedule,
					Prepare: fxRunner.PrepareScheduled,
				},
				// V3 : patrimoine net quotidien, après bank_sync (spec : "04:15").
				scheduler.Job{
					Name:    networth.JobNameNetWorthSnapshot,
					At:      networthSnapshotSchedule,
					Prepare: networthRunner.PrepareScheduled,
				},
				// V3 : snapshot mensuel des crédits — le scheduler ne connaît qu'un
				// horaire quotidien HH:MM (pas "le 1er du mois") : Runner.execute
				// vérifie lui-même le jour du mois et ne fait rien les autres jours
				// (cf. son commentaire), donc ce job est bien déclenché tous les
				// jours à 04:30 mais n'agit réellement qu'une fois par mois.
				scheduler.Job{
					Name:    liability.JobNameLiabilitySnapshot,
					At:      liabilitySnapshotSchedule,
					Prepare: liabilityRunner.PrepareScheduled,
				},
				// V3 : provisions fiscales estimées — même principe (jour du mois
				// vérifié dans Runner.execute, ici le 2).
				scheduler.Job{
					Name:    tax.JobNameTaxProvisionsEstimate,
					At:      taxProvisionsEstimateSchedule,
					Prepare: taxRunner.PrepareScheduled,
				},
			)
			if err != nil {
				logger.Error("scheduler non démarré — sync bancaire/fx planifiées indisponibles (déclenchement manuel toujours possible via l'API)", "err", err)
			} else {
				jobScheduler = js
				go jobScheduler.Run(rootCtx)
				// M3 : la sync post-callback passe par le MÊME verrou single-flight
				// que le job planifié bank_sync (scheduler.TriggerScoped réutilise
				// s.running["bank_sync"]) — jamais deux synchronisations concurrentes,
				// que l'une soit planifiée/manuelle et l'autre déclenchée par un
				// retour de consentement.
				syncTrigger = &syncTriggerAdapter{scheduler: jobScheduler, runner: syncRunner}
				replayTrigger = &replayTriggerAdapter{scheduler: jobScheduler, processor: rulesProcessor}

				// V2 : "au boot si table vide" (spec) — le premier passage immédiat
				// de jobScheduler.Run couvre déjà "redémarré après 07:00 aujourd'hui",
				// mais PAS "table encore vide à 3h du matin, bien avant l'horaire
				// planifié" : un premier déploiement de ce jalon doit peupler
				// fx_rates sans attendre potentiellement des heures. TriggerNow
				// passe par le même verrou single-flight que le job planifié.
				fxBootCtx, fxBootCancel := context.WithTimeout(rootCtx, 10*time.Second)
				fxCount, countErr := store.CountFxRates(fxBootCtx)
				fxBootCancel()
				if countErr != nil {
					logger.Error("fx: vérification table fx_rates au boot échouée", "err", countErr)
				} else if fxCount == 0 {
					logger.Info("fx: table fx_rates vide au boot, rafraîchissement immédiat déclenché")
					if _, err := jobScheduler.TriggerNow(rootCtx, fx.JobNameFxRefresh); err != nil {
						logger.Error("fx: déclenchement rafraîchissement au boot échoué", "err", err)
					}
				}

				// M3 (correctif review V3) : rattrapage au boot si le dernier
				// succès connu de liability_snapshot/tax_provisions_estimate
				// précède la période courante (mois civil courant) — un
				// conteneur resté éteint à cheval sur le 1er/2 du mois ne doit
				// jamais faire perdre un mois entier de snapshot/provision.
				// jobScheduler.TriggerNow marque TOUJOURS le déclenchement
				// "forcé" (scheduler.WithForce), donc bypass automatiquement
				// la garde "jour du mois" des deux Runner — même mécanisme que
				// le déclenchement manuel admin.
				triggerIfStalePeriod(rootCtx, logger, store, jobScheduler, liability.JobNameLiabilitySnapshot)
				triggerIfStalePeriod(rootCtx, logger, store, jobScheduler, tax.JobNameTaxProvisionsEstimate)
			}
		} else {
			repo = nil // cohérence : pas de moitié de flow bancaire câblée
		}
	}

	// Assignation conditionnelle explicite (et non un simple champ direct dans
	// le literal ci-dessous) : affecter un *T nil (concret) à un champ
	// d'interface produit une interface NON nil (piège classique Go, "typed
	// nil") — les vérifications `== nil` des handlers (degraded503) seraient
	// alors silencieusement contournées et un nil-deref surviendrait au
	// premier appel de méthode. N'assigner QUE dans la branche où le pointeur
	// concret est confirmé non-nil garde chaque champ d'interface soit
	// complètement nil, soit complètement valide.
	deps := handlers.Deps{
		Config:    cfg,
		DB:        db,
		Degraded:  degraded,
		Version:   version,
		GitSHA:    gitSHA,
		BuildDate: buildDate,
		Logger:    logger,
	}
	if repo != nil {
		deps.Repo = repo
	}
	if ebClient != nil {
		deps.EBClient = ebClient
	}
	if box != nil {
		deps.Secretbox = box
	}
	if syncTrigger != nil {
		deps.SyncRunner = syncTrigger
	}
	if jobScheduler != nil {
		deps.Scheduler = jobScheduler
	}
	if replayTrigger != nil {
		deps.ReplayTrigger = replayTrigger
	}
	if patrimonyRepo != nil {
		deps.Patrimony = patrimonyRepo
	}
	if netWorth != nil {
		deps.NetWorth = netWorth
	}

	handler := handlers.NewHandler(deps)

	srv := server.New(cfg, handler)
	metricsSrv := server.NewMetricsServer(cfg)

	go func() {
		logger.Info("serveur public démarré", "addr", cfg.HTTPAddr, "static", cfg.StaticDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("échec du serveur public", "err", err)
			os.Exit(1)
		}
	}()

	go func() {
		logger.Info("serveur de métriques démarré (réseau interne uniquement)", "addr", cfg.MetricsAddr)
		if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("échec du serveur de métriques", "err", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	logger.Info("arrêt en cours")
	cancelRoot()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	_ = metricsSrv.Shutdown(shutdownCtx)
	logger.Info("arrêt propre terminé")
}

// monitorDatabaseDegraded réévalue périodiquement la santé de la base après le
// démarrage et met à jour fire_degraded{subsystem="database"} en conséquence
// (M4 — visibilité du mode dégradé dans le temps, pas seulement au boot). Ne
// modifie PAS le config.Degraded figé passé à handlers.Deps : cette boucle
// n'alimente que l'observabilité Prometheus, pas la réponse de /api/health
// (qui reste un snapshot du démarrage) — cf. FIRE_README.md pour la limite
// connue, un futur jalon pourra unifier les deux derrière un état partagé.
func monitorDatabaseDegraded(ctx context.Context, db *database.DB, logger *slog.Logger) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	healthy := true
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := db.Ping(pingCtx)
			cancel()
			nowHealthy := err == nil
			if nowHealthy != healthy {
				logger.Warn("changement d'état de la base détecté (fire_degraded)", "healthy", nowHealthy, "err", err)
			}
			middleware.SetDegraded("database", !nowHealthy)
			healthy = nowHealthy
		}
	}
}

// jobSuccessReader est le sous-ensemble de repository.Store dont
// triggerIfStalePeriod a besoin.
type jobSuccessReader interface {
	LastJobSuccess(ctx context.Context, jobName string) (time.Time, bool, error)
}

// triggerIfStalePeriod implémente le rattrapage au boot de M3 (correctif
// review V3) : si aucun succès n'est connu pour jobName, OU si le dernier
// succès date d'un mois CIVIL antérieur au mois courant, déclenche
// immédiatement une exécution forcée (jobScheduler.TriggerNow marque
// toujours WithForce, cf. commentaire d'appel). "Mois civil" est la bonne
// granularité pour liability_snapshot (planifié le 1er) ET
// tax_provisions_estimate (planifié le 2) — les deux ne doivent produire
// qu'une fois par mois, donc "avant la période courante" se réduit à
// "pas encore réussi CE mois-ci".
func triggerIfStalePeriod(ctx context.Context, logger *slog.Logger, repo jobSuccessReader, sched *scheduler.Scheduler, jobName string) {
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	lastSuccess, found, err := repo.LastJobSuccess(checkCtx, jobName)
	cancel()
	if err != nil {
		logger.Error("rattrapage boot: lecture dernier succès échouée", "job", jobName, "err", err)
		return
	}
	now := time.Now()
	stale := !found || lastSuccess.Year() != now.Year() || lastSuccess.Month() != now.Month()
	if !stale {
		return
	}
	logger.Info("rattrapage boot: dernier succès antérieur à la période courante, déclenchement forcé", "job", jobName, "found", found, "last_success", lastSuccess)
	if _, err := sched.TriggerNow(ctx, jobName); err != nil {
		logger.Error("rattrapage boot: déclenchement échoué", "job", jobName, "err", err)
	}
}

// runHealthcheck effectue une requête GET /api/health locale et renvoie le
// code de sortie attendu par HEALTHCHECK Docker (0 = sain, 1 = échec).
func runHealthcheck(addr string) int {
	host := addr
	if len(addr) > 0 && addr[0] == ':' {
		host = "127.0.0.1" + addr
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + host + "/api/health")
	if err != nil {
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
