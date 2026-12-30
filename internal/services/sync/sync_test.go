package sync

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/enablebanking"
)

func newTestConnAndAccount() (models.EBConnection, models.Account) {
	connID := uuid.New()
	entityID := uuid.New()
	conn := models.EBConnection{ID: connID, EntityID: entityID, ASPSPName: "Boursorama", ASPSPCountry: "FR", Status: "active"}
	acc := models.Account{
		ID: uuid.New(), EntityID: entityID, ConnectionID: &connID, EBAccountUID: "eb-acc-1",
		Name: "Compte courant", Currency: "EUR", Kind: "checking", IsActive: true,
	}
	return conn, acc
}

// TestRunner_SkipsMirrorAccount (correctif 2026-08-07, "compte-miroir
// Bourso") : un compte marqué is_mirror (donc is_active=false, cf. migration
// 012) ne doit JAMAIS être interrogé par la sync — ni ses soldes, ni ses
// transactions. La garde vit dans repository.Store.ListAccountsByConnection
// (filtre SQL is_active), reproduite ici par le fake — ce test prouve que
// syncConnection ne fait AUCUN appel réseau pour ce compte, pas seulement
// qu'il en ignore le résultat.
func TestRunner_SkipsMirrorAccount(t *testing.T) {
	conn, checking := newTestConnAndAccount()
	mirror := models.Account{
		ID: uuid.New(), EntityID: checking.EntityID, ConnectionID: &conn.ID, EBAccountUID: "eb-acc-mirror",
		Name: "Carte Visa Ultim", Currency: "EUR", Kind: "card", IsActive: false, IsMirror: true,
	}
	repo := newFakeRepo()
	repo.addConnection(conn, checking, mirror)

	var calledFor []string
	client := &fakeEBClient{
		BalancesFunc: func(accountUID string) ([]enablebanking.Balance, error) {
			calledFor = append(calledFor, accountUID)
			return nil, nil
		},
		TransactionsFunc: func(accountUID, dateFrom string) ([]enablebanking.Transaction, error) {
			calledFor = append(calledFor, accountUID)
			return nil, nil
		},
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("RunForConnection: %v", err)
	}

	for _, uid := range calledFor {
		if uid == mirror.EBAccountUID {
			t.Fatalf("le compte miroir (%s) a été interrogé — calledFor = %v", mirror.EBAccountUID, calledFor)
		}
	}
	if len(calledFor) == 0 {
		t.Fatal("le compte courant (actif) n'a jamais été interrogé — le test ne prouve rien")
	}
}

func TestRunner_Idempotence_SameBatchTwice_ZeroNewInsertions(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	txs := []enablebanking.Transaction{
		{
			EntryReference: "e1", BookingDate: "2026-08-01",
			TransactionAmount:    enablebanking.AmountType{Amount: "12.50", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "BOOK",
			Creditor: &enablebanking.Party{Name: "Carrefour"}, RemittanceInformation: []string{"CB CARREFOUR PARIS"},
		},
		{
			EntryReference: "e2", BookingDate: "2026-08-02",
			TransactionAmount:    enablebanking.AmountType{Amount: "1500.00", Currency: "EUR"},
			CreditDebitIndicator: "CRDT", Status: "BOOK",
			Debtor: &enablebanking.Party{Name: "Employeur"}, RemittanceInformation: []string{"SALAIRE AOUT"},
		},
	}
	client := &fakeEBClient{
		TransactionsFunc: func(accountUID, dateFrom string) ([]enablebanking.Transaction, error) { return txs, nil },
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("1er run: %v", err)
	}
	if got := len(repo.bookedRows[acc.ID]); got != 2 {
		t.Fatalf("après 1er run: %d lignes booked, want 2", got)
	}

	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("2e run: %v", err)
	}
	if got := len(repo.bookedRows[acc.ID]); got != 2 {
		t.Fatalf("après 2e run (même lot exact) : %d lignes booked, want toujours 2 (0 nouvelle insertion)", got)
	}
}

