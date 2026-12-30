package handlers

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/rules"
)

// fakeV2Repo est un BankingRepo de test DÉDIÉ aux fonctionnalités V2
// (catégories, règles, preview, transactions, FX) — séparé de
// fakeBankingRepo (banking_test.go, flow de consentement Enable Banking) pour
// ne pas alourdir ce fake déjà volumineux avec une logique qu'il n'exerce
// jamais. Les méthodes du flow bancaire V1 ne sont JAMAIS appelées par les
// tests de ce fichier — présentes uniquement pour satisfaire l'interface
// BankingRepo (duck-typing).
type fakeV2Repo struct {
	ruleTransferFake
	mu sync.Mutex

	categories map[uuid.UUID]models.Category
	rules      map[uuid.UUID]models.CategoryRule
	txns       map[uuid.UUID]*models.Transaction
	accounts   map[uuid.UUID]*models.Account

	previewCandidates []rules.Candidate
	fxRates           []models.FxRate
	stats             *repository.TransactionStats
	// lastStatsEntity capture le paramètre entity reçu par le dernier appel à
	// TransactionStats (2026-08-07, cause 3) — permet aux tests de vérifier
	// sa propagation depuis le handler sans dupliquer la logique SQL réelle.
	lastStatsEntity string
}

func newFakeV2Repo() *fakeV2Repo {
	return &fakeV2Repo{
		categories: map[uuid.UUID]models.Category{},
		rules:      map[uuid.UUID]models.CategoryRule{},
		txns:       map[uuid.UUID]*models.Transaction{},
		accounts:   map[uuid.UUID]*models.Account{},
	}
}

func (f *fakeV2Repo) GetAccount(ctx context.Context, id uuid.UUID) (*models.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.accounts[id]
	if !ok {
		return nil, repository.ErrAccountNotFound
	}
	cp := *a
	return &cp, nil
}

func (f *fakeV2Repo) UpdateAccountName(ctx context.Context, id uuid.UUID, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.accounts[id]
	if !ok {
		return repository.ErrAccountNotFound
	}
	a.Name = name
	return nil
}

// --- V2 : catégories -------------------------------------------------------

func (f *fakeV2Repo) CreateCategory(ctx context.Context, parentID *uuid.UUID, slug, name, kind string) (*models.Category, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := models.Category{ID: uuid.New(), ParentID: parentID, Slug: slug, Name: name, Kind: kind}
	f.categories[c.ID] = c
	return &c, nil
}

func (f *fakeV2Repo) ListCategories(ctx context.Context) ([]models.Category, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.Category
	for _, c := range f.categories {
		out = append(out, c)
	}
	return out, nil
}

func (f *fakeV2Repo) GetCategory(ctx context.Context, id uuid.UUID) (*models.Category, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.categories[id]
	if !ok {
		return nil, repository.ErrCategoryNotFound
	}
	return &c, nil
}

func (f *fakeV2Repo) UpdateCategory(ctx context.Context, id uuid.UUID, name, kind string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.categories[id]
	if !ok {
		return repository.ErrCategoryNotFound
	}
	c.Name, c.Kind = name, kind
	f.categories[id] = c
	return nil
}

func (f *fakeV2Repo) DeleteCategory(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.categories[id]; !ok {
		return repository.ErrCategoryNotFound
	}
	for _, t := range f.txns {
		if t.CategoryID != nil && *t.CategoryID == id {
			return repository.ErrCategoryInUse
		}
	}
	for _, r := range f.rules {
		if r.CategoryID == id {
			return repository.ErrCategoryInUse
		}
	}
	delete(f.categories, id)
	return nil
}

// --- V2 : règles -------------------------------------------------------

func (f *fakeV2Repo) CreateCategoryRule(ctx context.Context, r models.CategoryRule) (*models.CategoryRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.ID = uuid.New()
	f.rules[r.ID] = r
	cp := r
	return &cp, nil
}

func (f *fakeV2Repo) ListCategoryRules(ctx context.Context) ([]models.CategoryRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.CategoryRule
	for _, r := range f.rules {
		out = append(out, r)
	}
	return out, nil
}

func (f *fakeV2Repo) GetCategoryRule(ctx context.Context, id uuid.UUID) (*models.CategoryRule, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rules[id]
	if !ok {
		return nil, repository.ErrCategoryRuleNotFound
	}
	return &r, nil
}

func (f *fakeV2Repo) UpdateCategoryRule(ctx context.Context, id uuid.UUID, r models.CategoryRule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	existing, ok := f.rules[id]
	if !ok {
		return repository.ErrCategoryRuleNotFound
	}
	r.ID = id
	r.HitCount = existing.HitCount // jamais réinitialisé par une édition (cf. repository.UpdateCategoryRule)
	f.rules[id] = r
	return nil
}

