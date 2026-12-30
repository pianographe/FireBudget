// Package models contient les structures de données métier de fire, alignées
// sur le schéma de internal/database/migrations/001_initial_schema.sql.
// V0 ne les exerce pas encore via un repository (aucune table n'est lue/écrite
// depuis les handlers) : elles posent le vocabulaire partagé pour les jalons
// suivants (import Enable Banking, catégorisation, budget, FIRE...).
package models

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Entity est un périmètre patrimonial (personne physique ou société).
type Entity struct {
	ID        uuid.UUID `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"` // "personal" | "company"
	CreatedAt time.Time `json:"created_at"`
}

// EBConnection est une connexion bancaire Enable Banking (une autorisation
// utilisateur auprès d'un ASPSP, ex. une banque).
type EBConnection struct {
	ID             uuid.UUID  `json:"id"`
	EntityID       uuid.UUID  `json:"entity_id"`
	ASPSPName      string     `json:"aspsp_name"`
	ASPSPCountry   string     `json:"aspsp_country"`
	DisplayName    string     `json:"display_name,omitempty"`
	Status         string     `json:"status"` // pending|active|expiring|expired|revoked|error
	EBSessionIDEnc []byte     `json:"-"`
	ValidUntil     *time.Time `json:"valid_until,omitempty"`
	AuthorizedAt   *time.Time `json:"authorized_at,omitempty"`
	LastSyncAt     *time.Time `json:"last_sync_at,omitempty"`
	LastError      string     `json:"last_error,omitempty"`
	// SyncRetryable/SyncFailureCount (2026-08-04, robustesse sync) : une
	// connexion status="error" avec SyncRetryable=true a échoué sur une
	// erreur HTTP Enable Banking transitoire (4xx/5xx hors 401/403) — elle
	// reste dans le périmètre de la sync automatique (nocturne + déclenchement
	// manuel global) jusqu'à SyncFailureCount atteignant 3 échecs consécutifs,
	// où elle est abandonnée (SyncRetryable repasse à false) et une alerte
	// "sync_failed" est créée. Remis à zéro (false/0) dès qu'une sync réussit.
	SyncRetryable    bool      `json:"sync_retryable"`
	SyncFailureCount int       `json:"sync_failure_count"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// EBAuthorization est le jeton d'état (state) d'un flux d'autorisation OAuth
// Enable Banking en cours, avant confirmation de la connexion.
type EBAuthorization struct {
	ID           uuid.UUID  `json:"id"`
	ConnectionID uuid.UUID  `json:"connection_id"`
	State        string     `json:"-"`
	ExpiresAt    time.Time  `json:"expires_at"`
	ConsumedAt   *time.Time `json:"consumed_at,omitempty"`
}

// Account est un compte bancaire ou d'investissement rattaché à une entité,
// éventuellement synchronisé via une EBConnection (nil si saisi manuellement).
type Account struct {
	ID           uuid.UUID  `json:"id"`
	EntityID     uuid.UUID  `json:"entity_id"`
	ConnectionID *uuid.UUID `json:"connection_id,omitempty"`
	EBAccountUID string     `json:"eb_account_uid,omitempty"`
	Name         string     `json:"name"`
	IBAN         string     `json:"iban,omitempty"`
	Currency     string     `json:"currency"`
	Kind         string     `json:"kind"` // checking|savings|loan|card|investment|other
	IsActive     bool       `json:"is_active"`
	// IsMirror (correctif 2026-08-07, "compte-miroir Bourso") : compte
	// technique qui RÉPLIQUE les transactions d'un autre compte de la même
	// connexion (ex. "Carte Visa Ultim" chez Boursorama, qui redouble chaque
	// opération carte déjà présente sur le compte courant) — marqué
	// manuellement pour l'instant (migration 012), jamais par heuristique
	// automatique. Toujours accompagné de IsActive=false : is_mirror
	// documente POURQUOI, is_active porte l'exclusion opérationnelle
	// (networth, stats, sync).
	IsMirror  bool      `json:"is_mirror"`
	CreatedAt time.Time `json:"created_at"`
}

// Category classe les transactions (arborescence via ParentID).
type Category struct {
	ID       uuid.UUID  `json:"id"`
	ParentID *uuid.UUID `json:"parent_id,omitempty"`
	Slug     string     `json:"slug"`
	Name     string     `json:"name"`
	Kind     string     `json:"kind"` // expense|income|transfer|tax|internal|reimbursement (migration 008)
	// InterEntity (migration 013, correctif 2026-08-07 "rémunération gonfle
	// le consolidé") : true si cette catégorie est une jambe d'un flux dont
	// l'autre jambe (dépense/revenu) vit sous une AUTRE catégorie, côté d'une
	// AUTRE entité, pour le MÊME mouvement réel (ex. remuneration ↔
	// remuneration-recue) — TransactionStats les retire du consolidé "Tous",
	// jamais des agrégats filtrés par entité. Exposé en lecture (GET/POST/PATCH
	// /api/v1/categories) pour un futur onglet réglages ; pas encore éditable
	// via PATCH (repository.UpdateCategory ne touche que name/kind).
	InterEntity bool `json:"inter_entity"`
}

// Transaction est un mouvement bancaire, importé (raw = payload Enable Banking
// d'origine) ou saisi manuellement.
type Transaction struct {
	ID        uuid.UUID `json:"id"`
	AccountID uuid.UUID `json:"account_id"`
	Status    string    `json:"status"` // booked|pending
	// BookingDate est nullable (migration 003, bug prod 2026-08-03) : une
	// transaction pending sur une carte à débit différé n'a pas encore de
	// date de comptabilisation côté banque — NULL en base plutôt qu'une
	// valeur inventée. Une transaction booked SANS booking_date est en
	// revanche anormale et n'est jamais insérée (cf. internal/services/sync,
	// skip loggé au mapping).
	BookingDate      *time.Time `json:"booking_date"`
	ValueDate        *time.Time `json:"value_date,omitempty"`
	Amount           string     `json:"amount"` // NUMERIC(14,2) représenté en string pour éviter la perte de précision float64
	Currency         string     `json:"currency"`
	Counterparty     string     `json:"counterparty,omitempty"`
	Description      string     `json:"description,omitempty"`
	EBEntryReference string     `json:"eb_entry_reference,omitempty"`
	DedupHash        string     `json:"-"`
	Raw              []byte     `json:"-"` // JSONB brut, jamais renvoyé tel quel au client
	CategoryID       *uuid.UUID `json:"category_id,omitempty"`
	CategorizedBy    string     `json:"categorized_by,omitempty"` // rule|manual
	RuleID           *uuid.UUID `json:"rule_id,omitempty"`
	NeedsReview      bool       `json:"needs_review"`
	// TransferPeerID (V2, migration 004) : id de l'autre jambe si cette
	// transaction est un virement interne détecté automatiquement (compte A ->
	// compte B, tous deux connus de cette base) — nil sinon.
	TransferPeerID *uuid.UUID `json:"transfer_peer_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// CategoryRule catégorise automatiquement les transactions entrantes, par
// ordre de priorité croissante (la plus basse valeur gagne).
type CategoryRule struct {
	ID                  uuid.UUID  `json:"id"`
	Priority            int        `json:"priority"`
	CategoryID          uuid.UUID  `json:"category_id"`
	CounterpartyPattern string     `json:"counterparty_pattern,omitempty"`
	DescriptionPattern  string     `json:"description_pattern,omitempty"`
	AmountMin           *string    `json:"amount_min,omitempty"`
	AmountMax           *string    `json:"amount_max,omitempty"`
	AccountID           *uuid.UUID `json:"account_id,omitempty"`
	EntityID            *uuid.UUID `json:"entity_id,omitempty"`
	IsActive            bool       `json:"is_active"`
	HitCount            int64      `json:"hit_count"`
	CreatedAt           time.Time  `json:"created_at"`
}

// BalanceSnapshot est le solde d'un compte à une date donnée (photo quotidienne).
type BalanceSnapshot struct {
	ID           uuid.UUID `json:"id"`
	AccountID    uuid.UUID `json:"account_id"`
	SnapshotDate time.Time `json:"snapshot_date"`
	Balance      string    `json:"balance"`
	Currency     string    `json:"currency"`
}

// Asset est un actif hors comptes bancaires (immobilier, assurance-vie, PEA...).
type Asset struct {
	ID        uuid.UUID `json:"id"`
	EntityID  uuid.UUID `json:"entity_id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"` // real_estate|life_insurance|pea|crypto|other
	Currency  string    `json:"currency"`
	IsLiquid  bool      `json:"is_liquid"`
	Notes     string    `json:"notes,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// AssetValuation est la valorisation d'un actif à une date donnée.
type AssetValuation struct {
	ID            uuid.UUID `json:"id"`
	AssetID       uuid.UUID `json:"asset_id"`
	ValuationDate time.Time `json:"valuation_date"`
	Value         string    `json:"value"`
	Source        string    `json:"source"` // défaut "manual"
}

// Liability est un passif (typiquement un crédit immobilier).
type Liability struct {
	ID               uuid.UUID  `json:"id"`
	EntityID         uuid.UUID  `json:"entity_id"`
	AccountID        *uuid.UUID `json:"account_id,omitempty"`
	Name             string     `json:"name"`
	Kind             string     `json:"kind"` // défaut "mortgage"
	PrincipalInitial string     `json:"principal_initial"`
	AnnualRate       string     `json:"annual_rate"`
	MonthlyPayment   string     `json:"monthly_payment"`
	StartDate        time.Time  `json:"start_date"`
	EndDate          *time.Time `json:"end_date,omitempty"`
}

// LiabilitySnapshot est le capital restant dû d'un passif à une date donnée.
type LiabilitySnapshot struct {
	ID                 uuid.UUID `json:"id"`
	LiabilityID        uuid.UUID `json:"liability_id"`
	SnapshotDate       time.Time `json:"snapshot_date"`
	RemainingPrincipal string    `json:"remaining_principal"`
	Source             string    `json:"source"` // computed|manual|bank
}

// NetWorthSnapshot est le patrimoine net agrégé à une date donnée, pour une
// entité (EntityID non nil) ou consolidé (EntityID nil).
type NetWorthSnapshot struct {
	ID               uuid.UUID  `json:"id"`
	SnapshotDate     time.Time  `json:"snapshot_date"`
	EntityID         *uuid.UUID `json:"entity_id,omitempty"`
	AssetsTotal      string     `json:"assets_total"`
	LiabilitiesTotal string     `json:"liabilities_total"`
	Net              string     `json:"net"`
}

// TaxProvision est une provision fiscale/sociale (TVA, IS, URSSAF, CFE...).
type TaxProvision struct {
	ID                uuid.UUID  `json:"id"`
	EntityID          uuid.UUID  `json:"entity_id"`
	Kind              string     `json:"kind"` // vat|is|csg|urssaf|cfe|other
	PeriodStart       time.Time  `json:"period_start"`
	PeriodEnd         time.Time  `json:"period_end"`
	Amount            string     `json:"amount"`
	DueDate           time.Time  `json:"due_date"`
	Status            string     `json:"status"` // open|paid
	Computed          bool       `json:"computed"`
	PaidAt            *time.Time `json:"paid_at"`
	PaidAmount        *string    `json:"paid_amount"`
	PaidTransactionID *uuid.UUID `json:"paid_transaction_id"`
}

// EnergyDaily est la consommation électrique quotidienne (import Tempo/Linky).
type EnergyDaily struct {
	ID         uuid.UUID `json:"id"`
	Day        time.Time `json:"day"`
	KWh        *string   `json:"kwh,omitempty"`
	CostEUR    *string   `json:"cost_eur,omitempty"`
	TempoColor string    `json:"tempo_color,omitempty"` // bleu|blanc|rouge
	Raw        []byte    `json:"-"`
}

// FireScenario est un scénario de calcul FIRE (indépendance financière).
type FireScenario struct {
	ID                     uuid.UUID `json:"id"`
	Name                   string    `json:"name"`
	IsDefault              bool      `json:"is_default"`
	AnnualExpenses         string    `json:"annual_expenses"`
	WithdrawalRate         string    `json:"withdrawal_rate"` // défaut 0.0400 (règle des 4%)
	ExpectedReturn         string    `json:"expected_return"`
	Inflation              string    `json:"inflation"`
	MonthlySavingsOverride *string   `json:"monthly_savings_override,omitempty"`
	CreatedAt              time.Time `json:"created_at"`
}

// FxRate est un taux de change quotidien (source BCE par défaut).
type FxRate struct {
	ID       uuid.UUID `json:"id"`
	RateDate time.Time `json:"rate_date"`
	Base     string    `json:"base"`
	Quote    string    `json:"quote"`
	Rate     string    `json:"rate"`
	Source   string    `json:"source"`
}

// JobRun trace l'exécution d'une tâche de fond planifiée (import bancaire,
// calcul de snapshots, etc.).
type JobRun struct {
	ID         uuid.UUID  `json:"id"`
	JobName    string     `json:"job_name"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Status     string     `json:"status"` // running|success|error
	Error      string     `json:"error,omitempty"`
	// Stats est json.RawMessage (F8, revue adversariale), PAS []byte : un
	// []byte est sérialisé en base64 par encoding/json (surprise côté front,
	// qui attend un objet JSON exploitable directement) — json.RawMessage
	// s'insère tel quel dans la sortie JSON sans ré-encodage.
	Stats json.RawMessage `json:"stats,omitempty"`
}

// Alert est une alerte applicative (ex. connexion bancaire expirée, provision
// fiscale en retard) affichée dans l'UI et/ou notifiée.
type Alert struct {
	ID             uuid.UUID  `json:"id"`
	Kind           string     `json:"kind"`
	Severity       string     `json:"severity"` // info|warning|critical
	Message        string     `json:"message"`
	Payload        []byte     `json:"payload,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty"`
}

type AccountingMonth struct {
	Month string `json:"month"`
	Cents int64  `json:"cents"`
}

type AccountingSnapshot struct {
	ExtractedAt      string            `json:"extracted_at"`
	BalanceCents     int64             `json:"balance_cents"`
	VATDueCents      int64             `json:"vat_due_cents"`
	CSGNCents        int64             `json:"csg_n_cents"`
	CSGN1Cents       int64             `json:"csg_n1_cents"`
	BNCCents         int64             `json:"bnc_cents"`
	IKCents          int64             `json:"ik_cents"`
	MonthlyRevenueHT []AccountingMonth `json:"monthly_revenue_ht"`
	PayloadSHA256    string            `json:"-"`
}

// CategoryRuleTransfer conserve les valeurs NULL et les bornes décimales exactes.
type CategoryRuleTransfer struct {
	Priority            int        `json:"priority"`
	CategorySlug        string     `json:"category_slug"`
	CounterpartyPattern *string    `json:"counterparty_pattern"`
	DescriptionPattern  *string    `json:"description_pattern"`
	AmountMin           *string    `json:"amount_min"`
	AmountMax           *string    `json:"amount_max"`
	EntitySlug          *string    `json:"entity_slug"`
	AccountID           *uuid.UUID `json:"account_id"`
}
