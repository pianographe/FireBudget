//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/pianographe/firebudget/internal/database"
	"github.com/pianographe/firebudget/internal/models"
)

func TestIntegration_Migration014(t *testing.T) {
	ctx := context.Background()
	s := newIntegrationStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	entity, err := s.GetEntityBySlug(ctx, "sasu")
	check(err)
	conn, err := s.CreateConnection(ctx, entity, "Boursorama Banque", "FR")
	check(err)
	account, err := s.UpsertAccountByConnUID(ctx, entity, conn.ID, "main", "Compte courant", "EUR", "checking")
	check(err)
	mirror, err := s.UpsertAccountByConnUID(ctx, entity, conn.ID, "mirror", "Carte Visa Ultim - MR CLIENT TEST", "EUR", "checking")
	check(err)
	date := time.Date(2026, 5, 21, 0, 0, 0, 0, time.UTC)
	seedTxnCurrencyDated(t, s, ctx, mirror, "-100", "EUR", date)
	debit := seedTxnCurrencyDated(t, s, ctx, account, "-100", "EUR", date)
	// Réinscrire uniquement la migration testée après le chargement du jeu de données.
	db := database.DB{Pool: s.pool}
	for range 2 {
		_, err = s.pool.Exec(ctx, `DELETE FROM schema_migrations WHERE version='014_settings_accounting_monthly_vat.sql'`)
		check(err)
		check(db.Migrate(ctx))
	}
	var active, isMirror bool
	var count int
	check(s.pool.QueryRow(ctx, `SELECT is_active,is_mirror,(SELECT count(*) FROM transactions WHERE account_id=$1) FROM accounts WHERE id=$1`, mirror).Scan(&active, &isMirror, &count))
	if active || !isMirror || count != 1 {
		t.Fatal("miroir ou historique incorrect")
	}
	check(s.pool.QueryRow(ctx, "SELECT count(*) FROM categories WHERE slug='indemnites-km' AND inter_entity AND kind='expense'").Scan(&count))
	if count != 1 {
		t.Fatal("catégorie IK absente")
	}
	settings, err := s.GetSettings(ctx)
	check(err)
	if settings["tax_regime"] != "ir" || settings["csg_rate"] != "0.097" || settings["vat_rate"] != "0.20" {
		t.Fatal(settings)
	}
	check(s.UpsertSetting(ctx, "tax_regime", "is"))
	settings, err = s.GetSettings(ctx)
	check(err)
	if settings["tax_regime"] != "is" {
		t.Fatal(settings)
	}
	check(s.UpsertSetting(ctx, "tax_regime", "ir"))
	_, err = s.pool.Exec(ctx, "TRUNCATE accounting_snapshots")
	check(err)
	h := models.AccountingSnapshot{ExtractedAt: "2026-12-30", MonthlyRevenueHT: []models.AccountingMonth{{Month: "2026-01", Cents: 100}}, PayloadSHA256: "a"}
	for _, want := range []string{"created", "unchanged", "replaced"} {
		if want == "replaced" {
			h.PayloadSHA256 = "b"
			h.BalanceCents = 123
		}
		status, err := s.UpsertAccountingSnapshot(ctx, h)
		check(err)
		if status != want {
			t.Fatal(status)
		}
	}
	latest, err := s.LatestAccountingSnapshot(ctx)
	check(err)
	if latest == nil || latest.BalanceCents != 123 || latest.MonthlyRevenueHT[0].Cents != 100 {
		t.Fatal(latest)
	}
	if ok, err := s.UpsertComputedTaxProvision(ctx, entity, "csg", date, date, "1.00", date); err != nil || !ok {
		t.Fatal("provision CSG", err)
	}
	if _, err := s.DeleteComputedTaxProvisions(ctx, entity, "csg", false); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	upsert := func(months int) bool {
		ok, err := s.UpsertComputedTaxProvision(ctx, entity, "vat", start, start.AddDate(0, months, -1), "200.00", date)
		check(err)
		return ok
	}
	if !upsert(1) || !upsert(3) {
		t.Fatal("provisions absentes")
	}
	n, err := s.DeleteComputedTaxProvisions(ctx, entity, "vat", true)
	check(err)
	if n != 1 {
		t.Fatal(n)
	}
	ps, err := s.ListTaxProvisions(ctx, &entity)
	check(err)
	if len(ps) != 1 {
		t.Fatal(ps)
	}
	check(s.MarkTaxProvisionPaid(ctx, ps[0].ID, date, "100.00", debit))
	if upsert(1) {
		t.Fatal("TVA payée recalculée")
	}
	n, err = s.DeleteComputedTaxProvisions(ctx, entity, "vat", false)
	check(err)
	if n != 0 {
		t.Fatal("TVA payée supprimée")
	}
	paid, err := s.GetTaxProvision(ctx, ps[0].ID)
	check(err)
	if paid.Status != "paid" || *paid.PaidAmount != "100.00" || !paid.PaidAt.Equal(date) || *paid.PaidTransactionID != debit {
		t.Fatal(paid)
	}
}

func TestIntegration_UpsertSettingsAtomic(t *testing.T) {
	ctx := context.Background()
	s := newIntegrationStore(t)
	if _, err := s.pool.Exec(ctx, "ALTER TABLE app_settings ADD CONSTRAINT test_rate CHECK (key <> 'vat_rate' OR value <> 'invalid')"); err != nil {
		t.Fatal(err)
	}
	defer s.pool.Exec(ctx, "ALTER TABLE app_settings DROP CONSTRAINT test_rate")
	if err := s.UpsertSettings(ctx, map[string]string{"tax_regime": "is", "vat_rate": "invalid"}); err == nil {
		t.Fatal("écriture invalide acceptée")
	}
	got, err := s.GetSettings(ctx)
	if err != nil || got["tax_regime"] != "ir" {
		t.Fatal(got, err)
	}
	if err := s.UpsertSettings(ctx, map[string]string{"tax_regime": "is", "vat_rate": "0.1"}); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetSettings(ctx)
	if err != nil || got["tax_regime"] != "is" || got["vat_rate"] != "0.1" {
		t.Fatal(got, err)
	}
	if err := s.UpsertSettings(ctx, map[string]string{"tax_regime": "ir", "vat_rate": "0.20"}); err != nil {
		t.Fatal(err)
	}
}

func TestIntegration_RuleTransfer(t *testing.T) {
	s := newIntegrationStore(t)
	ctx := t.Context()
	entity, limit := "sasu", "-0.01"
	r := models.CategoryRuleTransfer{Priority: 31, CategorySlug: "tva", EntitySlug: &entity, AmountMax: &limit}
	other := r
	other.EntitySlug = nil
	if n, err := s.ImportCategoryRules(ctx, []models.CategoryRuleTransfer{r, r, other}); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	list, err := s.ExportCategoryRules(ctx)
	if err != nil || len(list) < 2 {
		t.Fatal(list, err)
	}
	if n, err := s.ImportCategoryRules(ctx, list); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	other.Priority++
	bad := r
	bad.CategorySlug = "missing"
	if _, err = s.ImportCategoryRules(ctx, []models.CategoryRuleTransfer{other, bad}); err != ErrRuleReference {
		t.Fatal(err)
	}
	if n, err := s.ImportCategoryRules(ctx, []models.CategoryRuleTransfer{other}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