func TestRunner_PendingToBooked_ReformulatedLabel_NoDuplicate(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	pendingBatch := []enablebanking.Transaction{
		{
			BookingDate:          "2026-08-01",
			TransactionAmount:    enablebanking.AmountType{Amount: "45.00", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "PDNG",
			RemittanceInformation: []string{"CB EN COURS"},
		},
	}
	client := &fakeEBClient{
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) { return pendingBatch, nil },
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("round 1 (pending): %v", err)
	}
	if got := repo.totalRows(acc.ID); got != 1 {
		t.Fatalf("après round 1: %d lignes, want 1 (1 pending)", got)
	}

	// Round 2 : la banque confirme la transaction (booked), avec un libellé
	// reformulé (marchand identifié) — et elle disparaît des pending.
	bookedBatch := []enablebanking.Transaction{
		{
			EntryReference: "e-final", BookingDate: "2026-08-01",
			TransactionAmount:    enablebanking.AmountType{Amount: "45.00", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "BOOK",
			Creditor: &enablebanking.Party{Name: "Carrefour Market"}, RemittanceInformation: []string{"CARREFOUR MARKET PARIS 15"},
		},
	}
	client.TransactionsFunc = func(string, string) ([]enablebanking.Transaction, error) { return bookedBatch, nil }

	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("round 2 (booked reformulé): %v", err)
	}
	if got := repo.totalRows(acc.ID); got != 1 {
		t.Fatalf("après round 2 (pending→booked reformulé) : %d lignes, want 1 (pas de doublon)", got)
	}
	if got := len(repo.pendingRows[acc.ID]); got != 0 {
		t.Errorf("pending résiduel : %d, want 0 (remplacé par le lot vide)", got)
	}
	if got := len(repo.bookedRows[acc.ID]); got != 1 {
		t.Errorf("booked : %d, want 1", got)
	}
}

func TestRunner_FetchDeep_FallsBackOn4xxThenSucceeds(t *testing.T) {
	var calls int
	client := &fakeEBClient{
		TransactionsFunc: func(accountUID, dateFrom string) ([]enablebanking.Transaction, error) {
			calls++
			if calls < 3 {
				return nil, &enablebanking.APIError{StatusCode: 400}
			}
			return []enablebanking.Transaction{{
				BookingDate:          "2026-08-01",
				TransactionAmount:    enablebanking.AmountType{Amount: "1.00", Currency: "EUR"},
				CreditDebitIndicator: "DBIT", Status: "BOOK",
			}}, nil
		},
	}
	fixedNow := time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC)
	r := &Runner{Repo: newFakeRepo(), Client: client, Logger: testLogger(), Now: func() time.Time { return fixedNow }}

	txs, err := r.fetchDeep(context.Background(), "acc-uid")
	if err != nil {
		t.Fatalf("fetchDeep: %v", err)
	}
	if len(txs) != 1 {
		t.Fatalf("len(txs) = %d, want 1", len(txs))
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3 (730j échoue, 90j échoue, 30j réussit)", calls)
	}

	wantDates := []string{
		fixedNow.AddDate(0, 0, -730).Format(dateLayout),
		fixedNow.AddDate(0, 0, -90).Format(dateLayout),
		fixedNow.AddDate(0, 0, -30).Format(dateLayout),
	}
	if len(client.transactionsCalls) != 3 {
		t.Fatalf("len(transactionsCalls) = %d, want 3", len(client.transactionsCalls))
	}
	for i, want := range wantDates {
		if client.transactionsCalls[i] != want {
			t.Errorf("appel %d: dateFrom = %q, want %q", i, client.transactionsCalls[i], want)
		}
	}
}

