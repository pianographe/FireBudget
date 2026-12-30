// Package scheduler est l'ordonnanceur interne de fire (spec V1 : "boucle
// interne, time.Ticker 1 min, comparaison HH:MM Europe/Paris, single-flight
// par job via mutex, jitter ±5 min"). Pas de cron externe : le conteneur
// unique du service porte lui-même sa planification, cohérent avec le reste
// de la stack NAS (`~/.local/bin/proactive-tick`, pas de cron root-écrit).
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ErrJobAlreadyRunning est renvoyée par TriggerNow (et journalisée,
// silencieusement, par la boucle planifiée) quand une exécution du même job
// est déjà en cours — single-flight, jamais deux synchronisations bancaires
// concurrentes.
var ErrJobAlreadyRunning = errors.New("scheduler: job déjà en cours d'exécution")

// ErrJobUnknown est renvoyée par TriggerNow si aucun job n'est enregistré
// sous ce nom.
var ErrJobUnknown = errors.New("scheduler: job inconnu")

// forceKey est la clé de contexte posée par TriggerNow pour signaler à
// Job.Prepare qu'il s'agit d'un déclenchement MANUEL (admin), pas du ticker
// planifié (M3, correctif review V3) : certains jobs (liability_snapshot,
// tax_provisions_estimate) se dérobent la plupart des jours (garde "jour du
// mois != N -> skip") — cette garde ne doit JAMAIS s'appliquer à un
// déclenchement manuel explicite, qui doit toujours produire un résultat.
//
// Propagation : trigger() appelle j.Prepare(ctx) AVEC ce ctx encore "vivant"
// (pas encore détaché) — Prepare peut donc lire IsForced(ctx) et CAPTURER la
// décision dans la closure "execute" qu'il renvoie, avant que trigger() ne
// lance cette closure avec context.Background() (détaché de la requête HTTP,
// cf. commentaire de trigger ci-dessous) : le "force" survit donc au
// détachement de contexte parce qu'il est baké dans une variable Go capturée,
// jamais parce qu'il resterait porté par le contexte lui-même.
type forceKeyType struct{}

var forceKey = forceKeyType{}

// WithForce marque ctx comme un déclenchement manuel forcé — posé
// automatiquement par TriggerNow, jamais par le ticker planifié.
func WithForce(ctx context.Context) context.Context {
	return context.WithValue(ctx, forceKey, true)
}

// IsForced indique si ctx porte la marque WithForce — à consulter DANS
// Prepare (jamais dans execute, qui reçoit un contexte détaché, cf. forceKey).
func IsForced(ctx context.Context) bool {
	v, _ := ctx.Value(forceKey).(bool)
	return v
}

// Job est une tâche planifiée. Prepare doit être RAPIDE et SYNCHRONE (aucun
// appel réseau lent) : il crée l'enregistrement de suivi (job_runs) et
// renvoie son id immédiatement, ainsi qu'une closure "execute" qui porte le
// travail potentiellement long — le Scheduler lance execute dans sa propre
// goroutine et ne le ré-exécute jamais en parallèle de lui-même (single-flight).
type Job struct {
	Name    string
	At      string // "HH:MM", Europe/Paris
	Prepare func(ctx context.Context) (jobRunID uuid.UUID, execute func(context.Context) error, err error)

	// RecentSuccess, si non nil, est appelée UNE FOIS au démarrage de Run
	// (F4, revue adversariale — motif : quota DSP2 4 accès/jour/compte,
	// déploiements itératifs fréquents) pour éviter une sync de rattrapage
	// inutile après un redémarrage : renvoie l'instant du dernier succès
	// connu et found=true s'il existe. Si found && récent (< 24h), le
	// rattrapage immédiat au boot est sauté pour AUJOURD'HUI — le ticker
	// normal (une fois par jour à l'horaire cible) redéclenchera demain sans
	// re-consulter cette fonction. Erreur ⇒ fail-closed : PAS de rattrapage
	// (mieux vaut louper un rattrapage légitime que brûler du quota par
	// excès de prudence inversée).
	RecentSuccess func(ctx context.Context) (lastSuccess time.Time, found bool, err error)
}

// catchUpLookback est la fenêtre en-dessous de laquelle un succès récent
// annule le rattrapage immédiat au démarrage (F4).
const catchUpLookback = 24 * time.Hour

// Scheduler exécute une liste de Job selon leur horaire quotidien (heure de
// Paris), avec un jitter fixe par job tiré une fois au démarrage (±5 min —
// évite que plusieurs jobs déclenchés à la même minute cognent l'API externe
// exactement au même instant à chaque redémarrage) et garantit qu'un job
// donné n'a jamais deux exécutions concurrentes (single-flight).
type Scheduler struct {
	jobs   []Job
	logger *slog.Logger
	loc    *time.Location

	mu      sync.Mutex
	running map[string]bool
	jitter  map[string]time.Duration
}

// New construit un Scheduler. Erreur si le fuseau Europe/Paris n'est pas
// disponible (tzdata absente de l'image — ne devrait jamais arriver, l'image
// distroless "static-debian12" embarque tzdata, mais on refuse de démarrer
// silencieusement sur UTC par erreur plutôt que de planifier au mauvais horaire).
func New(logger *slog.Logger, jobs ...Job) (*Scheduler, error) {
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		return nil, fmt.Errorf("scheduler: chargement fuseau Europe/Paris: %w", err)
	}
	if logger == nil {
		logger = slog.Default()
	}
	s := &Scheduler{
		jobs:    jobs,
		logger:  logger,
		loc:     loc,
		running: make(map[string]bool, len(jobs)),
		jitter:  make(map[string]time.Duration, len(jobs)),
	}
	for _, j := range jobs {
		s.jitter[j.Name] = randomJitter(5 * time.Minute)
	}
	return s, nil
}

