package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/enablebanking"
	"github.com/pianographe/firebudget/internal/services/rules"
)

// JobNameBankSync est le nom de job tracé dans job_runs pour toute
// synchronisation bancaire (planifiée ET ad hoc post-callback — spec : "job
// « bank_sync », scope = cette connexion").
const JobNameBankSync = "bank_sync"

// deepWindows : fenêtres essayées dans l'ordre pour la sync deep initiale
// d'un compte qui n'a encore aucune transaction locale (spec : "dateFrom =
// today-730j ; si l'API refuse (4xx), retomber à 90j puis 30j").
var deepWindows = [3]int{730, 90, 30}

// incrementalOverlapDays est le recouvrement appliqué aux syncs incrémentales
// (spec : "dateFrom = max(booking_date) locale - 7j").
const incrementalOverlapDays = 7

// EBClient est le sous-ensemble de enablebanking.Client dont sync a besoin —
// interface étroite pour permettre un faux client dans les tests.
type EBClient interface {
	GetBalances(ctx context.Context, accountUID string) ([]enablebanking.Balance, error)
	GetTransactions(ctx context.Context, accountUID, dateFrom string) ([]enablebanking.Transaction, error)
}

// Repository est le sous-ensemble de repository.Store dont sync a besoin —
// interface étroite (duck-typing) satisfaite structurellement par
// *repository.Store, permettant un faux dépôt en mémoire dans les tests
// (notamment pour l'idempotence du dédup, sans base réelle).
type Repository interface {
	// ListSyncableConnections (ex-ListActiveConnections, 2026-08-04) renvoie
	// les "active" PLUS les "error" retryable (erreur EB transitoire) — cf.
	// repository.Store.ListSyncableConnections.
	ListSyncableConnections(ctx context.Context) ([]models.EBConnection, error)
	GetConnection(ctx context.Context, id uuid.UUID) (*models.EBConnection, error)
	ListAccountsByConnection(ctx context.Context, connectionID uuid.UUID) ([]models.Account, error)
	MaxBookingDate(ctx context.Context, accountID uuid.UUID) (*time.Time, error)
	InsertBooked(ctx context.Context, row repository.TransactionRow) (bool, error)
	ReplacePendingTransactions(ctx context.Context, accountID uuid.UUID, rows []repository.TransactionRow) error
	UpsertBalanceSnapshot(ctx context.Context, accountID uuid.UUID, date time.Time, balance, currency string) error
	// UpdateAccountCurrency corrige une devise placeholder ("" ou "XXX", bug
	// prod 2026-08-03) une fois qu'une devise réelle a été déduite depuis les
	// balances/transactions du compte — cf. deduceAccountCurrency.
	UpdateAccountCurrency(ctx context.Context, accountID uuid.UUID, currency string) error
	SetConnectionStatus(ctx context.Context, id uuid.UUID, status, lastError string) error
	// RecordConnectionSyncFailure/GiveUpConnectionRetry/MarkConnectionSyncSuccess
	// (2026-08-04, robustesse sync — cf. repository.Store pour la sémantique
	// complète) remplacent SetConnectionLastSync sur le chemin sync : le
	// compteur d'échecs consécutifs et le marqueur retryable vivent à côté du
	// statut/last_error, mis à jour ensemble à chaque tentative.
	RecordConnectionSyncFailure(ctx context.Context, id uuid.UUID, status, lastError string, retryable bool) (failureCount int, err error)
	GiveUpConnectionRetry(ctx context.Context, id uuid.UUID) error
	MarkConnectionSyncSuccess(ctx context.Context, id uuid.UUID, syncedAt time.Time) error
	// CreateAlert (2026-08-04) : alerte applicative levée après 3 échecs de
	// sync consécutifs sur une même connexion (kind "sync_failed").
	CreateAlert(ctx context.Context, kind, severity, message string, payload []byte) error
	StartJobRun(ctx context.Context, jobName string) (uuid.UUID, error)
	FinishJobRun(ctx context.Context, id uuid.UUID, status, errMsg string, stats []byte) error
	CountTransactions(ctx context.Context) (int64, error)
}

