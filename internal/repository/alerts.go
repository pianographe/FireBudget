package repository

import (
	"context"
	"fmt"
)

// CreateAlert insère une alerte applicative (table alerts, jamais exposée par
// un endpoint de lecture pour l'instant — la refonte design en cours s'en
// chargera ; cette table existe depuis la migration 001, ce correctif du
// 2026-08-04 est le premier à réellement l'alimenter). payload est un
// document JSON déjà encodé (json.Marshal côté appelant), nil si aucune
// donnée structurée à joindre.
func (s *Store) CreateAlert(ctx context.Context, kind, severity, message string, payload []byte) error {
	var payloadArg any
	if len(payload) > 0 {
		payloadArg = payload
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO alerts (kind, severity, message, payload) VALUES ($1, $2, $3, $4)
	`, kind, severity, message, payloadArg)
	if err != nil {
		return fmt.Errorf("repository: création alerte: %w", err)
	}
	return nil
}
