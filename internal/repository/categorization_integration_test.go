//go:build integration

// Tests d'intégration V2 (catégories, règles, détecteur de virements internes,
// replay) contre PostgreSQL réel — même harnais que
// repository_integration_test.go (newIntegrationStore), voir son en-tête pour
// la commande de lancement.
package repository

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/internal/models"
	"github.com/pianographe/firebudget/internal/services/rules"
)

// seedAccountOnly insère un compte SANS connexion (accounts.connection_id
// nullable, cf. migration 001) — évite de fabriquer une eb_connections
// factice pour chaque test de ce fichier.
func seedAccountOnly(t *testing.T, s *Store, ctx context.Context, entityID uuid.UUID, iban string) uuid.UUID {
	t.Helper()
	var accountID uuid.UUID
	err := s.pool.QueryRow(ctx, `
		INSERT INTO accounts (entity_id, name, iban, currency, kind)
		VALUES ($1, $2, $3, 'EUR', 'checking') RETURNING id
	`, entityID, "compte test "+uuid.NewString(), nullIfEmpty(iban)).Scan(&accountID)
	if err != nil {
		t.Fatalf("insertion compte: %v", err)
	}
	return accountID
}

func seedTxn(t *testing.T, s *Store, ctx context.Context, accountID uuid.UUID, amount string, bookingDate time.Time, counterparty, description string) uuid.UUID {
	t.Helper()
	txnID := uuid.New()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO transactions (id, account_id, status, booking_date, amount, currency, counterparty, description, dedup_hash)
		VALUES ($1, $2, 'booked', $3, $4, 'EUR', $5, $6, $7)
	`, txnID, accountID, bookingDate, amount, nullIfEmpty(counterparty), nullIfEmpty(description), "hash-"+txnID.String())
	if err != nil {
		t.Fatalf("insertion transaction: %v", err)
	}
	return txnID
}

func TestIntegration_Migration004_TransferPeerIDColumn(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	accA := seedAccountOnly(t, s, ctx, entityID, "")
	accB := seedAccountOnly(t, s, ctx, entityID, "")
	txA := seedTxn(t, s, ctx, accA, "-100.00", time.Now(), "", "")
	txB := seedTxn(t, s, ctx, accB, "100.00", time.Now(), "", "")

	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET transfer_peer_id = $2 WHERE id = $1`, txA, txB); err != nil {
		t.Fatalf("UPDATE transfer_peer_id: %v (colonne migration 004 absente ?)", err)
	}

	got, err := s.GetTransaction(ctx, txA)
	if err != nil {
		t.Fatalf("GetTransaction: %v", err)
	}
	if got.TransferPeerID == nil || *got.TransferPeerID != txB {
		t.Errorf("TransferPeerID = %v, want %v", got.TransferPeerID, txB)
	}
}

func TestIntegration_CategoryCRUD_DeleteRefusedIfTransactionsAttached(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	cat, err := s.CreateCategory(ctx, nil, "test-cat-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")
	txnID := seedTxn(t, s, ctx, accID, "-10.00", time.Now(), "", "")
	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id = $2 WHERE id = $1`, txnID, cat.ID); err != nil {
		t.Fatalf("rattachement transaction: %v", err)
	}

	if err := s.DeleteCategory(ctx, cat.ID); !errors.Is(err, ErrCategoryInUse) {
		t.Errorf("DeleteCategory: err = %v, want ErrCategoryInUse", err)
	}

	// Une fois la transaction détachée, la suppression doit réussir.
	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id = NULL WHERE id = $1`, txnID); err != nil {
		t.Fatalf("détachement: %v", err)
	}
	if err := s.DeleteCategory(ctx, cat.ID); err != nil {
		t.Errorf("DeleteCategory (après détachement): %v", err)
	}
}

