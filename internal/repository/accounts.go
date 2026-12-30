package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pianographe/firebudget/internal/models"
)

// ErrAccountNotFound est renvoyée quand un id de compte ne correspond à
// aucune ligne accounts.
var ErrAccountNotFound = errors.New("repository: compte introuvable")

// UpsertAccountByIBAN upserte un compte via la clé unique sur iban
// (uq_accounts_iban, index partiel WHERE iban IS NOT NULL) : c'est la clé de
// rattachement privilégiée dès qu'un IBAN est fourni (spec V1). Un compte
// déjà connu (ex. ressaisi manuellement, ou reconnecté après révocation) est
// simplement rattaché à la connexion courante — connection_id/eb_account_uid
// ET entity_id (F6, revue adversariale) sont mis à jour vers les valeurs
// actuelles : un IBAN déjà connu sous une autre entité (perso/SASU) doit
// suivre la connexion qui le rattache maintenant, pas rester figé sur
// l'ancienne entité.
//
// entityChanged indique si cet appel a RÉELLEMENT changé l'entité de
// rattachement d'un compte déjà existant (jamais true pour une première
// insertion) — l'appelant journalise ce cas (cf. internal/handlers/banking.go).
// Lecture puis upsert en deux allers-retours (pas une seule requête CTE
// atomique) : une micro-fenêtre de course existe entre les deux, mais
// entityChanged n'est qu'informationnel (log), jamais une garantie de
// cohérence — acceptable pour ce signal.
func (s *Store) UpsertAccountByIBAN(ctx context.Context, entityID, connectionID uuid.UUID, ebAccountUID, name, iban, currency, kind string) (id uuid.UUID, entityChanged bool, err error) {
	var previousEntityID *uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT entity_id FROM accounts WHERE iban = $1`, iban).Scan(&previousEntityID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, fmt.Errorf("repository: lecture entité existante par IBAN: %w", err)
	}

	err = s.pool.QueryRow(ctx, `
		INSERT INTO accounts (entity_id, connection_id, eb_account_uid, name, iban, currency, kind)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (iban) WHERE iban IS NOT NULL
		DO UPDATE SET connection_id = EXCLUDED.connection_id,
		              eb_account_uid = EXCLUDED.eb_account_uid,
		              name = EXCLUDED.name,
		              currency = EXCLUDED.currency,
		              entity_id = EXCLUDED.entity_id
		RETURNING id
	`, entityID, connectionID, ebAccountUID, name, iban, currency, kind).Scan(&id)
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("repository: upsert compte par IBAN: %w", err)
	}

	entityChanged = previousEntityID != nil && *previousEntityID != entityID
	return id, entityChanged, nil
}

// UpsertAccountByConnUID upserte un compte sans IBAN, via la clé unique
// (connection_id, eb_account_uid) (uq_accounts_connection_eb_uid) — repli
// spec quand la banque ne renvoie pas d'IBAN pour ce compte.
func (s *Store) UpsertAccountByConnUID(ctx context.Context, entityID, connectionID uuid.UUID, ebAccountUID, name, currency, kind string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `
		INSERT INTO accounts (entity_id, connection_id, eb_account_uid, name, currency, kind)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (connection_id, eb_account_uid)
		DO UPDATE SET name = EXCLUDED.name, currency = EXCLUDED.currency
		RETURNING id
	`, entityID, connectionID, ebAccountUID, name, currency, kind).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("repository: upsert compte par (connection_id, eb_account_uid): %w", err)
	}
	return id, nil
}

// ListAccountsByConnection liste les comptes ACTIFS rattachés à une connexion
// (ordre alphabétique) — utilisé par la synchronisation (un compte à la
// fois). is_active EXCLUT à la fois les comptes détachés (DeleteConnectionCascade)
// et les comptes miroirs (correctif 2026-08-07, "compte-miroir Bourso" :
// is_mirror=TRUE est TOUJOURS accompagné de is_active=FALSE, cf. migration
// 012) — la sync ne doit JAMAIS interroger l'API bancaire pour un compte qui
// ne fait que répliquer un autre compte de la même connexion.
func (s *Store) ListAccountsByConnection(ctx context.Context, connectionID uuid.UUID) ([]models.Account, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, entity_id, connection_id, COALESCE(eb_account_uid, ''), name,
		       COALESCE(iban, ''), currency, kind, is_active, is_mirror, created_at
		FROM accounts WHERE connection_id = $1 AND is_active ORDER BY name
	`, connectionID)
	if err != nil {
		return nil, fmt.Errorf("repository: liste comptes actifs de la connexion: %w", err)
	}
	defer rows.Close()
	return scanAccounts(rows)
}