// randomJitter renvoie une durée aléatoire dans [-max, +max].
func randomJitter(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	n := rand.Int64N(2*int64(max)) - int64(max)
	return time.Duration(n)
}

// Run bloque et déclenche chaque Job à son horaire (± jitter fixe), une fois
// par jour, jusqu'à annulation de ctx. À lancer dans sa propre goroutine
// depuis cmd/server/main.go.
func (s *Scheduler) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	lastRunDate := make(map[string]string, len(s.jobs))

	// F4 : avant tout, lit en base le dernier succès de chaque job qui expose
	// RecentSuccess — si récent (< 24h), pré-marque lastRunDate[job]=aujourd'hui
	// pour que le passage immédiat ci-dessous (et les ticks du reste de la
	// journée) ne redéclenchent PAS un rattrapage déjà satisfait. Le
	// lastRunDate mémoire reste ensuite la seule source de vérité pour le
	// reste de la journée courante (pas de re-consultation DB par tick).
	s.seedRecentSuccesses(ctx, time.Now(), lastRunDate)

	// Un premier passage immédiat au démarrage couvre le cas où le conteneur
	// redémarre juste après l'horaire cible (sinon il faudrait attendre jusqu'à
	// 24h le prochain déclenchement) — sans dupliquer si l'horaire n'est pas
	// encore atteint aujourd'hui, ni si un succès récent a déjà été constaté
	// ci-dessus (checkAndRun est idempotent par jour via lastRunDate).
	s.checkAndRun(ctx, time.Now(), lastRunDate)

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.checkAndRun(ctx, now, lastRunDate)
		}
	}
}

// seedRecentSuccesses implémente F4 : voir le commentaire de Job.RecentSuccess.
//
// Correctif 2026-08-07 (bug prod : le boot de 00h25 (déploiement) a fait
// sauter le bank_sync de 03:30 de la même nuit) : lastRunDate se pré-marque
// désormais au jour DU SUCCÈS (lastSuccess.In(s.loc)), jamais au jour du
// boot. Un succès d'hier soir (< 24h, donc "récent" au sens catchUpLookback)
// est réel mais date d'HIER — le marquer "aujourd'hui" empêchait à tort tout
// déclenchement du jour courant, y compris à l'horaire normal (03:30) plus
// tard dans la même journée. Avec le jour du succès : un succès d'hier ne
// bloque plus l'horaire d'aujourd'hui ; un succès déjà survenu AUJOURD'HUI
// (ex. la sync de 03:30 vient de réussir, redémarrage à 10h) continue de
// bloquer un second déclenchement du même jour, comportement F4 inchangé
// pour ce cas.
func (s *Scheduler) seedRecentSuccesses(ctx context.Context, now time.Time, lastRunDate map[string]string) {
	for _, j := range s.jobs {
		if j.RecentSuccess == nil {
			continue
		}
		lastSuccess, found, err := j.RecentSuccess(ctx)
		if err != nil {
			s.logger.Error("scheduler: lecture du dernier succès échouée — rattrapage au boot laissé au comportement normal (fail-closed : pas de rattrapage forcé)", "job", j.Name, "err", err)
			continue
		}
		if found && now.Sub(lastSuccess) < catchUpLookback {
			successDate := lastSuccess.In(s.loc).Format("2006-01-02")
			s.logger.Info("scheduler: dernier succès récent (<24h), pas de rattrapage au boot", "job", j.Name, "last_success", lastSuccess, "success_date", successDate)
			lastRunDate[j.Name] = successDate
		}
	}
}

