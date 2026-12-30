package sync

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"net"
	"net/url"
	"syscall"
	"testing"
	"time"

	"github.com/pianographe/firebudget/internal/services/enablebanking"
)

// TestRunner_NetworkOutage_RetriedNextNight : une coupure Internet pendant la
// sync laisse la connexion dans le périmètre de la nuit suivante, qui la
// réactive sans nouveau consentement bancaire.
func TestRunner_NetworkOutage_RetriedNextNight(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	down := true
	client := &fakeEBClient{
		BalancesFunc: func(string) ([]enablebanking.Balance, error) {
			if down {
				// Même enveloppe que enablebanking.Client (attempt puis doJSON).
				transport := &url.Error{Op: "Get", URL: "https://api.invalid/", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EHOSTUNREACH}}
				return nil, fmt.Errorf("échec après 4 tentatives: %w", fmt.Errorf("requête HTTP: %w", transport))
			}
			return nil, nil
		},
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunScheduled(context.Background()); err == nil {
		t.Fatal("nuit 1 (coupure) : erreur attendue")
	}
	after, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if after.Status != "error" || !after.SyncRetryable {
		t.Fatalf("après coupure : status=%q retryable=%v, want error/true", after.Status, after.SyncRetryable)
	}

	down = false
	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatalf("nuit 2 (réseau revenu) : %v", err)
	}
	after, err = repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if after.Status != "active" || after.SyncFailureCount != 0 {
		t.Errorf("après retour du réseau : status=%q échecs=%d, want active/0", after.Status, after.SyncFailureCount)
	}
}

func TestTransientHTTPFaults(t *testing.T) {
	for _, tc := range []struct {
		cause error
		want  bool
	}{
		{context.DeadlineExceeded, true}, {syscall.ECONNRESET, true}, {&net.DNSError{IsTemporary: true}, true},
		{context.Canceled, false}, {x509.UnknownAuthorityError{}, false}, {&net.DNSError{IsNotFound: true}, false},
		{errors.New("redirect refused"), false}, {enablebanking.ErrUnauthorized, false},
	} {
		if got := isTransientEBError(&url.Error{Op: "Get", Err: tc.cause}); got != tc.want {
			t.Errorf("%T: retry=%v", tc.cause, got)
		}
	}
}

type unavailableDB struct{ *fakeRepo }

func (*unavailableDB) MaxBookingDate(context.Context, uuid.UUID) (*time.Time, error) {
	return nil, errors.New("database unavailable")
}

func TestRunner_NetworkLimitAndDBFailure(t *testing.T) {
	for _, tc := range []struct {
		name          string
		cause         error
		calls, alerts int
	}{
		{"network", &url.Error{Op: "Get", Err: syscall.ENETUNREACH}, 3, 1},
		{"database", nil, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, acc := newTestConnAndAccount()
			repo := newFakeRepo()
			repo.addConnection(conn, acc)
			calls := 0
			client := &fakeEBClient{BalancesFunc: func(string) ([]enablebanking.Balance, error) { calls++; return nil, tc.cause }}
			r := &Runner{Repo: repo, Client: client, Logger: testLogger()}
			if tc.name == "database" {
				r.Repo = &unavailableDB{repo}
			}
			for i := 0; i < 4; i++ {
				r.RunScheduled(context.Background())
			}
			after, err := repo.GetConnection(context.Background(), conn.ID)
			if err != nil || calls != tc.calls || len(repo.alerts) != tc.alerts || after.SyncRetryable || after.Status != "error" {
				t.Fatalf("calls=%d alerts=%d retry=%v status=%s err=%v", calls, len(repo.alerts), after.SyncRetryable, after.Status, err)
			}
		})
	}
}