// Categorizer est satisfait par *rules.Processor (internal/services/rules) —
// interface étroite pour permettre un faux categorizer dans les tests sans
// dépendre d'une implémentation concrète. Appelé une seule fois par sync,
// APRÈS que toutes les connexions du lot ont été synchronisées (spec V2 :
// détecteur de virements internes PUIS moteur de règles, "après chaque
// sync" — jamais par connexion/compte individuellement, un virement interne
// pouvant relier deux comptes de connexions ou d'entités différentes).
type Categorizer interface {
	ProcessUncategorized(ctx context.Context) (rules.Stats, error)
}

// Runner orchestre la synchronisation bancaire : un Runner est partagé entre
// le scheduler (sync planifiée quotidienne), l'endpoint admin de
// déclenchement manuel et le handler de callback (sync ad hoc en goroutine
// après un premier consentement).
type Runner struct {
	Repo           Repository
	RefreshBanking func()
	Client         EBClient
	Logger         *slog.Logger
	Now            func() time.Time // injectable dans les tests ; time.Now en production

	// Categorizer (V2) : nil-safe — si non câblé (mode dégradé, ou tests
	// existants qui ne testent pas la catégorisation), la sync se comporte
	// exactement comme en V1, sans catégorisation automatique.
	Categorizer Categorizer
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// PrepareScheduled résout la liste des connexions actives et crée
// immédiatement la ligne job_runs (status running) — partie SYNCHRONE et
// rapide — puis renvoie une closure qui exécute le travail réel (potentiellement
// long : un aller-retour Enable Banking par compte). Sépare volontairement
// "obtenir l'id tout de suite" de "faire le travail", pour que l'appelant
// (internal/services/scheduler) puisse répondre 202 {job_run_id} avant que la
// synchronisation elle-même ne démarre.
func (r *Runner) PrepareScheduled(ctx context.Context) (uuid.UUID, func(context.Context) error, error) {
	conns, err := r.Repo.ListSyncableConnections(ctx)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("sync: liste connexions synchronisables: %w", err)
	}
	jobID, err := r.Repo.StartJobRun(ctx, JobNameBankSync)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("sync: démarrage job_run: %w", err)
	}
	exec := func(execCtx context.Context) error { return r.execute(execCtx, jobID, "all", conns) }
	return jobID, exec, nil
}

// PrepareForConnection est l'équivalent de PrepareScheduled pour une seule
// connexion (spec : callback de consentement → "sync deep en goroutine, scope
// = cette connexion"). La connexion doit être active ou en erreur
// avec une nouvelle tentative autorisée.
func (r *Runner) PrepareForConnection(ctx context.Context, connectionID uuid.UUID) (uuid.UUID, func(context.Context) error, error) {
	conn, err := r.Repo.GetConnection(ctx, connectionID)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("sync: lecture connexion %s: %w", connectionID, err)
	}
	if conn.Status != "active" && !(conn.Status == "error" && conn.SyncRetryable) {
		return uuid.Nil, nil, fmt.Errorf("sync: connexion %s non active (status=%s)", connectionID, conn.Status)
	}
	jobID, err := r.Repo.StartJobRun(ctx, JobNameBankSync)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("sync: démarrage job_run: %w", err)
	}
	scope := "connection:" + connectionID.String()
	conns := []models.EBConnection{*conn}
	exec := func(execCtx context.Context) error { return r.execute(execCtx, jobID, scope, conns) }
	return jobID, exec, nil
}

// RunScheduled synchronise TOUTES les connexions actives, de façon
// SYNCHRONE — utilisé par les tests et par tout appelant qui veut attendre la
// fin (le scheduler et l'endpoint admin, eux, passent par
// PrepareScheduled+exécution en arrière-plan pour répondre vite).
func (r *Runner) RunScheduled(ctx context.Context) error {
	_, exec, err := r.PrepareScheduled(ctx)
	if err != nil {
		return err
	}
	return exec(ctx)
}

// RunForConnection est l'équivalent synchrone de PrepareForConnection.
func (r *Runner) RunForConnection(ctx context.Context, connectionID uuid.UUID) error {
	_, exec, err := r.PrepareForConnection(ctx, connectionID)
	if err != nil {
		return err
	}
	return exec(ctx)
}

