-- Privilèges du rôle `fire_mcp_ro`, utilisé par le serveur MCP lecture seule (cmd/mcp).
-- Idempotent. Le rôle doit exister AVANT (création + mot de passe faites par
-- scripts/mcp-setup-role.sh, ou par le test d'intégration internal/mcpserver).
--
-- Trois verrous indépendants, du plus fort au plus faible :
--   1. privilèges : SELECT seulement, et seulement sur les tables utiles aux outils ;
--      transactions sans `raw` (charge bancaire brute) ni `dedup_hash` ; eb_connections
--      sans la session Enable Banking chiffrée ; aucune table de jobs, alertes, règles,
--      autorisations ;
--   2. `default_transaction_read_only = on` au niveau du rôle ;
--   3. le serveur pose aussi `default_transaction_read_only=on` dans ses paramètres de
--      session et refuse de servir si le rôle peut écrire (cf. internal/mcpserver/db.go).

ALTER ROLE fire_mcp_ro NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS CONNECTION LIMIT 4;
ALTER ROLE fire_mcp_ro SET default_transaction_read_only = on;
ALTER ROLE fire_mcp_ro SET statement_timeout = '10s';

DO $$
BEGIN
    EXECUTE format('GRANT CONNECT ON DATABASE %I TO fire_mcp_ro', current_database());
END
$$;

GRANT USAGE ON SCHEMA public TO fire_mcp_ro;

-- Repart d'une feuille blanche au niveau table (les droits colonne sont reposés plus bas).
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM fire_mcp_ro;

GRANT SELECT ON
    entities,
    accounts,
    categories,
    balance_snapshots,
    assets,
    asset_valuations,
    liabilities,
    net_worth_snapshots,
    app_settings,
    accounting_snapshots,
    fire_scenarios,
    fx_rates
TO fire_mcp_ro;

GRANT SELECT (
    id, account_id, status, booking_date, value_date, amount, currency,
    counterparty, description, eb_entry_reference, category_id, categorized_by,
    rule_id, needs_review, transfer_peer_id, created_at, updated_at
) ON transactions TO fire_mcp_ro;

GRANT SELECT (id, entity_id, aspsp_name, display_name, status, last_sync_at)
    ON eb_connections TO fire_mcp_ro;
