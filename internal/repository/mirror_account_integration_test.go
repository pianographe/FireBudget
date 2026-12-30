//go:build integration

// mirror_account_integration_test.go teste le correctif du 2026-08-07
// (bug prod "compte-miroir Bourso" — 1 708 paires miroirs, tout l'historique
// carte compté double) : la migration 012 (marquage manuel + purge) et son
// effet sur les agrégats (TransactionStats exclut les comptes inactifs).
//
// La migration 012 s'applique déjà, en tant que no-op, au moment où
// newIntegrationStore(t) tourne (aucune donnée Bourso n'existe encore dans
// une base de test fraîche). Pour tester son EFFET, ce fichier seed un état
// "avant migration" réaliste (connexion Bourso, compte courant + compte
// technique "Carte Visa Ultim" tous deux is_active=true à l'origine) PUIS
// rejoue le contenu SQL du fichier de migration directement — exactement le
// même code que celui qui tournera en prod, la seule différence étant le
// moment où il s'exécute par rapport au seed (idempotent par construction,
// cf. commentaires de la migration).
package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

// seedTxnCurrencyDated insère une transaction booked à une date de
// comptabilisation EXPLICITE (contrairement à seedTxnCurrency, qui pose
// toujours NOW()) — nécessaire pour fabriquer des paires miroirs à des dates
// distinctes sans dépendre d'un UPDATE ... ORDER BY created_at fragile.
func seedTxnCurrencyDated(t *testing.T, s *Store, ctx context.Context, accountID uuid.UUID, amount, currency string, bookingDate time.Time) uuid.UUID {
	t.Helper()
	txnID := uuid.New()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO transactions (id, account_id, status, booking_date, amount, currency, dedup_hash)
		VALUES ($1, $2, 'booked', $3, $4, $5, $6)
	`, txnID, accountID, bookingDate, amount, currency, "hash-"+txnID.String())
	if err != nil {
		t.Fatalf("insertion transaction devise %s: %v", currency, err)
	}
	return txnID
}

// applyMigration012 relit le fichier de migration 012 et l'exécute tel quel
// contre s — reproduit fidèlement ce qui tournera en prod, sans dupliquer le
// SQL dans ce fichier de test (une seule source de vérité).
func applyMigration012(t *testing.T, s *Store, ctx context.Context) {
	t.Helper()
	content, err := os.ReadFile("../database/migrations/012_bourso_mirror_account.sql")
	if err != nil {
		t.Fatalf("lecture migration 012: %v", err)
	}
	if _, err := s.pool.Exec(ctx, string(content)); err != nil {
		t.Fatalf("exécution migration 012: %v", err)
	}
}

// TestIntegration_Migration012_MarksAndPurgesBoursoMirrorAccount reproduit le
// scénario prod : connexion Bourso, compte courant + "Carte Visa Ultim",
// transactions CARTE% en double même montant/date sur les deux comptes.
// Après la migration : le compte miroir est marqué is_mirror=true/
// is_active=false, ses transactions sont purgées, celles du compte courant
// survivent intactes.
//
// kind='checking' pour LES DEUX comptes (correctif 2026-08-07, post-
// déploiement) : la première version de ce test seedait le compte miroir en
// kind='card', ce qui correspondait à l'HYPOTHÈSE de départ ("un compte
// technique carte devrait être kind=card"), pas à la RÉALITÉ observée en
// prod — Enable Banking/l'upsert (UpsertAccountByConnUID, heuristique
// IBAN→checking par défaut) posent kind='checking' pour ce compte, quel que
// soit son nom. La migration 012 filtrait alors sur kind='card' ET n'a RIEN
// attrapé en prod (chirurgie manuelle nécessaire post-déploiement, cf.
// commentaire d'en-tête de la migration). Ce test seede désormais la forme
// RÉELLE des données — la seule façon dont un test peut réellement prouver
// qu'une migration marchera en prod.
func TestIntegration_Migration012_MarksAndPurgesBoursoMirrorAccount(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	conn, err := s.CreateConnection(ctx, entityID, "BoursoBank", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}

	checkingID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-checking", "Compte courant", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID(checking): %v", err)
	}
	mirrorID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-mirror", "Carte Visa Ultim ****1234", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID(mirror): %v", err)
	}

	// 20 paires miroirs (même montant, même date, comptes différents) —
	// largement au-dessus du seuil de recouvrement 95%. checkingIDs/mirrorIDs
	// indexés par jour, pour retrouver précisément une paire ensuite (jamais
	// un ORDER BY created_at fragile).
	var firstMirrorID, firstCheckingID uuid.UUID
	for i := range 20 {
		date := time.Now().AddDate(0, 0, -i)
		amount := "-12.34"
		c := seedTxnCurrencyDated(t, s, ctx, checkingID, amount, "EUR", date)
		m := seedTxnCurrencyDated(t, s, ctx, mirrorID, amount, "EUR", date)
		if i == 0 {
			firstCheckingID, firstMirrorID = c, m
		}
	}

	// Une catégorisation MANUELLE posée côté miroir (l'utilisateur a corrigé
	// la ligne qu'il voyait, sans savoir qu'elle avait une jumelle sur le
	// compte courant) — doit être reportée sur la jumelle avant suppression.
	cat, err := s.CreateCategory(ctx, nil, "test-mirror-manual-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	manualMirrorID := firstMirrorID
	twinCheckingID := firstCheckingID
	if _, err := s.pool.Exec(ctx, `
		UPDATE transactions SET category_id = $2, categorized_by = 'manual', needs_review = false WHERE id = $1
	`, manualMirrorID, cat.ID); err != nil {
		t.Fatalf("pose catégorisation manuelle sur le miroir: %v", err)
	}

	applyMigration012(t, s, ctx)

	// Le compte miroir est marqué et désactivé.
	mirrorAcc, err := s.GetAccount(ctx, mirrorID)
	if err != nil {
		t.Fatalf("GetAccount(mirror): %v", err)
	}
	if !mirrorAcc.IsMirror {
		t.Error("IsMirror = false, want true")
	}
	if mirrorAcc.IsActive {
		t.Error("IsActive = true, want false (compte miroir désactivé par la migration)")
	}

	// Le compte courant, lui, n'est pas touché.
	checkingAcc, err := s.GetAccount(ctx, checkingID)
	if err != nil {
		t.Fatalf("GetAccount(checking): %v", err)
	}
	if checkingAcc.IsMirror || !checkingAcc.IsActive {
		t.Errorf("compte courant altéré à tort: %+v", checkingAcc)
	}

	// Les transactions du compte miroir sont purgées.
	var mirrorTxnCount int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM transactions WHERE account_id = $1`, mirrorID).Scan(&mirrorTxnCount); err != nil {
		t.Fatalf("comptage transactions miroir: %v", err)
	}
	if mirrorTxnCount != 0 {
		t.Errorf("transactions miroir restantes = %d, want 0 (purgées)", mirrorTxnCount)
	}

	// Les transactions du compte courant survivent (les 20 lignes, intactes).
	var checkingTxnCount int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM transactions WHERE account_id = $1`, checkingID).Scan(&checkingTxnCount); err != nil {
		t.Fatalf("comptage transactions checking: %v", err)
	}
	if checkingTxnCount != 20 {
		t.Errorf("transactions checking = %d, want 20 (jamais purgées)", checkingTxnCount)
	}

	// La catégorisation manuelle a été reportée sur la jumelle du courant.
	twin, err := s.GetTransaction(ctx, twinCheckingID)
	if err != nil {
		t.Fatalf("GetTransaction(twin): %v", err)
	}
	if twin.CategorizedBy != "manual" || twin.CategoryID == nil || *twin.CategoryID != cat.ID {
		t.Errorf("jumelle du courant = %+v, want categorized_by=manual, category=%s (report depuis le miroir avant purge)", twin, cat.ID)
	}
}

// TestIntegration_Migration012_NoBoursoAccount_NoOp vérifie qu'une base sans
// aucun compte Bourso "Carte Visa Ultim" n'est pas affectée par la migration
// (pas d'erreur, aucune ligne touchée) — le cas d'une base de test/dev
// fraîche, ou d'une entité qui n'a jamais eu de compte Bourso.
func TestIntegration_Migration012_NoBoursoAccount_NoOp(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	accID := seedAccountOnly(t, s, ctx, entityID, "")
	txnID := seedTxn(t, s, ctx, accID, "-10.00", time.Now(), "Carrefour", "CARTE COURSES")

	applyMigration012(t, s, ctx)

	acc, err := s.GetAccount(ctx, accID)
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	if acc.IsMirror || !acc.IsActive {
		t.Errorf("compte non-Bourso altéré à tort: %+v", acc)
	}
	if _, err := s.GetTransaction(ctx, txnID); err != nil {
		t.Errorf("transaction non-Bourso purgée à tort: %v", err)
	}
}

// TestIntegration_TransactionStats_ExcludesInactiveAccounts (correctif
// 2026-08-07, item 3) : une transaction d'un compte INACTIF (détaché ou
// miroir) est exclue de TOUS les agrégats de TransactionStats — comptages
// globaux ET agrégat par catégorie, jamais seulement la somme monétaire
// (contrairement au filtre devise, cf. cause 1 du correctif précédent).
func TestIntegration_TransactionStats_ExcludesInactiveAccounts(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	cat, err := s.CreateCategory(ctx, nil, "test-stats-inactive-"+uuid.NewString(), "Test", "expense")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	activeAccID := seedAccountOnly(t, s, ctx, entityID, "")
	inactiveAccID := seedAccountOnly(t, s, ctx, entityID, "")
	if _, err := s.pool.Exec(ctx, `UPDATE accounts SET is_active = false WHERE id = $1`, inactiveAccID); err != nil {
		t.Fatalf("désactivation compte: %v", err)
	}

	activeTxn := seedTxn(t, s, ctx, activeAccID, "-40.00", time.Now(), "", "")
	inactiveTxn := seedTxn(t, s, ctx, inactiveAccID, "-9999.00", time.Now(), "", "")
	for _, id := range []uuid.UUID{activeTxn, inactiveTxn} {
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
	if found.AmountSum != "-40.00" {
		t.Errorf("AmountSum = %s, want -40.00 (le compte inactif -9999.00 doit être exclu)", found.AmountSum)
	}
	if found.Count != 1 {
		t.Errorf("Count = %d, want 1 (seule la transaction du compte actif)", found.Count)
	}
}

// TestIntegration_ListAccountsByConnection_ExcludesInactive (correctif
// 2026-08-07, item 3 — vérification SQL réelle, en plus du fake testé côté
// internal/services/sync) : un compte inactif n'apparaît jamais dans le lot
// que la sync interroge.
func TestIntegration_ListAccountsByConnection_ExcludesInactive(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	entityID, err := s.GetEntityBySlug(ctx, "perso")
	if err != nil {
		t.Fatalf("GetEntityBySlug: %v", err)
	}
	conn, err := s.CreateConnection(ctx, entityID, "BoursoBank", "FR")
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	activeID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-active", "Compte courant", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID(active): %v", err)
	}
	// kind='checking' — même forme réelle que le compte miroir en prod (cf.
	// commentaire de TestIntegration_Migration012_MarksAndPurgesBoursoMirrorAccount),
	// pas 'card' : ce test-ci ne dépend pas du kind (is_mirror posé directement
	// par SQL), mais autant ne pas propager la forme supposée ailleurs.
	inactiveID, err := s.UpsertAccountByConnUID(ctx, entityID, conn.ID, "eb-inactive", "Carte Visa Ultim", "EUR", "checking")
	if err != nil {
		t.Fatalf("UpsertAccountByConnUID(inactive): %v", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE accounts SET is_active = false, is_mirror = true WHERE id = $1`, inactiveID); err != nil {
		t.Fatalf("désactivation compte: %v", err)
	}

	accounts, err := s.ListAccountsByConnection(ctx, conn.ID)
	if err != nil {
		t.Fatalf("ListAccountsByConnection: %v", err)
	}
	if len(accounts) != 1 || accounts[0].ID != activeID {
		t.Errorf("ListAccountsByConnection = %+v, want uniquement le compte actif %s", accounts, activeID)
	}
}
