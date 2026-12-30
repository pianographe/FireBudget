package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// blockingJob construit un Job dont l'exécution bloque jusqu'à ce que release
// soit fermé — sert à simuler "toujours en cours" pour tester le single-flight.
func blockingJob(name string, release <-chan struct{}) (Job, *int) {
	prepareCalls := 0
	j := Job{
		Name: name,
		At:   "03:30",
		Prepare: func(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
			prepareCalls++
			id := uuid.New()
			exec := func(context.Context) error {
				<-release
				return nil
			}
			return id, exec, nil
		},
	}
	return j, &prepareCalls
}

func TestTriggerNow_UnknownJob(t *testing.T) {
	s, err := New(testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.TriggerNow(context.Background(), "does-not-exist"); !errors.Is(err, ErrJobUnknown) {
		t.Errorf("err = %v, want ErrJobUnknown", err)
	}
}

func TestTriggerNow_SingleFlight_RejectsConcurrentTrigger(t *testing.T) {
	release := make(chan struct{})
	job, _ := blockingJob("bank_sync", release)
	defer close(release)

	s, err := New(testLogger(), job)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	id1, err := s.TriggerNow(context.Background(), "bank_sync")
	if err != nil {
		t.Fatalf("1er TriggerNow: %v", err)
	}
	if id1 == uuid.Nil {
		t.Fatal("1er TriggerNow: job_run_id vide")
	}

	// Le job est toujours "en cours" (bloqué sur release) : un 2e déclenchement
	// immédiat doit être rejeté.
	_, err = s.TriggerNow(context.Background(), "bank_sync")
	if !errors.Is(err, ErrJobAlreadyRunning) {
		t.Fatalf("2e TriggerNow pendant exécution : err = %v, want ErrJobAlreadyRunning", err)
	}
}

func TestTriggerNow_AllowsNewRunAfterPreviousCompletes(t *testing.T) {
	release := make(chan struct{})
	job, prepareCalls := blockingJob("bank_sync", release)

	s, err := New(testLogger(), job)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := s.TriggerNow(context.Background(), "bank_sync"); err != nil {
		t.Fatalf("1er TriggerNow: %v", err)
	}
	close(release) // laisse le job "en cours" se terminer

	// Attend (borné) que le single-flight se libère après la fin du job.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := s.TriggerNow(context.Background(), "bank_sync"); err == nil {
			if *prepareCalls != 2 {
				t.Errorf("prepareCalls = %d, want 2", *prepareCalls)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("le job n'a jamais pu être redéclenché après la fin du précédent (single-flight bloqué)")
}

func TestCheckAndRun_TriggersOnceAtScheduledTime(t *testing.T) {
	var triggered int
	job := Job{
		Name: "bank_sync",
		At:   "03:30",
		Prepare: func(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
			triggered++
			return uuid.New(), func(context.Context) error { return nil }, nil
		},
	}
	s, err := New(testLogger(), job)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.jitter["bank_sync"] = 0 // désactive le jitter aléatoire pour un test déterministe

	lastRunDate := map[string]string{}
	before := time.Date(2026, 8, 3, 3, 29, 0, 0, s.loc)
	s.checkAndRun(context.Background(), before, lastRunDate)
	if triggered != 0 {
		t.Fatalf("avant l'horaire (03:29 < 03:30) : triggered = %d, want 0", triggered)
	}

	atTime := time.Date(2026, 8, 3, 3, 30, 0, 0, s.loc)
	s.checkAndRun(context.Background(), atTime, lastRunDate)
	if triggered != 1 {
		t.Fatalf("à l'horaire (03:30) : triggered = %d, want 1", triggered)
	}

	// Un second passage la même minute/jour ne redéclenche pas.
	s.checkAndRun(context.Background(), atTime.Add(time.Minute), lastRunDate)
	if triggered != 1 {
		t.Fatalf("même jour, second tick : triggered = %d, want toujours 1 (pas de double déclenchement)", triggered)
	}
}

func TestCheckAndRun_RetriggersNextDay(t *testing.T) {
	var triggered int
	job := Job{
		Name: "bank_sync",
		At:   "03:30",
		Prepare: func(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
			triggered++
			return uuid.New(), func(context.Context) error { return nil }, nil
		},
	}
	s, err := New(testLogger(), job)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.jitter["bank_sync"] = 0

	lastRunDate := map[string]string{}
	day1 := time.Date(2026, 8, 3, 3, 30, 0, 0, s.loc)
	s.checkAndRun(context.Background(), day1, lastRunDate)

	// L'exécution de day1 se termine dans sa propre goroutine (single-flight
	// asynchrone) : attendre (borné) qu'elle libère le verrou avant de simuler
	// day2, sinon le déclenchement day2 serait rejeté par ErrJobAlreadyRunning
	// pour une raison de timing de test, pas de logique métier.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		stillRunning := s.running["bank_sync"]
		s.mu.Unlock()
		if !stillRunning {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	day2 := time.Date(2026, 8, 4, 3, 30, 0, 0, s.loc)
	s.checkAndRun(context.Background(), day2, lastRunDate)

	if triggered != 2 {
		t.Errorf("triggered = %d, want 2 (une fois par jour)", triggered)
	}
}

// TestTriggerScoped_SharesLockWithRegisteredJob (M3, revue adversariale) :
// TriggerScoped(ctx, "bank_sync", ...) doit être rejeté par le MÊME verrou
// single-flight qu'un job "bank_sync" enregistré via New — la sync
// post-callback ne doit jamais courir en parallèle d'une sync planifiée ou
// d'un déclenchement manuel admin, tous les trois partageant le nom de job
// "bank_sync".
func TestTriggerScoped_SharesLockWithRegisteredJob(t *testing.T) {
	release := make(chan struct{})
	registeredJob, _ := blockingJob("bank_sync", release)
	defer close(release)

	s, err := New(testLogger(), registeredJob)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Le job enregistré "bank_sync" est déclenché (ex. par l'admin, ou par le
	// scheduler) et reste "en cours" (bloqué sur release).
	if _, err := s.TriggerNow(context.Background(), "bank_sync"); err != nil {
		t.Fatalf("TriggerNow: %v", err)
	}

	// TriggerScoped sous le MÊME nom de job doit être rejeté tant que le
	// premier n'est pas terminé.
	scopedPrepareCalls := 0
	_, err = s.TriggerScoped(context.Background(), "bank_sync", func(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
		scopedPrepareCalls++
		return uuid.New(), func(context.Context) error { return nil }, nil
	})
	if !errors.Is(err, ErrJobAlreadyRunning) {
		t.Fatalf("TriggerScoped pendant que le job enregistré tourne : err = %v, want ErrJobAlreadyRunning", err)
	}
	if scopedPrepareCalls != 0 {
		t.Errorf("scopedPrepareCalls = %d, want 0 (prepare ne doit même pas être appelé si le verrou est déjà pris)", scopedPrepareCalls)
	}
}

// TestScheduler_RecentSuccess_SkipsBootCatchUp (F4, revue adversariale) :
// si RecentSuccess renvoie un succès de moins de 24h, le passage immédiat au
// démarrage (Run) ne doit PAS redéclencher le job.
func TestScheduler_RecentSuccess_SkipsBootCatchUp(t *testing.T) {
	var triggered int32
	fixedNow := time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC) // largement après 03:30
	job := Job{
		Name: "bank_sync",
		At:   "03:30",
		Prepare: func(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
			atomic.AddInt32(&triggered, 1)
			return uuid.New(), func(context.Context) error { return nil }, nil
		},
		RecentSuccess: func(ctx context.Context) (time.Time, bool, error) {
			return fixedNow.Add(-2 * time.Hour), true, nil // succès il y a 2h
		},
	}
	s, err := New(testLogger(), job)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.jitter["bank_sync"] = 0

	lastRunDate := map[string]string{}
	s.seedRecentSuccesses(context.Background(), fixedNow, lastRunDate)
	s.checkAndRun(context.Background(), fixedNow, lastRunDate)

	if got := atomic.LoadInt32(&triggered); got != 0 {
		t.Errorf("triggered = %d, want 0 (succès récent <24h, pas de rattrapage au boot)", got)
	}
	// Correctif 2026-08-07 : lastRunDate se pré-marque au jour DU SUCCÈS
	// (lastSuccess.In(s.loc)), pas au jour de fixedNow — ici les deux
	// coïncident (succès il y a 2h, même jour calendaire à Paris), mais
	// l'assertion vérifie explicitement la valeur ATTENDUE APRÈS LE FIX
	// (dérivée de lastSuccess), pas une coïncidence avec fixedNow qui
	// masquerait une régression vers l'ancien bug (jour du boot).
	wantDate := fixedNow.Add(-2 * time.Hour).In(s.loc).Format("2006-01-02")
	if lastRunDate["bank_sync"] != wantDate {
		t.Errorf("lastRunDate = %q, want %q (le jour DU succès)", lastRunDate["bank_sync"], wantDate)
	}
}

// TestScheduler_RecentSuccess_YesterdaySuccess_DoesNotBlockTodaysRun
// (bug prod 2026-08-07, seed scheduler) : reproduit exactement le scénario
// constaté — succès la veille à 18h, redémarrage (déploiement) à 00h25,
// horaire cible 03:30 le jour même. Avant le fix, seedRecentSuccesses
// marquait lastRunDate["bank_sync"] = AUJOURD'HUI (jour du boot, < 24h
// depuis le succès d'hier) et le tick de 03:30 ne déclenchait plus rien —
// la sync de la nuit sautait entièrement. Après le fix, lastRunDate pointe
// sur HIER (jour du succès) : le tick de 03:30 déclenche normalement.
func TestScheduler_RecentSuccess_YesterdaySuccess_DoesNotBlockTodaysRun(t *testing.T) {
	var triggered int32
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	yesterday18h := time.Date(2026, 8, 6, 18, 0, 0, 0, loc)
	bootTime := time.Date(2026, 8, 7, 0, 25, 0, 0, loc)   // redémarrage/déploiement
	tickAt0330 := time.Date(2026, 8, 7, 3, 30, 0, 0, loc) // horaire cible du jour

	job := Job{
		Name: "bank_sync",
		At:   "03:30",
		Prepare: func(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
			atomic.AddInt32(&triggered, 1)
			return uuid.New(), func(context.Context) error { return nil }, nil
		},
		RecentSuccess: func(ctx context.Context) (time.Time, bool, error) {
			return yesterday18h, true, nil // succès hier soir, < 24h avant le boot
		},
	}
	s, err := New(testLogger(), job)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.jitter["bank_sync"] = 0

	lastRunDate := map[string]string{}
	s.seedRecentSuccesses(context.Background(), bootTime, lastRunDate)
	if lastRunDate["bank_sync"] != "2026-08-06" {
		t.Fatalf("lastRunDate = %q, want 2026-08-06 (jour DU succès, pas 2026-08-07 = jour du boot)", lastRunDate["bank_sync"])
	}

	// Passage immédiat au boot (00h25) : l'horaire cible (03:30) n'est pas
	// encore atteint, rien ne doit se déclencher.
	s.checkAndRun(context.Background(), bootTime, lastRunDate)
	if got := atomic.LoadInt32(&triggered); got != 0 {
		t.Fatalf("triggered = %d, want 0 juste après le boot (03:30 pas encore atteint)", got)
	}

	// Tick de 03:30 : AUCUNE sync n'a encore eu lieu AUJOURD'HUI (le succès
	// pré-semé date d'hier) — le job doit se déclencher normalement.
	s.checkAndRun(context.Background(), tickAt0330, lastRunDate)
	if got := atomic.LoadInt32(&triggered); got != 1 {
		t.Errorf("triggered = %d, want 1 (le succès d'hier ne doit pas bloquer le déclenchement d'aujourd'hui — c'est le bug prod corrigé)", got)
	}
}

// TestScheduler_RecentSuccess_TodaySuccess_StillBlocksDuplicateSameDay (F4,
// non-régression du correctif 2026-08-07) : un succès POST-MINUIT, déjà
// survenu AUJOURD'HUI, doit continuer à bloquer un second déclenchement du
// même jour — le fix ne doit pas transformer "jour du succès" en "jamais de
// blocage".
func TestScheduler_RecentSuccess_TodaySuccess_StillBlocksDuplicateSameDay(t *testing.T) {
	var triggered int32
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	today0335 := time.Date(2026, 8, 7, 3, 35, 0, 0, loc)    // la sync de 03:30 vient de réussir
	restartAt10h := time.Date(2026, 8, 7, 10, 0, 0, 0, loc) // redémarrage plus tard le même jour

	job := Job{
		Name: "bank_sync",
		At:   "03:30",
		Prepare: func(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
			atomic.AddInt32(&triggered, 1)
			return uuid.New(), func(context.Context) error { return nil }, nil
		},
		RecentSuccess: func(ctx context.Context) (time.Time, bool, error) {
			return today0335, true, nil
		},
	}
	s, err := New(testLogger(), job)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.jitter["bank_sync"] = 0

	lastRunDate := map[string]string{}
	s.seedRecentSuccesses(context.Background(), restartAt10h, lastRunDate)
	if lastRunDate["bank_sync"] != "2026-08-07" {
		t.Fatalf("lastRunDate = %q, want 2026-08-07 (le succès de 03:35 date bien d'aujourd'hui)", lastRunDate["bank_sync"])
	}
	s.checkAndRun(context.Background(), restartAt10h, lastRunDate)
	if got := atomic.LoadInt32(&triggered); got != 0 {
		t.Errorf("triggered = %d, want 0 (un succès déjà survenu aujourd'hui doit toujours bloquer le doublon du jour)", got)
	}
}

// TestScheduler_RecentSuccess_AllowsCatchUpWhenStale (F4) : un succès vieux
// de plus de 24h (ou absent) ne doit PAS empêcher le rattrapage normal.
func TestScheduler_RecentSuccess_AllowsCatchUpWhenStale(t *testing.T) {
	var triggered int32
	fixedNow := time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC)
	job := Job{
		Name: "bank_sync",
		At:   "03:30",
		Prepare: func(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
			atomic.AddInt32(&triggered, 1)
			return uuid.New(), func(context.Context) error { return nil }, nil
		},
		RecentSuccess: func(ctx context.Context) (time.Time, bool, error) {
			return time.Time{}, false, nil // jamais réussi
		},
	}
	s, err := New(testLogger(), job)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.jitter["bank_sync"] = 0

	lastRunDate := map[string]string{}
	s.seedRecentSuccesses(context.Background(), fixedNow, lastRunDate)
	s.checkAndRun(context.Background(), fixedNow, lastRunDate)

	if got := atomic.LoadInt32(&triggered); got != 1 {
		t.Errorf("triggered = %d, want 1 (aucun succès connu : rattrapage normal attendu)", got)
	}
}

// TestScheduler_RecentSuccess_ErrorFailsClosed (F4) : une erreur de lecture
// du dernier succès ne doit JAMAIS forcer un rattrapage — fail-closed, on
// laisse le comportement normal de checkAndRun décider (qui, ici, redéclenche
// puisque l'horaire est dépassé et rien n'a été pré-semé).
func TestScheduler_RecentSuccess_ErrorFailsClosed(t *testing.T) {
	var triggered int32
	fixedNow := time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC)
	job := Job{
		Name: "bank_sync",
		At:   "03:30",
		Prepare: func(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
			atomic.AddInt32(&triggered, 1)
			return uuid.New(), func(context.Context) error { return nil }, nil
		},
		RecentSuccess: func(ctx context.Context) (time.Time, bool, error) {
			return time.Time{}, false, errors.New("panne DB simulée")
		},
	}
	s, err := New(testLogger(), job)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.jitter["bank_sync"] = 0

	lastRunDate := map[string]string{}
	s.seedRecentSuccesses(context.Background(), fixedNow, lastRunDate)
	if _, seeded := lastRunDate["bank_sync"]; seeded {
		t.Error("lastRunDate pré-semé malgré une erreur RecentSuccess (devrait être fail-closed = pas de pré-semage forcé)")
	}
	// Le comportement normal (non lié à F4) reprend la main : l'horaire est
	// dépassé, rien n'a été pré-semé, donc checkAndRun déclenche normalement.
	s.checkAndRun(context.Background(), fixedNow, lastRunDate)
	if got := atomic.LoadInt32(&triggered); got != 1 {
		t.Errorf("triggered = %d, want 1 (fail-closed : comportement normal, pas de blocage forcé)", got)
	}
}