func TestRunner_FetchDeep_UnauthorizedStopsImmediately(t *testing.T) {
	var calls int
	client := &fakeEBClient{
		TransactionsFunc: func(accountUID, dateFrom string) ([]enablebanking.Transaction, error) {
			calls++
			return nil, &enablebanking.APIError{StatusCode: 401}
		},
	}
	r := &Runner{Repo: newFakeRepo(), Client: client, Logger: testLogger()}

	_, err := r.fetchDeep(context.Background(), "acc-uid")
	if !errors.Is(err, enablebanking.ErrUnauthorized) {
		t.Fatalf("errors.Is(err, ErrUnauthorized) = false, err=%v", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1 (401 : pas de repli sur une fenêtre plus courte)", calls)
	}
}

// TestRunner_FetchDeep_429StopsImmediately_NoWindowNarrowing (M2, revue
// adversariale) : un 429 (quota/rate-limit épuisé côté client, qui a déjà
// retenté en interne) ne doit JAMAIS déclencher un repli 730→90→30j — ce
// n'est pas un problème de largeur de fenêtre, retomber consommerait
// davantage de quota pour re-heurter le même mur. Le compte doit échouer
// directement (job "error").
func TestRunner_FetchDeep_429StopsImmediately_NoWindowNarrowing(t *testing.T) {
	var calls int
	client := &fakeEBClient{
		TransactionsFunc: func(accountUID, dateFrom string) ([]enablebanking.Transaction, error) {
			calls++
			return nil, &enablebanking.APIError{StatusCode: 429}
		},
	}
	r := &Runner{Repo: newFakeRepo(), Client: client, Logger: testLogger()}

	_, err := r.fetchDeep(context.Background(), "acc-uid")
	if err == nil {
		t.Fatal("429 persistant : erreur attendue, got nil")
	}
	var apiErr *enablebanking.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 429 {
		t.Fatalf("err = %v, want *APIError{StatusCode:429} propagée telle quelle", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1 (429 : jamais de repli 730→90→30j, une seule tentative)", calls)
	}
}

// TestRunner_429_MarksConnectionError_NotExpired (M2) : un 429 doit marquer
// la connexion "error" (panne technique/quota), jamais "expired" (réservé à
// 401/403 — session à ré-autoriser, ce qui n'a aucun sens pour un 429).
func TestRunner_429_MarksConnectionError_NotExpired(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	client := &fakeEBClient{
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) {
			return nil, &enablebanking.APIError{StatusCode: 429}
		},
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err == nil {
		t.Fatal("429 : erreur attendue")
	}
	updated, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if updated.Status != "error" {
		t.Errorf("status = %q, want error (jamais expired sur un 429)", updated.Status)
	}
}

func TestRunner_Unauthorized_MarksConnectionExpired(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	client := &fakeEBClient{
		BalancesFunc: func(string) ([]enablebanking.Balance, error) { return nil, &enablebanking.APIError{StatusCode: 401} },
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err == nil {
		t.Fatal("erreur attendue (401 en amont)")
	}

	updated, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if updated.Status != "expired" {
		t.Errorf("status = %q, want expired", updated.Status)
	}
	if updated.LastError == "" {
		t.Error("last_error vide, want détail de l'échec (sans payload sensible)")
	}
}

func TestRunner_GenericFailure_MarksConnectionError(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	client := &fakeEBClient{
		BalancesFunc: func(string) ([]enablebanking.Balance, error) { return nil, errors.New("panne réseau") },
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err == nil {
		t.Fatal("erreur attendue")
	}

	updated, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if updated.Status != "error" {
		t.Errorf("status = %q, want error", updated.Status)
	}
}

func TestRunner_RunForConnection_RejectsNonActiveConnection(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	conn.Status = "revoked"
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	r := &Runner{Repo: repo, Client: &fakeEBClient{}, Logger: testLogger()}
	if err := r.RunForConnection(context.Background(), conn.ID); err == nil {
		t.Fatal("connexion révoquée : erreur attendue, got nil")
	}
}

func TestRunner_RunScheduled_TracesJobRun(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	client := &fakeEBClient{
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) { return nil, nil },
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled: %v", err)
	}
	if len(repo.jobRuns) != 1 {
		t.Fatalf("len(jobRuns) = %d, want 1", len(repo.jobRuns))
	}
	if repo.jobRuns[0].Name != JobNameBankSync {
		t.Errorf("job_name = %q, want %q", repo.jobRuns[0].Name, JobNameBankSync)
	}
	if repo.jobRuns[0].Status != "success" {
		t.Errorf("status = %q, want success", repo.jobRuns[0].Status)
	}
}

// TestRunner_BookedWithoutBookingDate_PayPalStyle_AccountSucceeds (amendement
// 2026-08-03, bug prod PayPal : toutes ses transactions booked arrivent sans
// booking_date) : la synchronisation du compte réussit bout-en-bout — pas
// d'erreur de connexion, la transaction est insérée avec booking_date =
// value_date (repli).
func TestRunner_BookedWithoutBookingDate_PayPalStyle_AccountSucceeds(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	txs := []enablebanking.Transaction{
		{
			EntryReference: "paypal-1", BookingDate: "", ValueDate: "2026-08-05",
			TransactionAmount:    enablebanking.AmountType{Amount: "9.99", Currency: "EUR"},
			CreditDebitIndicator: "DBIT", Status: "BOOK",
			Creditor: &enablebanking.Party{Name: "Marchand PayPal"},
		},
	}
	client := &fakeEBClient{
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) { return txs, nil },
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("RunForConnection: %v (le compte ne doit JAMAIS échouer sur ce cas PayPal)", err)
	}
	updated, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if updated.Status != "active" {
		t.Errorf("status = %q, want active (toujours actif après une sync réussie)", updated.Status)
	}
	if got := len(repo.bookedRows[acc.ID]); got != 1 {
		t.Fatalf("lignes booked = %d, want 1", got)
	}
	if repo.bookedRows[acc.ID][0].BookingDate == nil {
		t.Error("BookingDate = nil, want le repli value_date (2026-08-05)")
	}
}

// TestRunner_AccountCurrencyXXX_DeducedFromBalance_ThenUpdated (bug prod
// 2026-08-03, BoursoBank : les 3 comptes sont arrivés avec currency="XXX").
func TestRunner_AccountCurrencyXXX_DeducedFromBalance_ThenUpdated(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	acc.Currency = "XXX"
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	client := &fakeEBClient{
		BalancesFunc: func(string) ([]enablebanking.Balance, error) {
			return []enablebanking.Balance{{BalanceAmount: enablebanking.AmountType{Amount: "1234.56", Currency: "EUR"}, BalanceType: "CLBD"}}, nil
		},
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) { return nil, nil },
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("RunForConnection: %v", err)
	}

	updatedAccounts, err := repo.ListAccountsByConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("ListAccountsByConnection: %v", err)
	}
	if len(updatedAccounts) != 1 {
		t.Fatalf("len(updatedAccounts) = %d, want 1", len(updatedAccounts))
	}
	if updatedAccounts[0].Currency != "EUR" {
		t.Errorf("Currency = %q, want EUR (déduite du solde)", updatedAccounts[0].Currency)
	}
}

