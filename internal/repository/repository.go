// Package repository est la couche d'accès PostgreSQL de fire (pattern
// conventions API §1.5), alignée sur le schéma
// internal/database/migrations/001_initial_schema.sql. V1 n'exerce que le
// périmètre bancaire (entities en lecture, eb_connections, eb_authorizations,
// accounts, transactions, balance_snapshots, job_runs) — les autres tables
// (budget, FIRE, énergie...) restent posées en placeholder pour un jalon
// ultérieur.
//
// Store regroupe toutes les méthodes sur un seul récepteur (plutôt qu'une
// interface par domaine) : fire est un service mono-instance à un seul
// consommateur (le serveur HTTP lui-même), la sur-abstraction n'apporterait
// rien. Les packages appelants (internal/services/sync,
// internal/handlers/banking.go) déclarent leurs PROPRES interfaces étroites
// (uniquement les méthodes dont ils ont besoin), que *Store satisfait
// structurellement — ça garde le duck-typing idiomatique Go pour les tests
// (fakes en mémoire) sans complexifier ce package.
package repository

import (
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store encapsule le pool de connexions PostgreSQL et porte toutes les
// méthodes d'accès aux données de fire V1.
type Store struct {
	pool *pgxpool.Pool
}

// New construit un Store à partir d'un pool de connexions déjà établi (cf.
// internal/database.DB.Pool).
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}
