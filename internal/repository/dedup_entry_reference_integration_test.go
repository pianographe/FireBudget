//go:build integration

// dedup_entry_reference_integration_test.go teste le correctif LOT C
// (2026-08-06) : dédup des transactions booked par (account_id,
// eb_entry_reference) quand la référence est fournie — voir
// internal/database/migrations/011_dedup_by_entry_reference.sql et
// Store.InsertBooked pour le contexte complet (bug prod : Bourso reformule
// le libellé d'une même transaction entre deux syncs, l'ancien dédup par
// dedup_hash la comptait alors deux fois).
package repository

import (
	"context"
	"testing"
)

// TestIntegration_InsertBooked_SameEntryReference_EnrichesDescription_NoDuplicate
// reproduit exactement le bug prod : un premier sync insère une transaction
// avec un libellé TRONQUÉ, un second sync la voit reformulée (libellé plus
// LONG) sous la MÊME eb_entry_reference — doit rester UNE SEULE ligne, avec
// le libellé le plus riche des deux conservé.
func TestIntegration_InsertBooked_SameEntryReference_EnrichesDescription_NoDuplicate(t *testing.T) {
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
	accID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-dedup-ref", "Compte courant", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}

	// 1er sync : libellé tronqué.
	first := TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 1),
		Amount: "-45.00", Currency: "EUR", Counterparty: "AMAZON", Description: "CB AMAZON",
		EBEntryReference: "ref-stable-001", DedupHash: "hash-v1-tronque",
	}
	inserted, err := s.InsertBooked(ctx, first)
	if err != nil {
		t.Fatalf("InsertBooked (1er sync): %v", err)
	}
	if !inserted {
		t.Error("1er sync : inserted = false, want true")
	}

	// 2e sync : MÊME référence, libellé REFORMULÉ (plus long) -> dedup_hash
	// aurait changé avec l'ancien dédup (bug prod), plus maintenant.
	second := TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 1),
		Amount: "-45.00", Currency: "EUR", Counterparty: "AMAZON EU SARL", Description: "CB AMAZON EU SARL PAIEMENT CARTE 1234",
		EBEntryReference: "ref-stable-001", DedupHash: "hash-v2-reformule",
	}
	inserted2, err := s.InsertBooked(ctx, second)
	if err != nil {
		t.Fatalf("InsertBooked (2e sync, libellé reformulé): %v", err)
	}
	if inserted2 {
		t.Error("2e sync (même eb_entry_reference) : inserted = true, want false (enrichissement, pas une 2e ligne)")
	}

	n, err := s.CountTransactions(ctx)
	if err != nil {
		t.Fatalf("CountTransactions: %v", err)
	}
	if n != 1 {
		t.Fatalf("CountTransactions = %d, want 1 (0 doublon)", n)
	}

	page, err := s.ListTransactions(ctx, TransactionFilter{AccountID: &accID, Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	if len(page.Data) != 1 {
		t.Fatalf("len(page.Data) = %d, want 1", len(page.Data))
	}
	got := page.Data[0]
	if got.Description != "CB AMAZON EU SARL PAIEMENT CARTE 1234" {
		t.Errorf("Description = %q, want la forme la plus longue (2e sync)", got.Description)
	}
	if got.Counterparty != "AMAZON EU SARL" {
		t.Errorf("Counterparty = %q, want la forme la plus longue (2e sync)", got.Counterparty)
	}

	// 3e sync : la banque revient à une forme plus COURTE que celle déjà
	// enregistrée — ne doit PAS régresser le libellé déjà enrichi.
	third := TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 1),
		Amount: "-45.00", Currency: "EUR", Counterparty: "AMAZON", Description: "CB AMAZON",
		EBEntryReference: "ref-stable-001", DedupHash: "hash-v3-court",
	}
	if _, err := s.InsertBooked(ctx, third); err != nil {
		t.Fatalf("InsertBooked (3e sync, libellé re-tronqué): %v", err)
	}
	page2, err := s.ListTransactions(ctx, TransactionFilter{AccountID: &accID, Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListTransactions (après 3e sync): %v", err)
	}
	if len(page2.Data) != 1 || page2.Data[0].Description != "CB AMAZON EU SARL PAIEMENT CARTE 1234" {
		t.Errorf("le libellé enrichi a régressé : %+v", page2.Data)
	}
}

// TestIntegration_InsertBooked_DifferentReferences_TwoRows : deux
// transactions DISTINCTES (références différentes), même jour, même montant
// -> restent 2 lignes (jamais fusionnées à tort).
func TestIntegration_InsertBooked_DifferentReferences_TwoRows(t *testing.T) {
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
	accID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-dedup-distinct", "Compte courant", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}

	tx1 := TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 1),
		Amount: "-20.00", Currency: "EUR", Counterparty: "STATION TOTAL", Description: "CB STATION TOTAL",
		EBEntryReference: "ref-distinct-001", DedupHash: "hash-distinct-1",
	}
	tx2 := TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 1),
		Amount: "-20.00", Currency: "EUR", Counterparty: "STATION TOTAL", Description: "CB STATION TOTAL",
		EBEntryReference: "ref-distinct-002", DedupHash: "hash-distinct-2",
	}
	inserted1, err := s.InsertBooked(ctx, tx1)
	if err != nil {
		t.Fatalf("InsertBooked (tx1): %v", err)
	}
	inserted2, err := s.InsertBooked(ctx, tx2)
	if err != nil {
		t.Fatalf("InsertBooked (tx2): %v", err)
	}
	if !inserted1 || !inserted2 {
		t.Errorf("inserted1=%v inserted2=%v, want true/true (deux transactions distinctes)", inserted1, inserted2)
	}

	n, err := s.CountTransactions(ctx)
	if err != nil {
		t.Fatalf("CountTransactions: %v", err)
	}
	if n != 2 {
		t.Errorf("CountTransactions = %d, want 2 (jamais fusionnées à tort)", n)
	}
}

// TestIntegration_InsertBooked_EmptyEntryReference_FallsBackToDedupHash :
// repli défensif (aucun cas connu en prod) — comportement dedup_hash
// INCHANGÉ quand eb_entry_reference est vide.
func TestIntegration_InsertBooked_EmptyEntryReference_FallsBackToDedupHash(t *testing.T) {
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
	accID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-dedup-noref", "Compte courant", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID: %v", err)
	}

	row := TransactionRow{
		AccountID: accID, BookingDate: datePtr(2026, 8, 1),
		Amount: "-10.00", Currency: "EUR", Description: "SANS REFERENCE",
		DedupHash: "hash-sans-reference",
	}
	if _, err := s.InsertBooked(ctx, row); err != nil {
		t.Fatalf("InsertBooked (1er): %v", err)
	}
	inserted2, err := s.InsertBooked(ctx, row) // même dedup_hash, toujours pas de référence
	if err != nil {
		t.Fatalf("InsertBooked (2e, même dedup_hash): %v", err)
	}
	if inserted2 {
		t.Error("2e insertion (même dedup_hash, sans référence) : inserted = true, want false")
	}
	n, err := s.CountTransactions(ctx)
	if err != nil {
		t.Fatalf("CountTransactions: %v", err)
	}
	if n != 1 {
		t.Errorf("CountTransactions = %d, want 1", n)
	}
}
