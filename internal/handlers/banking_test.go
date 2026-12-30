package handlers

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/config"
	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/enablebanking"
	"github.com/pianographe/firebudget/internal/services/rules"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeBankingRepo est une implémentation en mémoire de BankingRepo, pour
// tester le handler de callback sans base PostgreSQL réelle. mu protège
// authorizations/connections : ConsumeAuthorization doit rester correcte sous
// appels concurrents (M1, cf. TestFakeBankingRepo_ConsumeAuthorization_ConcurrentRace_OnlyOneWins),
// exactement comme le UPDATE ... WHERE consumed_at IS NULL réel.
type fakeBankingRepo struct {
	ruleTransferFake
	mirrors int
	mu      sync.Mutex

	entities map[string]uuid.UUID

	connections    map[uuid.UUID]*models.EBConnection
	authorizations map[string]*models.EBAuthorization // state -> auth

	consumeCalls        int
	activateCalls       int
	upsertIBANCalls     int
	upsertUIDCalls      int
	setStatusCalls      []string // statuses passés à SetConnectionStatus, dans l'ordre
	deleteCascadeCalls  int
	deletedConnectionID uuid.UUID
}

func newFakeBankingRepo() *fakeBankingRepo {
	return &fakeBankingRepo{
		entities:       map[string]uuid.UUID{},
		connections:    map[uuid.UUID]*models.EBConnection{},
		authorizations: map[string]*models.EBAuthorization{},
	}
}

func (f *fakeBankingRepo) GetEntityBySlug(ctx context.Context, slug string) (uuid.UUID, error) {
	id, ok := f.entities[slug]
	if !ok {
		return uuid.Nil, repository.ErrEntityNotFound
	}
	return id, nil
}

func (f *fakeBankingRepo) CreateConnection(ctx context.Context, entityID uuid.UUID, aspspName, aspspCountry string) (*models.EBConnection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := &models.EBConnection{ID: uuid.New(), EntityID: entityID, ASPSPName: aspspName, ASPSPCountry: aspspCountry, Status: "pending"}
	f.connections[c.ID] = c
	return c, nil
}

func (f *fakeBankingRepo) CreateAuthorization(ctx context.Context, connectionID uuid.UUID, state string, expiresAt time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authorizations[state] = &models.EBAuthorization{ID: uuid.New(), ConnectionID: connectionID, State: state, ExpiresAt: expiresAt}
	return nil
}

func (f *fakeBankingRepo) GetAuthorizationByState(ctx context.Context, state string) (*models.EBAuthorization, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.authorizations[state]
	if !ok {
		return nil, repository.ErrAuthorizationNotFound
	}
	cp := *a
	return &cp, nil
}

