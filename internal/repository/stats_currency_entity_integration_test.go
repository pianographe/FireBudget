//go:build integration

// TransactionStats
// borne désormais son agrégat MONÉTAIRE (ByCategory) à t.currency = 'EUR'
// (cause 1) et accepte un filtre entity (cause 3). Même harnais que
// categorization_integration_test.go (newIntegrationStore, seedAccountOnly).
package repository

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// seedTxnCurrency insère une transaction booked dans la devise donnée — comme
// seedTxn (categorization_integration_test.go) mais sans le figer sur EUR,
// nécessaire pour reproduire le cas des devises (transactions VND additionnées
// comme si leur montant brut était en euros).
func seedTxnCurrency(t *testing.T, s *Store, ctx context.Context, accountID uuid.UUID, amount, currency string) uuid.UUID {
	t.Helper()
	txnID := uuid.New()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO transactions (id, account_id, status, booking_date, amount, currency, dedup_hash)
		VALUES ($1, $2, 'booked', NOW(), $3, $4, $5)
	`, txnID, accountID, amount, currency, "hash-"+txnID.String())
	if err != nil {
		t.Fatalf("insertion transaction devise %s: %v", currency, err)
	}
	return txnID
}

// TestIntegration_TransactionStats_ExcludesNonEURFromByCategory reproduit le
// bug prod : une transaction VND ne doit JAMAIS être additionnée à
// ByCategory[...].AmountSum comme si son montant brut (des dizaines de
// milliers d'unités) était en euros — elle doit être EXCLUE et comptée dans
// ExcludedCount, jamais silencieusement absente des deux.
func TestIntegration_TransactionStats_ExcludesNonEURFromByCategory(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	cat, err := s.CreateCategory(ctx, nil, "test-stats-currency-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")

	eurTxn := seedTxnCurrency(t, s, ctx, accID, "-10.00", "EUR")
	// Exemple fictif : un virement VND dont le
	// montant BRUT (5 000 000) ferait exploser le total s'il était additionné
	// tel quel comme s'il s'agissait d'euros.
	vndTxn := seedTxnCurrency(t, s, ctx, accID, "-5000000.00", "VND")
	for _, id := range []uuid.UUID{eurTxn, vndTxn} {
		if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id=$2 WHERE id=$1`, id, cat.ID); err != nil {
			t.Fatalf("rattachement catégorie: %v", err)
		}
	}

	stats, err := s.TransactionStats(ctx, nil, nil, "")
	if err != nil {
		t.Fatalf("TransactionStats: %v", err)
	}

	var found *CategoryStat
	for i := range stats.ByCategory {
		if stats.ByCategory[i].CategoryID == cat.ID {
			found = &stats.ByCategory[i]
		}
	}
	if found == nil {
		t.Fatal("catégorie de test absente de ByCategory")
	}
	if found.AmountSum != "-10.00" {
		t.Errorf("AmountSum = %s, want -10.00 (le VND doit être EXCLU, pas additionné brut)", found.AmountSum)
	}
	if found.Count != 1 {
		t.Errorf("Count = %d, want 1 (seule la transaction EUR compte dans l'agrégat par catégorie)", found.Count)
	}
	if stats.ExcludedCount < 1 {
		t.Errorf("ExcludedCount = %d, want >= 1 (la transaction VND doit être signalée exclue)", stats.ExcludedCount)
	}
	// Total/Categorized restent, eux, currency-agnostiques (comptages
	// d'enregistrements, pas une somme monétaire) — les DEUX transactions
	// doivent y être comptées.
	if stats.Total < 2 || stats.Categorized < 2 {
		t.Errorf("stats = %+v, want Total/Categorized >= 2 (comptages currency-agnostiques)", stats)
	}
}

// TestIntegration_TransactionStats_EntityFilter (cause 3) : même mécanique
// qu'entity sur ListTransactions — une transaction SASU n'apparaît pas dans
// l'agrégat filtré ?entity=perso, et réciproquement.
func TestIntegration_TransactionStats_EntityFilter(t *testing.T) {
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
	cat, err := s.CreateCategory(ctx, nil, "test-stats-entity-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	accPerso := seedAccountOnly(t, s, ctx, persoID, "")
	accSASU := seedAccountOnly(t, s, ctx, sasuID, "")

	persoTxn := seedTxnCurrency(t, s, ctx, accPerso, "-30.00", "EUR")
	sasuTxn := seedTxnCurrency(t, s, ctx, accSASU, "-3500.00", "EUR")
	for _, id := range []uuid.UUID{persoTxn, sasuTxn} {
		if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id=$2 WHERE id=$1`, id, cat.ID); err != nil {
			t.Fatalf("rattachement catégorie: %v", err)
		}
	}

	persoStats, err := s.TransactionStats(ctx, nil, nil, "perso")
	if err != nil {
		t.Fatalf("TransactionStats(perso): %v", err)
	}
	found := false
	for _, cs := range persoStats.ByCategory {
		if cs.CategoryID == cat.ID {
			found = true
			if cs.AmountSum != "-30.00" {
				t.Errorf("perso AmountSum = %s, want -30.00 (la ligne SASU ne doit pas fuiter)", cs.AmountSum)
			}
		}
	}
	if !found {
		t.Fatal("catégorie absente des stats perso")
	}

	sasuStats, err := s.TransactionStats(ctx, nil, nil, "sasu")
	if err != nil {
		t.Fatalf("TransactionStats(sasu): %v", err)
	}
	for _, cs := range sasuStats.ByCategory {
		if cs.CategoryID == cat.ID && cs.AmountSum != "-3500.00" {
			t.Errorf("sasu AmountSum = %s, want -3500.00 (la ligne perso ne doit pas fuiter)", cs.AmountSum)
		}
	}
}

// TestIntegration_SumAmountByCategorySlug_NonEURExcluded (défensif, cause 1) :
// alignement de pro.go sur la même règle EUR — Swan n'opère qu'en EUR en
// pratique, ce test prouve juste que le filtre est bien posé et actif, pas
// une régression constatée en prod.
func TestIntegration_SumAmountByCategorySlug_NonEURExcluded(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	sasuID, err := s.GetEntityBySlug(ctx, "sasu")
	if err != nil {
		t.Fatalf("GetEntityBySlug(sasu): %v", err)
	}
	cat, err := s.GetCategoryBySlug(ctx, "remuneration")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(remuneration): %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, sasuID, "")

	now := time.Now()
	eurTxn := seedTxnCurrency(t, s, ctx, accID, "-3500.00", "EUR")
	usdTxn := seedTxnCurrency(t, s, ctx, accID, "-100000.00", "USD")
	for _, id := range []uuid.UUID{eurTxn, usdTxn} {
		if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id=$2 WHERE id=$1`, id, cat.ID); err != nil {
			t.Fatalf("rattachement catégorie: %v", err)
		}
	}

	sum, err := s.SumAmountByCategorySlug(ctx, sasuID, "remuneration", now.AddDate(0, 0, -1), now.AddDate(0, 0, 1))
	if err != nil {
		t.Fatalf("SumAmountByCategorySlug: %v", err)
	}
	if sum != "-3500.00" {
		t.Errorf("sum = %s, want -3500.00 (l'USD doit être exclu, pas additionné brut)", sum)
	}
}