// runStats est le contenu JSON de job_runs.stats pour le job bank_sync.
type runStats struct {
	Scope                string `json:"scope"`
	ConnectionsTotal     int    `json:"connections_total"`
	ConnectionsErrored   int    `json:"connections_errored"`
	AccountsTotal        int    `json:"accounts_total"`
	TransactionsInserted int    `json:"transactions_inserted"`
	TransactionsSkipped  int    `json:"transactions_skipped"`
	// Catégorisation V2 (détecteur de virements internes + moteur de règles) —
	// omis (zero value) si Categorizer n'est pas câblé ou si le lot de
	// transactions non catégorisées était vide, jamais une erreur.
	TransfersPaired int     `json:"transfers_paired,omitempty"`
	RuleMatched     int     `json:"rule_matched,omitempty"`
	NeedsReview     int     `json:"needs_review,omitempty"`
	DurationSeconds float64 `json:"duration_seconds"`
}

// execute effectue le travail réel pour UNE ligne job_runs déjà créée
// (jobID) : synchronise chaque connexion du lot séquentiellement, clôture le
// job_runs et met à jour les métriques Prometheus. Une connexion en échec ne
// fait PAS échouer les autres : chaque connexion porte son propre
// statut/last_error (cf. syncConnection) ; le job_runs global n'est marqué
// "error" que si TOUTES les connexions du lot ont échoué.
func (r *Runner) execute(ctx context.Context, jobID uuid.UUID, scope string, conns []models.EBConnection) error {
	if r.RefreshBanking != nil {
		defer r.RefreshBanking()
	}
	start := r.now()

	stats := runStats{Scope: scope, ConnectionsTotal: len(conns)}
	var firstErr error

	for _, conn := range conns {
		accStats, err := r.syncConnection(ctx, conn)
		stats.AccountsTotal += len(accStats)
		for _, as := range accStats {
			stats.TransactionsInserted += as.Inserted
			stats.TransactionsSkipped += as.Skipped
		}
		if err != nil {
			stats.ConnectionsErrored++
			if firstErr == nil {
				firstErr = err
			}
		}
	}

	// Catégorisation V2 : détecteur de virements internes PUIS moteur de
	// règles, sur TOUTES les transactions actuellement non catégorisées —
	// APRÈS la boucle ci-dessus, jamais par connexion (un virement interne
	// peut relier deux comptes de connexions différentes, cf. Categorizer).
	// Non bloquant : une erreur ici est journalisée mais ne fait PAS échouer
	// le job bank_sync — les transactions restent alors non catégorisées
	// (needs_review implicite via category_id NULL), rattrapables au
	// prochain sync ou par un replay manuel.
	if r.Categorizer != nil {
		catStats, err := r.Categorizer.ProcessUncategorized(ctx)
		if err != nil {
			r.Logger.Error("sync: catégorisation automatique post-sync échouée", "job_id", jobID, "err", err)
		} else {
			stats.TransfersPaired = catStats.TransfersPaired
			stats.RuleMatched = catStats.RuleMatched
			stats.NeedsReview = catStats.NeedsReview
		}
	}

	stats.DurationSeconds = r.now().Sub(start).Seconds()
	statsJSON, marshalErr := json.Marshal(stats)
	if marshalErr != nil {
		r.Logger.Error("sync: encodage stats job_run échoué", "err", marshalErr)
	}

	status := "success"
	errMsg := ""
	allFailed := stats.ConnectionsTotal > 0 && stats.ConnectionsErrored == stats.ConnectionsTotal
	if allFailed {
		status = "error"
		errMsg = firstErr.Error()
	}

	if err := r.Repo.FinishJobRun(ctx, jobID, status, errMsg, statsJSON); err != nil {
		r.Logger.Error("sync: clôture job_run échouée", "job_id", jobID, "err", err)
	}

	middleware.JobDurationSeconds.WithLabelValues(JobNameBankSync).Set(stats.DurationSeconds)
	if status == "success" {
		middleware.JobLastSuccessTimestamp.WithLabelValues(JobNameBankSync).Set(float64(r.now().Unix()))
	}
	r.refreshGlobalMetrics(ctx)

	r.Logger.Info("sync: exécution bank_sync terminée",
		"job_id", jobID, "scope", scope, "status", status,
		"connections_total", stats.ConnectionsTotal, "connections_errored", stats.ConnectionsErrored,
		"transactions_inserted", stats.TransactionsInserted, "transactions_skipped", stats.TransactionsSkipped,
		"duration_seconds", stats.DurationSeconds,
	)

	if allFailed {
		return firstErr
	}
	return nil
}