// ConsumeAuthorization reproduit fidèlement la sémantique atomique du
// UPDATE ... WHERE consumed_at IS NULL réel (M1) : sous le mutex, une seule
// requête concurrente peut voir consumed_at encore nil et "gagner" (true) —
// toutes les autres, arrivées avant ou après, trouvent consumed_at déjà posé
// et reçoivent false.
func (f *fakeBankingRepo) ConsumeAuthorization(ctx context.Context, id uuid.UUID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.consumeCalls++
	for _, a := range f.authorizations {
		if a.ID == id {
			if a.ConsumedAt != nil {
				return false, nil
			}
			now := time.Now()
			a.ConsumedAt = &now
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeBankingRepo) ActivateConnection(ctx context.Context, id uuid.UUID, sessionIDEnc []byte, validUntil time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activateCalls++
	if c, ok := f.connections[id]; ok {
		c.Status = "active"
		c.EBSessionIDEnc = sessionIDEnc
		c.ValidUntil = &validUntil
	}
	return nil
}

func (f *fakeBankingRepo) GetConnection(ctx context.Context, id uuid.UUID) (*models.EBConnection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.connections[id]
	if !ok {
		return nil, repository.ErrConnectionNotFound
	}
	cp := *c
	return &cp, nil
}

func (f *fakeBankingRepo) SetConnectionStatus(ctx context.Context, id uuid.UUID, status, lastError string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setStatusCalls = append(f.setStatusCalls, status)
	if c, ok := f.connections[id]; ok {
		c.Status = status
		c.LastError = lastError
	}
	return nil
}

func (f *fakeBankingRepo) ListConnections(ctx context.Context) ([]repository.ConnectionSummary, error) {
	return nil, nil
}

// DeleteConnectionCascade reproduit la sémantique réelle a minima pour les
// tests de câblage du handler (le comportement de cascade lui-même —
// comptes détachés vs supprimés — est prouvé contre PostgreSQL réel par
// internal/repository/repository_integration_test.go, ce fake n'a pas de
// notion de comptes/transactions).
func (f *fakeBankingRepo) DeleteConnectionCascade(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteCascadeCalls++
	if _, ok := f.connections[id]; !ok {
		return repository.ErrConnectionNotFound
	}
	f.deletedConnectionID = id
	delete(f.connections, id)
	return nil
}

func (f *fakeBankingRepo) CountActiveConnections(ctx context.Context) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.connections {
		if c.Status == "active" {
			n++
		}
	}
	return n, nil
}

func (f *fakeBankingRepo) UpsertAccountByIBAN(ctx context.Context, entityID, connectionID uuid.UUID, ebAccountUID, name, iban, currency, kind string) (uuid.UUID, bool, error) {
	f.mu.Lock()
	f.upsertIBANCalls++
	f.mu.Unlock()
	return uuid.New(), false, nil
}

func (f *fakeBankingRepo) UpsertAccountByConnUID(ctx context.Context, entityID, connectionID uuid.UUID, ebAccountUID, name, currency, kind string) (uuid.UUID, error) {
	f.mu.Lock()
	f.upsertUIDCalls++
	f.mu.Unlock()
	return uuid.New(), nil
}

func (f *fakeBankingRepo) ListAccounts(ctx context.Context) ([]models.Account, error) {
	return nil, nil
}

func (f *fakeBankingRepo) GetAccount(ctx context.Context, id uuid.UUID) (*models.Account, error) {
	return nil, repository.ErrAccountNotFound
}

func (f *fakeBankingRepo) UpdateAccountName(ctx context.Context, id uuid.UUID, name string) error {
	return repository.ErrAccountNotFound
}

func (f *fakeBankingRepo) ListTransactions(ctx context.Context, filter repository.TransactionFilter) (*repository.TransactionsPage, error) {
	return &repository.TransactionsPage{}, nil
}

func (f *fakeBankingRepo) ListJobRuns(ctx context.Context, jobName string, limit int) ([]models.JobRun, error) {
	return nil, nil
}

// --- V2 : stubs minimaux (non exercés par les tests de ce fichier, qui
// portent sur le flow bancaire — cf. category_rules_test.go/categories_test.go
// pour la couverture dédiée de ces méthodes via un fake séparé). ---

func (f *fakeBankingRepo) GetTransaction(ctx context.Context, id uuid.UUID) (*models.Transaction, error) {
	return nil, repository.ErrTransactionNotFound
}

func (f *fakeBankingRepo) UpdateTransactionManualCategory(ctx context.Context, id uuid.UUID, categoryID *uuid.UUID) (*models.Transaction, error) {
	return nil, repository.ErrTransactionNotFound
}

func (f *fakeBankingRepo) UnpairTransaction(ctx context.Context, id uuid.UUID) (*models.Transaction, error) {
	return nil, repository.ErrTransactionNotFound
}

func (f *fakeBankingRepo) TransactionStats(ctx context.Context, from, to *time.Time, entity string) (*repository.TransactionStats, error) {
	return &repository.TransactionStats{}, nil
}

func (f *fakeBankingRepo) CreateCategory(ctx context.Context, parentID *uuid.UUID, slug, name, kind string) (*models.Category, error) {
	return nil, nil
}

func (f *fakeBankingRepo) ListCategories(ctx context.Context) ([]models.Category, error) {
	return nil, nil
}

func (f *fakeBankingRepo) GetCategory(ctx context.Context, id uuid.UUID) (*models.Category, error) {
	return nil, repository.ErrCategoryNotFound
}

func (f *fakeBankingRepo) UpdateCategory(ctx context.Context, id uuid.UUID, name, kind string) error {
	return repository.ErrCategoryNotFound
}

func (f *fakeBankingRepo) DeleteCategory(ctx context.Context, id uuid.UUID) error {
	return repository.ErrCategoryNotFound
}

func (f *fakeBankingRepo) CreateCategoryRule(ctx context.Context, r models.CategoryRule) (*models.CategoryRule, error) {
	return nil, nil
}

func (f *fakeBankingRepo) ListCategoryRules(ctx context.Context) ([]models.CategoryRule, error) {
	return nil, nil
}

func (f *fakeBankingRepo) GetCategoryRule(ctx context.Context, id uuid.UUID) (*models.CategoryRule, error) {
	return nil, repository.ErrCategoryRuleNotFound
}

func (f *fakeBankingRepo) UpdateCategoryRule(ctx context.Context, id uuid.UUID, r models.CategoryRule) error {
	return repository.ErrCategoryRuleNotFound
}

func (f *fakeBankingRepo) DeleteCategoryRule(ctx context.Context, id uuid.UUID) error {
	return repository.ErrCategoryRuleNotFound
}

func (f *fakeBankingRepo) ListTransactionsForPreview(ctx context.Context) ([]rules.Candidate, error) {
	return nil, nil
}

func (f *fakeBankingRepo) ListLatestFxRates(ctx context.Context) ([]models.FxRate, error) {
	return nil, nil
}

// fakeBankingEBClient est un BankingEBClient de test.
type fakeBankingEBClient struct {
	CreateSessionCalls    int
	CreateSessionFunc     func(code string) (*enablebanking.Session, error)
	StartAuthFunc         func(req enablebanking.StartAuthRequest) (*enablebanking.StartAuthResponse, error)
	DeleteSessionFunc     func(sessionID string) error
	ASPSPs                []enablebanking.ASPSP // renvoyé par ListASPSPs/ListASPSPsCached
	ListASPSPsCachedCalls int
}

func (f *fakeBankingEBClient) ListASPSPs(ctx context.Context, country string) ([]enablebanking.ASPSP, error) {
	return f.ASPSPs, nil
}

func (f *fakeBankingEBClient) ListASPSPsCached(ctx context.Context, country string) ([]enablebanking.ASPSP, error) {
	f.ListASPSPsCachedCalls++
	return f.ASPSPs, nil
}

func (f *fakeBankingEBClient) StartAuth(ctx context.Context, req enablebanking.StartAuthRequest) (*enablebanking.StartAuthResponse, error) {
	if f.StartAuthFunc != nil {
		return f.StartAuthFunc(req)
	}
	return &enablebanking.StartAuthResponse{URL: "https://bank.example/auth"}, nil
}

func (f *fakeBankingEBClient) CreateSession(ctx context.Context, code string) (*enablebanking.Session, error) {
	f.CreateSessionCalls++
	if f.CreateSessionFunc != nil {
		return f.CreateSessionFunc(code)
	}
	return &enablebanking.Session{SessionID: "sess-1", Access: enablebanking.Access{ValidUntil: time.Now().AddDate(0, 0, 90).Format(time.RFC3339)}}, nil
}

func (f *fakeBankingEBClient) DeleteSession(ctx context.Context, sessionID string) error {
	if f.DeleteSessionFunc != nil {
		return f.DeleteSessionFunc(sessionID)
	}
	return nil
}

// fakeSecretbox est un Secretbox de test (identité, pas de vrai chiffrement —
// suffisant pour vérifier le CÂBLAGE du handler, le chiffrement réel étant
// déjà testé exhaustivement dans internal/secretbox).
type fakeSecretbox struct{}

func (fakeSecretbox) Seal(plaintext []byte) ([]byte, error) {
	return append([]byte("sealed:"), plaintext...), nil
}
func (fakeSecretbox) Open(ciphertext []byte) ([]byte, error) { return ciphertext, nil }

// fakeSyncTrigger est un SyncTrigger de test.
type fakeSyncTrigger struct {
	mu           sync.Mutex
	PrepareCalls int
	LastConnID   uuid.UUID
}

func (f *fakeSyncTrigger) TriggerForConnection(ctx context.Context, connectionID uuid.UUID) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.PrepareCalls++
	f.LastConnID = connectionID
	return uuid.New(), nil
}

