//go:build integration

// inter_entity_categories_integration_test.go teste le correctif du
// 2026-08-07 ("rémunération gonfle le consolidé", migration 013) :
// TransactionStats neutralise les catégories inter_entity (remuneration/
// remuneration-recue) en scope "Tous" (aucun filtre entity), mais les compte
// normalement dès qu'un filtre entity est posé. Même harnais que
// categorization_integration_test.go (newIntegrationStore, seedAccountOnly,
// seedTxn).
package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestIntegration_TransactionStats_InterEntity_ExcludedFromConsolidated
// reproduit le scénario exact du rectificatif utilisateur : la rémunération
// SASU→perso est catégorisée "remuneration" (expense) côté SASU et
// "remuneration-recue" (income) côté perso — même flux, deux jambes. En
// scope "Tous", les DEUX jambes disparaissent ensemble ; avec un filtre
// entity, chacune compte normalement pour son entité. Une dépense/un revenu
// "normaux" (non inter_entity) servent de témoin : jamais touchés.
func TestIntegration_TransactionStats_InterEntity_ExcludedFromConsolidated(t *testing.T) {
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
	remuneration, err := s.GetCategoryBySlug(ctx, "remuneration")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(remuneration) — migration 013 non appliquée ?: %v", err)
	}
	if !remuneration.InterEntity {
		t.Fatal("remuneration.InterEntity = false, want true (posé par la migration 013)")
	}
	remunerationRecue, err := s.GetCategoryBySlug(ctx, "remuneration-recue")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(remuneration-recue): %v", err)
	}
	if !remunerationRecue.InterEntity {
		t.Fatal("remuneration-recue.InterEntity = false, want true")
	}
	courses, err := s.GetCategoryBySlug(ctx, "courses")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(courses): %v", err)
	}
	ca, err := s.GetCategoryBySlug(ctx, "ca")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(ca): %v", err)
	}

	sasuAcc := seedAccountOnly(t, s, ctx, sasuID, "")
	persoAcc := seedAccountOnly(t, s, ctx, persoID, "")
	now := time.Now()

	// Le flux inter-entités : la même rémunération, vue des deux côtés.
	remunerationTxn := seedTxn(t, s, ctx, sasuAcc, "-3500.00", now, "Client Test", "Rémunération")
	remunerationRecueTxn := seedTxn(t, s, ctx, persoAcc, "3500.00", now, "Société", "Rémunération reçue")
	for id, cat := range map[uuid.UUID]uuid.UUID{remunerationTxn: remuneration.ID, remunerationRecueTxn: remunerationRecue.ID} {
		if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id = $2 WHERE id = $1`, id, cat); err != nil {
			t.Fatalf("rattachement catégorie: %v", err)
		}
	}

	// Témoins : une dépense perso normale, un revenu SASU normal — jamais
	// des catégories inter_entity, jamais concernés par la neutralisation.
	coursesTxn := seedTxn(t, s, ctx, persoAcc, "-42.00", now, "Carrefour", "Courses")
	caTxn := seedTxn(t, s, ctx, sasuAcc, "1200.00", now, "Client X", "Facture")
	for id, cat := range map[uuid.UUID]uuid.UUID{coursesTxn: courses.ID, caTxn: ca.ID} {
		if _, err := s.pool.Exec(ctx, `UPDATE transactions SET category_id = $2 WHERE id = $1`, id, cat); err != nil {
			t.Fatalf("rattachement catégorie témoin: %v", err)
		}
	}

	// Scope "Tous" : ni remuneration ni remuneration-recue, les témoins si.
	all, err := s.TransactionStats(ctx, nil, nil, "")
	if err != nil {
		t.Fatalf("TransactionStats(Tous): %v", err)
	}
	byCatSlug := func(stats *TransactionStats) map[string]CategoryStat {
		m := make(map[string]CategoryStat, len(stats.ByCategory))
		for _, cs := range stats.ByCategory {
			m[cs.CategorySlug] = cs
		}
		return m
	}
	allBySlug := byCatSlug(all)
	if _, found := allBySlug["remuneration"]; found {
		t.Error(`ByCategory contient "remuneration" en scope Tous, want absent (neutralisé)`)
	}
	if _, found := allBySlug["remuneration-recue"]; found {
		t.Error(`ByCategory contient "remuneration-recue" en scope Tous, want absent (neutralisé)`)
	}
	if cs, found := allBySlug["courses"]; !found || cs.AmountSum != "-42.00" {
		t.Errorf(`ByCategory["courses"] = %+v, found=%v, want -42.00 (témoin, jamais neutralisé)`, cs, found)
	}
	if cs, found := allBySlug["ca"]; !found || cs.AmountSum != "1200.00" {
		t.Errorf(`ByCategory["ca"] = %+v, found=%v, want 1200.00 (témoin, jamais neutralisé)`, cs, found)
	}
	if all.InterEntityExcludedCount != 2 {
		t.Errorf("InterEntityExcludedCount = %d, want 2 (les deux jambes du flux)", all.InterEntityExcludedCount)
	}

	// Filtre entity=sasu : remuneration compte normalement (une vraie
	// dépense du point de vue SASU).
	sasuStats, err := s.TransactionStats(ctx, nil, nil, "sasu")
	if err != nil {
		t.Fatalf("TransactionStats(sasu): %v", err)
	}
	sasuBySlug := byCatSlug(sasuStats)
	if cs, found := sasuBySlug["remuneration"]; !found || cs.AmountSum != "-3500.00" {
		t.Errorf(`sasu ByCategory["remuneration"] = %+v, found=%v, want -3500.00 (compte normalement avec un filtre entity)`, cs, found)
	}
	if sasuStats.InterEntityExcludedCount != 0 {
		t.Errorf("sasu InterEntityExcludedCount = %d, want 0 (la neutralisation ne s'applique qu'au scope Tous)", sasuStats.InterEntityExcludedCount)
	}

	// Filtre entity=perso : remuneration-recue compte normalement (un vrai
	// revenu du point de vue perso).
	persoStats, err := s.TransactionStats(ctx, nil, nil, "perso")
	if err != nil {
		t.Fatalf("TransactionStats(perso): %v", err)
	}
	persoBySlug := byCatSlug(persoStats)
	if cs, found := persoBySlug["remuneration-recue"]; !found || cs.AmountSum != "3500.00" {
		t.Errorf(`perso ByCategory["remuneration-recue"] = %+v, found=%v, want 3500.00`, cs, found)
	}
	if persoStats.InterEntityExcludedCount != 0 {
		t.Errorf("perso InterEntityExcludedCount = %d, want 0", persoStats.InterEntityExcludedCount)
	}
}

// TestIntegration_Migration013_Idempotent : rejouer le contenu SQL de la
// migration 013 une seconde fois (ALTER COLUMN IF NOT EXISTS, UPDATE,
// INSERT ON CONFLICT DO NOTHING) ne doit produire aucune erreur ni aucun
// doublon — même garantie que les autres migrations idempotentes de ce
// projet (002, 007, 011, 012).
func TestIntegration_Migration013_Idempotent(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := context.Background()

	content, err := os.ReadFile("../database/migrations/013_inter_entity_categories.sql")
	if err != nil {
		t.Fatalf("lecture migration 013: %v", err)
	}

	// Rejouée une seconde fois (la première a déjà eu lieu via
	// newIntegrationStore -> db.Migrate).
	if _, err := s.pool.Exec(ctx, string(content)); err != nil {
		t.Fatalf("ré-exécution migration 013: %v", err)
	}

	var count int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM categories WHERE slug = 'remuneration-recue'`).Scan(&count); err != nil {
		t.Fatalf("comptage remuneration-recue: %v", err)
	}
	if count != 1 {
		t.Errorf("count(remuneration-recue) = %d, want 1 (pas de doublon après ré-exécution)", count)
	}

	remuneration, err := s.GetCategoryBySlug(ctx, "remuneration")
	if err != nil {
		t.Fatalf("GetCategoryBySlug(remuneration): %v", err)
	}
	if !remuneration.InterEntity {
		t.Error("remuneration.InterEntity = false après ré-exécution, want true")
	}
}
