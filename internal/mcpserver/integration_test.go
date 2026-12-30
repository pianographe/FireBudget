package mcpserver

// Test d'intégration bout en bout : migre une base JETABLE, y sème un jeu de données
// connu, crée le rôle fire_mcp_ro avec scripts/mcp_ro_role.sql, puis pilote le serveur
// MCP connecté AVEC CE RÔLE (handshake + tools/list + un appel par outil).
//
// Exige FIRE_TEST_DATABASE_DSN (superutilisateur d'une base de test, JAMAIS la prod :
// le test vide les tables). Ignoré sinon. Ne jamais lancer en parallèle d'une autre suite
// d'intégration sur la même base.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pianographe/firebudget/internal/database"
)

const testRolePassword = "mcp-test-only"

func setupIntegration(t *testing.T) (adminDSN, roDSN string) {
	t.Helper()
	adminDSN = os.Getenv("FIRE_TEST_DATABASE_DSN")
	if adminDSN == "" {
		t.Skip("FIRE_TEST_DATABASE_DSN non positionnée — test d'intégration ignoré")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, adminDSN)
	if err != nil {
		t.Fatalf("connexion admin: %v", err)
	}
	defer pool.Close()
	if err := (&database.DB{Pool: pool}).Migrate(ctx); err != nil {
		t.Fatalf("migrations: %v", err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("seed %q: %v", strings.SplitN(strings.TrimSpace(sql), "\n", 2)[0], err)
		}
	}
	exec(`TRUNCATE transactions, balance_snapshots, accounts, eb_authorizations, eb_connections, job_runs, alerts,
	      asset_valuations, assets, liability_snapshots, liabilities, net_worth_snapshots, fire_scenarios, fx_rates CASCADE`)

	// Comptes : courant perso (avec IBAN), livret perso, courant SASU, compte inactif perso.
	exec(`INSERT INTO eb_connections (id, entity_id, aspsp_name, status)
	      SELECT '00000000-0000-0000-0000-0000000000c1', id, 'BoursoBank', 'active' FROM entities WHERE slug = 'perso'`)
	exec(`INSERT INTO accounts (id, entity_id, connection_id, name, iban, currency, kind, is_active)
	      SELECT v.id::uuid, e.id, v.conn::uuid, v.name, v.iban, 'EUR', v.kind, v.active
	        FROM (VALUES
	          ('00000000-0000-0000-0000-0000000000a1', 'perso', '00000000-0000-0000-0000-0000000000c1', 'Compte courant', 'FR7630006000011234567890189', 'checking', TRUE),
	          ('00000000-0000-0000-0000-0000000000a2', 'perso', NULL, 'Livret A', NULL, 'savings', TRUE),
	          ('00000000-0000-0000-0000-0000000000a3', 'sasu', NULL, 'Swan pro', NULL, 'checking', TRUE),
	          ('00000000-0000-0000-0000-0000000000a4', 'perso', NULL, 'Miroir carte', NULL, 'checking', FALSE)
	        ) AS v(id, slug, conn, name, iban, kind, active)
	        JOIN entities e ON e.slug = v.slug`)
	exec(`INSERT INTO balance_snapshots (account_id, snapshot_date, balance, currency) VALUES
	      ('00000000-0000-0000-0000-0000000000a1', '2026-10-10', 2500.00, 'EUR'),
	      ('00000000-0000-0000-0000-0000000000a1', '2026-09-30', 1800.00, 'EUR'),
	      ('00000000-0000-0000-0000-0000000000a2', '2026-10-10', 10000.00, 'EUR'),
	      ('00000000-0000-0000-0000-0000000000a3', '2026-10-10', 7000.00, 'EUR'),
	      ('00000000-0000-0000-0000-0000000000a4', '2026-10-10', 999999.00, 'EUR')`)

	// Transactions : septembre et octobre 2026 (perso), une SASU, une sur compte inactif.
	type txn struct {
		acct, date, amount, cat, cp, desc string
	}
	txns := []txn{
		{"a1", "2026-09-01", "3000.00", "salaire", "EMPLOYEUR", "SALAIRE SEPT"},
		{"a1", "2026-09-05", "-400.00", "courses", "CARREFOUR", "CB CARREFOUR"},
		{"a1", "2026-09-10", "-600.00", "logement", "", "ECH PRET"},
		{"a1", "2026-10-01", "3000.00", "salaire", "EMPLOYEUR", "SALAIRE OCT"},
		{"a1", "2026-10-03", "-50.00", "courses", "CARREFOUR", "CB CARREFOUR 03/10"},
		{"a1", "2026-10-07", "-30.50", "courses", "LIDL", "CB LIDL"},
		{"a1", "2026-10-08", "-120.00", "restaurants", "", "CB LE BISTROT 50%_OFF"},
		{"a1", "2026-10-09", "20.00", "remboursements", "CLIENT", "VIR CLIENT"},
		{"a1", "2026-10-11", "-15.00", "", "", "PRLV INCONNU"},
		{"a3", "2026-10-04", "-200.00", "frais-pro", "OVH", "OVH CLOUD"},
		{"a4", "2026-10-05", "-50.00", "courses", "CARREFOUR", "REFLET CARTE"},
	}
	for i, x := range txns {
		exec(`INSERT INTO transactions (account_id, status, booking_date, amount, currency, counterparty, description, dedup_hash, category_id, raw)
		      VALUES ($1::uuid, 'booked', $2::date, $3::numeric, 'EUR', NULLIF($4, ''), $5, $6,
		              (SELECT id FROM categories WHERE slug = NULLIF($7, '')), '{"secret":"charge bancaire brute"}')`,
			"00000000-0000-0000-0000-0000000000"+x.acct, x.date, x.amount, x.cp, x.desc, fmt.Sprintf("h%d", i), x.cat)
	}

	// Patrimoine : maison (non liquide), assurance-vie (liquide), un crédit.
	exec(`INSERT INTO assets (id, entity_id, name, kind, is_liquid)
	      SELECT v.id::uuid, e.id, v.name, v.kind, v.liquid FROM (VALUES
	        ('00000000-0000-0000-0000-0000000000b1', 'Maison', 'real_estate', FALSE),
	        ('00000000-0000-0000-0000-0000000000b2', 'Assurance-vie', 'life_insurance', TRUE)
	      ) AS v(id, name, kind, liquid) JOIN entities e ON e.slug = 'perso'`)
	exec(`INSERT INTO asset_valuations (asset_id, valuation_date, value) VALUES
	      ('00000000-0000-0000-0000-0000000000b1', '2026-01-01', 300000.00),
	      ('00000000-0000-0000-0000-0000000000b2', '2026-06-01', 20000.00)`)
	exec(`INSERT INTO liabilities (entity_id, name, kind, principal_initial, annual_rate, monthly_payment, start_date)
	      SELECT id, 'Prêt immo', 'mortgage', 100000.00, 0.0200, 1000.00, '2026-01-01' FROM entities WHERE slug = 'perso'`)
	exec(`INSERT INTO fire_scenarios (name, is_default, annual_expenses, withdrawal_rate, expected_return, inflation, monthly_savings_override)
	      VALUES ('Base', TRUE, 30000, 0.04, 0.05, 0.02, 1500), ('Prudent', FALSE, 36000, 0.035, 0.04, 0.02, NULL)`)
	exec(`INSERT INTO net_worth_snapshots (snapshot_date, entity_id, assets_total, liabilities_total, net) VALUES
	      ('2026-08-15', NULL, 300000, 100000, 200000),
	      ('2026-08-31', NULL, 310000, 99000, 211000),
	      ('2026-09-30', NULL, 320000, 98000, 222000),
	      ('2026-10-10', NULL, 330000, 97000, 233000)`)

	// Rôle lecture seule, exactement comme en production.
	exec(fmt.Sprintf(`DO $$ BEGIN
	      IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'fire_mcp_ro')
	        THEN ALTER ROLE fire_mcp_ro WITH LOGIN PASSWORD '%s';
	        ELSE CREATE ROLE fire_mcp_ro WITH LOGIN PASSWORD '%s';
	      END IF; END $$`, testRolePassword, testRolePassword))
	grants, err := os.ReadFile("../../scripts/mcp_ro_role.sql")
	if err != nil {
		t.Fatalf("lecture mcp_ro_role.sql: %v", err)
	}
	exec(string(grants))

	u, err := url.Parse(adminDSN)
	if err != nil {
		t.Fatalf("FIRE_TEST_DATABASE_DSN doit être une URL postgres://: %v", err)
	}
	u.User = url.UserPassword("fire_mcp_ro", testRolePassword)
	return adminDSN, u.String()
}