func newCallbackTestSetup() (*fakeBankingRepo, *fakeBankingEBClient, *fakeSyncTrigger, uuid.UUID) {
	repo := newFakeBankingRepo()
	client := &fakeBankingEBClient{}
	trigger := &fakeSyncTrigger{}

	entityID := uuid.New()
	repo.entities["perso"] = entityID
	conn, _ := repo.CreateConnection(context.Background(), entityID, "Boursorama", "FR")
	return repo, client, trigger, conn.ID
}

func TestCallbackHandler_UnknownState_RedirectsWithoutEBCall(t *testing.T) {
	repo, client, trigger, _ := newCallbackTestSetup()
	h := CallbackHandler(repo, client, fakeSecretbox{}, trigger, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/banking/callback?code=abc&state=inconnu", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc == "" || loc == "/reglages?connected=" {
		t.Errorf("Location = %q, want une redirection d'erreur vers /reglages", loc)
	}
	if client.CreateSessionCalls != 0 {
		t.Errorf("CreateSessionCalls = %d, want 0 (state inconnu : aucun appel EB)", client.CreateSessionCalls)
	}
}

func TestCallbackHandler_ExpiredState_RedirectsWithoutEBCall(t *testing.T) {
	repo, client, trigger, connID := newCallbackTestSetup()
	_ = repo.CreateAuthorization(context.Background(), connID, "state-expire", time.Now().Add(-time.Minute))
	h := CallbackHandler(repo, client, fakeSecretbox{}, trigger, testLogger())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/banking/callback?code=abc&state=state-expire", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	if client.CreateSessionCalls != 0 {
		t.Errorf("CreateSessionCalls = %d, want 0 (state expiré : aucun appel EB)", client.CreateSessionCalls)
	}
}

func TestCallbackHandler_AlreadyConsumedState_RedirectsWithoutEBCall(t *testing.T) {
	repo, client, trigger, connID := newCallbackTestSetup()
	_ = repo.CreateAuthorization(context.Background(), connID, "state-used", time.Now().Add(stateExpiry))
	auth, _ := repo.GetAuthorizationByState(context.Background(), "state-used")
	_, _ = repo.ConsumeAuthorization(context.Background(), auth.ID)

	h := CallbackHandler(repo, client, fakeSecretbox{}, trigger, testLogger())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/banking/callback?code=abc&state=state-used", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	if client.CreateSessionCalls != 0 {
		t.Errorf("CreateSessionCalls = %d, want 0 (state déjà consommé : aucun appel EB)", client.CreateSessionCalls)
	}
}

