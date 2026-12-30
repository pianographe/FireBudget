package handlers

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/enablebanking"
	"github.com/pianographe/firebudget/internal/services/rules"
)

// BankingRepo est le sous-ensemble de repository.Store dont les handlers V1
// ont besoin — interface étroite (duck-typing, *repository.Store la satisfait
// structurellement), qui permet un faux dépôt en mémoire pour les tests du
// callback de consentement sans base PostgreSQL réelle.
type BankingRepo interface {
	MarkAccountMirror(context.Context, uuid.UUID) error
	ResetConnectionSyncFailure(context.Context, uuid.UUID) error
	GetEntityBySlug(ctx context.Context, slug string) (uuid.UUID, error)

	CreateConnection(ctx context.Context, entityID uuid.UUID, aspspName, aspspCountry string) (*models.EBConnection, error)
	CreateAuthorization(ctx context.Context, connectionID uuid.UUID, state string, expiresAt time.Time) error
	GetAuthorizationByState(ctx context.Context, state string) (*models.EBAuthorization, error)
	// ConsumeAuthorization consomme ATOMIQUEMENT l'autorisation : le bool
	// renvoyé indique si CET appel a gagné la course (M1) — false signifie
	// qu'un autre appel concurrent (ou un rejeu) l'a déjà consommée.
	ConsumeAuthorization(ctx context.Context, id uuid.UUID) (bool, error)
	ActivateConnection(ctx context.Context, id uuid.UUID, sessionIDEnc []byte, validUntil time.Time) error
	GetConnection(ctx context.Context, id uuid.UUID) (*models.EBConnection, error)
	SetConnectionStatus(ctx context.Context, id uuid.UUID, status, lastError string) error
	ListConnections(ctx context.Context) ([]repository.ConnectionSummary, error)
	CountActiveConnections(ctx context.Context) (int, error)
	// DeleteConnectionCascade supprime définitivement la connexion (spec
	// 2026-08-03 : "supprimer la ligne, pas juste révoquer") — jamais de perte
	// d'historique financier, cf. repository.Store.DeleteConnectionCascade.
	DeleteConnectionCascade(ctx context.Context, id uuid.UUID) error

	// UpsertAccountByIBAN renvoie en plus entityChanged (F6) : true si l'appel
	// a changé l'entité de rattachement d'un compte déjà connu sous cet IBAN.
	UpsertAccountByIBAN(ctx context.Context, entityID, connectionID uuid.UUID, ebAccountUID, name, iban, currency, kind string) (id uuid.UUID, entityChanged bool, err error)
	UpsertAccountByConnUID(ctx context.Context, entityID, connectionID uuid.UUID, ebAccountUID, name, currency, kind string) (uuid.UUID, error)
	ListAccounts(ctx context.Context) ([]models.Account, error)
	GetAccount(ctx context.Context, id uuid.UUID) (*models.Account, error)
	// UpdateAccountName (2026-08-06, LOT B) : renommage convivial d'un compte
	// depuis /reglages (PATCH /api/v1/accounts/{id}).
	UpdateAccountName(ctx context.Context, id uuid.UUID, name string) error

	ListTransactions(ctx context.Context, filter repository.TransactionFilter) (*repository.TransactionsPage, error)
	// GetTransaction/UpdateTransactionManualCategory (V2) : lecture d'une
	// transaction et catégorisation MANUELLE (PATCH /api/v1/transactions/{id}).
	GetTransaction(ctx context.Context, id uuid.UUID) (*models.Transaction, error)
	UpdateTransactionManualCategory(ctx context.Context, id uuid.UUID, categoryID *uuid.UUID) (*models.Transaction, error)
	// TransactionStats gagne un filtre entity (2026-08-07, cause 3) — même
	// mécanique qu'entity sur ListTransactions ("perso"|"sasu", "" = pas de
	// filtre).
	TransactionStats(ctx context.Context, from, to *time.Time, entity string) (*repository.TransactionStats, error)
	// UnpairTransaction (M3, revue adversariale) : dissocie une paire de
	// virement interne détectée à tort — un faux positif ne doit jamais être
	// irréparable depuis l'UI.
	UnpairTransaction(ctx context.Context, id uuid.UUID) (*models.Transaction, error)

	ListJobRuns(ctx context.Context, jobName string, limit int) ([]models.JobRun, error)

	// --- V2 : catégories, règles, preview, FX --------------------------------

	CreateCategory(ctx context.Context, parentID *uuid.UUID, slug, name, kind string) (*models.Category, error)
	ListCategories(ctx context.Context) ([]models.Category, error)
	GetCategory(ctx context.Context, id uuid.UUID) (*models.Category, error)
	UpdateCategory(ctx context.Context, id uuid.UUID, name, kind string) error
	DeleteCategory(ctx context.Context, id uuid.UUID) error

	ExportCategoryRules(context.Context) ([]models.CategoryRuleTransfer, error)
	ImportCategoryRules(context.Context, []models.CategoryRuleTransfer) (int, error)
	CreateCategoryRule(ctx context.Context, r models.CategoryRule) (*models.CategoryRule, error)
	ListCategoryRules(ctx context.Context) ([]models.CategoryRule, error)
	GetCategoryRule(ctx context.Context, id uuid.UUID) (*models.CategoryRule, error)
	UpdateCategoryRule(ctx context.Context, id uuid.UUID, r models.CategoryRule) error
	DeleteCategoryRule(ctx context.Context, id uuid.UUID) error
	// ListTransactionsForPreview sert POST /api/v1/category-rules/preview :
	// le handler applique rules.Matches lui-même sur le résultat (même
	// logique que le moteur réel, jamais une réplique divergente).
	ListTransactionsForPreview(ctx context.Context) ([]rules.Candidate, error)

	ListLatestFxRates(ctx context.Context) ([]models.FxRate, error)
}

