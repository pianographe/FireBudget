//go:build integration

// Tests d'intégration RÉELS contre PostgreSQL — pas exécutés par un simple
// `go test ./...` (build tag "integration") : ils exigent une base
// PostgreSQL joignable via FIRE_TEST_DATABASE_DSN. Utilisés pour valider les
// comportements que la sémantique SQL exacte de PostgreSQL seule peut prouver
// (l'index partiel unique sur dedup_hash, l'upsert IBAN vs (connection_id,
// eb_account_uid), le tri/pagination réels) — internal/services/sync teste
// déjà exhaustivement la LOGIQUE de dédup avec un dépôt en mémoire fidèle,
// mais seule une vraie base prouve que le SQL écrit ici colle au schéma.
//
// Lancer :
//
//	docker run --rm -d --name fire-repo-itest -e POSTGRES_PASSWORD=test \
//	  -e POSTGRES_DB=firetest -e POSTGRES_USER=fire -p 127.0.0.1:55433:5432 \
//	  postgres:17-alpine
//	FIRE_TEST_DATABASE_DSN="postgres://fire:test@127.0.0.1:55433/firetest?sslmode=disable" \
//	  go test -tags=integration ./internal/repository/... -v
package repository

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pianographe/firebudget/internal/database"
)

func newIntegrationStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("FIRE_TEST_DATABASE_DSN")
	if dsn == "" {
		t.Skip("FIRE_TEST_DATABASE_DSN non positionnée — test d'intégration ignoré")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connexion pool: %v", err)
	}
	t.Cleanup(pool.Close)

	db := &database.DB{Pool: pool}
	migrateCtx, mcancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer mcancel()
	if err := db.Migrate(migrateCtx); err != nil {
		t.Fatalf("migrations: %v", err)
	}

	// Chaque test repart d'un état propre (hors schema_migrations et entities
	// seedées par 001) — troncature des tables exercées par ce fichier de test.
	if _, err := pool.Exec(context.Background(), `
		TRUNCATE transactions, balance_snapshots, accounts, eb_authorizations, eb_connections, job_runs, alerts CASCADE
	`); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	return New(pool)
}

