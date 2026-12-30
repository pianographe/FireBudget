package fx

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type fakeRateKey struct {
	date  time.Time
	base  string
	quote string
}

type fakeFxRepo struct {
	mu        sync.Mutex
	rates     map[fakeRateKey]string // clé -> rate (dernière valeur upsertée, ON CONFLICT DO UPDATE)
	upserts   int                    // nombre TOTAL d'appels UpsertFxRate (prouve idempotence : 2 runs identiques -> même contenu final, upserts compte les appels)
	jobStatus []string
}

func newFakeFxRepo() *fakeFxRepo {
	return &fakeFxRepo{rates: map[fakeRateKey]string{}}
}

func (f *fakeFxRepo) UpsertFxRate(ctx context.Context, rateDate time.Time, base, quote, rate, source string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rates[fakeRateKey{rateDate, base, quote}] = rate
	f.upserts++
	return nil
}

func (f *fakeFxRepo) CountFxRates(ctx context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return int64(len(f.rates)), nil
}

func (f *fakeFxRepo) StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error) {
	return uuid.New(), nil
}

func (f *fakeFxRepo) FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobStatus = append(f.jobStatus, status)
	return nil
}

type fakeFxClient struct {
	resp *LatestResponse
	err  error
}

func (f *fakeFxClient) Latest(ctx context.Context, base string) (*LatestResponse, error) {
	return f.resp, f.err
}

func TestRunner_Execute_StoresInverseRate(t *testing.T) {
	repo := newFakeFxRepo()
	client := &fakeFxClient{resp: &LatestResponse{
		Amount: 1, Base: "EUR", Date: "2026-07-31",
		Rates: map[string]float64{"USD": 1.1485},
	}}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled: %v", err)
	}

	rateDate := time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC)
	got, ok := repo.rates[fakeRateKey{rateDate, "USD", "EUR"}]
	if !ok {
		t.Fatal("aucun taux stocké pour USD/EUR")
	}
	// 1/1.1485 ≈ 0.87070091... — stocké base=devise/quote=EUR (spec V2), donc
	// l'INVERSE de la valeur Frankfurter (qui donne "USD pour 1 EUR").
	want := "0.87070091"
	if got != want {
		t.Errorf("rate USD = %q, want %q (1/1.1485, 8 décimales)", got, want)
	}
}

// TestRunner_Execute_MissingCurrency_Silent (spec V2, VND absent du
// référentiel BCE) : aucune erreur, aucune ligne pour la devise manquante —
// elle n'apparaît simplement jamais dans la réponse Frankfurter, rien à
// gérer de spécial côté Runner au-delà de ne pas planter sur un lot partiel.
func TestRunner_Execute_MissingCurrency_Silent(t *testing.T) {
	repo := newFakeFxRepo()
	client := &fakeFxClient{resp: &LatestResponse{
		Amount: 1, Base: "EUR", Date: "2026-07-31",
		Rates: map[string]float64{"USD": 1.1485, "GBP": 0.85573}, // pas de VND
	}}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled: %v (une devise manquante ne doit jamais faire échouer le job)", err)
	}
	if len(repo.rates) != 2 {
		t.Errorf("len(rates) = %d, want 2 (USD, GBP — VND silencieusement absent)", len(repo.rates))
	}
	rateDate := time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC)
	if _, ok := repo.rates[fakeRateKey{rateDate, "VND", "EUR"}]; ok {
		t.Error("une ligne VND a été créée alors qu'elle ne devrait jamais l'être")
	}
	if repo.jobStatus[len(repo.jobStatus)-1] != "success" {
		t.Errorf("statut job = %q, want success", repo.jobStatus[len(repo.jobStatus)-1])
	}
}

// TestRunner_Execute_Idempotent : rejouer le même run deux fois produit
// EXACTEMENT le même état final (ON CONFLICT DO UPDATE, cf. repository —
// vérifié ici côté Runner via le fake qui reproduit fidèlement cette
// sémantique d'upsert par clé).
func TestRunner_Execute_Idempotent(t *testing.T) {
	repo := newFakeFxRepo()
	client := &fakeFxClient{resp: &LatestResponse{
		Amount: 1, Base: "EUR", Date: "2026-07-31",
		Rates: map[string]float64{"USD": 1.1485},
	}}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatalf("1er run: %v", err)
	}
	firstLen := len(repo.rates)
	firstUpserts := repo.upserts

	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatalf("2e run: %v", err)
	}
	if len(repo.rates) != firstLen {
		t.Errorf("len(rates) après 2e run = %d, want %d (idempotent, pas de doublon)", len(repo.rates), firstLen)
	}
	if repo.upserts != firstUpserts*2 {
		t.Errorf("upserts = %d, want %d (2 appels UpsertFxRate au total, même clé écrasée)", repo.upserts, firstUpserts*2)
	}
}

func TestRunner_Execute_ClientError_JobMarkedError(t *testing.T) {
	repo := newFakeFxRepo()
	client := &fakeFxClient{err: errors.New("réseau indisponible")}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunScheduled(context.Background()); err == nil {
		t.Error("RunScheduled: err = nil, want une erreur (client Frankfurter en échec)")
	}
	if len(repo.jobStatus) == 0 || repo.jobStatus[0] != "error" {
		t.Errorf("jobStatus = %v, want [error]", repo.jobStatus)
	}
}

func TestRunner_Execute_InvalidDate_Errors(t *testing.T) {
	repo := newFakeFxRepo()
	client := &fakeFxClient{resp: &LatestResponse{Base: "EUR", Date: "pas-une-date", Rates: map[string]float64{"USD": 1.1}}}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunScheduled(context.Background()); err == nil {
		t.Error("RunScheduled: err = nil, want une erreur (date Frankfurter illisible)")
	}
}