func TestIntegration_CategoryCRUD_DeleteRefusedIfRuleAttached(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	cat, err := s.CreateCategory(ctx, nil, "test-cat-rule-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	if _, err := s.CreateCategoryRule(ctx, modelsRuleFor(cat.ID)); err != nil {
		t.Fatalf("CreateCategoryRule: %v", err)
	}

	if err := s.DeleteCategory(ctx, cat.ID); !errors.Is(err, ErrCategoryInUse) {
		t.Errorf("DeleteCategory: err = %v, want ErrCategoryInUse (règle attachée)", err)
	}
}

func TestIntegration_CategoryRuleCRUD_HitCountBatchAndReset(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	cat, err := s.CreateCategory(ctx, nil, "test-hitcount-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	rule, err := s.CreateCategoryRule(ctx, modelsRuleFor(cat.ID))
	if err != nil {
		t.Fatalf("CreateCategoryRule: %v", err)
	}
	other, err := s.CreateCategoryRule(ctx, modelsRuleFor(cat.ID))
	if err != nil {
		t.Fatalf("CreateCategoryRule (other): %v", err)
	}

	if err := s.IncrementRuleHitCounts(ctx, map[uuid.UUID]int64{rule.ID: 3, other.ID: 5}); err != nil {
		t.Fatalf("IncrementRuleHitCounts: %v", err)
	}
	got, err := s.GetCategoryRule(ctx, rule.ID)
	if err != nil {
		t.Fatalf("GetCategoryRule: %v", err)
	}
	if got.HitCount != 3 {
		t.Errorf("hit_count = %d, want 3", got.HitCount)
	}
	gotOther, err := s.GetCategoryRule(ctx, other.ID)
	if err != nil {
		t.Fatalf("GetCategoryRule (other): %v", err)
	}
	if gotOther.HitCount != 5 {
		t.Errorf("hit_count (other) = %d, want 5", gotOther.HitCount)
	}

	// Incrément supplémentaire EN LOT : prouve que la même règle peut être
	// incrémentée sur plusieurs passages sans écraser la valeur précédente.
	if err := s.IncrementRuleHitCounts(ctx, map[uuid.UUID]int64{rule.ID: 2}); err != nil {
		t.Fatalf("IncrementRuleHitCounts (2e passage): %v", err)
	}
	got2, _ := s.GetCategoryRule(ctx, rule.ID)
	if got2.HitCount != 5 {
		t.Errorf("hit_count après 2e incrément = %d, want 5 (3+2)", got2.HitCount)
	}

	// ReplaySetRuleHitCounts (F6) : pose la valeur EXACTE en une transaction
	// atomique — ici rule reçoit 1, other n'apparaît pas dans counts (repasse
	// à 0, comme le ferait un replay où other n'a matché aucune transaction).
	if err := s.ReplaySetRuleHitCounts(ctx, map[uuid.UUID]int64{rule.ID: 1}); err != nil {
		t.Fatalf("ReplaySetRuleHitCounts: %v", err)
	}
	got3, _ := s.GetCategoryRule(ctx, rule.ID)
	if got3.HitCount != 1 {
		t.Errorf("hit_count après ReplaySetRuleHitCounts = %d, want 1", got3.HitCount)
	}
	gotOther2, _ := s.GetCategoryRule(ctx, other.ID)
	if gotOther2.HitCount != 0 {
		t.Errorf("hit_count (other, absente de counts) après ReplaySetRuleHitCounts = %d, want 0", gotOther2.HitCount)
	}

	// Appel avec une map vide : remet TOUTES les règles à 0 (cas "replay qui
	// n'a matché aucune transaction pour aucune règle").
	if err := s.ReplaySetRuleHitCounts(ctx, nil); err != nil {
		t.Fatalf("ReplaySetRuleHitCounts (vide): %v", err)
	}
	got4, _ := s.GetCategoryRule(ctx, rule.ID)
	if got4.HitCount != 0 {
		t.Errorf("hit_count après ReplaySetRuleHitCounts(nil) = %d, want 0", got4.HitCount)
	}
}

// TestIntegration_ListReplayCandidates_NeverIncludesManual est le test
// central du replay (spec V2 : "jamais toucher les 'manual'").
func TestIntegration_ListReplayCandidates_NeverIncludesManual(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	cat, err := s.CreateCategory(ctx, nil, "test-replay-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")

	manualTxn := seedTxn(t, s, ctx, accID, "-1.00", time.Now(), "MANUEL", "")
	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id=$2, categorized_by='manual', needs_review=false WHERE id=$1`, manualTxn, cat.ID); err != nil {
		t.Fatalf("marquage manuel: %v", err)
	}

	ruleTxn := seedTxn(t, s, ctx, accID, "-2.00", time.Now(), "RULE", "")
	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id=$2, categorized_by='rule', needs_review=false WHERE id=$1`, ruleTxn, cat.ID); err != nil {
		t.Fatalf("marquage rule: %v", err)
	}

	uncategorizedTxn := seedTxn(t, s, ctx, accID, "-3.00", time.Now(), "NEW", "")

	candidates, err := s.ListReplayCandidates(ctx)
	if err != nil {
		t.Fatalf("ListReplayCandidates: %v", err)
	}
	ids := map[uuid.UUID]bool{}
	for _, c := range candidates {
		ids[c.ID] = true
	}
	if ids[manualTxn] {
		t.Error("la transaction 'manual' NE DOIT JAMAIS apparaître dans les candidats de replay")
	}
	if !ids[ruleTxn] {
		t.Error("la transaction 'rule' doit apparaître dans les candidats de replay")
	}
	if !ids[uncategorizedTxn] {
		t.Error("la transaction non catégorisée doit apparaître dans les candidats de replay")
	}

	// La méthode a aussi dû remettre à zéro la catégorisation de ruleTxn et
	// uncategorizedTxn (jamais manualTxn) — vérifié directement en base.
	manual, err := s.GetTransaction(ctx, manualTxn)
	if err != nil {
		t.Fatalf("GetTransaction (manual): %v", err)
	}
	if manual.CategorizedBy != "manual" || manual.CategoryID == nil {
		t.Errorf("transaction manuelle modifiée par ListReplayCandidates : %+v", manual)
	}
	reset, err := s.GetTransaction(ctx, ruleTxn)
	if err != nil {
		t.Fatalf("GetTransaction (rule): %v", err)
	}
	if reset.CategoryID != nil || reset.CategorizedBy != "" || !reset.NeedsReview {
		t.Errorf("transaction 'rule' pas remise à zéro : %+v", reset)
	}
}