func (s *Scheduler) checkAndRun(ctx context.Context, now time.Time, lastRunDate map[string]string) {
	nowParis := now.In(s.loc)
	today := nowParis.Format("2006-01-02")

	for _, j := range s.jobs {
		if lastRunDate[j.Name] == today {
			continue // déjà déclenché aujourd'hui
		}
		target, err := time.ParseInLocation("15:04", j.At, s.loc)
		if err != nil {
			s.logger.Error("scheduler: horaire de job invalide", "job", j.Name, "at", j.At, "err", err)
			continue
		}
		scheduled := time.Date(nowParis.Year(), nowParis.Month(), nowParis.Day(), target.Hour(), target.Minute(), 0, 0, s.loc).
			Add(s.jitter[j.Name])
		if nowParis.Before(scheduled) {
			continue
		}
		lastRunDate[j.Name] = today
		if _, err := s.trigger(ctx, j); err != nil {
			if errors.Is(err, ErrJobAlreadyRunning) {
				s.logger.Warn("scheduler: déclenchement planifié ignoré, exécution déjà en cours", "job", j.Name)
			} else {
				s.logger.Error("scheduler: échec de préparation du job planifié", "job", j.Name, "err", err)
			}
		}
	}
}

// TriggerNow déclenche immédiatement le job nommé jobName (endpoint admin,
// spec : "POST /api/v1/admin/jobs/bank_sync/run → 202 {job_run_id}"). Renvoie
// ErrJobAlreadyRunning si une exécution est déjà en cours (single-flight) —
// l'appelant HTTP doit alors répondre un statut adapté plutôt qu'un 202
// mensonger. Ne bloque PAS jusqu'à la fin du job : Prepare est synchrone et
// rapide, l'exécution réelle continue en arrière-plan après le retour.
//
// M3 (correctif review V3) : marque TOUJOURS ctx via WithForce avant d'appeler
// Prepare — un déclenchement manuel (admin ou rattrapage au boot, cf.
// cmd/server/main.go) ignore la garde "jour du mois" de liability_snapshot/
// tax_provisions_estimate. Sans effet sur les jobs qui ne consultent pas
// IsForced (bank_sync, fx_refresh, networth_snapshot).
func (s *Scheduler) TriggerNow(ctx context.Context, jobName string) (uuid.UUID, error) {
	ctx = WithForce(ctx)
	for _, j := range s.jobs {
		if j.Name == jobName {
			return s.trigger(ctx, j)
		}
	}
	return uuid.Nil, ErrJobUnknown
}

// TriggerScoped exécute IMMÉDIATEMENT prepare sous le verrou single-flight du
// job jobName — MÊME verrou que celui du job planifié/enregistré sous ce nom
// (M3, revue adversariale) : utilisé par le callback de consentement pour que
// la sync post-callback ne coure JAMAIS en parallèle du bank_sync planifié ou
// d'un déclenchement manuel admin, sans que jobName soit forcément un job
// enregistré via New (contrairement à TriggerNow, qui ne connaît que les jobs
// enregistrés). Renvoie ErrJobAlreadyRunning si jobName est déjà en cours.
func (s *Scheduler) TriggerScoped(ctx context.Context, jobName string, prepare func(context.Context) (uuid.UUID, func(context.Context) error, error)) (uuid.UUID, error) {
	return s.trigger(ctx, Job{Name: jobName, Prepare: prepare})
}

func (s *Scheduler) trigger(ctx context.Context, j Job) (uuid.UUID, error) {
	s.mu.Lock()
	if s.running[j.Name] {
		s.mu.Unlock()
		return uuid.Nil, ErrJobAlreadyRunning
	}
	s.running[j.Name] = true
	s.mu.Unlock()

	jobID, execute, err := j.Prepare(ctx)
	if err != nil {
		s.mu.Lock()
		s.running[j.Name] = false
		s.mu.Unlock()
		return uuid.Nil, fmt.Errorf("scheduler: préparation job %q: %w", j.Name, err)
	}

	s.logger.Info("scheduler: démarrage job", "job", j.Name, "job_run_id", jobID)
	go func() {
		defer func() {
			s.mu.Lock()
			s.running[j.Name] = false
			s.mu.Unlock()
		}()
		// Contexte détaché de celui de la requête HTTP éventuelle qui a déclenché
		// TriggerNow (annulé dès la réponse envoyée) — le travail continue même
		// après la réponse 202.
		if err := execute(context.Background()); err != nil {
			s.logger.Error("scheduler: job en échec", "job", j.Name, "job_run_id", jobID, "err", err)
		}
	}()

	return jobID, nil
}
