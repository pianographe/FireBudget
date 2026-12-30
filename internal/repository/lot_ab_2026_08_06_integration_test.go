//go:build integration

// lot_ab_2026_08_06_integration_test.go teste les correctifs du 2026-08-06 :
// LOT A (politique "révision par exception" — migration 010) et LOT B
// (visibilité banque/compte/entité, renommage de compte). Même harnais que
// categorization_integration_test.go/repository_integration_test.go.
package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestIntegration_ListTransactions_EnrichedFields_BankAccountEntity(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	// Compte SYNCHRONISÉ via une vraie connexion — bank doit refléter aspsp_name.
	conn, err := s.CreateConnection(ctx, entityID, "Boursorama", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	syncedAccID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-lotb-1", "Compte courant Bourso", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}
	syncedTxn := seedTxn(t, s, ctx, syncedAccID, "-15.00", time.Now(), "", "")

	// Compte MANUEL (jamais rattaché à une connexion) — bank doit valoir "Manuel".
	manualAccID := seedAccountOnly(t, s, ctx, entityID, "")
	if _, err := s.pool.Exec(ctx, `UPDATE accounts SET name = 'Livret manuel' WHERE id = $1`, manualAccID); err != nil {
		t.Fatalf("renommage compte manuel: %v", err)
	}
	manualTxn := seedTxn(t, s, ctx, manualAccID, "-8.00", time.Now(), "", "")

	page, err := s.ListTransactions(ctx, TransactionFilter{Page: 1, PerPage: 50})
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}

	byID := map[uuid.UUID]TransactionSummary{}
	for _, ts := range page.Data {
		byID[ts.ID] = ts
	}

	gotSynced, ok := byID[syncedTxn]
	if !ok {
		t.Fatal("transaction du compte synchronisé absente du résultat")
	}
	if gotSynced.Bank != "Boursorama" {
		t.Errorf("Bank = %q, want Boursorama", gotSynced.Bank)
	}
	if gotSynced.AccountName != "Compte courant Bourso" {
		t.Errorf("AccountName = %q, want %q", gotSynced.AccountName, "Compte courant Bourso")
	}
	if gotSynced.EntitySlug != "perso" {
		t.Errorf("EntitySlug = %q, want perso", gotSynced.EntitySlug)
	}

	gotManual, ok := byID[manualTxn]
	if !ok {
		t.Fatal("transaction du compte manuel absente du résultat")
	}
	if gotManual.Bank != "Manuel" {
		t.Errorf("Bank = %q, want Manuel (compte jamais rattaché à une connexion)", gotManual.Bank)
	}
	if gotManual.AccountName != "Livret manuel" {
		t.Errorf("AccountName = %q, want %q", gotManual.AccountName, "Livret manuel")
	}
}

func TestIntegration_ListTransactions_EntityFilter(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	persoID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug(perso): %v", err)
	}
	sasuID, err := s.GetEntityBySlug(ctx, "sasu")
	if err != nil {
		t.Fatalf("GetEntityBySlug(sasu): %v", err)
	}
	accPerso := seedAccountOnly(t, s, ctx, persoID, "")
	accSASU := seedAccountOnly(t, s, ctx, sasuID, "")
	txPerso := seedTxn(t, s, ctx, accPerso, "-10.00", time.Now(), "", "")
	txSASU := seedTxn(t, s, ctx, accSASU, "-20.00", time.Now(), "", "")

	pagePerso, err := s.ListTransactions(ctx, TransactionFilter{Entity: "perso", Page: 1, PerPage: 50})
	if err != nil {
		t.Fatalf("ListTransactions(perso): %v", err)
	}
	if len(pagePerso.Data) != 1 || pagePerso.Data[0].ID != txPerso {
		t.Errorf("filtre perso: got %+v, want uniquement %v", pagePerso.Data, txPerso)
	}

	pageSASU, err := s.ListTransactions(ctx, TransactionFilter{Entity: "sasu", Page: 1, PerPage: 50})
	if err != nil {
		t.Fatalf("ListTransactions(sasu): %v", err)
	}
	if len(pageSASU.Data) != 1 || pageSASU.Data[0].ID != txSASU {
		t.Errorf("filtre sasu: got %+v, want uniquement %v", pageSASU.Data, txSASU)
	}
}

