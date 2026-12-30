package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pianographe/firebudget/internal/models"
)

// ErrCategoryRuleNotFound est renvoyée quand un id de règle ne correspond à
// aucune ligne category_rules.
var ErrCategoryRuleNotFound = errors.New("repository: règle de catégorisation introuvable")

// categoryRuleColumns est la liste de colonnes partagée par toutes les
// requêtes SELECT de ce fichier — évite la divergence entre ListCategoryRules/
// ListActiveCategoryRules/GetCategoryRule.
const categoryRuleColumns = `
	id, priority, category_id, COALESCE(counterparty_pattern, ''), COALESCE(description_pattern, ''),
	amount_min, amount_max, account_id, entity_id, is_active, hit_count, created_at
`

func scanCategoryRule(row pgx.Row) (*models.CategoryRule, error) {
	var r models.CategoryRule
	var amountMin, amountMax *string
	if err := row.Scan(
		&r.ID, &r.Priority, &r.CategoryID, &r.CounterpartyPattern, &r.DescriptionPattern,
		&amountMin, &amountMax, &r.AccountID, &r.EntityID, &r.IsActive, &r.HitCount, &r.CreatedAt,
	); err != nil {
		return nil, err
	}
	r.AmountMin, r.AmountMax = amountMin, amountMax
	return &r, nil
}

// CreateCategoryRule insère une nouvelle règle.
func (s *Store) CreateCategoryRule(ctx context.Context, r models.CategoryRule) (*models.CategoryRule, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO category_rules (priority, category_id, counterparty_pattern, description_pattern,
		                             amount_min, amount_max, account_id, entity_id, is_active)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+categoryRuleColumns,
		r.Priority, r.CategoryID, nullIfEmpty(r.CounterpartyPattern), nullIfEmpty(r.DescriptionPattern),
		r.AmountMin, r.AmountMax, r.AccountID, r.EntityID, r.IsActive,
	)
	out, err := scanCategoryRule(row)
	if err != nil {
		return nil, fmt.Errorf("repository: création règle: %w", err)
	}
	return out, nil
}

// ListCategoryRules liste TOUTES les règles (actives ou non), triées par
// priorité croissante — vue d'ensemble pour /reglages.
func (s *Store) ListCategoryRules(ctx context.Context) ([]models.CategoryRule, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+categoryRuleColumns+` FROM category_rules ORDER BY priority, created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste règles: %w", err)
	}
	defer rows.Close()
	return scanCategoryRules(rows)
}

// ListActiveCategoryRules liste les règles actives, triées par
// (priority ASC, created_at ASC, id ASC) — ordre total déterministe consommé
// par rules.Apply (qui re-trie défensivement par priority seule, cf.
// rules.go, mais s'appuie sur cet ordre stable pour les égalités de priorité).
func (s *Store) ListActiveCategoryRules(ctx context.Context) ([]models.CategoryRule, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+categoryRuleColumns+` FROM category_rules WHERE is_active ORDER BY priority, created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste règles actives: %w", err)
	}
	defer rows.Close()
	return scanCategoryRules(rows)
}