func TestCallbackHandler_ValidState_CreatesSessionUpsertsAccountsAndConsumesState(t *testing.T) {
	repo, client, trigger, connID := newCallbackTestSetup()
	_ = repo.CreateAuthorization(context.Background(), connID, "state-ok", time.Now().Add(stateExpiry))

	client.CreateSessionFunc = func(code string) (*enablebanking.Session, error) {
		if code != "auth-code-123" {
			t.Errorf("code reçu par CreateSession = %q, want auth-code-123", code)
		}
		return &enablebanking.Session{
			SessionID: "sess-xyz",
			Access:    enablebanking.Access{ValidUntil: time.Now().AddDate(0, 0, 90).Format(time.RFC3339)},
			Accounts: []enablebanking.AccountResource{
				{UID: "acc-1", Name: "Compte courant", Currency: "EUR", AccountID: enablebanking.AccountIdentification{IBAN: "FR7612345678901234567890123"}},
				{UID: "acc-2", Name: "Livret", Currency: "EUR"}, // pas d'IBAN
			},
		}, nil
	}

	h := CallbackHandler(repo, client, fakeSecretbox{}, trigger, testLogger())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/banking/callback?code=auth-code-123&state=state-ok", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302 (body=%s)", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	if loc != "/reglages?connected=Boursorama" {
		t.Errorf("Location = %q, want /reglages?connected=Boursorama", loc)
	}
	if client.CreateSessionCalls != 1 {
		t.Errorf("CreateSessionCalls = %d, want 1", client.CreateSessionCalls)
	}
	if repo.consumeCalls != 1 {
		t.Errorf("consumeCalls = %d, want 1", repo.consumeCalls)
	}
	if repo.activateCalls != 1 {
		t.Errorf("activateCalls = %d, want 1", repo.activateCalls)
	}
	if repo.upsertIBANCalls != 1 {
		t.Errorf("upsertIBANCalls = %d, want 1 (le compte avec IBAN)", repo.upsertIBANCalls)
	}
	if repo.upsertUIDCalls != 1 {
		t.Errorf("upsertUIDCalls = %d, want 1 (le compte sans IBAN)", repo.upsertUIDCalls)
	}

	updated, _ := repo.GetConnection(context.Background(), connID)
	if updated.Status != "active" {
		t.Errorf("status connexion = %q, want active", updated.Status)
	}

	if trigger.PrepareCalls != 1 {
		t.Errorf("PrepareCalls (sync post-callback) = %d, want 1", trigger.PrepareCalls)
	}
	if trigger.LastConnID != connID {
		t.Errorf("sync déclenchée pour la mauvaise connexion: %v, want %v", trigger.LastConnID, connID)
	}
}

func TestCallbackHandler_SessionCreationFails_MarksConnectionErrorAndConsumesState(t *testing.T) {
	repo, client, trigger, connID := newCallbackTestSetup()
	_ = repo.CreateAuthorization(context.Background(), connID, "state-fail", time.Now().Add(stateExpiry))

	client.CreateSessionFunc = func(code string) (*enablebanking.Session, error) {
		return nil, errFakeEBFailure
	}

	h := CallbackHandler(repo, client, fakeSecretbox{}, trigger, testLogger())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/banking/callback?code=abc&state=state-fail", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302", rec.Code)
	}
	if repo.consumeCalls != 1 {
		t.Errorf("consumeCalls = %d, want 1 (state consommé même si EB échoue ensuite : pas de rejeu possible)", repo.consumeCalls)
	}
	updated, _ := repo.GetConnection(context.Background(), connID)
	if updated.Status != "error" {
		t.Errorf("status connexion = %q, want error", updated.Status)
	}
	if trigger.PrepareCalls != 0 {
		t.Errorf("PrepareCalls = %d, want 0 (pas de sync déclenchée si la session n'a pas été créée)", trigger.PrepareCalls)
	}
}

type fakeEBError struct{ msg string }

func (e *fakeEBError) Error() string { return e.msg }

var errFakeEBFailure = &fakeEBError{msg: "panne EB simulée"}

// TestFakeBankingRepo_ConsumeAuthorization_ConcurrentRace_OnlyOneWins (M1,
// revue adversariale) : deux consommations concurrentes du même state ne
// doivent jamais toutes les deux réussir — exactement le comportement
// garanti côté PostgreSQL par UPDATE ... WHERE consumed_at IS NULL (une seule
// requête peut voir la ligne encore non consommée).
func TestFakeBankingRepo_ConsumeAuthorization_ConcurrentRace_OnlyOneWins(t *testing.T) {
	repo := newFakeBankingRepo()
	entityID := uuid.New()
	repo.entities["perso"] = entityID
	conn, _ := repo.CreateConnection(context.Background(), entityID, "Boursorama", "FR")
	_ = repo.CreateAuthorization(context.Background(), conn.ID, "state-race", time.Now().Add(stateExpiry))
	auth, err := repo.GetAuthorizationByState(context.Background(), "state-race")
	if err != nil {
		t.Fatalf("GetAuthorizationByState: %v", err)
	}

	const attempts = 50
	results := make(chan bool, attempts)
	var wg sync.WaitGroup
	wg.Add(attempts)
	for i := 0; i < attempts; i++ {
		go func() {
			defer wg.Done()
			won, err := repo.ConsumeAuthorization(context.Background(), auth.ID)
			if err != nil {
				t.Errorf("ConsumeAuthorization: %v", err)
				return
			}
			results <- won
		}()
	}
	wg.Wait()
	close(results)

	wins := 0
	for won := range results {
		if won {
			wins++
		}
	}
	if wins != 1 {
		t.Errorf("wins = %d sur %d tentatives concurrentes, want exactement 1", wins, attempts)
	}
}

// TestCallbackHandler_ConcurrentCallbacks_OnlyOneCallsEB (M1) : deux requêtes
// callback concurrentes portant le MÊME state (rejeu, double-clic, onglet
// dupliqué) ne doivent déclencher CreateSession qu'une seule fois — la
// perdante s'arrête sur la vérification atomique de state SANS jamais
// appeler l'API Enable Banking.
func TestCallbackHandler_ConcurrentCallbacks_OnlyOneCallsEB(t *testing.T) {
	repo, client, trigger, connID := newCallbackTestSetup()
	_ = repo.CreateAuthorization(context.Background(), connID, "state-concurrent", time.Now().Add(stateExpiry))

	var createSessionCalls int32
	client.CreateSessionFunc = func(code string) (*enablebanking.Session, error) {
		atomic.AddInt32(&createSessionCalls, 1)
		return &enablebanking.Session{
			SessionID: "sess-race",
			Access:    enablebanking.Access{ValidUntil: time.Now().AddDate(0, 0, 90).Format(time.RFC3339)},
		}, nil
	}

	h := CallbackHandler(repo, client, fakeSecretbox{}, trigger, testLogger())

	const attempts = 10
	var wg sync.WaitGroup
	wg.Add(attempts)
	for i := 0; i < attempts; i++ {
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/banking/callback?code=abc&state=state-concurrent", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&createSessionCalls); got != 1 {
		t.Errorf("CreateSession appelé %d fois sur %d callbacks concurrents du même state, want 1", got, attempts)
	}
}