func TestIntegration_FullConsentAndSyncFlow(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}

	conn, err := s.CreateConnection(ctx, entityID, "Boursorama", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	if conn.Status != "pending" {
		t.Errorf("status = %q, want pending", conn.Status)
	}

	state := "test-state-abc"
	expiresAt := time.Now().Add(15 * time.Minute).Truncate(time.Second)
	if err := s.CreateAuthorization(ctx, conn.ID, state, expiresAt); err != nil {
		t.Fatalf("CreateAuthorization: %v", err)
	}

	auth, err := s.GetAuthorizationByState(ctx, state)
	if err != nil {
		t.Fatalf("GetAuthorizationByState: %v", err)
	}
	if auth.ConsumedAt != nil {
		t.Error("ConsumedAt non nil avant consommation")
	}
	won, err := s.ConsumeAuthorization(ctx, auth.ID)
	if err != nil {
		t.Fatalf("ConsumeAuthorization: %v", err)
	}
	if !won {
		t.Error("1ère consommation : won = false, want true")
	}
	// M1 : rejouer la même consommation doit échouer (rowcount 0) — c'est
	// exactement la condition WHERE consumed_at IS NULL qui protège contre le
	// rejeu, prouvée ici contre PostgreSQL réel (pas seulement le fake en
	// mémoire testé dans internal/handlers).
	wonAgain, err := s.ConsumeAuthorization(ctx, auth.ID)
	if err != nil {
		t.Fatalf("ConsumeAuthorization (rejeu): %v", err)
	}
	if wonAgain {
		t.Error("2e consommation (rejeu du même id) : won = true, want false (déjà consommée)")
	}
	auth2, err := s.GetAuthorizationByState(ctx, state)
	if err != nil {
		t.Fatalf("GetAuthorizationByState (2): %v", err)
	}
	if auth2.ConsumedAt == nil {
		t.Error("ConsumedAt toujours nil après consommation")
	}

	validUntil := time.Now().AddDate(0, 0, 90).Truncate(time.Second)
	if err := s.ActivateConnection(ctx, conn.ID, []byte("ciphertext-fake"), validUntil); err != nil {
		t.Fatalf("ActivateConnection: %v", err)
	}
	active, err := s.GetConnection(ctx, conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if active.Status != "active" {
		t.Errorf("status = %q, want active", active.Status)
	}
	if active.ValidUntil == nil || !active.ValidUntil.Equal(validUntil) {
		t.Errorf("ValidUntil = %v, want %v", active.ValidUntil, validUntil)
	}

	// Upsert compte AVEC IBAN.
	accID, entityChanged, err := s.UpsertAccountByIBAN(ctx, entityID, conn.ID, "eb-uid-1", "Compte courant", "FR7612345678901234567890123", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByIBAN: %v", err)
	}
	if entityChanged {
		t.Error("1ère insertion : entityChanged = true, want false (compte inexistant avant)")
	}
	// Rejoue le même upsert (même IBAN, même entité) : doit mettre à jour, pas dupliquer.
	accID2, entityChanged2, err := s.UpsertAccountByIBAN(ctx, entityID, conn.ID, "eb-uid-1", "Compte courant (renommé)", "FR7612345678901234567890123", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByIBAN (2e passage): %v", err)
	}
	if accID != accID2 {
		t.Errorf("upsert IBAN a créé une 2e ligne: %v vs %v", accID, accID2)
	}
	if entityChanged2 {
		t.Error("2e passage même entité : entityChanged = true, want false")
	}

	// F6 : même IBAN, mais rattaché à une AUTRE entité (ex. la SASU plutôt que
	// perso) — entityChanged doit être vrai, et l'entité doit être mise à jour.
	otherEntityID, err := s.GetEntityBySlug(ctx, "sasu")
	if err != nil {
		t.Fatalf("GetEntityBySlug(sasu): %v", err)
	}
	accID3IBAN, entityChanged3, err := s.UpsertAccountByIBAN(ctx, otherEntityID, conn.ID, "eb-uid-1", "Compte courant", "FR7612345678901234567890123", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByIBAN (changement entité): %v", err)
	}
	if !entityChanged3 {
		t.Error("F6 : entityChanged = false, want true (IBAN déjà connu sous une autre entité)")
	}
	if accID3IBAN != accID {
		t.Errorf("F6 : changement d'entité a créé une nouvelle ligne compte: %v vs %v", accID3IBAN, accID)
	}
	movedAccount, err := s.GetAccount(ctx, accID)
	if err != nil {
		t.Fatalf("GetAccount après changement d'entité: %v", err)
	}
	if movedAccount.EntityID != otherEntityID {
		t.Errorf("F6 : entity_id = %v, want %v (non mis à jour)", movedAccount.EntityID, otherEntityID)
	}
	// Remet l'entité d'origine pour la suite du test (ListConnections/comptage
	// plus bas suppose tout rattaché à entityID).
	if _, _, err := s.UpsertAccountByIBAN(ctx, entityID, conn.ID, "eb-uid-1", "Compte courant", "FR7612345678901234567890123", "EUR", "checking"); err != nil {
		t.Fatalf("UpsertAccountByIBAN (remise en place): %v", err)
	}

	// Upsert compte SANS IBAN.
	accID3, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-uid-2", "Livret", "EUR", "savings")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}

	accounts, err := s.ListAccountsByConnection(ctx, conn.ID)
	if err != nil {
		t.Fatalf("ListAccountsByConnection: %v", err)
	}
	if len(accounts) != 2 {
		t.Fatalf("len(accounts) = %d, want 2", len(accounts))
	}

	// --- Cœur critique : dédup réel via l'index partiel PostgreSQL ---
	row := TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 1),
		Amount: "-12.50", Currency: "EUR", Counterparty: "Carrefour", Description: "CB CARREFOUR PARIS",
		DedupHash: "hash-unique-test-1",
	}
	inserted, err := s.InsertBooked(ctx, row)
	if err != nil {
		t.Fatalf("InsertBooked (1er): %v", err)
	}
	if !inserted {
		t.Error("1ère insertion : inserted = false, want true")
	}
	inserted2, err := s.InsertBooked(ctx, row) // même dedup_hash
	if err != nil {
		t.Fatalf("InsertBooked (2e, même hash): %v", err)
	}
	if inserted2 {
		t.Error("2e insertion (même dedup_hash) : inserted = true, want false (ON CONFLICT DO NOTHING)")
	}

	n, err := s.CountTransactions(ctx)
	if err != nil {
		t.Fatalf("CountTransactions: %v", err)
	}
	if n != 1 {
		t.Errorf("CountTransactions = %d, want 1 (dédup réel côté PostgreSQL)", n)
	}

	// Pending : remplacement atomique.
	pending1 := []TransactionRow{
		{AccountID: accID, BookingDate: datePtr(2026, 8, 2), Amount: "-5.00", Currency: "EUR", Description: "CB EN COURS", DedupHash: "pending-hash-1"},
	}
	if err := s.ReplacePendingTransactions(ctx, accID, pending1); err != nil {
		t.Fatalf("ReplacePendingTransactions (1er lot): %v", err)
	}
	if err := s.ReplacePendingTransactions(ctx, accID, nil); err != nil {
		t.Fatalf("ReplacePendingTransactions (lot vide): %v", err)
	}
	n2, err := s.CountTransactions(ctx)
	if err != nil {
		t.Fatalf("CountTransactions (2): %v", err)
	}
	if n2 != 1 {
		t.Errorf("CountTransactions après purge des pending = %d, want 1 (seul le booked reste)", n2)
	}

	// Balance snapshot upsert.
	if err := s.UpsertBalanceSnapshot(ctx, accID, time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC), "1234.56", "EUR"); err != nil {
		t.Fatalf("UpsertBalanceSnapshot: %v", err)
	}
	if err := s.UpsertBalanceSnapshot(ctx, accID, time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC), "1300.00", "EUR"); err != nil {
		t.Fatalf("UpsertBalanceSnapshot (upsert): %v", err)
	}

	// ListTransactions : filtre par compte + pagination.
	page, err := s.ListTransactions(ctx, TransactionFilter{AccountID: &accID, Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	if page.Total != 1 {
		t.Errorf("page.Total = %d, want 1", page.Total)
	}
	if page.Page != 1 || page.PerPage != 10 {
		t.Errorf("page.Page/PerPage = %d/%d, want 1/10 (valeurs déjà dans les bornes)", page.Page, page.PerPage)
	}

	// F2 : per_page/page hors bornes doivent revenir avec la valeur RÉELLEMENT
	// appliquée dans la page renvoyée (jamais la valeur brute demandée) —
	// per_page=99999 est hors de la plage valide [1,200], donc ListTransactions
	// retombe sur son défaut (50, cf. bornage dans ListTransactions) ; page=0
	// redescend à 1. Le test vérifie que meta reflète CETTE valeur (50), pas
	// 99999 ni une autre borne inventée.
	pageOOB, err := s.ListTransactions(ctx, TransactionFilter{AccountID: &accID, Page: 0, PerPage: 99999})
	if err != nil {
		t.Fatalf("ListTransactions (hors bornes): %v", err)
	}
	if pageOOB.Page != 1 {
		t.Errorf("F2 : pageOOB.Page = %d, want 1 (bornage page<1)", pageOOB.Page)
	}
	if pageOOB.PerPage != 50 {
		t.Errorf("F2 : pageOOB.PerPage = %d, want 50 (défaut appliqué pour une valeur hors plage)", pageOOB.PerPage)
	}

	// Job runs.
	jobID, err := s.StartJobRun(ctx, "bank_sync")
	if err != nil {
		t.Fatalf("StartJobRun: %v", err)
	}
	if err := s.FinishJobRun(ctx, jobID, "success", "", []byte(`{"scope":"test"}`)); err != nil {
		t.Fatalf("FinishJobRun: %v", err)
	}
	runs, err := s.ListJobRuns(ctx, "bank_sync", 5)
	if err != nil {
		t.Fatalf("ListJobRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].Status != "success" {
		t.Errorf("runs = %+v, want 1 run success", runs)
	}
	// F8 : Stats doit être du JSON exploitable tel quel (json.RawMessage), pas
	// du base64 — comparaison SÉMANTIQUE (PostgreSQL reformate le texte JSON
	// stocké en jsonb, ex. espace après ":", donc pas de comparaison de
	// chaîne exacte).
	if len(runs) == 1 {
		var stats map[string]string
		if err := json.Unmarshal(runs[0].Stats, &stats); err != nil {
			t.Errorf("F8 : Stats n'est pas du JSON valide (base64 non décodé ?) : %v (raw=%s)", err, runs[0].Stats)
		} else if stats["scope"] != "test" {
			t.Errorf("F8 : Stats[\"scope\"] = %q, want \"test\"", stats["scope"])
		}
	}

	// F4 : LastJobSuccess doit retrouver ce succès.
	lastSuccess, found, err := s.LastJobSuccess(ctx, "bank_sync")
	if err != nil {
		t.Fatalf("LastJobSuccess: %v", err)
	}
	if !found {
		t.Error("LastJobSuccess : found = false, want true")
	}
	if time.Since(lastSuccess) > time.Minute {
		t.Errorf("LastJobSuccess trop ancien: %v", lastSuccess)
	}
	if _, found, err := s.LastJobSuccess(ctx, "job-jamais-vu"); err != nil || found {
		t.Errorf("LastJobSuccess(job inconnu) = found=%v err=%v, want found=false err=nil", found, err)
	}

	// F3 : une ligne restée "running" doit être marquée en erreur au boot.
	staleID, err := s.StartJobRun(ctx, "bank_sync")
	if err != nil {
		t.Fatalf("StartJobRun (stale): %v", err)
	}
	n3, err := s.MarkStaleRunningJobsAsError(ctx)
	if err != nil {
		t.Fatalf("MarkStaleRunningJobsAsError: %v", err)
	}
	if n3 != 1 {
		t.Errorf("MarkStaleRunningJobsAsError = %d, want 1", n3)
	}
	staleRun, err := s.GetJobRun(ctx, staleID)
	if err != nil {
		t.Fatalf("GetJobRun (stale): %v", err)
	}
	if staleRun.Status != "error" {
		t.Errorf("F3 : status = %q, want error", staleRun.Status)
	}

	// Connexions : liste + révocation.
	summaries, err := s.ListConnections(ctx)
	if err != nil {
		t.Fatalf("ListConnections: %v", err)
	}
	if len(summaries) != 1 || summaries[0].AccountsCount != 2 {
		t.Errorf("summaries = %+v, want 1 connexion avec 2 comptes", summaries)
	}
	// accID a une transaction (InsertBooked plus haut), accID3 (Livret) n'en a
	// aucune : AccountsWithHistoryCount doit valoir exactement 1.
	if len(summaries) == 1 && summaries[0].AccountsWithHistoryCount != 1 {
		t.Errorf("AccountsWithHistoryCount = %d, want 1", summaries[0].AccountsWithHistoryCount)
	}

	activeCount, err := s.CountActiveConnections(ctx)
	if err != nil {
		t.Fatalf("CountActiveConnections: %v", err)
	}
	if activeCount != 1 {
		t.Errorf("CountActiveConnections = %d, want 1", activeCount)
	}

	if err := s.SetConnectionStatus(ctx, conn.ID, "revoked", ""); err != nil {
		t.Fatalf("SetConnectionStatus: %v", err)
	}
	revoked, err := s.GetConnection(ctx, conn.ID)
	if err != nil {
		t.Fatalf("GetConnection (révoqué): %v", err)
	}
	if revoked.Status != "revoked" {
		t.Errorf("status = %q, want revoked", revoked.Status)
	}

	// --- Suppression définitive (2026-08-03, "supprimer la ligne, pas juste
	// révoquer") : accID (transactions) doit être DÉTACHÉ et préservé, accID3
	// (Livret, aucune transaction) doit être SUPPRIMÉ, les eb_authorizations
	// purgées, la ligne eb_connections disparue.
	if err := s.DeleteConnectionCascade(ctx, conn.ID); err != nil {
		t.Fatalf("DeleteConnectionCascade: %v", err)
	}

	if _, err := s.GetConnection(ctx, conn.ID); !errors.Is(err, ErrConnectionNotFound) {
		t.Errorf("GetConnection après suppression: err = %v, want ErrConnectionNotFound", err)
	}
	if _, err := s.GetAuthorizationByState(ctx, state); !errors.Is(err, ErrAuthorizationNotFound) {
		t.Errorf("GetAuthorizationByState après suppression: err = %v, want ErrAuthorizationNotFound (purgée)", err)
	}

	survivor, err := s.GetAccount(ctx, accID)
	if err != nil {
		t.Fatalf("GetAccount (compte avec historique, doit survivre): %v", err)
	}
	if survivor.ConnectionID != nil {
		t.Errorf("survivor.ConnectionID = %v, want nil (détaché)", survivor.ConnectionID)
	}
	if survivor.IsActive {
		t.Error("survivor.IsActive = true, want false (détaché)")
	}
	survivorPage, err := s.ListTransactions(ctx, TransactionFilter{AccountID: &accID, Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListTransactions (survivant): %v", err)
	}
	if survivorPage.Total != 1 {
		t.Errorf("transactions du compte détaché = %d, want 1 (historique JAMAIS perdu)", survivorPage.Total)
	}

	if _, err := s.GetAccount(ctx, accID3); !errors.Is(err, ErrAccountNotFound) {
		t.Errorf("GetAccount (compte SANS historique, doit être supprimé): err = %v, want ErrAccountNotFound", err)
	}
}

// TestIntegration_DeleteConnectionCascade_AllAccountsEmpty couvre le cas
// "cascade complète" isolément : une connexion dont AUCUN compte n'a de
// transaction doit disparaître intégralement (connexion + tous ses comptes +
// autorisations), sans rien laisser derrière elle.
func TestIntegration_DeleteConnectionCascade_AllAccountsEmpty(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	conn, err := s.CreateConnection(ctx, entityID, "Boursorama", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	acc1, _, err := s.UpsertAccountByIBAN(ctx, entityID, conn.ID, "eb-empty-1", "Compte 1", "FR7600000000000000000000001", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByIBAN: %v", err)
	}
	acc2, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-empty-2", "Compte 2", "EUR", "savings")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}
	// Un solde existe (balance_snapshots) mais AUCUNE transaction : doit lui
	// aussi disparaître avec le compte.
	if err := s.UpsertBalanceSnapshot(ctx, acc1, time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), "500.00", "EUR"); err != nil {
		t.Fatalf("UpsertBalanceSnapshot: %v", err)
	}

	if err := s.DeleteConnectionCascade(ctx, conn.ID); err != nil {
		t.Fatalf("DeleteConnectionCascade: %v", err)
	}

	if _, err := s.GetConnection(ctx, conn.ID); !errors.Is(err, ErrConnectionNotFound) {
		t.Errorf("GetConnection: err = %v, want ErrConnectionNotFound", err)
	}
	if _, err := s.GetAccount(ctx, acc1); !errors.Is(err, ErrAccountNotFound) {
		t.Errorf("GetAccount(acc1): err = %v, want ErrAccountNotFound", err)
	}
	if _, err := s.GetAccount(ctx, acc2); !errors.Is(err, ErrAccountNotFound) {
		t.Errorf("GetAccount(acc2): err = %v, want ErrAccountNotFound", err)
	}
	var snapshotCount int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM balance_snapshots WHERE account_id = $1`, acc1).Scan(&snapshotCount); err != nil {
		t.Fatalf("comptage balance_snapshots: %v", err)
	}
	if snapshotCount != 0 {
		t.Errorf("balance_snapshots restants = %d, want 0 (supprimés avec le compte)", snapshotCount)
	}
}

// TestIntegration_DeleteConnectionCascade_UnknownID vérifie l'erreur typée
// sur un id de connexion inconnu (404 côté handler).
func TestIntegration_DeleteConnectionCascade_UnknownID(t *testing.T) {
	s := newIntegrationStore(t)
	if err := s.DeleteConnectionCascade(context.Background(), uuid.New()); !errors.Is(err, ErrConnectionNotFound) {
		t.Errorf("err = %v, want ErrConnectionNotFound", err)
	}
}

// datePtr est un raccourci pour construire un *time.Time UTC dans les
// TransactionRow des tests (BookingDate/ValueDate sont nullable, migration 003).
func datePtr(year int, month time.Month, day int) *time.Time {
	t := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	return &t
}

// TestIntegration_PendingWithoutBookingDate_StoredAsNull (bug prod
// 2026-08-03, BoursoBank carte à débit différé) : une ligne pending SANS
// booking_date doit s'insérer avec NULL en base — jamais une erreur SQL
// (colonne rendue nullable par la migration 003).
func TestIntegration_PendingWithoutBookingDate_StoredAsNull(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	conn, err := s.CreateConnection(ctx, entityID, "Boursorama", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	accID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-cb-differe", "Carte différée", "EUR", "card")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}

	pending := []TransactionRow{
		{AccountID: accID, BookingDate: nil, ValueDate: datePtr(2026, 8, 10), Amount: "-42.00", Currency: "EUR", Description: "CB DIFFEREE", DedupHash: "pending-nodate-1"},
	}
	if err := s.ReplacePendingTransactions(ctx, accID, pending); err != nil {
		t.Fatalf("ReplacePendingTransactions: %v (ne doit JAMAIS échouer sur booking_date NULL)", err)
	}

	page, err := s.ListTransactions(ctx, TransactionFilter{AccountID: &accID, Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("page.Total = %d, want 1", page.Total)
	}
	got := page.Data[0]
	if got.BookingDate != nil {
		t.Errorf("BookingDate = %v, want nil (NULL en base)", got.BookingDate)
	}
	if got.ValueDate == nil || !got.ValueDate.Equal(*datePtr(2026, 8, 10)) {
		t.Errorf("ValueDate = %v, want 2026-08-10 (conservée malgré booking_date NULL)", got.ValueDate)
	}
	if got.Status != "pending" {
		t.Errorf("Status = %q, want pending", got.Status)
	}
}

// TestIntegration_ListTransactions_MixedOrdering (bug prod 2026-08-03) : les
// pending sont listées EN TÊTE, triées par value_date DESC ; puis les booked,
// triées par booking_date DESC ; NULLS LAST partout.
func TestIntegration_ListTransactions_MixedOrdering(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	conn, err := s.CreateConnection(ctx, entityID, "Boursorama", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	accID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-tri-mixte", "Compte tri", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}

	// Booked : 1er août puis 3 août (dedup_hash différents, comptes distincts).
	if _, err := s.InsertBooked(ctx, TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 1), Amount: "-1.00", Currency: "EUR",
		Description: "BOOKED AOUT 1", DedupHash: "order-booked-1",
	}); err != nil {
		t.Fatalf("InsertBooked (1): %v", err)
	}
	if _, err := s.InsertBooked(ctx, TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 3), Amount: "-2.00", Currency: "EUR",
		Description: "BOOKED AOUT 3", DedupHash: "order-booked-2",
	}); err != nil {
		t.Fatalf("InsertBooked (2): %v", err)
	}

	// Pending : une avec value_date 5 août, une sans aucune date connue.
	pending := []TransactionRow{
		{AccountID: accID, BookingDate: nil, ValueDate: datePtr(2026, 8, 5), Amount: "-3.00", Currency: "EUR", Description: "PENDING AVEC VALUE_DATE", DedupHash: "order-pending-1"},
		{AccountID: accID, BookingDate: nil, ValueDate: nil, Amount: "-4.00", Currency: "EUR", Description: "PENDING SANS AUCUNE DATE", DedupHash: "order-pending-2"},
	}
	if err := s.ReplacePendingTransactions(ctx, accID, pending); err != nil {
		t.Fatalf("ReplacePendingTransactions: %v", err)
	}

	page, err := s.ListTransactions(ctx, TransactionFilter{AccountID: &accID, Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	if len(page.Data) != 4 {
		t.Fatalf("len(page.Data) = %d, want 4", len(page.Data))
	}

	var gotOrder []string
	for _, tx := range page.Data {
		gotOrder = append(gotOrder, tx.Description)
	}
	wantOrder := []string{
		"PENDING AVEC VALUE_DATE",  // pending, value_date le plus récent
		"PENDING SANS AUCUNE DATE", // pending, NULLS LAST
		"BOOKED AOUT 3",            // booked, booking_date le plus récent
		"BOOKED AOUT 1",
	}
	for i, want := range wantOrder {
		if i >= len(gotOrder) || gotOrder[i] != want {
			t.Errorf("ordre[%d] = %v, want %q (ordre complet = %v)", i, gotOrder, want, gotOrder)
			break
		}
	}
}

// TestIntegration_UpdateAccountCurrency (bug prod 2026-08-03, BoursoBank : 3
// comptes arrivés avec currency="XXX") : la devise persiste correctement.
func TestIntegration_UpdateAccountCurrency(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	conn, err := s.CreateConnection(ctx, entityID, "Boursorama", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	accID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-xxx", "Compte XXX", "XXX", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}
	before, err := s.GetAccount(ctx, accID)
	if err != nil {
		t.Fatalf("GetAccount (avant): %v", err)
	}
	if before.Currency != "XXX" {
		t.Fatalf("Currency avant correctif = %q, want XXX", before.Currency)
	}

	if err := s.UpdateAccountCurrency(ctx, accID, "EUR"); err != nil {
		t.Fatalf("UpdateAccountCurrency: %v", err)
	}

	after, err := s.GetAccount(ctx, accID)
	if err != nil {
		t.Fatalf("GetAccount (après): %v", err)
	}
	if after.Currency != "EUR" {
		t.Errorf("Currency après correctif = %q, want EUR", after.Currency)
	}
}

// --- Robustesse sync (2026-08-04) : erreur EB transitoire retentée par la
// sync automatique, session expirée jamais retentée, abandon + alerte après
// 3 échecs consécutifs — contre PostgreSQL réel (migration 009).

// TestIntegration_ListSyncableConnections_ActiveAndRetryableError vérifie le
// filtre réel : "active" OR ("error" AND sync_retryable), rien d'autre.
func TestIntegration_ListSyncableConnections_ActiveAndRetryableError(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}

	active, err := s.CreateConnection(ctx, entityID, "Active Bank", "FR")
	if err != nil {
		t.Fatalf("CreateConnection (active): %v", err)
	}

	retryableError, err := s.CreateConnection(ctx, entityID, "Retryable Error Bank", "FR")
	if err != nil {
		t.Fatalf("CreateConnection (retryable): %v", err)
	}
	if _, err := s.RecordConnectionSyncFailure(ctx, retryableError.ID, "error", "422 transitoire", true); err != nil {
		t.Fatalf("RecordConnectionSyncFailure (retryable): %v", err)
	}

	permanentError, err := s.CreateConnection(ctx, entityID, "Permanent Error Bank", "FR")
	if err != nil {
		t.Fatalf("CreateConnection (permanent): %v", err)
	}
	if _, err := s.RecordConnectionSyncFailure(ctx, permanentError.ID, "error", "panne DB", false); err != nil {
		t.Fatalf("RecordConnectionSyncFailure (permanent): %v", err)
	}

	expired, err := s.CreateConnection(ctx, entityID, "Expired Bank", "FR")
	if err != nil {
		t.Fatalf("CreateConnection (expired): %v", err)
	}
	if _, err := s.RecordConnectionSyncFailure(ctx, expired.ID, "expired", "401", false); err != nil {
		t.Fatalf("RecordConnectionSyncFailure (expired): %v", err)
	}

	// "active" doit rester "active" en base (CreateConnection insère en
	// "pending" — on l'active explicitement pour ce test).
	if err := s.ActivateConnection(ctx, active.ID, []byte("sess"), time.Now().AddDate(0, 0, 90)); err != nil {
		t.Fatalf("ActivateConnection: %v", err)
	}

	syncable, err := s.ListSyncableConnections(ctx)
	if err != nil {
		t.Fatalf("ListSyncableConnections: %v", err)
	}
	gotIDs := map[uuid.UUID]bool{}
	for _, c := range syncable {
		gotIDs[c.ID] = true
	}
	if !gotIDs[active.ID] {
		t.Error("la connexion active est absente de ListSyncableConnections")
	}
	if !gotIDs[retryableError.ID] {
		t.Error("la connexion error+retryable est absente de ListSyncableConnections (c'est TOUT le sujet du correctif)")
	}
	if gotIDs[permanentError.ID] {
		t.Error("la connexion error NON retryable ne doit PAS être dans ListSyncableConnections")
	}
	if gotIDs[expired.ID] {
		t.Error("la connexion expired ne doit JAMAIS être dans ListSyncableConnections")
	}
	if len(syncable) != 2 {
		t.Errorf("len(syncable) = %d, want 2 (active + error-retryable)", len(syncable))
	}
}

// TestIntegration_RecordConnectionSyncFailure_IncrementsAndGiveUp vérifie
// l'incrément atomique du compteur, puis l'abandon (GiveUpConnectionRetry)
// et une alerte créée par CreateAlert.
func TestIntegration_RecordConnectionSyncFailure_IncrementsAndGiveUp(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	conn, err := s.CreateConnection(ctx, entityID, "Boursorama", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}

	for i, want := range []int{1, 2, 3} {
		count, err := s.RecordConnectionSyncFailure(ctx, conn.ID, "error", "422 transitoire", true)
		if err != nil {
			t.Fatalf("RecordConnectionSyncFailure (%d): %v", i, err)
		}
		if count != want {
			t.Errorf("RecordConnectionSyncFailure (%d) = %d, want %d", i, count, want)
		}
	}

	afterThree, err := s.GetConnection(ctx, conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if afterThree.SyncFailureCount != 3 {
		t.Errorf("SyncFailureCount = %d, want 3", afterThree.SyncFailureCount)
	}
	if !afterThree.SyncRetryable {
		t.Error("SyncRetryable = false, want true (pas encore abandonnée — c'est l'appelant, sync.go, qui décide d'abandonner)")
	}

	if err := s.GiveUpConnectionRetry(ctx, conn.ID); err != nil {
		t.Fatalf("GiveUpConnectionRetry: %v", err)
	}
	if err := s.CreateAlert(ctx, "sync_failed", "warning", "abandon après 3 échecs", []byte(`{"connection_id":"`+conn.ID.String()+`"}`)); err != nil {
		t.Fatalf("CreateAlert: %v", err)
	}

	gaveUp, err := s.GetConnection(ctx, conn.ID)
	if err != nil {
		t.Fatalf("GetConnection (après abandon): %v", err)
	}
	if gaveUp.SyncRetryable {
		t.Error("SyncRetryable = true, want false après GiveUpConnectionRetry")
	}
	if gaveUp.Status != "error" {
		t.Errorf("status = %q, want error (inchangé par l'abandon)", gaveUp.Status)
	}

	var alertCount int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM alerts WHERE kind = 'sync_failed'`).Scan(&alertCount); err != nil {
		t.Fatalf("comptage alerts: %v", err)
	}
	if alertCount != 1 {
		t.Errorf("alerts sync_failed = %d, want 1", alertCount)
	}
}

// TestIntegration_MarkConnectionSyncSuccess_ResetsEverything vérifie la
// remise à l'état sain complet après une sync réussie.
func TestIntegration_MarkConnectionSyncSuccess_ResetsEverything(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	conn, err := s.CreateConnection(ctx, entityID, "Boursorama", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	if _, err := s.RecordConnectionSyncFailure(ctx, conn.ID, "error", "422 transitoire", true); err != nil {
		t.Fatalf("RecordConnectionSyncFailure: %v", err)
	}

	syncedAt := time.Now().Truncate(time.Second)
	if err := s.MarkConnectionSyncSuccess(ctx, conn.ID, syncedAt); err != nil {
		t.Fatalf("MarkConnectionSyncSuccess: %v", err)
	}

	recovered, err := s.GetConnection(ctx, conn.ID)
	if err != nil {
		t.Fatalf("GetConnection: %v", err)
	}
	if recovered.Status != "active" {
		t.Errorf("status = %q, want active", recovered.Status)
	}
	if recovered.LastError != "" {
		t.Errorf("LastError = %q, want vide", recovered.LastError)
	}
	if recovered.SyncRetryable {
		t.Error("SyncRetryable = true, want false")
	}
	if recovered.SyncFailureCount != 0 {
		t.Errorf("SyncFailureCount = %d, want 0", recovered.SyncFailureCount)
	}
	if recovered.LastSyncAt == nil || !recovered.LastSyncAt.Equal(syncedAt) {
		t.Errorf("LastSyncAt = %v, want %v", recovered.LastSyncAt, syncedAt)
	}
}

// MaxBookingDate ignore les pending : Bourso poste des pending à date FUTURE
// (frais de prélèvement impayé annoncés à J+11, vécu 2026-08-06) — s'ils
// pilotaient la fenêtre incrémentale, elle tombait dans le futur (422
// DATE_FROM_IN_FUTURE) ; et avec le clamp seul, un trou de collecte
// s'ouvrait entre le dernier booked réel et la veille.
func TestIntegration_MaxBookingDate_IgnoresPending(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	conn, err := s.CreateConnection(ctx, entityID, "Boursorama", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	accID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-uid-maxbook", "Compte joint", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}

	if _, err := s.InsertBooked(ctx, TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 1),
		Amount: "-30.00", Currency: "EUR", Description: "PRLV EDF", DedupHash: "maxbook-booked-1",
	}); err != nil {
		t.Fatalf("InsertBooked: %v", err)
	}
	if err := s.ReplacePendingTransactions(ctx, accID, []TransactionRow{{
		AccountID: accID, BookingDate: datePtr(2026, 8, 17),
		Amount: "-20.00", Currency: "EUR", Description: "*FRAIS PRLV IMP SGC", DedupHash: "maxbook-pending-futur",
	}}); err != nil {
		t.Fatalf("ReplacePendingTransactions: %v", err)
	}

	max, err := s.MaxBookingDate(ctx, accID)
	if err != nil {
		t.Fatalf("MaxBookingDate: %v", err)
	}
	if max == nil {
		t.Fatal("MaxBookingDate = nil, want 2026-08-01")
	}
	if got := max.Format("2006-01-02"); got != "2026-08-01" {
		t.Fatalf("MaxBookingDate = %s, want 2026-08-01 (le pending futur du 17/08 doit être IGNORÉ)", got)
	}
}
