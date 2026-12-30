// Package database fournit la connexion PostgreSQL (pgx/v5) et la gestion des
// migrations embarquées pour fire.
package database

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DB encapsule un pool de connexions PostgreSQL.
type DB struct {
	Pool *pgxpool.Pool
}

// Connect établit un pool de connexions vers PostgreSQL et vérifie qu'il répond
// (Ping). N'effectue AUCUNE tentative de reconnexion : c'est ConnectWithRetry,
// appelé au démarrage, qui porte la politique de retry/backoff.
func Connect(ctx context.Context, dsn string) (*DB, error) {
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse DSN: %w", err)
	}

	config.MaxConns = 10
	if v := strings.TrimSpace(os.Getenv("FIRE_DB_MAX_CONNS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 200 {
			config.MaxConns = int32(n)
		}
	}
	config.MinConns = 2
	config.MaxConnLifetime = 5 * time.Minute
	config.MaxConnIdleTime = 1 * time.Minute
	config.HealthCheckPeriod = 1 * time.Minute

	if config.ConnConfig.RuntimeParams == nil {
		config.ConnConfig.RuntimeParams = map[string]string{}
	}
	if _, ok := config.ConnConfig.RuntimeParams["statement_timeout"]; !ok {
		config.ConnConfig.RuntimeParams["statement_timeout"] = "15000" // ms
	}

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	slog.Info("database connected", "max_conns", config.MaxConns, "min_conns", config.MinConns)
	return &DB{Pool: pool}, nil
}

// RetryBackoff est la séquence d'attente entre tentatives de ConnectWithRetry :
// 1 essai immédiat puis 5 nouvelles tentatives espacées par ce backoff
// (2s/4s/8s/16s/32s), soit 6 tentatives de connexion au total avant abandon.
var RetryBackoff = []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second}

// ConnectWithRetry tente Connect une première fois puis, en cas d'échec, jusqu'à
// len(RetryBackoff) nouvelles tentatives espacées par les délais de RetryBackoff.
// Ne retourne jamais d'erreur fatale au sens panique : si toutes les tentatives
// échouent (DSN vide y compris), elle renvoie (nil, err) et l'appelant est censé
// démarrer en mode dégradé (Degraded.Database = true) plutôt que refuser de démarrer.
func ConnectWithRetry(ctx context.Context, dsn string, logger *slog.Logger) (*DB, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("DSN vide")
	}

	var lastErr error
	for attempt, delay := range append(RetryBackoff, 0) {
		if attempt > 0 {
			logger.Warn("connexion base échouée, nouvelle tentative", "attempt", attempt, "err", lastErr)
		}
		connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		db, err := Connect(connectCtx, dsn)
		cancel()
		if err == nil {
			return db, nil
		}
		lastErr = err
		if delay == 0 {
			break // dernière tentative : pas d'attente supplémentaire
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, fmt.Errorf("connexion base après %d tentatives: %w", len(RetryBackoff)+1, lastErr)
}

// Ping vérifie qu'une connexion du pool répond (sonde de readiness).
func (db *DB) Ping(ctx context.Context) error {
	return db.Pool.Ping(ctx)
}

// Close ferme le pool de connexions.
func (db *DB) Close() {
	db.Pool.Close()
	slog.Info("database connection closed")
}
