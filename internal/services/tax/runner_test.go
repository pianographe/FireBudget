package tax

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
)

// fakeTxn est une transaction fictive minimale pour fakeRepo.
type fakeTxn struct {
	slug   string
	amount float64
	date   time.Time
}

type storedProvision struct {
	amount   string
	computed bool
}

// fakeRepo implémente tax.Repository en mémoire — SumAmountByCategorySlug
// somme réellement les fakeTxn dans [from, to], comme le ferait la vraie
// requête SQL (nécessaire pour tester G3 : la fenêtre de sommation doit
// changer selon la période recalculée).
type fakeRepo struct {
	settled    []models.TaxProvision
	settings   map[string]string
	deleted    map[string]bool
	paid       string
	paidIDs    []uuid.UUID
	due        map[string]time.Time
	entities   map[string]uuid.UUID
	txns       []fakeTxn
	provisions map[string]storedProvision
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{settings: map[string]string{"tax_regime": "is"}, deleted: map[string]bool{}, due: map[string]time.Time{},
		entities:   map[string]uuid.UUID{"sasu": uuid.New()},
		provisions: map[string]storedProvision{},
	}
}

func (f *fakeRepo) GetEntityBySlug(ctx context.Context, slug string) (uuid.UUID, error) {
	return f.entities[slug], nil
}

func (f *fakeRepo) SumAmountByCategorySlug(ctx context.Context, entityID uuid.UUID, slug string, from, to time.Time) (string, error) {
	var sum float64
	for _, t := range f.txns {
		if t.slug != slug {
			continue
		}
		if t.date.Before(from) || t.date.After(to) {
			continue
		}
		sum += t.amount
	}
	return strconv.FormatFloat(sum, 'f', 2, 64), nil
}

func provisionKey(kind string, periodStart, periodEnd time.Time) string {
	return kind + "|" + periodStart.Format("2006-01-02") + "|" + periodEnd.Format("2006-01-02")
}

func (f *fakeRepo) UpsertComputedTaxProvision(ctx context.Context, entityID uuid.UUID, kind string, periodStart, periodEnd time.Time, amount string, dueDate time.Time) (bool, error) {
	key := provisionKey(kind, periodStart, periodEnd)
	if existing, ok := f.provisions[key]; ok && !existing.computed {
		return false, nil // override humain protégé
	}
	f.due[key] = dueDate
	f.provisions[key] = storedProvision{amount: amount, computed: true}
	return true, nil
}

func (f *fakeRepo) StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error) {
	return uuid.New(), nil
}

func (f *fakeRepo) FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error {
	return nil
}

func mustParseDate(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func (f *fakeRepo) GetSettings(context.Context) (map[string]string, error) { return f.settings, nil }
func (f *fakeRepo) DeleteComputedTaxProvisions(_ context.Context, _ uuid.UUID, k string, monthly bool) (int64, error) {
	f.deleted[k] = monthly
	return 1, nil
}
func (f *fakeRepo) ListTaxProvisions(context.Context, *uuid.UUID) ([]models.TaxProvision, error) {
	return append(f.settled, models.TaxProvision{Kind: "vat", Status: "open", PeriodStart: mustParseDate("2026-03-01"), PeriodEnd: mustParseDate("2026-03-31")}), nil
}
func (f *fakeRepo) ListVATPaymentCandidates(context.Context, uuid.UUID, time.Time, time.Time) ([]repository.VATPaymentCandidate, error) {
	return []repository.VATPaymentCandidate{{Description: "TVA1-032026", Amount: "-99.00"}, {Description: "TVA1-042026", Amount: "-186.42", BookingDate: mustParseDate("2026-04-21")}}, nil
}
func (f *fakeRepo) MarkTaxProvisionPaid(_ context.Context, id uuid.UUID, date time.Time, amount string, _ uuid.UUID) error {
	f.paidIDs = append(f.paidIDs, id)
	f.paid = date.Format(time.DateOnly) + " " + amount
	return nil
}

func TestRunnerMonthlyVATAndRegime(t *testing.T) {
	for _, regime := range []string{"ir", "is"} {
		repo := newFakeRepo()
		repo.settings["tax_regime"] = regime
		d := mustParseDate("2026-03-28")
		repo.txns = []fakeTxn{{"ca", 1200, d}, {"remuneration", -1000, d}, {"indemnites-km", -123, d}}
		r := Runner{Repo: repo, Now: func() time.Time { return mustParseDate("2026-04-02") }}
		if err := r.RunScheduled(context.Background()); err != nil {
			t.Fatal(err)
		}
		key := "vat|2026-03-01|2026-03-31"
		if repo.provisions[key].amount != "200.00" || repo.due[key].Format(time.DateOnly) != "2026-04-24" || !repo.deleted["vat"] || repo.paid != "2026-04-21 186.42" || len(repo.provisions) != 4 {
			t.Fatalf("TVA %+v", repo)
		}
		annual := "|2026-01-01|2026-12-31"
		_, is := repo.provisions["is"+annual]
		csg, hasCSG := repo.provisions["csg"+annual]
		obsolete := "is"
		if regime == "is" {
			obsolete = "csg"
		}
		if flag, ok := repo.deleted[obsolete]; !ok || flag || is != (regime == "is") || hasCSG == is || hasCSG && (csg.amount != "97.00" || repo.due["csg"+annual].Format(time.DateOnly) != "2027-11-30") {
			t.Fatalf("%s %+v", regime, repo)
		}
	}
}

// TestG3_January_RecomputesPreviousFiscalYear vérifie le volet IS de G3 :
// une transaction de décembre postée en retard, découverte seulement en
// janvier, doit être absorbée dans l'IS de l'exercice PRÉCÉDENT.
func TestG3_January_RecomputesPreviousFiscalYear(t *testing.T) {
	repo := newFakeRepo()
	repo.txns = []fakeTxn{
		{slug: "ca", amount: 12000.00, date: mustParseDate("2025-12-28")},
	}
	runner := &Runner{Repo: repo, Now: func() time.Time { return mustParseDate("2026-01-02") }}

	if err := runner.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled: %v", err)
	}

	prevYearKey := provisionKey("is", mustParseDate("2025-01-01"), mustParseDate("2025-12-31"))
	if _, ok := repo.provisions[prevYearKey]; !ok {
		t.Fatal("provision IS 2025 absente — la transaction de décembre postée en retard n'a jamais été absorbée")
	}
}