// TestRunner_AccountCurrencyXXX_FallsBackToTransactionWhenBalanceAlsoXXX
// prouve le repli sur la première transaction quand le solde ne fournit pas
// non plus de devise exploitable.
func TestRunner_AccountCurrencyXXX_FallsBackToTransactionWhenBalanceAlsoXXX(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	acc.Currency = "XXX"
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	client := &fakeEBClient{
		BalancesFunc: func(string) ([]enablebanking.Balance, error) {
			return []enablebanking.Balance{{BalanceAmount: enablebanking.AmountType{Amount: "100.00", Currency: "XXX"}, BalanceType: "CLBD"}}, nil
		},
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) {
			return []enablebanking.Transaction{{
				EntryReference: "e1", BookingDate: "2026-08-01",
				TransactionAmount:    enablebanking.AmountType{Amount: "5.00", Currency: "GBP"},
				CreditDebitIndicator: "DBIT", Status: "BOOK",
			}}, nil
		},
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("RunForConnection: %v", err)
	}

	updatedAccounts, err := repo.ListAccountsByConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("ListAccountsByConnection: %v", err)
	}
	if len(updatedAccounts) != 1 || updatedAccounts[0].Currency != "GBP" {
		t.Errorf("Currency = %+v, want GBP (repli sur la première transaction, solde=XXX)", updatedAccounts)
	}
}