func scanCategoryRules(rows pgx.Rows) ([]models.CategoryRule, error) {
	var out []models.CategoryRule
	for rows.Next() {
		r, err := scanCategoryRule(rows)
		if err != nil {
			return nil, fmt.Errorf("repository: scan règle: %w", err)
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// GetCategoryRule lit une règle par id.
func (s *Store) GetCategoryRule(ctx context.Context, id uuid.UUID) (*models.CategoryRule, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+categoryRuleColumns+` FROM category_rules WHERE id = $1`, id)
	out, err := scanCategoryRule(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCategoryRuleNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture règle: %w", err)
	}
	return out, nil
}

// UpdateCategoryRule REMPLACE l'intégralité des critères de la règle id (pas
// un patch partiel champ-par-champ) : choix délibéré (V2) pour éviter
// l'ambiguïté "champ omis" vs "champ explicitement remis à null" sur des
// colonnes nullable (counterparty_pattern, amount_min...) — cohérent avec
// l'usage attendu (formulaire d'édition complet dans /reglages, cf.
// POST/PATCH côté handler qui décodent la même forme de corps). Ne touche
// PAS hit_count (compteur, jamais réinitialisé par une édition manuelle —
// seul un replay complet le remet à zéro, cf. ResetAllRuleHitCounts).
// ErrCategoryRuleNotFound si id est inconnu.
func (s *Store) UpdateCategoryRule(ctx context.Context, id uuid.UUID, r models.CategoryRule) error {
	ct, err := s.pool.Exec(ctx, `
		UPDATE category_rules
		SET priority = $2, category_id = $3, counterparty_pattern = $4, description_pattern = $5,
		    amount_min = $6, amount_max = $7, account_id = $8, entity_id = $9, is_active = $10
		WHERE id = $1
	`, id, r.Priority, r.CategoryID, nullIfEmpty(r.CounterpartyPattern), nullIfEmpty(r.DescriptionPattern),
		r.AmountMin, r.AmountMax, r.AccountID, r.EntityID, r.IsActive,
	)
	if err != nil {
		return fmt.Errorf("repository: mise à jour règle: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrCategoryRuleNotFound
	}
	return nil
}

// DeleteCategoryRule supprime une règle. Les transactions déjà catégorisées
// par cette règle gardent leur category_id (categories.rule_id référence la
// règle sans ON DELETE CASCADE au niveau schéma — le champ transactions.rule_id
// n'a pas de FK stricte, cf. migration 001, donc aucune erreur de contrainte
// ici) : supprimer une règle n'efface JAMAIS rétroactivement une
// catégorisation déjà posée, seul un futur replay peut la remettre en jeu.
func (s *Store) DeleteCategoryRule(ctx context.Context, id uuid.UUID) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM category_rules WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("repository: suppression règle: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrCategoryRuleNotFound
	}
	return nil
}

// IncrementRuleHitCounts incrémente hit_count de PLUSIEURS règles EN UNE
// SEULE requête SQL (spec V2 : "hit_count incrémenté en batch après
// application, pas par tx") via unnest — jamais un UPDATE par transaction
// catégorisée par une règle.
func (s *Store) IncrementRuleHitCounts(ctx context.Context, counts map[uuid.UUID]int64) error {
	if len(counts) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(counts))
	deltas := make([]int64, 0, len(counts))
	for id, n := range counts {
		ids = append(ids, id)
		deltas = append(deltas, n)
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE category_rules AS cr
		SET hit_count = cr.hit_count + u.delta
		FROM (SELECT * FROM unnest($1::uuid[], $2::bigint[]) AS t(id, delta)) AS u
		WHERE cr.id = u.id
	`, ids, deltas)
	if err != nil {
		return fmt.Errorf("repository: incrément hit_count en lot: %w", err)
	}
	return nil
}

// ReplaySetRuleHitCounts POSE la valeur EXACTE de hit_count pour TOUTES les
// règles (0 pour celles absentes de counts, la valeur de counts[id] pour les
// autres) EN UNE SEULE transaction SQL — remplace un "reset puis incrément"
// en deux étapes séparées (F6, revue adversariale du 2026-08-03) :
//
//   - AVANT : Processor.replay appelait ResetAllRuleHitCounts (hit_count=0
//     partout) EN TÊTE de son traitement, PUIS IncrementRuleHitCounts à la
//     fin — si le replay échouait entre les deux (ex. panne réseau DB,
//     catégorie "virement-interne" manquante...), hit_count restait à 0
//     pour TOUTES les règles, un état pire que celui d'avant le replay raté.
//   - MAINTENANT : cette méthode n'est appelée par internal/services/rules.Processor
//     QU'UNE FOIS tout le reste du replay a réussi (dernière étape du chemin
//     de succès) — un replay qui échoue n'appelle jamais cette méthode,
//     hit_count reste inchangé, exactement comme avant la tentative.
//
// Une seule transaction SQL en interne (reset + pose ciblée) : jamais de
// fenêtre où hit_count serait visible à 0 pour une règle qui va recevoir sa
// vraie valeur juste après.
func (s *Store) ReplaySetRuleHitCounts(ctx context.Context, counts map[uuid.UUID]int64) (err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("repository: begin pose hit_count replay: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if _, err = tx.Exec(ctx, `UPDATE category_rules SET hit_count = 0`); err != nil {
		err = fmt.Errorf("repository: remise à zéro hit_count replay: %w", err)
		return err
	}
	if len(counts) > 0 {
		ids := make([]uuid.UUID, 0, len(counts))
		values := make([]int64, 0, len(counts))
		for id, n := range counts {
			ids = append(ids, id)
			values = append(values, n)
		}
		if _, err = tx.Exec(ctx, `
			UPDATE category_rules AS cr
			SET hit_count = u.value
			FROM (SELECT * FROM unnest($1::uuid[], $2::bigint[]) AS t(id, value)) AS u
			WHERE cr.id = u.id
		`, ids, values); err != nil {
			err = fmt.Errorf("repository: pose hit_count replay en lot: %w", err)
			return err
		}
	}

	if err = tx.Commit(ctx); err != nil {
		err = fmt.Errorf("repository: commit pose hit_count replay: %w", err)
		return err
	}
	return nil
}

func (s *Store) ExportCategoryRules(ctx context.Context) ([]models.CategoryRuleTransfer, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.priority,c.slug,r.counterparty_pattern,r.description_pattern,
 r.amount_min::text,r.amount_max::text,e.slug,r.account_id FROM category_rules r
 JOIN categories c ON c.id=r.category_id LEFT JOIN entities e ON e.id=r.entity_id
 ORDER BY r.priority,r.created_at,r.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[models.CategoryRuleTransfer])
}

var ErrRuleReference = errors.New("catégorie, entité ou compte introuvable")

func (s *Store) ImportCategoryRules(ctx context.Context, rules []models.CategoryRuleTransfer) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	// Sérialise les imports pour que deux requêtes simultanées ne créent pas de doublon.
	if _, err = tx.Exec(ctx, "LOCK TABLE category_rules IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return 0, err
	}
	created := 0
	for _, r := range rules {
		var inserted bool
		err = tx.QueryRow(ctx, `WITH input AS (
 SELECT $1::int priority,c.id category_id,$3::text counterparty_pattern,$4::text description_pattern,
 $5::numeric(14,2) amount_min,$6::numeric(14,2) amount_max,e.id entity_id,a.id account_id
 FROM categories c LEFT JOIN entities e ON e.slug=$7 LEFT JOIN accounts a ON a.id=$8
 WHERE c.slug=$2 AND ($7::text IS NULL OR e.id IS NOT NULL) AND ($8::uuid IS NULL OR a.id IS NOT NULL)
 ), added AS (
 INSERT INTO category_rules(priority,category_id,counterparty_pattern,description_pattern,amount_min,amount_max,entity_id,account_id)
 SELECT i.* FROM input i WHERE NOT EXISTS (
 SELECT FROM category_rules r WHERE r.priority=i.priority AND r.category_id=i.category_id
 AND (r.counterparty_pattern,r.description_pattern,r.amount_min,r.amount_max,r.entity_id,r.account_id)
 IS NOT DISTINCT FROM (i.counterparty_pattern,i.description_pattern,i.amount_min,i.amount_max,i.entity_id,i.account_id))
 RETURNING id)
 SELECT EXISTS(SELECT FROM added) FROM input`, r.Priority, r.CategorySlug, r.CounterpartyPattern, r.DescriptionPattern, r.AmountMin, r.AmountMax, r.EntitySlug, r.AccountID).Scan(&inserted)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrRuleReference
		}
		if err != nil {
			return 0, err
		}
		if inserted {
			created++
		}
	}
	return created, tx.Commit(ctx)
}