// TestG3_NonJanuary_NeverRecomputesPreviousFiscalYear — en dehors de janvier,
// l'exercice précédent (déjà clos depuis longtemps) ne doit PAS être
// recalculé indéfiniment (coût inutile, et surtout aucune raison légitime :
// le seul mois où décembre peut encore être en retard, c'est janvier).
func TestG3_NonJanuary_NeverRecomputesPreviousFiscalYear(t *testing.T) {
	repo := newFakeRepo()
	runner := &Runner{Repo: repo, Now: func() time.Time { return mustParseDate("2026-06-02") }}

	if err := runner.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled: %v", err)
	}

	prevYearKey := provisionKey("is", mustParseDate("2025-01-01"), mustParseDate("2025-12-31"))
	if _, ok := repo.provisions[prevYearKey]; ok {
		t.Error("provision IS 2025 recalculée en juin — ne devrait arriver qu'en janvier")
	}
}

// TestM3_ScheduledRun_SkipsOnWrongDay vérifie que la garde "jour != 2" reste
// active pour le ticker planifié (RunScheduled, forced=false).
func TestM3_ScheduledRun_SkipsOnWrongDay(t *testing.T) {
	repo := newFakeRepo()
	repo.txns = []fakeTxn{{slug: "ca", amount: 1000.00, date: mustParseDate("2026-06-10")}}
	runner := &Runner{Repo: repo, Now: func() time.Time { return mustParseDate("2026-06-15") }} // pas le 2

	if err := runner.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled: %v", err)
	}
	if len(repo.provisions) != 0 {
		t.Errorf("provisions = %+v, want aucune (jour != 2, jamais forcé)", repo.provisions)
	}
}

// TestM3_ForcedRun_BypassesWrongDayGuard — un déclenchement manuel (admin,
// ou rattrapage au boot) doit produire un résultat MÊME un jour où le job
// planifié se dérobe normalement.
func TestM3_ForcedRun_BypassesWrongDayGuard(t *testing.T) {
	repo := newFakeRepo()
	repo.txns = []fakeTxn{{slug: "ca", amount: 1000.00, date: mustParseDate("2026-06-10")}}
	runner := &Runner{Repo: repo, Now: func() time.Time { return mustParseDate("2026-06-15") }} // pas le 2

	if err := runner.RunForced(context.Background()); err != nil {
		t.Fatalf("RunForced: %v", err)
	}
	if len(repo.provisions) == 0 {
		t.Error("aucune provision créée par un déclenchement forcé — la garde jour du mois n'a pas été bypassée")
	}
}

func TestRunnerSkipsPaidVAT(t *testing.T) {
	repo := newFakeRepo()
	repo.settled = []models.TaxProvision{{Kind: "vat", Status: "paid", PeriodStart: mustParseDate("2026-02-01"), PeriodEnd: mustParseDate("2026-02-28")}}
	repo.settings = map[string]string{"vat_rate": "0.10", "csg_rate": "0.05"}
	repo.txns = []fakeTxn{{"ca", 1100, mustParseDate("2026-03-02")}, {"remuneration", -1000, mustParseDate("2026-03-01")}}
	r := Runner{Repo: repo, Now: func() time.Time { return mustParseDate("2026-04-02") }}
	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := repo.provisions["vat|2026-02-01|2026-02-28"]; ok {
		t.Fatal("TVA payée recalculée")
	}
	if repo.provisions["vat|2026-03-01|2026-03-31"].amount != "100.00" || repo.provisions["csg|2026-01-01|2026-12-31"].amount != "50.00" {
		t.Fatal(repo.provisions)
	}
}

func TestManualQuarterlyVATStaysOpen(t *testing.T) {
	repo := newFakeRepo()
	repo.settled = []models.TaxProvision{{ID: uuid.New(), Kind: "vat", Status: "open", PeriodStart: mustParseDate("2026-03-01"), PeriodEnd: mustParseDate("2026-05-31")}}
	r := Runner{Repo: repo, Now: func() time.Time { return mustParseDate("2026-04-02") }}
	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.paidIDs) != 1 || repo.paidIDs[0] != uuid.Nil {
		t.Fatal(repo.paidIDs)
	}
}