// TestRunner_AccountCurrencyAlreadyReal_NeverOverwritten vérifie qu'un compte
// déjà en devise réelle n'est jamais réécrit (pas d'appel UpdateAccountCurrency).
func TestRunner_AccountCurrencyAlreadyReal_NeverOverwritten(t *testing.T) {
	conn, acc := newTestConnAndAccount() // Currency: "EUR" par défaut (cf. newTestConnAndAccount)
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	client := &fakeEBClient{
		BalancesFunc: func(string) ([]enablebanking.Balance, error) {
			return []enablebanking.Balance{{BalanceAmount: enablebanking.AmountType{Amount: "1.00", Currency: "USD"}, BalanceType: "CLBD"}}, nil
		},
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) { return nil, nil },
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("RunForConnection: %v", err)
	}

	updatedAccounts, err := repo.ListAccountsByConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("ListAccountsByConnection: %v", err)
	}
	if len(updatedAccounts) != 1 || updatedAccounts[0].Currency != "EUR" {
		t.Errorf("Currency = %+v, want EUR (jamais écrasée par le solde USD : elle était déjà réelle)", updatedAccounts)
	}
}

// --- Robustesse sync (2026-08-04) : erreur EB transitoire retentée par la
// sync nocturne/manuelle globale, session expirée jamais retentée, abandon +
// alerte après 3 échecs consécutifs. Bug prod réel : CA (400) et BoursoBank
// (422) transitoires sortaient la connexion du périmètre de la sync jusqu'à
// réactivation manuelle, alors que le même appel EB repassait quelques
// heures plus tard.

func TestIsTransientEBError(t *testing.T) {
	if isTransientEBError(nil) {
		t.Error("nil ne doit jamais être transitoire")
	}
	if !isTransientEBError(&enablebanking.APIError{StatusCode: 400}) {
		t.Error("400 (CA) doit être transitoire")
	}
	if !isTransientEBError(&enablebanking.APIError{StatusCode: 422}) {
		t.Error("422 (BoursoBank) doit être transitoire")
	}
	if !isTransientEBError(&enablebanking.APIError{StatusCode: 500}) {
		t.Error("5xx doit être transitoire")
	}
	// 401/403 sont exclus EN AMONT par la branche ErrUnauthorized dans
	// recordFailure, jamais par isTransientEBError elle-même (qui, prise
	// isolément, classerait n'importe quel *APIError comme transitoire) —
	// cf. TestRunner_SessionExpired_NeverRetried pour la garantie de bout en
	// bout que 401/403 ne sont JAMAIS retentés.
	if isTransientEBError(errors.New("panne DB")) {
		t.Error("une erreur non-EB (DB, réseau non normalisé...) ne doit jamais être transitoire")
	}
}

// TestRunner_TransientEBError_RetriedThenReactivatedOnSuccess : une erreur
// HTTP EB transitoire (400/422/5xx hors 401/403) marque la connexion "error"
// mais RETRYABLE — une sync planifiée ultérieure la reprend automatiquement,
// et un succès la réactive intégralement (status=active, compteur remis à 0).
func TestRunner_TransientEBError_RetriedThenReactivatedOnSuccess(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	failing := true
	client := &fakeEBClient{
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) {
			if failing {
				return nil, &enablebanking.APIError{StatusCode: 422} // Bourso, transitoire
			}
			return nil, nil
		},
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	// Nuit 1 : échec transitoire.
	if err := r.RunScheduled(context.Background()); err == nil {
		t.Fatal("RunScheduled (nuit 1) : erreur attendue (connexion en échec)")
	}
	afterFailure, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if afterFailure.Status != "error" {
		t.Errorf("status = %q, want error", afterFailure.Status)
	}
	if !afterFailure.SyncRetryable {
		t.Error("SyncRetryable = false, want true (erreur EB transitoire)")
	}
	if afterFailure.SyncFailureCount != 1 {
		t.Errorf("SyncFailureCount = %d, want 1", afterFailure.SyncFailureCount)
	}

	// Vérifie que la connexion "error" retryable reste bien dans le périmètre
	// de la sync planifiée (c'est tout le sujet du correctif).
	syncable, err := repo.ListSyncableConnections(context.Background())
	if err != nil {
		t.Fatalf("ListSyncableConnections: %v", err)
	}
	if len(syncable) != 1 {
		t.Fatalf("ListSyncableConnections après échec transitoire = %d connexions, want 1 (toujours reprise)", len(syncable))
	}

	// Nuit 2 : la banque a résolu son incident, la même connexion réussit.
	failing = false
	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled (nuit 2): %v (want succès)", err)
	}

	reactivated, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if reactivated.Status != "active" {
		t.Errorf("status = %q, want active (réactivée au succès)", reactivated.Status)
	}
	if reactivated.SyncRetryable {
		t.Error("SyncRetryable = true, want false (remis à zéro au succès)")
	}
	if reactivated.SyncFailureCount != 0 {
		t.Errorf("SyncFailureCount = %d, want 0 (remis à zéro au succès)", reactivated.SyncFailureCount)
	}
	if reactivated.LastError != "" {
		t.Errorf("LastError = %q, want vide (purgé au succès)", reactivated.LastError)
	}
}