// --- resolveConsentValidity (correctif défensif maximum_consent_validity, 2026-08-03) ---

func TestResolveConsentValidity_ASPSPWithLowerCap_UsesCap(t *testing.T) {
	aspsps := []enablebanking.ASPSP{
		{Name: "Boursorama", Country: "FR", MaximumConsentValiditySeconds: 90 * 24 * 3600}, // 90j
	}
	validity, capped := resolveConsentValidity(aspsps, "Boursorama")

	if !capped {
		t.Error("capped = false, want true (plafond ASPSP 90j < 180j maison)")
	}
	wantDays := 90
	if gotDays := int(validity / (24 * time.Hour)); gotDays != wantDays {
		t.Errorf("validity = %d jours, want %d", gotDays, wantDays)
	}
}

func TestResolveConsentValidity_NoASPSPMatch_DefaultsTo180Days(t *testing.T) {
	aspsps := []enablebanking.ASPSP{
		{Name: "Une Autre Banque", Country: "FR", MaximumConsentValiditySeconds: 30 * 24 * 3600},
	}
	validity, capped := resolveConsentValidity(aspsps, "Boursorama")

	if capped {
		t.Error("capped = true, want false (ASPSP demandé absent de la liste)")
	}
	if gotDays := int(validity / (24 * time.Hour)); gotDays != consentValidityDays {
		t.Errorf("validity = %d jours, want %d (défaut)", gotDays, consentValidityDays)
	}
}

func TestResolveConsentValidity_ASPSPWithoutCapField_DefaultsTo180Days(t *testing.T) {
	// maximum_consent_validity absent/zéro : l'ASPSP est dans la liste, mais
	// ne documente aucun plafond — ne JAMAIS traiter 0 comme "valide 0s".
	aspsps := []enablebanking.ASPSP{
		{Name: "Boursorama", Country: "FR"}, // MaximumConsentValiditySeconds == 0 (zero value)
	}
	validity, capped := resolveConsentValidity(aspsps, "Boursorama")

	if capped {
		t.Error("capped = true, want false (pas de plafond documenté par l'ASPSP)")
	}
	if gotDays := int(validity / (24 * time.Hour)); gotDays != consentValidityDays {
		t.Errorf("validity = %d jours, want %d (défaut)", gotDays, consentValidityDays)
	}
}

func TestResolveConsentValidity_ASPSPCapAbove180Days_DefaultWins(t *testing.T) {
	// Un plafond ASPSP plus large que le plafond maison (ex. 400j) ne doit
	// jamais faire monter la demande au-delà de consentValidityDays.
	aspsps := []enablebanking.ASPSP{
		{Name: "Boursorama", Country: "FR", MaximumConsentValiditySeconds: 400 * 24 * 3600},
	}
	validity, capped := resolveConsentValidity(aspsps, "Boursorama")

	if capped {
		t.Error("capped = true, want false (le plafond maison 180j est plus restrictif)")
	}
	if gotDays := int(validity / (24 * time.Hour)); gotDays != consentValidityDays {
		t.Errorf("validity = %d jours, want %d", gotDays, consentValidityDays)
	}
}

func TestResolveConsentValidity_EmptyASPSPList_DefaultsTo180Days(t *testing.T) {
	validity, capped := resolveConsentValidity(nil, "Boursorama")
	if capped {
		t.Error("capped = true, want false (liste ASPSP vide/indisponible)")
	}
	if gotDays := int(validity / (24 * time.Hour)); gotDays != consentValidityDays {
		t.Errorf("validity = %d jours, want %d", gotDays, consentValidityDays)
	}
}

