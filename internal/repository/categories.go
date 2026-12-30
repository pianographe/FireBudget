package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/pianographe/firebudget/internal/models"
)

// pgForeignKeyViolation est le code SQLSTATE Postgres d'une violation de
// contrainte FK (23503) — cf. DeleteCategory.
const pgForeignKeyViolation = "23503"

// ErrCategoryNotFound est renvoyée quand un id de catégorie ne correspond à
// aucune ligne categories.
var ErrCategoryNotFound = errors.New("repository: catégorie introuvable")

// ErrCategoryInUse est renvoyée par DeleteCategory si la catégorie est encore
// référencée par au moins une transaction, une category_rules, ou une
// catégorie enfant (parent_id) — 409 côté handler, jamais une violation de
// contrainte FK brute remontée au client.
var ErrCategoryInUse = errors.New("repository: catégorie utilisée (transactions, règles ou sous-catégories rattachées)")

// CreateCategory insère une nouvelle catégorie. inter_entity n'est PAS
// paramétrable à la création (migration 013, correctif 2026-08-07) : seules
// remuneration/remuneration-recue le portent aujourd'hui, posées par
// migration — une catégorie créée via l'API reste inter_entity=false (défaut
// colonne), à éditer plus tard si un onglet réglages l'expose en écriture.
func (s *Store) CreateCategory(ctx context.Context, parentID *uuid.UUID, slug, name, kind string) (*models.Category, error) {
	var c models.Category
	err := s.pool.QueryRow(ctx, `
		INSERT INTO categories (parent_id, slug, name, kind) VALUES ($1, $2, $3, $4)
		RETURNING id, parent_id, slug, name, kind, inter_entity
	`, parentID, slug, name, kind).Scan(&c.ID, &c.ParentID, &c.Slug, &c.Name, &c.Kind, &c.InterEntity)
	if err != nil {
		return nil, fmt.Errorf("repository: création catégorie: %w", err)
	}
	return &c, nil
}

// ListCategories liste toutes les catégories (tri par nom).
func (s *Store) ListCategories(ctx context.Context) ([]models.Category, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, parent_id, slug, name, kind, inter_entity FROM categories ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste catégories: %w", err)
	}
	defer rows.Close()

	var out []models.Category
	for rows.Next() {
		var c models.Category
		if err := rows.Scan(&c.ID, &c.ParentID, &c.Slug, &c.Name, &c.Kind, &c.InterEntity); err != nil {
			return nil, fmt.Errorf("repository: scan catégorie: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetCategory lit une catégorie par id.
func (s *Store) GetCategory(ctx context.Context, id uuid.UUID) (*models.Category, error) {
	var c models.Category
	err := s.pool.QueryRow(ctx, `SELECT id, parent_id, slug, name, kind, inter_entity FROM categories WHERE id = $1`, id).
		Scan(&c.ID, &c.ParentID, &c.Slug, &c.Name, &c.Kind, &c.InterEntity)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCategoryNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture catégorie: %w", err)
	}
	return &c, nil
}

// GetCategoryBySlug résout une catégorie par son slug (ex. "virement-interne",
// posée par le seed 002) — utilisée par le détecteur de virements internes
// (internal/services/rules) pour résoudre la catégorie cible sans dépendre
// d'un id fixe en dur.
func (s *Store) GetCategoryBySlug(ctx context.Context, slug string) (*models.Category, error) {
	var c models.Category
	err := s.pool.QueryRow(ctx, `SELECT id, parent_id, slug, name, kind, inter_entity FROM categories WHERE slug = $1`, slug).
		Scan(&c.ID, &c.ParentID, &c.Slug, &c.Name, &c.Kind, &c.InterEntity)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCategoryNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture catégorie par slug: %w", err)
	}
	return &c, nil
}

// UpdateCategory met à jour name/kind (PATCH V2 — parent_id et slug restent
// IMMUABLES après création : le slug est une clé stable référencée par le
// seed et par le détecteur de virements internes (GetCategoryBySlug), et
// l'arborescence parent_id n'est pas exposée à l'édition dans ce jalon,
// choix délibéré pour éviter l'ambiguïté "champ omis" vs "champ remis à
// null" sur un PATCH JSON partiel portant sur une colonne nullable — cf.
// rapport de livraison). ErrCategoryNotFound si id est inconnu.
func (s *Store) UpdateCategory(ctx context.Context, id uuid.UUID, name, kind string) error {
	ct, err := s.pool.Exec(ctx, `UPDATE categories SET name = $2, kind = $3 WHERE id = $1`, id, name, kind)
	if err != nil {
		return fmt.Errorf("repository: mise à jour catégorie: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrCategoryNotFound
	}
	return nil
}

// DeleteCategory refuse la suppression (ErrCategoryInUse) si la catégorie est
// référencée par au moins une transaction, une category_rules, ou une
// sous-catégorie — jamais une 500 issue d'une violation de contrainte FK.
//
// F5 (revue adversariale du 2026-08-03) : check-puis-delete dans UNE SEULE
// transaction SQL (pas deux requêtes indépendantes comme avant) — ferme la
// fenêtre de course où une transaction/règle pourrait être rattachée à cette
// catégorie ENTRE la vérification et la suppression. Filet de sécurité
// supplémentaire : si le DELETE échoue quand même avec une violation de
// contrainte FK (23503 — ex. une race que même la transaction n'aurait pas
// empêchée sous un niveau d'isolation READ COMMITTED), l'erreur Postgres
// brute est traduite en ErrCategoryInUse plutôt que remontée telle quelle
// (jamais un 500 générique pour un cas qui a un sens métier clair).
func (s *Store) DeleteCategory(ctx context.Context, id uuid.UUID) (err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("repository: begin suppression catégorie: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	var inUse bool
	if err = tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM transactions WHERE category_id = $1)
		    OR EXISTS(SELECT 1 FROM category_rules WHERE category_id = $1)
		    OR EXISTS(SELECT 1 FROM categories WHERE parent_id = $1)
	`, id).Scan(&inUse); err != nil {
		err = fmt.Errorf("repository: vérification usage catégorie: %w", err)
		return err
	}
	if inUse {
		err = ErrCategoryInUse
		return err
	}

	ct, execErr := tx.Exec(ctx, `DELETE FROM categories WHERE id = $1`, id)
	if execErr != nil {
		var pgErr *pgconn.PgError
		if errors.As(execErr, &pgErr) && pgErr.Code == pgForeignKeyViolation {
			err = ErrCategoryInUse
			return err
		}
		err = fmt.Errorf("repository: suppression catégorie: %w", execErr)
		return err
	}
	if ct.RowsAffected() == 0 {
		err = ErrCategoryNotFound
		return err
	}

	if err = tx.Commit(ctx); err != nil {
		err = fmt.Errorf("repository: commit suppression catégorie: %w", err)
		return err
	}
	return nil
}