// refreshGlobalMetrics recalcule les gauges qui résument l'état global (pas
// per-connection/per-job) après chaque run — best-effort, une erreur ici ne
// fait pas échouer la synchronisation elle-même.
func (r *Runner) refreshGlobalMetrics(ctx context.Context) {
	if n, err := r.Repo.CountTransactions(ctx); err == nil {
		middleware.TransactionsRows.Set(float64(n))
	} else {
		r.Logger.Warn("sync: comptage transactions (métriques) échoué", "err", err)
	}
}

type accountStat struct {
	Inserted int
	Skipped  int
	Pending  int
}

// maxSyncFailuresBeforeGivingUp : après ce nombre d'échecs consécutifs sur
// une connexion restée classée "retryable" à chaque tentative (2026-08-04),
// on cesse de la retenter automatiquement et on lève une alerte plutôt que
// de continuer indéfiniment sur une panne en fait durable — "3 nuits
// d'échec consécutif" (spec, bug prod CA/BoursoBank du 2026-08-04).
const maxSyncFailuresBeforeGivingUp = 3

// syncConnection synchronise tous les comptes d'UNE connexion. En cas
// d'erreur sur au moins un compte, l'échec est classé et enregistré (cf.
// recordFailure) ; sinon la connexion est remise à l'état sain (cf.
// MarkConnectionSyncSuccess) et l'échéance de consentement republiée en métrique.
func (r *Runner) syncConnection(ctx context.Context, conn models.EBConnection) ([]accountStat, error) {
	accounts, err := r.Repo.ListAccountsByConnection(ctx, conn.ID)
	if err != nil {
		return nil, fmt.Errorf("sync: liste comptes connexion %s: %w", conn.ID, err)
	}

	stats := make([]accountStat, 0, len(accounts))
	var firstErr error
	for _, acc := range accounts {
		as, err := r.syncAccount(ctx, acc)
		stats = append(stats, as)
		if err != nil {
			r.Logger.Error("sync: échec synchronisation compte", "account_id", acc.ID, "connection_id", conn.ID, "err", err)
			if firstErr == nil || errors.Is(err, enablebanking.ErrConsentRequired) {
				firstErr = err
			}
		}
	}

	if firstErr != nil {
		r.recordFailure(ctx, conn, firstErr)
		return stats, firstErr
	}

	if err := r.Repo.MarkConnectionSyncSuccess(ctx, conn.ID, r.now()); err != nil {
		r.Logger.Error("sync: marquage succès sync connexion échoué", "connection_id", conn.ID, "err", err)
	}
	return stats, nil
}

// recordFailure handles expired consent first. Keep the existing API policy,
// and retry transport faults only when the HTTP cause is transient.
func isTransientEBError(err error) bool {
	var apiErr *enablebanking.APIError
	if errors.As(err, &apiErr) {
		return true
	}
	var transport *url.Error
	if !errors.As(err, &transport) || errors.Is(err, context.Canceled) {
		return false
	}
	return transport.Timeout() || transport.Temporary() ||
		errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ENETDOWN) || errors.Is(err, syscall.EPIPE)
}