// TestRunner_SessionExpired_NeverRetried : un 401/403 (session à
// ré-autoriser) ne doit JAMAIS être repris par une sync planifiée
// ultérieure — contrairement à une erreur transitoire.
func TestRunner_SessionExpired_NeverRetried(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	var calls int
	client := &fakeEBClient{
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) {
			calls++
			return nil, &enablebanking.APIError{StatusCode: 401}
		},
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	if err := r.RunScheduled(context.Background()); err == nil {
		t.Fatal("RunScheduled (1er passage) : erreur attendue")
	}
	afterFailure, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if afterFailure.Status != "expired" {
		t.Errorf("status = %q, want expired", afterFailure.Status)
	}
	if afterFailure.SyncRetryable {
		t.Error("SyncRetryable = true, want false (session expirée : jamais retentée)")
	}
	callsAfterFirstFailure := calls

	// "Nuit" suivante : la connexion expirée ne doit plus jamais être reprise
	// par la sync planifiée — aucun nouvel appel EB.
	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled (2e passage) : %v (want succès, 0 connexion à traiter)", err)
	}
	if calls != callsAfterFirstFailure {
		t.Errorf("calls = %d après le 2e passage, want %d (connexion expirée jamais reprise)", calls, callsAfterFirstFailure)
	}
}

// TestRunner_ThreeConsecutiveFailures_GivesUpAndAlerts : 3 échecs
// transitoires consécutifs sur la même connexion -> abandon du retry
// automatique (sync_retryable -> false) ET une alerte "sync_failed" créée ;
// une 4e "nuit" ne retente plus la connexion (alerte non dupliquée).
func TestRunner_ThreeConsecutiveFailures_GivesUpAndAlerts(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	var calls int
	client := &fakeEBClient{
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) {
			calls++
			return nil, &enablebanking.APIError{StatusCode: 400}
		},
	}
	r := &Runner{Repo: repo, Client: client, Logger: testLogger()}

	for night := 1; night <= 3; night++ {
		if err := r.RunScheduled(context.Background()); err == nil {
			t.Fatalf("RunScheduled (nuit %d) : erreur attendue", night)
		}
	}

	gaveUp, err := repo.GetConnection(context.Background(), conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if gaveUp.Status != "error" {
		t.Errorf("status = %q, want error (le statut lui-même ne change pas à l'abandon)", gaveUp.Status)
	}
	if gaveUp.SyncFailureCount != 3 {
		t.Errorf("SyncFailureCount = %d, want 3", gaveUp.SyncFailureCount)
	}
	if gaveUp.SyncRetryable {
		t.Error("SyncRetryable = true, want false (abandon après 3 échecs consécutifs)")
	}

	if len(repo.alerts) != 1 {
		t.Fatalf("len(alerts) = %d, want 1", len(repo.alerts))
	}
	if repo.alerts[0].Kind != "sync_failed" {
		t.Errorf("alert.Kind = %q, want sync_failed", repo.alerts[0].Kind)
	}

	callsAfterGivingUp := calls

	// 4e "nuit" : la connexion a abandonné (sync_retryable=false), elle ne
	// doit plus être reprise — ni nouvel appel EB, ni nouvelle alerte.
	if err := r.RunScheduled(context.Background()); err != nil {
		t.Fatalf("RunScheduled (nuit 4) : %v (want succès, 0 connexion à traiter)", err)
	}
	if calls != callsAfterGivingUp {
		t.Errorf("calls = %d après la nuit 4, want %d (connexion abandonnée jamais reprise)", calls, callsAfterGivingUp)
	}
	if len(repo.alerts) != 1 {
		t.Errorf("len(alerts) = %d après la nuit 4, want toujours 1 (pas de doublon)", len(repo.alerts))
	}
}