// TestCreateConnectionHandler_UsesASPSPConsentCap est le test bout-en-bout
// demandé par la revue : un ASPSP avec un plafond de 90j doit se traduire en
// une demande StartAuth à ~90j (pas 180j) ; sans plafond, ~180j.
func TestCreateConnectionHandler_UsesASPSPConsentCap(t *testing.T) {
	repo := newFakeBankingRepo()
	entityID := uuid.New()
	repo.entities["perso"] = entityID
	cfg := &config.Config{EBRedirectURL: "https://budget.example.com/api/v1/banking/callback"}

	var gotValidUntil string
	client := &fakeBankingEBClient{
		ASPSPs: []enablebanking.ASPSP{
			{Name: "Boursorama", Country: "FR", MaximumConsentValiditySeconds: 90 * 24 * 3600},
		},
		StartAuthFunc: func(req enablebanking.StartAuthRequest) (*enablebanking.StartAuthResponse, error) {
			gotValidUntil = req.Access.ValidUntil
			return &enablebanking.StartAuthResponse{URL: "https://bank.example/auth"}, nil
		},
	}

	h := CreateConnectionHandler(repo, client, cfg, testLogger())
	body := `{"aspsp_name":"Boursorama","entity_slug":"perso"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/connections", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	assertValidUntilDays(t, gotValidUntil, 90)
	if client.ListASPSPsCachedCalls != 1 {
		t.Errorf("ListASPSPsCachedCalls = %d, want 1 (résolution du plafond via le cache, pas ListASPSPs brut)", client.ListASPSPsCachedCalls)
	}
}

func TestCreateConnectionHandler_NoASPSPCap_Defaults180Days(t *testing.T) {
	repo := newFakeBankingRepo()
	entityID := uuid.New()
	repo.entities["perso"] = entityID
	cfg := &config.Config{EBRedirectURL: "https://budget.example.com/api/v1/banking/callback"}

	var gotValidUntil string
	client := &fakeBankingEBClient{
		ASPSPs: []enablebanking.ASPSP{
			{Name: "Boursorama", Country: "FR"}, // pas de plafond documenté
		},
		StartAuthFunc: func(req enablebanking.StartAuthRequest) (*enablebanking.StartAuthResponse, error) {
			gotValidUntil = req.Access.ValidUntil
			return &enablebanking.StartAuthResponse{URL: "https://bank.example/auth"}, nil
		},
	}

	h := CreateConnectionHandler(repo, client, cfg, testLogger())
	body := `{"aspsp_name":"Boursorama","entity_slug":"perso"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/connections", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	assertValidUntilDays(t, gotValidUntil, consentValidityDays)
}

// assertValidUntilDays vérifie que gotValidUntil (RFC3339) tombe à ±1 jour de
// now+wantDays — tolérance large pour absorber le temps d'exécution du test,
// jamais un calcul de jour calendaire exact.
func assertValidUntilDays(t *testing.T, gotValidUntil string, wantDays int) {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, gotValidUntil)
	if err != nil {
		t.Fatalf("Access.ValidUntil = %q non RFC3339: %v", gotValidUntil, err)
	}
	gotDays := time.Until(parsed).Hours() / 24
	if gotDays < float64(wantDays)-1 || gotDays > float64(wantDays)+1 {
		t.Errorf("Access.ValidUntil correspond à %.1f jours, want ~%d", gotDays, wantDays)
	}
}

// --- resolvePSUType (déblocage Swan, 422 sur /auth — correctif 2026-08-03) ---

func TestResolvePSUType_BusinessOnlyASPSP_AutoSelectsBusiness(t *testing.T) {
	aspsps := []enablebanking.ASPSP{{Name: "Swan", Country: "FR", PSUTypes: []string{"business"}}}

	// Peu importe ce que le client demande (y compris rien, y compris
	// "personal" explicitement) : Swan ne supporte QUE business.
	for _, requested := range []string{"", "personal", "business"} {
		got := resolvePSUType(aspsps, "Swan", requested)
		if got != "business" {
			t.Errorf("requested=%q: resolvePSUType = %q, want business (auto, banque business-only)", requested, got)
		}
	}
}

func TestResolvePSUType_PersonalOnlyASPSP_AutoSelectsPersonal(t *testing.T) {
	aspsps := []enablebanking.ASPSP{{Name: "Boursorama", Country: "FR", PSUTypes: []string{"personal"}}}
	got := resolvePSUType(aspsps, "Boursorama", "business") // demande ignorée : un seul type supporté
	if got != "personal" {
		t.Errorf("resolvePSUType = %q, want personal (auto, banque personal-only)", got)
	}
}

func TestResolvePSUType_BothSupported_DefaultsToPersonal(t *testing.T) {
	aspsps := []enablebanking.ASPSP{{Name: "Boursorama", Country: "FR", PSUTypes: []string{"personal", "business"}}}
	got := resolvePSUType(aspsps, "Boursorama", "")
	if got != defaultPSUType {
		t.Errorf("resolvePSUType = %q, want %q (défaut, aucune demande explicite)", got, defaultPSUType)
	}
}

func TestResolvePSUType_BothSupported_RespectsExplicitOverride(t *testing.T) {
	aspsps := []enablebanking.ASPSP{{Name: "Boursorama", Country: "FR", PSUTypes: []string{"personal", "business"}}}
	got := resolvePSUType(aspsps, "Boursorama", "business")
	if got != "business" {
		t.Errorf("resolvePSUType = %q, want business (override explicite respecté)", got)
	}
}

func TestResolvePSUType_BothSupported_InvalidRequestFallsBackToDefault(t *testing.T) {
	aspsps := []enablebanking.ASPSP{{Name: "Boursorama", Country: "FR", PSUTypes: []string{"personal", "business"}}}
	got := resolvePSUType(aspsps, "Boursorama", "n-importe-quoi")
	if got != defaultPSUType {
		t.Errorf("resolvePSUType = %q, want %q (valeur demandée invalide, repli défaut)", got, defaultPSUType)
	}
}