// ListAccounts liste TOUS les comptes, actifs et inactifs confondus (tri par
// nom) — GET /api/v1/accounts, alimente le filtre "compte" du front
// /transactions (spec 2026-08-07 : la liste /transactions continue de tout
// montrer, y compris un compte miroir purgé, si jamais réactivé un jour —
// seuls les AGRÉGATS excluent les comptes inactifs, jamais ce catalogue).
func (s *Store) ListAccounts(ctx context.Context) ([]models.Account, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, entity_id, connection_id, COALESCE(eb_account_uid, ''), name,
		       COALESCE(iban, ''), currency, kind, is_active, is_mirror, created_at
		FROM accounts ORDER BY name
	`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste comptes: %w", err)
	}
	defer rows.Close()
	return scanAccounts(rows)
}

func scanAccounts(rows pgx.Rows) ([]models.Account, error) {
	var out []models.Account
	for rows.Next() {
		var a models.Account
		if err := rows.Scan(
			&a.ID, &a.EntityID, &a.ConnectionID, &a.EBAccountUID, &a.Name,
			&a.IBAN, &a.Currency, &a.Kind, &a.IsActive, &a.IsMirror, &a.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("repository: scan compte: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetAccount lit un compte par id.
func (s *Store) GetAccount(ctx context.Context, id uuid.UUID) (*models.Account, error) {
	var a models.Account
	err := s.pool.QueryRow(ctx, `
		SELECT id, entity_id, connection_id, COALESCE(eb_account_uid, ''), name,
		       COALESCE(iban, ''), currency, kind, is_active, is_mirror, created_at
		FROM accounts WHERE id = $1
	`, id).Scan(&a.ID, &a.EntityID, &a.ConnectionID, &a.EBAccountUID, &a.Name, &a.IBAN, &a.Currency, &a.Kind, &a.IsActive, &a.IsMirror, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture compte: %w", err)
	}
	return &a, nil
}

// UpdateAccountName (2026-08-06, LOT B) renomme un compte — PATCH
// /api/v1/accounts/{id}, renommage convivial depuis /reglages (le nom brut
// renvoyé par la banque, ex. "LIVRET A 00001234567", n'est pas toujours
// lisible). ErrAccountNotFound si id est inconnu.
func (s *Store) UpdateAccountName(ctx context.Context, id uuid.UUID, name string) error {
	ct, err := s.pool.Exec(ctx, `UPDATE accounts SET name = $2 WHERE id = $1`, id, name)
	if err != nil {
		return fmt.Errorf("repository: renommage compte: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return ErrAccountNotFound
	}
	return nil
}

// UpdateAccountCurrency corrige la devise d'un compte (bug prod 2026-08-03,
// BoursoBank : le champ devise du cash account Enable Banking arrive parfois
// vide ou "XXX" — code placeholder, pas une vraie devise ISO 4217). Appelée
// UNIQUEMENT par internal/services/sync une fois qu'une devise réelle a pu
// être déduite (première balance, à défaut première transaction) — jamais
// pour écraser une devise déjà correcte.
func (s *Store) UpdateAccountCurrency(ctx context.Context, accountID uuid.UUID, currency string) error {
	_, err := s.pool.Exec(ctx, `UPDATE accounts SET currency = $2 WHERE id = $1`, accountID, currency)
	if err != nil {
		return fmt.Errorf("repository: mise à jour devise compte: %w", err)
	}
	return nil
}

// MaxBookingDate renvoie la plus récente booking_date connue pour un compte
// (nil si aucune transaction) — utilisé pour calculer la fenêtre de sync
// incrémentale (spec : max(booking_date) - 7j de recouvrement).
func (s *Store) MaxBookingDate(ctx context.Context, accountID uuid.UUID) (*time.Time, error) {
	var t *time.Time
	// booked SEULEMENT : les pending sont volatils (supprimés/réinsérés à
	// chaque sync) et Bourso en poste à date FUTURE (ex. frais de prélèvement
	// impayé annoncés à J+11) — un pending futur poussait la fenêtre
	// incrémentale dans le futur (422 DATE_FROM_IN_FUTURE, vécu 2026-08-06),
	// et un clamp seul aurait pu créer un trou entre le dernier booked réel
	// et la veille. La fenêtre se calcule sur l'historique STABLE.
	err := s.pool.QueryRow(ctx, `SELECT MAX(booking_date) FROM transactions WHERE account_id = $1 AND status = 'booked'`, accountID).Scan(&t)
	if err != nil {
		return nil, fmt.Errorf("repository: max booking_date: %w", err)
	}
	return t, nil
}

func (s *Store) MarkAccountMirror(ctx context.Context, id uuid.UUID) error {
	ct, err := s.pool.Exec(ctx, "UPDATE accounts SET is_mirror=TRUE,is_active=FALSE WHERE id=$1", id)
	if err == nil && ct.RowsAffected() == 0 {
		return ErrAccountNotFound
	}
	return err
}
