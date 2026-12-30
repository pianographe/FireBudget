package sync

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/enablebanking"
)

// testLogger fournit un *slog.Logger silencieux pour les tests (sync.Runner
// journalise abondamment, aucun besoin de voir ces logs dans `go test`).
func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakeRepo est une implémentation en mémoire de sync.Repository, fidèle aux
// invariants PostgreSQL réellement exercés par sync.go :
//   - InsertBooked applique la même sémantique que
//     "ON CONFLICT (dedup_hash) WHERE status='booked' DO NOTHING" (index
//     partiel réel, cf. internal/database/migrations/001_initial_schema.sql) :
//     un dedup_hash déjà présent parmi les lignes booked est ignoré.
//   - ReplacePendingTransactions supprime tous les pending du compte puis
//     réinsère atomiquement le lot fourni (jamais de coexistence ancien/nouveau).
//
// Utilisée pour tester l'idempotence du dédup SANS base PostgreSQL réelle
// (contrainte d'environnement — cf. rapport de livraison, section "tests").
type fakeRepo struct {
	mu sync.Mutex

	connections map[uuid.UUID]*models.EBConnection
	accounts    map[uuid.UUID][]models.Account // connectionID -> comptes

	bookedHashes map[uuid.UUID]map[string]bool             // accountID -> dedup_hash -> présent
	bookedRows   map[uuid.UUID][]repository.TransactionRow // accountID -> lignes booked insérées, dans l'ordre
	pendingRows  map[uuid.UUID][]repository.TransactionRow // accountID -> lignes pending courantes

	jobRuns []fakeJobRun
	alerts  []fakeAlert
}

type fakeAlert struct {
	Kind     string
	Severity string
	Message  string
	Payload  []byte
}

type fakeJobRun struct {
	ID     uuid.UUID
	Name   string
	Status string
	Error  string
	Stats  []byte
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		connections:  map[uuid.UUID]*models.EBConnection{},
		accounts:     map[uuid.UUID][]models.Account{},
		bookedHashes: map[uuid.UUID]map[string]bool{},
		bookedRows:   map[uuid.UUID][]repository.TransactionRow{},
		pendingRows:  map[uuid.UUID][]repository.TransactionRow{},
	}
}

func (f *fakeRepo) addConnection(conn models.EBConnection, accounts ...models.Account) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := conn
	f.connections[conn.ID] = &c
	f.accounts[conn.ID] = accounts
}

// ListSyncableConnections reproduit le filtre réel (2026-08-04) :
// "active" OR ("error" AND sync_retryable).
func (f *fakeRepo) ListSyncableConnections(ctx context.Context) ([]models.EBConnection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.EBConnection
	for _, c := range f.connections {
		if c.Status == "active" || (c.Status == "error" && c.SyncRetryable) {
			out = append(out, *c)
		}
	}
	return out, nil
}

func (f *fakeRepo) GetConnection(ctx context.Context, id uuid.UUID) (*models.EBConnection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.connections[id]
	if !ok {
		return nil, repository.ErrConnectionNotFound
	}
	cp := *c
	return &cp, nil
}

// ListAccountsByConnection reproduit le filtre réel (correctif 2026-08-07,
// "compte-miroir Bourso") : seuls les comptes ACTIFS sont renvoyés — un
// compte inactif (détaché, ou miroir via is_mirror+is_active=false) ne doit
// jamais être soumis à la sync.
func (f *fakeRepo) ListAccountsByConnection(ctx context.Context, connectionID uuid.UUID) ([]models.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.Account
	for _, a := range f.accounts[connectionID] {
		if a.IsActive {
			out = append(out, a)
		}
	}
	return out, nil
}

// UpdateAccountCurrency mute la devise d'un compte, où qu'il soit rangé
// (recherche par id à travers toutes les connexions — le fake n'indexe pas
// les comptes autrement).
func (f *fakeRepo) UpdateAccountCurrency(ctx context.Context, accountID uuid.UUID, currency string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, accs := range f.accounts {
		for i := range accs {
			if accs[i].ID == accountID {
				accs[i].Currency = currency
				return nil
			}
		}
	}
	return nil
}

// MaxBookingDate reproduit MAX(booking_date) : ignore les lignes dont
// BookingDate est nil (pending sans date, bug prod 2026-08-03), exactement
// comme MAX() SQL ignore les NULL.
func (f *fakeRepo) MaxBookingDate(ctx context.Context, accountID uuid.UUID) (*time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := f.bookedRows[accountID]
	var max *time.Time
	for _, r := range rows {
		if r.BookingDate == nil {
			continue
		}
		if max == nil || r.BookingDate.After(*max) {
			max = r.BookingDate
		}
	}
	return max, nil
}