func TestIntegration_ApplyCategorizations_And_ApplyTransferPairs(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	virCat, err := s.GetCategoryBySlug(ctx, "virement-interne")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(virement-interne) — seed 002 absent ?: %v", err)
	}
	cat, err := s.CreateCategory(ctx, nil, "test-apply-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	rule, err := s.CreateCategoryRule(ctx, modelsRuleFor(cat.ID))
	if err != nil {
		t.Fatalf("CreateCategoryRule: %v", err)
	}

	accA := seedAccountOnly(t, s, ctx, entityID, "")
	accB := seedAccountOnly(t, s, ctx, entityID, "")
	matchedTxn := seedTxn(t, s, ctx, accA, "-10.00", time.Now(), "", "")
	legA := seedTxn(t, s, ctx, accA, "-500.00", time.Now(), "", "")
	legB := seedTxn(t, s, ctx, accB, "500.00", time.Now(), "", "")

	ruleID := rule.ID
	if err := s.ApplyCategorizations(ctx, []rules.CategorizationUpdate{
		{TransactionID: matchedTxn, CategoryID: &cat.ID, CategorizedBy: "rule", RuleID: &ruleID, NeedsReview: false},
	}); err != nil {
		t.Fatalf("ApplyCategorizations: %v", err)
	}
	got, err := s.GetTransaction(ctx, matchedTxn)
	if err != nil {
		t.Fatalf("GetTransaction: %v", err)
	}
	if got.CategoryID == nil || *got.CategoryID != cat.ID || got.CategorizedBy != "rule" || got.RuleID == nil || *got.RuleID != ruleID {
		t.Errorf("transaction après ApplyCategorizations = %+v", got)
	}

	// NeedsReview=true propagé (G3) — cette paire simule une heuristique
	// amount_date.
	if err := s.ApplyTransferPairs(ctx, []rules.TransferPairUpdate{{LegA: legA, LegB: legB, NeedsReview: true}}, virCat.ID); err != nil {
		t.Fatalf("ApplyTransferPairs: %v", err)
	}
	gotA, err := s.GetTransaction(ctx, legA)
	if err != nil {
		t.Fatalf("GetTransaction (legA): %v", err)
	}
	gotB, err := s.GetTransaction(ctx, legB)
	if err != nil {
		t.Fatalf("GetTransaction (legB): %v", err)
	}
	if gotA.CategoryID == nil || *gotA.CategoryID != virCat.ID || gotA.TransferPeerID == nil || *gotA.TransferPeerID != legB {
		t.Errorf("legA après ApplyTransferPairs = %+v", gotA)
	}
	if gotB.TransferPeerID == nil || *gotB.TransferPeerID != legA {
		t.Errorf("legB.TransferPeerID = %v, want %v", gotB.TransferPeerID, legA)
	}
	if gotA.RuleID != nil || gotB.RuleID != nil {
		t.Error("un virement interne n'a jamais de rule_id")
	}
	if !gotA.NeedsReview || !gotB.NeedsReview {
		t.Errorf("NeedsReview non propagé : legA=%v legB=%v, want true/true", gotA.NeedsReview, gotB.NeedsReview)
	}
}