func TestIntegration_ReadOnlyGuarantees(t *testing.T) {
	adminDSN, roDSN := setupIntegration(t)
	ctx := context.Background()

	// 1. Le serveur refuse un rôle capable d'écrire (ici le superutilisateur de test).
	if _, err := OpenReadOnlyPool(ctx, adminDSN); !errors.Is(err, ErrWritableRole) {
		t.Fatalf("un rôle superutilisateur doit être refusé, reçu %v", err)
	}

	pool, err := OpenReadOnlyPool(ctx, roDSN)
	if err != nil {
		t.Fatalf("pool lecture seule: %v", err)
	}
	defer pool.Close()

	// 2. Écriture refusée, même en désactivant la lecture seule de la session :
	//    c'est le verrou des privilèges qui tient.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	for _, sql := range []string{
		`INSERT INTO categories (slug, name, kind) VALUES ('pirate', 'Pirate', 'expense')`,
		`UPDATE transactions SET amount = 0`,
		`DELETE FROM accounts`,
		`CREATE TABLE pirate (id int)`,
	} {
		if _, err := conn.Exec(ctx, sql); err == nil {
			t.Errorf("écriture acceptée en session lecture seule : %s", sql)
		}
	}
	if _, err := conn.Exec(ctx, `SET default_transaction_read_only = off`); err != nil {
		t.Fatalf("SET: %v", err)
	}
	for _, sql := range []string{
		`INSERT INTO categories (slug, name, kind) VALUES ('pirate', 'Pirate', 'expense')`,
		`UPDATE transactions SET amount = 0`,
		`TRUNCATE fx_rates`,
	} {
		if _, err := conn.Exec(ctx, sql); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("le rôle doit être bloqué par ses privilèges : %s → %v", sql, err)
		}
	}

	// 3. Colonnes et tables sensibles inaccessibles.
	for _, sql := range []string{
		`SELECT raw FROM transactions LIMIT 1`,
		`SELECT dedup_hash FROM transactions LIMIT 1`,
		`SELECT eb_session_id_enc FROM eb_connections LIMIT 1`,
		`SELECT * FROM eb_authorizations LIMIT 1`,
		`SELECT * FROM category_rules LIMIT 1`,
		`SELECT * FROM job_runs LIMIT 1`,
	} {
		var x any
		if err := conn.QueryRow(ctx, sql).Scan(&x); err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("lecture sensible autorisée : %s → %v", sql, err)
		}
	}
}