func TestResolvePSUType_ASPSPAbsentOrNoInfo_DefaultsToPersonal(t *testing.T) {
	if got := resolvePSUType(nil, "Boursorama", ""); got != defaultPSUType {
		t.Errorf("liste vide: resolvePSUType = %q, want %q", got, defaultPSUType)
	}
	aspsps := []enablebanking.ASPSP{{Name: "Une Autre Banque", Country: "FR", PSUTypes: []string{"business"}}}
	if got := resolvePSUType(aspsps, "Boursorama", ""); got != defaultPSUType {
		t.Errorf("ASPSP absent de la liste: resolvePSUType = %q, want %q", got, defaultPSUType)
	}
	aspsps2 := []enablebanking.ASPSP{{Name: "Boursorama", Country: "FR"}} // psu_types absent/vide
	if got := resolvePSUType(aspsps2, "Boursorama", ""); got != defaultPSUType {
		t.Errorf("psu_types absent: resolvePSUType = %q, want %q", got, defaultPSUType)
	}
}

func TestCreateConnectionHandler_BusinessOnlyASPSP_UsesBusinessAutomatically(t *testing.T) {
	repo := newFakeBankingRepo()
	entityID := uuid.New()
	repo.entities["perso"] = entityID
	cfg := &config.Config{EBRedirectURL: "https://budget.example.com/api/v1/banking/callback"}

	var gotPSUType string
	client := &fakeBankingEBClient{
		ASPSPs: []enablebanking.ASPSP{{Name: "Swan", Country: "FR", PSUTypes: []string{"business"}}},
		StartAuthFunc: func(req enablebanking.StartAuthRequest) (*enablebanking.StartAuthResponse, error) {
			gotPSUType = req.PSUType
			return &enablebanking.StartAuthResponse{URL: "https://swan.example/auth"}, nil
		},
	}

	h := CreateConnectionHandler(repo, client, cfg, testLogger())
	// Le client ne demande RIEN (pas de psu_type dans le corps) : Swan doit
	// quand même recevoir "business", jamais le défaut "personal" qui
	// provoquait le 422 diagnostiqué cette nuit.
	body := `{"aspsp_name":"Swan","entity_slug":"perso"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/connections", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if gotPSUType != "business" {
		t.Errorf("psu_type envoyé à StartAuth = %q, want business", gotPSUType)
	}
}

func TestCreateConnectionHandler_BothSupported_OverrideRespected(t *testing.T) {
	repo := newFakeBankingRepo()
	entityID := uuid.New()
	repo.entities["perso"] = entityID
	cfg := &config.Config{EBRedirectURL: "https://budget.example.com/api/v1/banking/callback"}

	var gotPSUType string
	client := &fakeBankingEBClient{
		ASPSPs: []enablebanking.ASPSP{{Name: "Boursorama", Country: "FR", PSUTypes: []string{"personal", "business"}}},
		StartAuthFunc: func(req enablebanking.StartAuthRequest) (*enablebanking.StartAuthResponse, error) {
			gotPSUType = req.PSUType
			return &enablebanking.StartAuthResponse{URL: "https://bank.example/auth"}, nil
		},
	}

	h := CreateConnectionHandler(repo, client, cfg, testLogger())
	body := `{"aspsp_name":"Boursorama","entity_slug":"perso","psu_type":"business"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/connections", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if gotPSUType != "business" {
		t.Errorf("psu_type envoyé à StartAuth = %q, want business (override explicite)", gotPSUType)
	}
}

// --- Révocation vs suppression définitive (correctif 2026-08-03) ---

func TestRevokeConnectionHandler_SetsRevokedStatus_KeepsLine(t *testing.T) {
	repo := newFakeBankingRepo()
	entityID := uuid.New()
	repo.entities["perso"] = entityID
	conn, _ := repo.CreateConnection(context.Background(), entityID, "Boursorama", "FR")

	client := &fakeBankingEBClient{}
	h := RevokeConnectionHandler(repo, client, fakeSecretbox{}, testLogger())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/connections/"+conn.ID.String()+"/revoke", nil)
	req.SetPathValue("id", conn.ID.String())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if repo.deleteCascadeCalls != 0 {
		t.Errorf("deleteCascadeCalls = %d, want 0 (revoke ne supprime jamais la ligne)", repo.deleteCascadeCalls)
	}
	updated, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v (la ligne doit toujours exister après revoke)", err)
	}
	if updated.Status != "revoked" {
		t.Errorf("status = %q, want revoked", updated.Status)
	}
}

func TestDeleteConnectionHandler_CallsCascade_NotSetStatus(t *testing.T) {
	repo := newFakeBankingRepo()
	entityID := uuid.New()
	repo.entities["perso"] = entityID
	conn, _ := repo.CreateConnection(context.Background(), entityID, "Boursorama", "FR")

	client := &fakeBankingEBClient{}
	h := DeleteConnectionHandler(repo, client, fakeSecretbox{}, testLogger())

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/connections/"+conn.ID.String(), nil)
	req.SetPathValue("id", conn.ID.String())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if repo.deleteCascadeCalls != 1 {
		t.Errorf("deleteCascadeCalls = %d, want 1", repo.deleteCascadeCalls)
	}
	if repo.deletedConnectionID != conn.ID {
		t.Errorf("deletedConnectionID = %v, want %v", repo.deletedConnectionID, conn.ID)
	}
	if _, err := repo.GetConnection(context.Background(), conn.ID); !errors.Is(err, repository.ErrConnectionNotFound) {
		t.Errorf("GetConnection après suppression: err = %v, want ErrConnectionNotFound (ligne bien supprimée)", err)
	}
	for _, status := range repo.setStatusCalls {
		if status == "revoked" {
			t.Error("SetConnectionStatus(\"revoked\") appelé pendant une suppression définitive, want jamais")
		}
	}
}