// TestIntegration_ApplyCategorizations_NeverOverwritesManual (M1, revue
// adversariale) : le garde `IS DISTINCT FROM 'manual'` protège une ligne
// catégorisée manuellement même si elle figure dans le lot d'updates soumis
// (simule la course lecture->écriture décrite par la revue).
func TestIntegration_ApplyCategorizations_NeverOverwritesManual(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	manualCat, err := s.CreateCategory(ctx, nil, "test-m1-manual-"+uuid.NewString(), "Manuel", "expense")
	if err != nil {
		t.Fatalf("CreateCategory (manuel): %v", err)
	}
	ruleCat, err := s.CreateCategory(ctx, nil, "test-m1-rule-"+uuid.NewString(), "Règle", "expense")
	if err != nil {
		t.Fatalf("CreateCategory (règle): %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")
	txnID := seedTxn(t, s, ctx, accID, "-10.00", time.Now(), "", "")

	// La transaction devient 'manual' APRÈS avoir été lue par un hypothétique
	// ListUncategorizedCandidates (simulé ici : on l'appelle manuel directement).
	if _, err := s.UpdateTransactionManualCategory(ctx, txnID, &manualCat.ID); err != nil {
		t.Fatalf("UpdateTransactionManualCategory: %v", err)
	}

	// Le pipeline automatique tente quand même de l'écraser (lot construit
	// AVANT la catégorisation manuelle, dans un scénario réel) — doit être un
	// no-op sur cette ligne.
	if err := s.ApplyCategorizations(ctx, []rules.CategorizationUpdate{
		{TransactionID: txnID, CategoryID: &ruleCat.ID, CategorizedBy: "rule", NeedsReview: false},
	}); err != nil {
		t.Fatalf("ApplyCategorizations: %v", err)
	}

	got, err := s.GetTransaction(ctx, txnID)
	if err != nil {
		t.Fatalf("GetTransaction: %v", err)
	}
	if got.CategorizedBy != "manual" || got.CategoryID == nil || *got.CategoryID != manualCat.ID {
		t.Errorf("M1 : catégorisation manuelle écrasée par ApplyCategorizations, got %+v", got)
	}
}

// TestIntegration_ApplyTransferPairs_NeverOverwritesManual (M1) : même garde
// côté ApplyTransferPairs.
func TestIntegration_ApplyTransferPairs_NeverOverwritesManual(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	virCat, err := s.GetCategoryBySlug(ctx, "virement-interne")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(virement-interne): %v", err)
	}
	manualCat, err := s.CreateCategory(ctx, nil, "test-m1-transfer-"+uuid.NewString(), "Manuel", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	accA := seedAccountOnly(t, s, ctx, entityID, "")
	accB := seedAccountOnly(t, s, ctx, entityID, "")
	legA := seedTxn(t, s, ctx, accA, "-42.00", time.Now(), "", "VIR X")
	legB := seedTxn(t, s, ctx, accB, "42.00", time.Now(), "", "VIR Y")

	if _, err := s.UpdateTransactionManualCategory(ctx, legA, &manualCat.ID); err != nil {
		t.Fatalf("UpdateTransactionManualCategory: %v", err)
	}

	if err := s.ApplyTransferPairs(ctx, []rules.TransferPairUpdate{{LegA: legA, LegB: legB, NeedsReview: true}}, virCat.ID); err != nil {
		t.Fatalf("ApplyTransferPairs: %v", err)
	}

	gotA, err := s.GetTransaction(ctx, legA)
	if err != nil {
		t.Fatalf("GetTransaction (legA): %v", err)
	}
	if gotA.CategorizedBy != "manual" || gotA.CategoryID == nil || *gotA.CategoryID != manualCat.ID || gotA.TransferPeerID != nil {
		t.Errorf("M1 : legA (manuel) écrasé par ApplyTransferPairs, got %+v", gotA)
	}
	// legB, lui, n'était pas manuel : la ligne est bien mise à jour côté
	// legB (comportement du garde : PAR LIGNE, pas par paire entière).
	gotB, err := s.GetTransaction(ctx, legB)
	if err != nil {
		t.Fatalf("GetTransaction (legB): %v", err)
	}
	if gotB.CategoryID == nil || *gotB.CategoryID != virCat.ID {
		t.Errorf("legB (non manuel) aurait dû être catégorisé, got %+v", gotB)
	}
}

// TestIntegration_TransferPeerID_OnDeleteSetNull (G1, migration 005) : la
// suppression d'une transaction référencée par transfer_peer_id NE DOIT PAS
// échouer — l'autre jambe repasse simplement à NULL. Preuve directe du
// correctif de contrainte FK (avant la migration 005, cette suppression
// levait une violation de contrainte, cf. commentaire de la migration).
func TestIntegration_TransferPeerID_OnDeleteSetNull(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	accA := seedAccountOnly(t, s, ctx, entityID, "")
	accB := seedAccountOnly(t, s, ctx, entityID, "")
	txA := seedTxn(t, s, ctx, accA, "-10.00", time.Now(), "", "")
	txB := seedTxn(t, s, ctx, accB, "10.00", time.Now(), "", "")

	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET transfer_peer_id = $2 WHERE id = $1`, txA, txB); err != nil {
		t.Fatalf("UPDATE transfer_peer_id: %v", err)
	}

	// Supprime la jambe RÉFÉRENCÉE (txB) — scénario réel : ReplacePendingTransactions
	// purgeant un pending appariée par erreur avant le correctif G1.
	if _, err := s.pool.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, txB); err != nil {
		t.Fatalf("DELETE txB: %v (ON DELETE SET NULL absent ? migration 005 non appliquée ?)", err)
	}

	gotA, err := s.GetTransaction(ctx, txA)
	if err != nil {
		t.Fatalf("GetTransaction (txA): %v", err)
	}
	if gotA.TransferPeerID != nil {
		t.Errorf("txA.TransferPeerID = %v après suppression de sa jambe, want nil", gotA.TransferPeerID)
	}
}

// TestIntegration_ListReplayCandidates_NullsInverseLink (M3, revue
// adversariale) : A+B appariées automatiquement, B recatégorisée
// manuellement ENTRE-TEMPS (categorized_by devient 'manual', B sort du lot
// replay) ; le replay reset A (categorized_by='rule') — B.transfer_peer_id
// doit repasser à NULL même si B elle-même n'est pas dans le lot resetée.
func TestIntegration_ListReplayCandidates_NullsInverseLink(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	virCat, err := s.GetCategoryBySlug(ctx, "virement-interne")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(virement-interne): %v", err)
	}
	manualCat, err := s.CreateCategory(ctx, nil, "test-m3-"+uuid.NewString(), "Manuel", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	accA := seedAccountOnly(t, s, ctx, entityID, "")
	accB := seedAccountOnly(t, s, ctx, entityID, "")
	txA := seedTxn(t, s, ctx, accA, "-55.00", time.Now(), "", "")
	txB := seedTxn(t, s, ctx, accB, "55.00", time.Now(), "", "")

	// Simule l'état "appariées par le détecteur" pour les deux.
	if err := s.ApplyTransferPairs(ctx, []rules.TransferPairUpdate{{LegA: txA, LegB: txB}}, virCat.ID); err != nil {
		t.Fatalf("ApplyTransferPairs: %v", err)
	}
	// B recatégorisée manuellement APRÈS l'appariement — sort du lot replay,
	// mais garde encore son transfer_peer_id pointant vers A à ce stade.
	if _, err := s.UpdateTransactionManualCategory(ctx, txB, &manualCat.ID); err != nil {
		t.Fatalf("UpdateTransactionManualCategory: %v", err)
	}
	preCheck, err := s.GetTransaction(ctx, txB)
	if err != nil {
		t.Fatalf("GetTransaction (txB, avant replay): %v", err)
	}
	if preCheck.TransferPeerID == nil {
		t.Fatal("préconditions du test invalides : txB.TransferPeerID devrait encore pointer vers txA avant le replay")
	}

	if _, err := s.ListReplayCandidates(ctx); err != nil {
		t.Fatalf("ListReplayCandidates: %v", err)
	}

	gotB, err := s.GetTransaction(ctx, txB)
	if err != nil {
		t.Fatalf("GetTransaction (txB, après replay): %v", err)
	}
	if gotB.TransferPeerID != nil {
		t.Errorf("M3 : txB.TransferPeerID = %v après le reset de txA par le replay, want nil (lien inverse nettoyé)", gotB.TransferPeerID)
	}
	if gotB.CategorizedBy != "manual" {
		t.Errorf("txB.CategorizedBy = %q après replay, want manual (jamais retouché à part le lien)", gotB.CategorizedBy)
	}
}

// TestIntegration_UnpairTransaction (M3) : dissociation d'une paire de
// virement interne détectée à tort — les deux jambes perdent leur lien, la
// jambe demandée redevient non catégorisée.
func TestIntegration_UnpairTransaction(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	virCat, err := s.GetCategoryBySlug(ctx, "virement-interne")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(virement-interne): %v", err)
	}
	accA := seedAccountOnly(t, s, ctx, entityID, "")
	accB := seedAccountOnly(t, s, ctx, entityID, "")
	txA := seedTxn(t, s, ctx, accA, "-70.00", time.Now(), "", "")
	txB := seedTxn(t, s, ctx, accB, "70.00", time.Now(), "", "")

	if err := s.ApplyTransferPairs(ctx, []rules.TransferPairUpdate{{LegA: txA, LegB: txB}}, virCat.ID); err != nil {
		t.Fatalf("ApplyTransferPairs: %v", err)
	}

	got, err := s.UnpairTransaction(ctx, txA)
	if err != nil {
		t.Fatalf("UnpairTransaction: %v", err)
	}
	if got.TransferPeerID != nil || got.CategoryID != nil || got.CategorizedBy != "" || !got.NeedsReview {
		t.Errorf("txA après dissociation = %+v", got)
	}

	gotB, err := s.GetTransaction(ctx, txB)
	if err != nil {
		t.Fatalf("GetTransaction (txB): %v", err)
	}
	if gotB.TransferPeerID != nil {
		t.Errorf("txB.TransferPeerID = %v après dissociation de txA, want nil", gotB.TransferPeerID)
	}
	// txB garde sa catégorie "virement interne" (orpheline) — spec M3 : elle
	// redevient recatégorisable normalement, pas remise à needs_review d'office.
	if gotB.CategoryID == nil || *gotB.CategoryID != virCat.ID {
		t.Errorf("txB.CategoryID = %v, want %v (conservée, juste orpheline)", gotB.CategoryID, virCat.ID)
	}
}

func TestIntegration_UnpairTransaction_UnknownID(t *testing.T) {
	s := newIntegrationStore(t)
	if _, err := s.UnpairTransaction(context.Background(), uuid.New()); !errors.Is(err, ErrTransactionNotFound) {
		t.Errorf("err = %v, want ErrTransactionNotFound", err)
	}
}

func TestIntegration_UpdateTransactionManualCategory(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	cat, err := s.CreateCategory(ctx, nil, "test-manual-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")
	txnID := seedTxn(t, s, ctx, accID, "-10.00", time.Now(), "", "")

	got, err := s.UpdateTransactionManualCategory(ctx, txnID, &cat.ID)
	if err != nil {
		t.Fatalf("UpdateTransactionManualCategory: %v", err)
	}
	if got.CategorizedBy != "manual" || got.NeedsReview {
		t.Errorf("après catégorisation manuelle: categorized_by=%q needs_review=%v", got.CategorizedBy, got.NeedsReview)
	}

	got2, err := s.UpdateTransactionManualCategory(ctx, txnID, nil)
	if err != nil {
		t.Fatalf("UpdateTransactionManualCategory (null): %v", err)
	}
	if got2.CategoryID != nil || got2.CategorizedBy != "" || !got2.NeedsReview {
		t.Errorf("après décatégorisation: %+v", got2)
	}
}

func TestIntegration_TransactionStats(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	cat, err := s.CreateCategory(ctx, nil, "test-stats-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")

	catTxn := seedTxn(t, s, ctx, accID, "-10.00", time.Now(), "", "")
	if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id=$2 WHERE id=$1`, catTxn, cat.ID); err != nil {
		t.Fatalf("rattachement: %v", err)
	}
	seedTxn(t, s, ctx, accID, "-20.00", time.Now(), "", "") // non catégorisée

	stats, err := s.TransactionStats(ctx, nil, nil, "")
	if err != nil {
		t.Fatalf("TransactionStats: %v", err)
	}
	if stats.Total < 2 || stats.Categorized < 1 {
		t.Errorf("stats = %+v, want au moins 2 total / 1 catégorisée", stats)
	}
	found := false
	for _, cs := range stats.ByCategory {
		if cs.CategoryID == cat.ID {
			found = true
			if cs.Count != 1 {
				t.Errorf("count catégorie test = %d, want 1", cs.Count)
			}
		}
	}
	if !found {
		t.Error("catégorie de test absente de by_category")
	}
}