// Une carte à débit différé poste des écritures à date FUTURE (le prélèvement
// du relevé, ex. J+11 chez Bourso) : la fenêtre incrémentale
// « max(booking_date) − 7 j » tombait alors dans le futur et Enable Banking
// répondait 422 DATE_FROM_IN_FUTURE — 3 nuits d'échec puis abandon (vécu en
// prod le 2026-08-06). La fenêtre doit être bornée à la veille du jour courant.
func TestRunner_Incremental_FutureBookingDate_DateFromClampedToYesterday(t *testing.T) {
	conn, acc := newTestConnAndAccount()
	repo := newFakeRepo()
	repo.addConnection(conn, acc)

	futureBatch := []enablebanking.Transaction{{
		EntryReference: "releve-0817", BookingDate: "2026-08-17",
		TransactionAmount:    enablebanking.AmountType{Amount: "812.00", Currency: "EUR"},
		CreditDebitIndicator: "DBIT", Status: "BOOK",
		RemittanceInformation: []string{"RELEVE DIFFERE CARTE"},
	}}
	client := &fakeEBClient{
		TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) { return futureBatch, nil },
	}
	fixedNow := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	r := &Runner{Repo: repo, Client: client, Logger: testLogger(), Now: func() time.Time { return fixedNow }}

	// 1er run : deep (aucune donnée locale) — insère l'écriture datée du futur.
	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("1er run: %v", err)
	}
	// 2e run : incrémental — sans clamp, dateFrom vaudrait 2026-08-10 (futur).
	if err := r.RunForConnection(context.Background(), conn.ID); err != nil {
		t.Fatalf("2e run: %v", err)
	}
	last := client.transactionsCalls[len(client.transactionsCalls)-1]
	if want := "2026-08-05"; last != want {
		t.Fatalf("dateFrom incrémental = %q, want %q (borné à la veille, jamais dans le futur)", last, want)
	}
}

func TestIncremental422Retry(t *testing.T) {
	for _, status := range []int{0, 422, 503} {
		conn, acc := newTestConnAndAccount()
		conn.Status = "error"
		conn.SyncRetryable = true
		repo := newFakeRepo()
		repo.addConnection(conn, acc)
		now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
		last := now.AddDate(0, -6, 0)
		repo.bookedRows[acc.ID] = []repository.TransactionRow{{BookingDate: &last}}
		n := 0
		client := &fakeEBClient{TransactionsFunc: func(string, string) ([]enablebanking.Transaction, error) {
			n++
			if n == 2 && status != 0 {
				return nil, &enablebanking.APIError{StatusCode: status}
			}
			if n == 1 {
				return nil, &enablebanking.APIError{StatusCode: 422}
			}
			return nil, nil
		}}
		r := Runner{Repo: repo, Client: client, Logger: testLogger(), Now: func() time.Time { return now }}
		ctx := context.Background()
		err := r.RunForConnection(ctx, conn.ID)
		got, _ := repo.GetConnection(ctx, conn.ID)
		if n != 2 || client.transactionsCalls[1] != "2026-10-02" {
			t.Fatalf("fenêtres %v, erreur %v", client.transactionsCalls, err)
		}
		if status == 503 {
			if got.Status != "error" || !got.SyncRetryable || errors.Is(err, enablebanking.ErrConsentRequired) {
				t.Fatal(got, err)
			}
		} else if status == 422 {
			if got.Status != "expired" || got.SyncRetryable || got.LastError != enablebanking.ErrConsentRequired.Error() {
				t.Fatal(got)
			}
		} else if len(repo.alerts) != 1 || repo.alerts[0].Message != "historique partiel : les écritures entre 2026-06-23 et 2026-10-02 n'ont pas pu être récupérées (limite de 90 jours de la banque)" {
			t.Fatal(repo.alerts)
		} else if err != nil || got.Status != "active" {
			t.Fatal(err, got)
		}
	}
}