func (f *fakeV2Repo) DeleteCategoryRule(ctx context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.rules[id]; !ok {
		return repository.ErrCategoryRuleNotFound
	}
	delete(f.rules, id)
	return nil
}

func (f *fakeV2Repo) ListTransactionsForPreview(ctx context.Context) ([]rules.Candidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.previewCandidates, nil
}

// --- V2 : transactions -------------------------------------------------------

func (f *fakeV2Repo) GetTransaction(ctx context.Context, id uuid.UUID) (*models.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.txns[id]
	if !ok {
		return nil, repository.ErrTransactionNotFound
	}
	cp := *t
	return &cp, nil
}

func (f *fakeV2Repo) UpdateTransactionManualCategory(ctx context.Context, id uuid.UUID, categoryID *uuid.UUID) (*models.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.txns[id]
	if !ok {
		return nil, repository.ErrTransactionNotFound
	}
	t.CategoryID = categoryID
	t.RuleID = nil
	if categoryID != nil {
		t.CategorizedBy = "manual"
		t.NeedsReview = false
	} else {
		t.CategorizedBy = ""
		t.NeedsReview = true
	}
	cp := *t
	return &cp, nil
}

func (f *fakeV2Repo) UnpairTransaction(ctx context.Context, id uuid.UUID) (*models.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.txns[id]
	if !ok {
		return nil, repository.ErrTransactionNotFound
	}
	if t.TransferPeerID != nil {
		if peer, ok := f.txns[*t.TransferPeerID]; ok {
			peer.TransferPeerID = nil
		}
	}
	t.TransferPeerID = nil
	t.CategoryID = nil
	t.CategorizedBy = ""
	t.NeedsReview = true
	cp := *t
	return &cp, nil
}

func (f *fakeV2Repo) TransactionStats(ctx context.Context, from, to *time.Time, entity string) (*repository.TransactionStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastStatsEntity = entity
	if f.stats != nil {
		return f.stats, nil
	}
	return &repository.TransactionStats{}, nil
}

func (f *fakeV2Repo) ListLatestFxRates(ctx context.Context) ([]models.FxRate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fxRates, nil
}

// --- flow bancaire V1 : jamais exercé par les tests de ce fichier ----------

func (f *fakeV2Repo) GetEntityBySlug(ctx context.Context, slug string) (uuid.UUID, error) {
	return uuid.Nil, repository.ErrEntityNotFound
}
func (f *fakeV2Repo) CreateConnection(ctx context.Context, entityID uuid.UUID, aspspName, aspspCountry string) (*models.EBConnection, error) {
	return nil, nil
}
func (f *fakeV2Repo) CreateAuthorization(ctx context.Context, connectionID uuid.UUID, state string, expiresAt time.Time) error {
	return nil
}
func (f *fakeV2Repo) GetAuthorizationByState(ctx context.Context, state string) (*models.EBAuthorization, error) {
	return nil, repository.ErrAuthorizationNotFound
}
func (f *fakeV2Repo) ConsumeAuthorization(ctx context.Context, id uuid.UUID) (bool, error) {
	return false, nil
}
func (f *fakeV2Repo) ActivateConnection(ctx context.Context, id uuid.UUID, sessionIDEnc []byte, validUntil time.Time) error {
	return nil
}
func (f *fakeV2Repo) GetConnection(ctx context.Context, id uuid.UUID) (*models.EBConnection, error) {
	return nil, repository.ErrConnectionNotFound
}
func (f *fakeV2Repo) SetConnectionStatus(ctx context.Context, id uuid.UUID, status, lastError string) error {
	return nil
}
func (f *fakeV2Repo) ListConnections(ctx context.Context) ([]repository.ConnectionSummary, error) {
	return nil, nil
}
func (f *fakeV2Repo) CountActiveConnections(ctx context.Context) (int, error) { return 0, nil }
func (f *fakeV2Repo) DeleteConnectionCascade(ctx context.Context, id uuid.UUID) error {
	return repository.ErrConnectionNotFound
}
func (f *fakeV2Repo) UpsertAccountByIBAN(ctx context.Context, entityID, connectionID uuid.UUID, ebAccountUID, name, iban, currency, kind string) (uuid.UUID, bool, error) {
	return uuid.Nil, false, nil
}
func (f *fakeV2Repo) UpsertAccountByConnUID(ctx context.Context, entityID, connectionID uuid.UUID, ebAccountUID, name, currency, kind string) (uuid.UUID, error) {
	return uuid.Nil, nil
}
func (f *fakeV2Repo) ListAccounts(ctx context.Context) ([]models.Account, error) { return nil, nil }
func (f *fakeV2Repo) ListTransactions(ctx context.Context, filter repository.TransactionFilter) (*repository.TransactionsPage, error) {
	return &repository.TransactionsPage{}, nil
}
func (f *fakeV2Repo) ListJobRuns(ctx context.Context, jobName string, limit int) ([]models.JobRun, error) {
	return nil, nil
}