// TestIntegration_Processor_Replay_EndToEnd exerce le pipeline complet
// (rules.Processor réel, *Store réel) contre PostgreSQL : détecteur de
// virements internes PUIS moteur de règles, jamais 'manual', hit_count exact
// après coup — la preuve que *repository.Store satisfait bien rules.Repository
// avec la SÉMANTIQUE attendue (pas seulement la signature, déjà vérifiée à
// la compilation par cmd/server/main.go).
func TestIntegration_Processor_Replay_EndToEnd(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	cat, err := s.CreateCategory(ctx, nil, "test-e2e-"+uuid.NewString(), "Test E2E", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	ruleID := uuid.New()
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO category_rules (id, priority, category_id, counterparty_pattern, is_active)
		VALUES ($1, 1, $2, 'EDF', true)
	`, ruleID, cat.ID); err != nil {
		t.Fatalf("insertion règle: %v", err)
	}

	accA := seedAccountOnly(t, s, ctx, entityID, "")
	accB := seedAccountOnly(t, s, ctx, entityID, "")

	// Jambe de virement interne (doit être appariée par le détecteur, JAMAIS
	// par la règle EDF même si le texte matchait par accident) — libellé "VIR"
	// requis (G3, revue adversariale) puisqu'aucun IBAN n'est renseigné ici.
	legA := seedTxn(t, s, ctx, accA, "-777.00", time.Now(), "", "VIR EPARGNE")
	legB := seedTxn(t, s, ctx, accB, "777.00", time.Now(), "", "VIR RECU")

	// Transaction qui matche la règle EDF.
	edfTxn := seedTxn(t, s, ctx, accA, "-89.50", time.Now(), "EDF SA", "")

	// Transaction déjà catégorisée MANUELLEMENT — ne doit JAMAIS être touchée
	// par le replay, même si son texte matcherait aussi la règle EDF.
	manualCat, err := s.CreateCategory(ctx, nil, "manual-cat-"+uuid.NewString(), "Manuel", "expense")
	if err != nil {
		t.Fatalf("CreateCategory (manuel): %v", err)
	}
	manualTxn := seedTxn(t, s, ctx, accA, "-1.00", time.Now(), "EDF SA MAIS CHOIX MANUEL", "")
	if _, err := s.pool.Exec(ctx, `
		UPDATE transactions SET category_id = $2, categorized_by = 'manual', needs_review = false WHERE id = $1
	`, manualTxn, manualCat.ID); err != nil {
		t.Fatalf("marquage manuel: %v", err)
	}

	p := &rules.Processor{Repo: s, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := p.RunReplay(ctx); err != nil {
		t.Fatalf("RunReplay: %v", err)
	}

	virCat, err := s.GetCategoryBySlug(ctx, "virement-interne")
	if err != nil {
		t.Fatalf("GetCategoryBySlug: %v", err)
	}

	gotA, err := s.GetTransaction(ctx, legA)
	if err != nil {
		t.Fatalf("GetTransaction (legA): %v", err)
	}
	if gotA.CategoryID == nil || *gotA.CategoryID != virCat.ID || gotA.TransferPeerID == nil || *gotA.TransferPeerID != legB {
		t.Errorf("legA après replay = %+v, want virement interne apparié à legB", gotA)
	}
	// G3 : appariée via l'heuristique amount_date (pas d'IBAN dans ce test) ->
	// needs_review doit être true.
	if !gotA.NeedsReview {
		t.Error("legA.NeedsReview = false, want true (heuristique amount_date)")
	}

	gotEDF, err := s.GetTransaction(ctx, edfTxn)
	if err != nil {
		t.Fatalf("GetTransaction (edfTxn): %v", err)
	}
	if gotEDF.CategoryID == nil || *gotEDF.CategoryID != cat.ID || gotEDF.RuleID == nil || *gotEDF.RuleID != ruleID {
		t.Errorf("edfTxn après replay = %+v, want catégorisée par la règle EDF", gotEDF)
	}

	gotManual, err := s.GetTransaction(ctx, manualTxn)
	if err != nil {
		t.Fatalf("GetTransaction (manualTxn): %v", err)
	}
	if gotManual.CategorizedBy != "manual" {
		t.Errorf("manualTxn.CategorizedBy = %q après replay, want manual (JAMAIS retouché)", gotManual.CategorizedBy)
	}

	gotRule, err := s.GetCategoryRule(ctx, ruleID)
	if err != nil {
		t.Fatalf("GetCategoryRule: %v", err)
	}
	if gotRule.HitCount != 1 {
		t.Errorf("hit_count règle EDF = %d, want 1 (exact — une seule transaction matchée dans ce lot)", gotRule.HitCount)
	}
}

// modelsRuleFor construit une category_rules minimale valide pour les tests
// de ce fichier.
func modelsRuleFor(categoryID uuid.UUID) models.CategoryRule {
	return models.CategoryRule{Priority: 1, CategoryID: categoryID, IsActive: true}
}