// recordFailure classe l'échec (expired / error transitoire / error
// permanente), l'enregistre (compteur d'échecs consécutifs inclus), et
// abandonne le retry automatique + lève une alerte applicative
// ("sync_failed") après maxSyncFailuresBeforeGivingUp échecs consécutifs sur
// une connexion restée transitoire à chaque tentative.
func (r *Runner) recordFailure(ctx context.Context, conn models.EBConnection, syncErr error) {
	status := "error"
	retryable := false
	lastError := syncErr.Error()
	switch {
	case errors.Is(syncErr, enablebanking.ErrConsentRequired):
		status = "expired"
		lastError = enablebanking.ErrConsentRequired.Error()
	case errors.Is(syncErr, enablebanking.ErrUnauthorized):
		status = "expired" // session à ré-autoriser : jamais retentée automatiquement
	case isTransientEBError(syncErr):
		retryable = true
	}

	failureCount, err := r.Repo.RecordConnectionSyncFailure(ctx, conn.ID, status, lastError, retryable)
	if err != nil {
		r.Logger.Error("sync: enregistrement échec connexion échoué", "connection_id", conn.ID, "err", err)
		return
	}

	if !retryable || failureCount < maxSyncFailuresBeforeGivingUp {
		return
	}

	// Abandon : échecs consécutifs restés transitoires à chaque tentative
	// jusqu'au seuil — sort la connexion du périmètre de la sync automatique
	// et lève une alerte visible (table alerts, kind sync_failed).
	if err := r.Repo.GiveUpConnectionRetry(ctx, conn.ID); err != nil {
		r.Logger.Error("sync: abandon retry connexion échoué", "connection_id", conn.ID, "err", err)
	}
	r.Logger.Error("sync: connexion abandonnée après échecs consécutifs (alerte levée)",
		"connection_id", conn.ID, "aspsp", conn.ASPSPName, "failure_count", failureCount)

	payload, marshalErr := json.Marshal(map[string]any{
		"connection_id": conn.ID,
		"aspsp_name":    conn.ASPSPName,
		"failure_count": failureCount,
		"last_error":    syncErr.Error(),
	})
	if marshalErr != nil {
		r.Logger.Error("sync: encodage payload alerte échoué", "err", marshalErr)
		payload = nil
	}
	message := fmt.Sprintf(
		"Synchronisation de %s en échec depuis %d nuits consécutives — abandon automatique, réactivation manuelle nécessaire.",
		conn.ASPSPName, failureCount,
	)
	if alertErr := r.Repo.CreateAlert(ctx, "sync_failed", "warning", message, payload); alertErr != nil {
		r.Logger.Error("sync: création alerte sync_failed échouée", "connection_id", conn.ID, "err", alertErr)
	}
}

// syncAccount synchronise un compte : solde du jour puis transactions
// (fenêtre deep si aucune transaction locale, sinon incrémentale avec
// recouvrement de 7j), dédup et insertion.
func (r *Runner) syncAccount(ctx context.Context, acc models.Account) (accountStat, error) {
	var stat accountStat

	balances, err := r.Client.GetBalances(ctx, acc.EBAccountUID)
	if err != nil {
		return stat, fmt.Errorf("sync: solde compte %s: %w", acc.ID, err)
	}
	if bal := pickClosingBalance(balances); bal != nil {
		snapshotDate := r.now().Truncate(24 * time.Hour)
		if err := r.Repo.UpsertBalanceSnapshot(ctx, acc.ID, snapshotDate, bal.BalanceAmount.Amount, bal.BalanceAmount.Currency); err != nil {
			return stat, fmt.Errorf("sync: enregistrement solde compte %s: %w", acc.ID, err)
		}
	}

	maxDate, err := r.Repo.MaxBookingDate(ctx, acc.ID)
	if err != nil {
		return stat, fmt.Errorf("sync: max booking_date compte %s: %w", acc.ID, err)
	}

	var txs []enablebanking.Transaction
	if maxDate == nil {
		txs, err = r.fetchDeep(ctx, acc.EBAccountUID)
	} else {
		// Borne au jour courant : une carte à débit différé poste des écritures
		// à date FUTURE (le prélèvement du relevé, ex. J+11 chez Bourso), et une
		// fenêtre « max(booking_date) − 7 j » peut alors tomber dans le futur —
		// Enable Banking répond 422 DATE_FROM_IN_FUTURE et la connexion finit
		// par être abandonnée après 3 nuits (vécu, 2026-08-06).
		from := maxDate.AddDate(0, 0, -incrementalOverlapDays)
		if today := r.now().AddDate(0, 0, -1); from.After(today) {
			from = today
		}
		txs, err = r.Client.GetTransactions(ctx, acc.EBAccountUID, from.Format(dateLayout))
		var apiErr *enablebanking.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 422 {
			today := r.now()
			from = today.AddDate(0, 0, -89)
			txs, err = r.Client.GetTransactions(ctx, acc.EBAccountUID, from.Format(dateLayout))
			if errors.As(err, &apiErr) && apiErr.StatusCode == 422 {
				err = fmt.Errorf("%w: %w", enablebanking.ErrConsentRequired, err)
			} else if err == nil && maxDate.Format(dateLayout) < today.AddDate(0, 0, -96).Format(dateLayout) {
				start := maxDate.AddDate(0, 0, -incrementalOverlapDays).Format(dateLayout)
				message := fmt.Sprintf("historique partiel : les écritures entre %s et %s n'ont pas pu être récupérées (limite de 90 jours de la banque)", start, from.Format(dateLayout))
				r.Logger.Warn(message, "account_id", acc.ID)
				payload, _ := json.Marshal(map[string]string{"account_id": acc.ID.String()})
				if alertErr := r.Repo.CreateAlert(ctx, "sync_failed", "warning", message, payload); alertErr != nil {
					r.Logger.Error("sync: création de l’alerte d’historique partiel impossible", "err", alertErr)
				}
			}
		}
	}
	if err != nil {
		return stat, fmt.Errorf("sync: transactions compte %s: %w", acc.ID, err)
	}

	// Devise placeholder ("" ou "XXX", bug prod 2026-08-03 — les 3 comptes
	// BoursoBank sont arrivés ainsi) : déduite du solde ou, à défaut, de la
	// première transaction du lot qu'on vient de récupérer, puis persistée.
	// Jamais bloquant : une déduction impossible (aucune source exploitable)
	// laisse simplement le placeholder en l'état, une prochaine sync réessaiera.
	if !isRealCurrency(acc.Currency) {
		if deduced := deduceAccountCurrency(balances, txs); deduced != "" {
			if err := r.Repo.UpdateAccountCurrency(ctx, acc.ID, deduced); err != nil {
				r.Logger.Error("sync: mise à jour devise compte échouée", "account_id", acc.ID, "err", err)
			} else {
				r.Logger.Info("sync: devise du compte déduite et corrigée", "account_id", acc.ID, "currency", deduced, "previous", acc.Currency)
			}
		}
	}

	bookedTxs, pendingTxs := splitByStatus(txs)

	bookedRows, err := mapTransactions(r.Logger, acc.ID, bookedTxs)
	if err != nil {
		return stat, fmt.Errorf("sync: mapping booked compte %s: %w", acc.ID, err)
	}
	for _, row := range bookedRows {
		inserted, err := r.Repo.InsertBooked(ctx, row)
		if err != nil {
			return stat, fmt.Errorf("sync: insertion booked compte %s: %w", acc.ID, err)
		}
		if inserted {
			stat.Inserted++
		} else {
			stat.Skipped++
		}
	}

	pendingRows, err := mapTransactions(r.Logger, acc.ID, pendingTxs)
	if err != nil {
		return stat, fmt.Errorf("sync: mapping pending compte %s: %w", acc.ID, err)
	}
	if err := r.Repo.ReplacePendingTransactions(ctx, acc.ID, pendingRows); err != nil {
		return stat, fmt.Errorf("sync: remplacement pending compte %s: %w", acc.ID, err)
	}
	stat.Pending = len(pendingRows)

	return stat, nil
}