// BankingEBClient est le sous-ensemble de enablebanking.Client dont les
// handlers ont besoin.
type BankingEBClient interface {
	ListASPSPs(ctx context.Context, country string) ([]enablebanking.ASPSP, error)
	// ListASPSPsCached est ListASPSPs avec un cache 24h côté client — utilisée
	// par ListASPSPsHandler ET CreateConnectionHandler (résolution du plafond
	// de consentement par ASPSP) pour partager le même appel réseau.
	ListASPSPsCached(ctx context.Context, country string) ([]enablebanking.ASPSP, error)
	StartAuth(ctx context.Context, req enablebanking.StartAuthRequest) (*enablebanking.StartAuthResponse, error)
	CreateSession(ctx context.Context, code string) (*enablebanking.Session, error)
	DeleteSession(ctx context.Context, sessionID string) error
}

// Secretbox est le sous-ensemble de *secretbox.Box dont les handlers ont besoin.
type Secretbox interface {
	Seal(plaintext []byte) ([]byte, error)
	Open(ciphertext []byte) ([]byte, error)
}

// SyncTrigger déclenche la sync deep post-callback SOUS LE MÊME VERROU
// single-flight que le job planifié bank_sync (M3, revue adversariale) — la
// sync post-callback ne court jamais en parallèle d'une sync planifiée ou
// d'un déclenchement manuel. Satisfait par l'adaptateur construit dans
// cmd/server/main.go (scheduler.Scheduler.TriggerScoped + sync.Runner.PrepareForConnection).
type SyncTrigger interface {
	TriggerForConnection(ctx context.Context, connectionID uuid.UUID) (uuid.UUID, error)
}

// JobTrigger est satisfait par *scheduler.Scheduler : déclenchement manuel admin.
type JobTrigger interface {
	TriggerNow(ctx context.Context, jobName string) (uuid.UUID, error)
}

// ReplayTrigger déclenche le replay du pipeline de catégorisation
// (POST /api/v1/admin/rules/replay) SOUS LE MÊME VERROU single-flight que le
// job "rules_replay" (M3-like, cf. syncTriggerAdapter dans cmd/server/main.go) —
// satisfait par un adaptateur scheduler.Scheduler.TriggerScoped +
// rules.Processor.PrepareReplay construit dans cmd/server/main.go.
type ReplayTrigger interface {
	TriggerReplay(ctx context.Context) (uuid.UUID, error)
}