func TestIntegration_AllToolsOverStdio(t *testing.T) {
	_, roDSN := setupIntegration(t)
	old := nowFunc
	nowFunc = func() time.Time { return time.Date(2026, 10, 15, 12, 0, 0, 0, parisLoc) }
	defer func() { nowFunc = old }()

	db := NewLazyDB(roDSN)
	defer db.Close()
	srv := New(db, nil)

	call := func(id int, name, arguments string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, arguments)
	}
	r := rpc(t, srv,
		initMsg, initializedMsg,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		call(10, "categories", `{}`),
		call(11, "comptes", `{}`),
		call(12, "transactions", `{"mois":"2026-10","categorie":"courses","limite":1}`),
		call(13, "transactions", `{"recherche":"50%_off"}`),
		call(14, "depenses_par_categorie", `{}`),
		call(15, "depenses_par_categorie", `{"mois":"2026-10","categorie":"courses"}`),
		call(16, "patrimoine", `{"detail":true}`),
		call(17, "historique_patrimoine", `{"mois":3}`),
		call(18, "taux_epargne", `{"mois":2}`),
		call(19, "projection_fire", `{}`),
		call(20, "projection_fire", `{"scenario":"inexistant"}`),
		call(21, "depenses_par_categorie", `{"categorie":"pas-une-categorie"}`),
	)
	if len(r["2"]["result"].(map[string]any)["tools"].([]any)) != 8 {
		t.Fatal("tools/list ne renvoie pas 8 outils")
	}

	get := func(id string) map[string]any {
		t.Helper()
		text, isErr := toolResult(t, r[id])
		if isErr {
			t.Fatalf("appel %s en erreur : %s", id, text)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(text), &m); err != nil {
			t.Fatalf("appel %s : JSON invalide %v", id, err)
		}
		return m
	}
	num := func(v any) float64 { f, _ := v.(float64); return f }

	// categories
	if cats := get("10")["categories"].([]any); len(cats) < 20 {
		t.Errorf("categories : %d seulement", len(cats))
	}

	// comptes : 3 actifs (l'inactif est masqué), IBAN masqué, dernier solde retenu.
	comptes := get("11")["comptes"].([]any)
	if len(comptes) != 3 {
		t.Fatalf("comptes actifs = %d, attendu 3", len(comptes))
	}
	for _, c := range comptes {
		c := c.(map[string]any)
		if c["nom"] == "Compte courant" {
			if c["iban"] != "FR76…0189" || num(c["solde"]) != 2500 || c["date_solde"] != "2026-10-10" || c["banque"] != "BoursoBank" {
				t.Errorf("compte courant inattendu : %v", c)
			}
		}
	}

	// transactions : courses d'octobre = 2 lignes (le reflet du compte inactif exclu),
	// somme sur TOUTES les lignes filtrées, pagination à 1.
	tx := get("12")
	if num(tx["total"]) != 2 || num(tx["somme_eur"]) != -80.5 || num(tx["pages"]) != 2 || len(tx["transactions"].([]any)) != 1 {
		t.Errorf("transactions courses octobre : %v", tx)
	}
	if first := tx["transactions"].([]any)[0].(map[string]any); first["date"] != "2026-10-07" || num(first["montant"]) != -30.5 {
		t.Errorf("tri date décroissante : %v", first)
	}
	// Les jokers LIKE saisis par l'utilisateur sont pris littéralement.
	if tx := get("13"); num(tx["total"]) != 1 {
		t.Errorf("recherche littérale 50%%_off : %v", tx["total"])
	}

	// depenses_par_categorie : défaut = mois en cours (1er→15 octobre), perso.
	dep := get("14")
	tot := dep["totaux"].(map[string]any)
	if num(tot["depenses"]) != -200.5 || num(tot["remboursements"]) != 20 || num(tot["depenses_nettes"]) != -180.5 || num(tot["revenus"]) != 3000 {
		t.Errorf("totaux octobre perso : %v", tot)
	}
	if num(dep["non_categorisees"]) != 1 {
		t.Errorf("non catégorisées : %v", dep["non_categorisees"])
	}
	if first := dep["categories"].([]any)[0].(map[string]any); first["categorie"] != "restaurants" {
		t.Errorf("tri : plus grosse dépense d'abord, reçu %v", first)
	}
	courses := get("15")["categories"].([]any)
	if len(courses) != 1 || num(courses[0].(map[string]any)["montant"]) != -80.5 {
		t.Errorf("courses octobre : %v", courses)
	}

	// patrimoine : perso = 2500 + 10000 + 300000 + 20000 − (100000 − 9×1000 à taux 0).
	pat := get("16")
	perso := pat["perso"].(map[string]any)
	if num(perso["actifs"]) != 332500 || num(perso["liquidites"]) != 32500 {
		t.Errorf("patrimoine perso : %v", perso)
	}
	if num(perso["net"]) != num(perso["actifs"])-num(perso["passifs"]) || num(perso["passifs"]) <= 0 {
		t.Errorf("net incohérent : %v", perso)
	}
	if num(pat["sasu"].(map[string]any)["actifs"]) != 7000 {
		t.Errorf("patrimoine sasu : %v", pat["sasu"])
	}
	if len(perso["credits"].([]any)) != 1 {
		t.Errorf("détail crédits : %v", perso["credits"])
	}

	// historique : 3 mois (août→octobre), dernier instantané de chaque mois.
	hist := get("17")
	if pts := hist["points"].([]any); len(pts) != 3 || pts[0].(map[string]any)["date"] != "2026-08-31" {
		t.Errorf("historique : %v", hist["points"])
	}
	if num(hist["variation_net"]) != 22000 {
		t.Errorf("variation : %v", hist["variation_net"])
	}

	// taux d'épargne : septembre = (3000 − 400 − 600) / 3000 = 66,7 %.
	te := get("18")
	months := te["mois"].([]any)
	if len(months) != 2 || num(months[0].(map[string]any)["taux_pct"]) != 66.7 || months[1].(map[string]any)["mois_en_cours"] != true {
		t.Errorf("taux d'épargne : %v", months)
	}
	if num(te["synthese"].(map[string]any)["epargne_mensuelle_moyenne"]) != 2000 {
		t.Errorf("synthèse : %v", te["synthese"])
	}

	// projection : scénario par défaut « Base », nombre FIRE = 30000 / 0,04.
	pf := get("19")
	if num(pf["nombre_fire"]) != 750000 || pf["scenario"].(map[string]any)["nom"] != "Base" || num(pf["capital_liquide_actuel"]) != 32500 {
		t.Errorf("projection : %v", pf)
	}
	if pf["date_atteinte"] == nil {
		t.Errorf("date d'atteinte attendue avec 1500 €/mois sur 30 ans : %v", pf)
	}

	// erreurs métier lisibles
	if text, isErr := toolResult(t, r["20"]); !isErr || !strings.Contains(text, "Prudent") {
		t.Errorf("scénario inexistant : %q", text)
	}
	if text, isErr := toolResult(t, r["21"]); !isErr || !strings.Contains(text, "inconnue") {
		t.Errorf("catégorie inexistante : %q", text)
	}
}