// fetchDeep essaie successivement les fenêtres deepWindows (730/90/30 jours),
// en ne retombant sur une fenêtre plus courte QUE si l'échec est un 4xx
// hors 401/403 ET hors 429 (M2, revue adversariale) :
//   - 401/403 signale une session invalide (ErrUnauthorized propagé tel
//     quel) — retenter avec une fenêtre plus courte n'y changerait rien.
//   - 429 signale un quota/rate-limit ÉPUISÉ (le client a déjà retenté en
//     interne avec son propre backoff avant de remonter cette erreur, cf.
//     enablebanking.Client) — ce n'est pas un problème de largeur de fenêtre,
//     retomber sur 90j puis 30j ne ferait que consommer plus de quota pour
//     re-heurter le même mur. Un 429 fait donc échouer le compte directement
//     (job "error"), jamais de repli de fenêtre.
func (r *Runner) fetchDeep(ctx context.Context, accountUID string) ([]enablebanking.Transaction, error) {
	now := r.now()
	var lastErr error
	for _, days := range deepWindows {
		dateFrom := now.AddDate(0, 0, -days).Format(dateLayout)
		txs, err := r.Client.GetTransactions(ctx, accountUID, dateFrom)
		if err == nil {
			return txs, nil
		}
		if errors.Is(err, enablebanking.ErrUnauthorized) {
			return nil, err
		}
		var apiErr *enablebanking.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 429 {
			return nil, err
		}
		if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
			lastErr = err
			continue
		}
		return nil, err
	}
	return nil, fmt.Errorf("sync: fenêtre deep épuisée (730/90/30j): %w", lastErr)
}
