package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pianographe/firebudget/internal/models"
)

// ErrEntityNotFound est renvoyée par GetEntityBySlug si aucune entité ne
// porte ce slug.
var ErrEntityNotFound = errors.New("repository: entité introuvable")

// GetEntityBySlug résout un slug d'entité ("perso", "sasu") vers son UUID.
// Utilisé par POST /api/v1/connections (entity_slug dans le corps).
func (s *Store) GetEntityBySlug(ctx context.Context, slug string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT id FROM entities WHERE slug = $1`, slug).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrEntityNotFound
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("repository: lecture entité %q: %w", slug, err)
	}
	return id, nil
}

// ListEntities liste toutes les entités patrimoniales (V3 : "perso" et
// "sasu", posées par le seed 001 — jamais d'autre flux de création dans
// l'app) — utilisé par internal/services/networth.Compute pour itérer
// "par entité + consolidé".
func (s *Store) ListEntities(ctx context.Context) ([]models.Entity, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, slug, name, kind, created_at FROM entities ORDER BY slug`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste entités: %w", err)
	}
	defer rows.Close()

	var out []models.Entity
	for rows.Next() {
		var e models.Entity
		if err := rows.Scan(&e.ID, &e.Slug, &e.Name, &e.Kind, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("repository: scan entité: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
