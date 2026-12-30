package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Backend fournit le pool Postgres aux outils. Interface pour les tests de protocole
// (backend nil ou en échec) ; l'implémentation de production est LazyDB.
type Backend interface {
	Pool(ctx context.Context) (*pgxpool.Pool, error)
}

// ErrWritableRole est renvoyée quand le rôle Postgres fourni peut écrire : le serveur
// refuse alors de servir la moindre donnée plutôt que de s'en remettre à sa propre
// discipline (aucun outil n'écrit, mais un rôle trop large reste une faute de config).
var ErrWritableRole = errors.New("rôle Postgres NON lecture seule : le serveur MCP FireBudget refuse de servir (utiliser fire_mcp_ro, cf. scripts/mcp_ro_role.sql)")

// LazyDB ouvre la connexion au PREMIER appel d'outil seulement : initialize et
// tools/list répondent instantanément même si la base est lente ou arrêtée (leçon de
// l'incident du 2026-07-16 : un MCP qui traîne au démarrage fige la session Claude).
type LazyDB struct {
	dsn  string
	mu   sync.Mutex
	pool *pgxpool.Pool
}

// NewLazyDB prépare un backend sans se connecter.
func NewLazyDB(dsn string) *LazyDB { return &LazyDB{dsn: strings.TrimSpace(dsn)} }

// Pool renvoie le pool, en le créant et en vérifiant le caractère lecture seule du rôle
// au premier appel. Un échec n'est pas mis en cache : l'appel suivant réessaie.
func (d *LazyDB) Pool(ctx context.Context) (*pgxpool.Pool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pool != nil {
		return d.pool, nil
	}
	if d.dsn == "" {
		return nil, errors.New("DSN absent (FIRE_MCP_DSN ou FIRE_MCP_DSN_FILE)")
	}
	pool, err := OpenReadOnlyPool(ctx, d.dsn)
	if err != nil {
		return nil, err
	}
	d.pool = pool
	return pool, nil
}

// Close libère le pool s'il a été ouvert.
func (d *LazyDB) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pool != nil {
		d.pool.Close()
		d.pool = nil
	}
}

// OpenReadOnlyPool ouvre un petit pool (2 connexions max) dont chaque session est en
// `default_transaction_read_only=on`, puis vérifie que le rôle n'a AUCUN droit d'écriture.
func OpenReadOnlyPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		// Ne jamais renvoyer l'erreur brute : elle peut citer le DSN (donc le mot de passe).
		return nil, errors.New("DSN illisible")
	}
	cfg.MaxConns = 2
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 2 * time.Minute
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "10000"
	cfg.ConnConfig.RuntimeParams["application_name"] = "fire-mcp"

	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(cctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("création du pool: %w", err)
	}
	if err := pool.Ping(cctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("base injoignable: %w", err)
	}
	if err := VerifyReadOnly(cctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}

// VerifyReadOnly échoue si la session n'est pas en lecture seule, si le rôle est
// superutilisateur, ou s'il détient un quelconque droit d'écriture (table OU colonne)
// sur une table du schéma public, ou le droit CREATE sur ce schéma.
func VerifyReadOnly(ctx context.Context, pool *pgxpool.Pool) error {
	var readOnly string
	var super, schemaCreate bool
	var writableTables int64
	err := pool.QueryRow(ctx, `
		SELECT current_setting('transaction_read_only'),
		       (SELECT rolsuper FROM pg_roles WHERE rolname = current_user),
		       has_schema_privilege('public', 'CREATE'),
		       (SELECT COUNT(*)
		          FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		         WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
		           AND (has_table_privilege(c.oid, 'INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER')
		                OR has_any_column_privilege(c.oid, 'INSERT, UPDATE, REFERENCES')))
	`).Scan(&readOnly, &super, &schemaCreate, &writableTables)
	if err != nil {
		return fmt.Errorf("vérification lecture seule impossible: %w", err)
	}
	if readOnly != "on" || super || schemaCreate || writableTables > 0 {
		return ErrWritableRole
	}
	return nil
}