func TestIntegration_ListTransactions_NeedsReview_SortedByAbsAmount(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")

	small := seedTxn(t, s, ctx, accID, "-5.00", time.Now(), "", "")
	big := seedTxn(t, s, ctx, accID, "-500.00", time.Now(), "", "")
	medium := seedTxn(t, s, ctx, accID, "120.00", time.Now(), "", "")
	for _, id := range []uuid.UUID{small, big, medium} {
		if _, err := s.pool.Exec(ctx, `UPDATE transactions SET needs_review = true WHERE id = $1`, id); err != nil {
			t.Fatalf("marquage needs_review: %v", err)
		}
	}

	nr := true
	page, err := s.ListTransactions(ctx, TransactionFilter{NeedsReview: &nr, Page: 1, PerPage: 50})
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	if len(page.Data) != 3 {
		t.Fatalf("len(page.Data) = %d, want 3", len(page.Data))
	}
	wantOrder := []uuid.UUID{big, medium, small} // abs(amount) DESC : 500, 120, 5
	for i, want := range wantOrder {
		if page.Data[i].ID != want {
			t.Errorf("ordre[%d] = %v, want %v (tri ABS(amount) DESC)", i, page.Data[i].ID, want)
		}
	}
}

// TestIntegration_CategorizedByAuto_AllowedAndDiversSeeded (migration 010) :
// 'auto' est accepté par la contrainte CHECK, et les catégories
// divers/divers-revenus existent (seed de la migration 010).
func TestIntegration_CategorizedByAuto_AllowedAndDiversSeeded(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	divers, err := s.GetCategoryBySlug(ctx, "divers")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(divers) — migration 010 non appliquée ?: %v", err)
	}
	if divers.Kind != "expense" {
		t.Errorf("divers.Kind = %q, want expense", divers.Kind)
	}
	diversRevenus, err := s.GetCategoryBySlug(ctx, "divers-revenus")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(divers-revenus): %v", err)
	}
	if diversRevenus.Kind != "income" {
		t.Errorf("diversRevenus.Kind = %q, want income", diversRevenus.Kind)
	}

	accID := seedAccountOnly(t, s, ctx, entityID, "")
	txnID := seedTxn(t, s, ctx, accID, "-4.50", time.Now(), "", "")
	if _, err := s.pool.Exec(ctx, `
		UPDATE transactions SET category_id = $2, categorized_by = 'auto', needs_review = false WHERE id = $1
	`, txnID, divers.ID); err != nil {
		t.Fatalf("UPDATE categorized_by='auto' rejeté par la contrainte CHECK: %v", err)
	}
	got, err := s.GetTransaction(ctx, txnID)
	if err != nil {
		t.Fatalf("GetTransaction: %v", err)
	}
	if got.CategorizedBy != "auto" {
		t.Errorf("CategorizedBy = %q, want auto", got.CategorizedBy)
	}
}

// TestIntegration_ListReplayCandidates_IncludesAuto (item 4, LOT A) : une
// transaction categorized_by='auto' fait partie du lot replay (jamais
// 'manual').
func TestIntegration_ListReplayCandidates_IncludesAuto(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	divers, err := s.GetCategoryBySlug(ctx, "divers")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(divers): %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")
	autoTxn := seedTxn(t, s, ctx, accID, "-4.50", time.Now(), "", "")
	if _, err := s.pool.Exec(ctx, `
		UPDATE transactions SET category_id = $2, categorized_by = 'auto', needs_review = false WHERE id = $1
	`, autoTxn, divers.ID); err != nil {
		t.Fatalf("marquage auto: %v", err)
	}

	candidates, err := s.ListReplayCandidates(ctx)
	if err != nil {
		t.Fatalf("ListReplayCandidates: %v", err)
	}
	found := false
	for _, c := range candidates {
		if c.ID == autoTxn {
			found = true
		}
	}
	if !found {
		t.Error("transaction categorized_by='auto' absente du lot replay")
	}
	// Remise à zéro immédiate (comme pour 'rule').
	got, err := s.GetTransaction(ctx, autoTxn)
	if err != nil {
		t.Fatalf("GetTransaction: %v", err)
	}
	if got.CategoryID != nil || got.CategorizedBy != "" || !got.NeedsReview {
		t.Errorf("transaction 'auto' pas remise à zéro par ListReplayCandidates : %+v", got)
	}
}

func TestIntegration_UpdateAccountName(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")

	if err := s.UpdateAccountName(ctx, accID, "Compte courant (renommé)"); err != nil {
		t.Fatalf("UpdateAccountName: %v", err)
	}
	got, err := s.GetAccount(ctx, accID)
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	if got.Name != "Compte courant (renommé)" {
		t.Errorf("Name = %q, want %q", got.Name, "Compte courant (renommé)")
	}
}

func TestIntegration_UpdateAccountName_UnknownID(t *testing.T) {
	s := newIntegrationStore(t)
	if err := s.UpdateAccountName(context.Background(), uuid.New(), "X"); !errors.Is(err, ErrAccountNotFound) {
		t.Errorf("err = %v, want ErrAccountNotFound", err)
	}
}