func TestDeleteConnectionHandler_UnknownID_404(t *testing.T) {
	repo := newFakeBankingRepo()
	client := &fakeBankingEBClient{}
	h := DeleteConnectionHandler(repo, client, fakeSecretbox{}, testLogger())

	unknown := uuid.New()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/connections/"+unknown.String(), nil)
	req.SetPathValue("id", unknown.String())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
	}
	if repo.deleteCascadeCalls != 0 {
		t.Errorf("deleteCascadeCalls = %d, want 0 (jamais appelé si GetConnection échoue déjà en 404)", repo.deleteCascadeCalls)
	}
}

// --- Callback : session sans aucun compte (production restreinte EB) ---

func TestCallbackHandler_SessionWithNoAccounts_MarksErrorAndRedirects(t *testing.T) {
	repo, client, trigger, connID := newCallbackTestSetup()
	_ = repo.CreateAuthorization(context.Background(), connID, "state-no-accounts", time.Now().Add(stateExpiry))

	client.CreateSessionFunc = func(code string) (*enablebanking.Session, error) {
		return &enablebanking.Session{
			SessionID: "sess-empty",
			Access:    enablebanking.Access{ValidUntil: time.Now().AddDate(0, 0, 90).Format(time.RFC3339)},
			Accounts:  nil, // AUCUN compte — le cas diagnostiqué cette nuit
		}, nil
	}

	h := CallbackHandler(repo, client, fakeSecretbox{}, trigger, testLogger())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/banking/callback?code=abc&state=state-no-accounts", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302 (body=%s)", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/reglages?error=aucun_compte" {
		t.Errorf("Location = %q, want /reglages?error=aucun_compte", loc)
	}
	if repo.activateCalls != 0 {
		t.Errorf("activateCalls = %d, want 0 (jamais activer une connexion sans compte)", repo.activateCalls)
	}
	if repo.upsertIBANCalls != 0 || repo.upsertUIDCalls != 0 {
		t.Errorf("upsert comptes appelé (IBAN=%d, UID=%d), want 0/0", repo.upsertIBANCalls, repo.upsertUIDCalls)
	}
	if trigger.PrepareCalls != 0 {
		t.Errorf("PrepareCalls (sync) = %d, want 0 (rien à synchroniser)", trigger.PrepareCalls)
	}
	updated, err := repo.GetConnection(context.Background(), connID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if updated.Status != "error" {
		t.Errorf("status = %q, want error", updated.Status)
	}
	const wantErrSubstr = "aucun compte accessible"
	if !strings.Contains(updated.LastError, wantErrSubstr) {
		t.Errorf("last_error = %q, want contenir %q", updated.LastError, wantErrSubstr)
	}
}

func (f *fakeV2Repo) MarkAccountMirror(context.Context, uuid.UUID) error          { return nil }
func (f *fakeV2Repo) ResetConnectionSyncFailure(context.Context, uuid.UUID) error { return nil }
func (f *fakeBankingRepo) MarkAccountMirror(context.Context, uuid.UUID) error {
	f.mirrors++
	return nil
}
func (f *fakeBankingRepo) ResetConnectionSyncFailure(_ context.Context, id uuid.UUID) error {
	c := f.connections[id]
	if c == nil {
		return repository.ErrConnectionNotFound
	}
	c.SyncRetryable = true
	c.SyncFailureCount = 0
	return nil
}
func TestRetryConnection(t *testing.T) {
	repo, _, trigger, id := newCallbackTestSetup()
	c := repo.connections[id]
	c.Status = "error"
	c.SyncFailureCount = 3
	for key, status := range map[uuid.UUID]int{id: 200, uuid.New(): 404} {
		req := httptest.NewRequest("POST", "/", nil)
		req.SetPathValue("id", key.String())
		rec := httptest.NewRecorder()
		RetryConnectionHandler(repo, trigger)(rec, req)
		if rec.Code != status {
			t.Fatal(rec.Body)
		}
	}
	if c.Status != "error" || !c.SyncRetryable || c.SyncFailureCount != 0 || trigger.PrepareCalls != 1 || trigger.LastConnID != id {
		t.Fatal("relance incorrecte")
	}
}
func TestBoursoMirrorAtUpsert(t *testing.T) {
	repo, _, _, id := newCallbackTestSetup()
	accounts := []enablebanking.AccountResource{{Name: "Carte Visa Ultim - MR CLIENT TEST"}, {Name: "CARTE VISA ULTIM"}, {Name: "Courant"}}
	accounts[1].AccountID.IBAN = "test"
	for _, bank := range []string{"Boursorama Banque", "Autre"} {
		upsertAccounts(context.Background(), repo, testLogger(), id, repo.entities["perso"], bank, accounts)
	}
	if repo.mirrors != 2 {
		t.Fatal(repo.mirrors)
	}
}

func TestRetryConnectionExpired(t *testing.T) {
	repo, _, trigger, id := newCallbackTestSetup()
	c := repo.connections[id]
	c.Status, c.SyncFailureCount, c.SyncRetryable = "expired", 3, false
	req := httptest.NewRequest("POST", "/", nil)
	req.SetPathValue("id", id.String())
	rec := httptest.NewRecorder()
	RetryConnectionHandler(repo, trigger)(rec, req)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "CONNECTION_EXPIRED") || c.SyncFailureCount != 3 || c.SyncRetryable || trigger.PrepareCalls != 0 {
		t.Fatal(rec.Body, c)
	}
}