func (f *fakeRepo) InsertBooked(ctx context.Context, row repository.TransactionRow) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bookedHashes[row.AccountID] == nil {
		f.bookedHashes[row.AccountID] = map[string]bool{}
	}
	if f.bookedHashes[row.AccountID][row.DedupHash] {
		return false, nil // ON CONFLICT ... DO NOTHING
	}
	f.bookedHashes[row.AccountID][row.DedupHash] = true
	f.bookedRows[row.AccountID] = append(f.bookedRows[row.AccountID], row)
	return true, nil
}

func (f *fakeRepo) ReplacePendingTransactions(ctx context.Context, accountID uuid.UUID, rows []repository.TransactionRow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pendingRows[accountID] = append([]repository.TransactionRow(nil), rows...)
	return nil
}

func (f *fakeRepo) UpsertBalanceSnapshot(ctx context.Context, accountID uuid.UUID, date time.Time, balance, currency string) error {
	return nil
}

func (f *fakeRepo) SetConnectionStatus(ctx context.Context, id uuid.UUID, status, lastError string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.connections[id]; ok {
		c.Status = status
		c.LastError = lastError
	}
	return nil
}

// RecordConnectionSyncFailure reproduit l'incrément atomique du compteur
// d'échecs consécutifs et la pose du statut/marqueur retryable (2026-08-04).
func (f *fakeRepo) RecordConnectionSyncFailure(ctx context.Context, id uuid.UUID, status, lastError string, retryable bool) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.connections[id]
	if !ok {
		return 0, repository.ErrConnectionNotFound
	}
	c.Status = status
	c.LastError = lastError
	c.SyncRetryable = retryable
	c.SyncFailureCount++
	return c.SyncFailureCount, nil
}

func (f *fakeRepo) GiveUpConnectionRetry(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.connections[id]; ok {
		c.SyncRetryable = false
	}
	return nil
}

func (f *fakeRepo) MarkConnectionSyncSuccess(ctx context.Context, id uuid.UUID, syncedAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.connections[id]; ok {
		c.Status = "active"
		c.LastError = ""
		c.SyncRetryable = false
		c.SyncFailureCount = 0
		c.LastSyncAt = &syncedAt
	}
	return nil
}

func (f *fakeRepo) CreateAlert(ctx context.Context, kind, severity, message string, payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.alerts = append(f.alerts, fakeAlert{Kind: kind, Severity: severity, Message: message, Payload: payload})
	return nil
}

func (f *fakeRepo) StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.New()
	f.jobRuns = append(f.jobRuns, fakeJobRun{ID: id, Name: jobName, Status: "running"})
	return id, nil
}

func (f *fakeRepo) FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.jobRuns {
		if f.jobRuns[i].ID == id {
			f.jobRuns[i].Status = status
			f.jobRuns[i].Error = errMsg
			f.jobRuns[i].Stats = stats
		}
	}
	return nil
}

func (f *fakeRepo) CountTransactions(ctx context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, rows := range f.bookedRows {
		n += int64(len(rows))
	}
	for _, rows := range f.pendingRows {
		n += int64(len(rows))
	}
	return n, nil
}

// totalRows renvoie le nombre TOTAL de lignes logiques (booked + pending)
// pour un compte — utilisé par les tests pour vérifier l'absence de doublon
// pending→booked.
func (f *fakeRepo) totalRows(accountID uuid.UUID) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bookedRows[accountID]) + len(f.pendingRows[accountID])
}

// fakeEBClient est un enablebanking.Client de test, entièrement scripté par
// des fonctions injectées (pas de httptest ici : sync.go ne parle qu'à
// l'interface EBClient, jamais au client HTTP réel).
type fakeEBClient struct {
	mu sync.Mutex

	BalancesFunc     func(accountUID string) ([]enablebanking.Balance, error)
	TransactionsFunc func(accountUID, dateFrom string) ([]enablebanking.Transaction, error)

	transactionsCalls []string // dateFrom de chaque appel, dans l'ordre — inspecté par les tests deep-window
}

func (f *fakeEBClient) GetBalances(ctx context.Context, accountUID string) ([]enablebanking.Balance, error) {
	if f.BalancesFunc == nil {
		return nil, nil
	}
	return f.BalancesFunc(accountUID)
}

func (f *fakeEBClient) GetTransactions(ctx context.Context, accountUID, dateFrom string) ([]enablebanking.Transaction, error) {
	f.mu.Lock()
	f.transactionsCalls = append(f.transactionsCalls, dateFrom)
	f.mu.Unlock()
	if f.TransactionsFunc == nil {
		return nil, nil
	}
	return f.TransactionsFunc(accountUID, dateFrom)
}
