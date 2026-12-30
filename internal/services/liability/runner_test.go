package liability

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
)

type fakeRepo struct {
	liabilities []models.Liability
	snapshots   map[string]string // liabilityID|date -> remaining_principal
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{snapshots: map[string]string{}}
}

func (f *fakeRepo) ListLiabilities(ctx context.Context) ([]models.Liability, error) {
	return f.liabilities, nil
}

func (f *fakeRepo) UpsertLiabilitySnapshot(ctx context.Context, liabilityID uuid.UUID, date time.Time, remainingPrincipal, source string) (*models.LiabilitySnapshot, error) {
	key := liabilityID.String() + "|" + date.Format("2006-01-02")
	f.snapshots[key] = remainingPrincipal
	return &models.LiabilitySnapshot{ID: uuid.New(), LiabilityID: liabilityID, SnapshotDate: date, RemainingPrincipal: remainingPrincipal, Source: source}, nil
}

func (f *fakeRepo) StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error) {
	return uuid.New(), nil
}

func (f *fakeRepo) FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error {
	return nil
}

func mustParseDate(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		t.Fatalf("date invalide: %v", err)
	}
	return d
}

// TestM3_ScheduledRun_SkipsOnWrongDay — le ticker planifié (RunScheduled)
// respecte la garde "1er du mois".
func TestM3_ScheduledRun_SkipsOnWrongDay(t *testing.T) {
	repo := newFakeRepo()
	repo.liabilities = []models.Liability{{
		ID: uuid.New(), PrincipalInitial: "10000.00", AnnualRate: "0.12", MonthlyPayment: "300.00",
		StartDate: mustParseDate(t, "2026-01-01"),
	}}
	runner := &Runner{Repo: repo, Now: func() time.Time { return mustParseDate(t, "2026-06-15") }}

	if err := runner.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled: %v", err)
	}
	if len(repo.snapshots) != 0 {
		t.Errorf("snapshots = %+v, want aucun (jour != 1, jamais forcé)", repo.snapshots)
	}
}

// TestM3_ForcedRun_BypassesWrongDayGuard — un déclenchement manuel doit
// produire un snapshot MÊME hors du 1er du mois.
func TestM3_ForcedRun_BypassesWrongDayGuard(t *testing.T) {
	repo := newFakeRepo()
	repo.liabilities = []models.Liability{{
		ID: uuid.New(), PrincipalInitial: "10000.00", AnnualRate: "0.12", MonthlyPayment: "300.00",
		StartDate: mustParseDate(t, "2026-01-01"),
	}}
	runner := &Runner{Repo: repo, Now: func() time.Time { return mustParseDate(t, "2026-06-15") }}

	if err := runner.RunForced(context.Background()); err != nil {
		t.Fatalf("RunForced: %v", err)
	}
	if len(repo.snapshots) != 1 {
		t.Errorf("snapshots = %+v, want 1 (déclenchement forcé, garde bypassée)", repo.snapshots)
	}
}
