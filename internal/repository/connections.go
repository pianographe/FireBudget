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

// ErrConnectionNotFound est renvoyée quand un id de connexion ne correspond à
// aucune ligne eb_connections.
var ErrConnectionNotFound = errors.New("repository: connexion introuvable")

// ErrAuthorizationNotFound est renvoyée par GetAuthorizationByState si aucun
// state ne correspond (state inconnu ou jamais émis par fire — ne JAMAIS
// distinguer ce cas d'un state falsifié dans la réponse HTTP, cf. handler
// callback : les deux valent le même 302 générique).
var ErrAuthorizationNotFound = errors.New("repository: autorisation introuvable")

// CreateConnection insère une nouvelle eb_connections en status "pending".
func (s *Store) CreateConnection(ctx context.Context, entityID uuid.UUID, aspspName, aspspCountry string) (*models.EBConnection, error) {
	var c models.EBConnection
	err := s.pool.QueryRow(ctx, `
		INSERT INTO eb_connections (entity_id, aspsp_name, aspsp_country, status)
		VALUES ($1, $2, $3, 'pending')
		RETURNING id, entity_id, aspsp_name, aspsp_country, COALESCE(display_name, ''),
		          status, valid_until, authorized_at, last_sync_at, COALESCE(last_error, ''),
		          created_at, updated_at
	`, entityID, aspspName, aspspCountry).Scan(
		&c.ID, &c.EntityID, &c.ASPSPName, &c.ASPSPCountry, &c.DisplayName,
		&c.Status, &c.ValidUntil, &c.AuthorizedAt, &c.LastSyncAt, &c.LastError,
		&c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("repository: création connexion: %w", err)
	}
	return &c, nil
}

// CreateAuthorization insère le jeton d'état (state) du flux de consentement
// en cours pour connectionID, avec l'échéance expiresAt (spec : now+15min).
func (s *Store) CreateAuthorization(ctx context.Context, connectionID uuid.UUID, state string, expiresAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO eb_authorizations (connection_id, state, expires_at)
		VALUES ($1, $2, $3)
	`, connectionID, state, expiresAt)
	if err != nil {
		return fmt.Errorf("repository: création autorisation: %w", err)
	}
	return nil
}

// GetAuthorizationByState résout un state reçu sur le callback OAuth vers son
// enregistrement eb_authorizations. Ne filtre PAS ici sur expiré/consommé :
// c'est à l'appelant (handler callback) de faire ces vérifications
// explicitement, pour pouvoir distinguer les trois cas dans ses logs internes
// même si la réponse HTTP au navigateur reste le même 302 générique.
func (s *Store) GetAuthorizationByState(ctx context.Context, state string) (*models.EBAuthorization, error) {
	var a models.EBAuthorization
	err := s.pool.QueryRow(ctx, `
		SELECT id, connection_id, state, expires_at, consumed_at
		FROM eb_authorizations WHERE state = $1
	`, state).Scan(&a.ID, &a.ConnectionID, &a.State, &a.ExpiresAt, &a.ConsumedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAuthorizationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture autorisation: %w", err)
	}
	return &a, nil
}

// ConsumeAuthorization marque ATOMIQUEMENT l'autorisation comme consommée
// (consumed_at = maintenant) — le WHERE consumed_at IS NULL fait de cet
// UPDATE le point de synchronisation unique entre deux requêtes concurrentes
// sur le même state (M1, revue adversariale) : PostgreSQL sérialise les
// UPDATE concurrents sur la même ligne, donc une seule des deux requêtes peut
// voir consumed_at IS NULL au moment où elle s'exécute et affecter une ligne
// (RowsAffected()==1) — la ou les autres affectent 0 ligne, quel que soit
// l'ordre d'arrivée. Renvoie true si CETTE requête a gagné la course.
func (s *Store) ConsumeAuthorization(ctx context.Context, id uuid.UUID) (bool, error) {
	ct, err := s.pool.Exec(ctx, `UPDATE eb_authorizations SET consumed_at = NOW() WHERE id = $1 AND consumed_at IS NULL`, id)
	if err != nil {
		return false, fmt.Errorf("repository: consommation autorisation: %w", err)
	}
	return ct.RowsAffected() == 1, nil
}

// ActivateConnection marque la connexion comme active après création de
// session EB réussie : stocke le session_id chiffré, l'échéance de
// consentement renvoyée par la banque, authorized_at = maintenant, et efface
// tout last_error résiduel d'une tentative précédente.
func (s *Store) ActivateConnection(ctx context.Context, id uuid.UUID, sessionIDEnc []byte, validUntil time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE eb_connections
		SET status = 'active', eb_session_id_enc = $2, valid_until = $3,
		    authorized_at = NOW(), last_error = NULL, updated_at = NOW()
		WHERE id = $1
	`, id, sessionIDEnc, validUntil)
	if err != nil {
		return fmt.Errorf("repository: activation connexion: %w", err)
	}
	return nil
}

// SetConnectionStatus positionne status et last_error (vide = pas d'erreur,
// stocké NULL). Utilisé par le handler DELETE pour "revoked" — PAS par le
// sync sur un échec, qui passe désormais par RecordConnectionSyncFailure
// (2026-08-04) pour tenir le compteur d'échecs consécutifs et le marqueur de
// retry en même temps que le statut.
func (s *Store) SetConnectionStatus(ctx context.Context, id uuid.UUID, status, lastError string) error {
	var lastErrorArg any
	if lastError != "" {
		lastErrorArg = lastError
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE eb_connections SET status = $2, last_error = $3, updated_at = NOW() WHERE id = $1
	`, id, status, lastErrorArg)
	if err != nil {
		return fmt.Errorf("repository: mise à jour statut connexion: %w", err)
	}
	return nil
}

// RecordConnectionSyncFailure (2026-08-04, robustesse sync) enregistre
// l'échec d'une synchronisation : statut ("error" ou "expired"), last_error,
// et le marqueur retryable classifié par l'appelant (cf.
// internal/services/sync : true UNIQUEMENT pour une erreur HTTP Enable
// Banking transitoire, 4xx/5xx hors 401/403 — jamais pour une session
// expirée ni pour une erreur non-EB comme une panne DB). sync_failure_count
// est incrémenté ATOMIQUEMENT (RETURNING la valeur après incrément) : c'est
// ce compteur qui permet à l'appelant de décider d'abandonner après 3 échecs
// consécutifs (cf. GiveUpConnectionRetry) sans avoir à relire la ligne.
func (s *Store) RecordConnectionSyncFailure(ctx context.Context, id uuid.UUID, status, lastError string, retryable bool) (failureCount int, err error) {
	var lastErrorArg any
	if lastError != "" {
		lastErrorArg = lastError
	}
	err = s.pool.QueryRow(ctx, `
		UPDATE eb_connections
		SET status = $2, last_error = $3, sync_retryable = $4,
		    sync_failure_count = sync_failure_count + 1, updated_at = NOW()
		WHERE id = $1
		RETURNING sync_failure_count
	`, id, status, lastErrorArg, retryable).Scan(&failureCount)
	if err != nil {
		return 0, fmt.Errorf("repository: enregistrement échec sync connexion: %w", err)
	}
	return failureCount, nil
}

// GiveUpConnectionRetry (2026-08-04) sort une connexion du périmètre de la
// sync automatique après 3 échecs consécutifs (sync_retryable -> false),
// SANS changer son status ("error" reste "error") ni son last_error (déjà à
// jour depuis le dernier RecordConnectionSyncFailure) — seule l'éligibilité
// au retry automatique change. Réactivation ensuite uniquement manuelle.
func (s *Store) GiveUpConnectionRetry(ctx context.Context, id uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `UPDATE eb_connections SET sync_retryable = false, updated_at = NOW() WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("repository: abandon retry connexion: %w", err)
	}
	return nil
}

// MarkConnectionSyncSuccess (2026-08-04) remet une connexion à l'état sain
// après une synchronisation réussie : status="active", last_error purgé,
// compteur d'échecs et marqueur de retry remis à zéro, last_sync_at mis à
// jour. Remplace l'ancien SetConnectionLastSync — appelé inconditionnellement
// sur tout succès (qu'il s'agisse d'une connexion déjà active ou d'une
// reprise après erreur transitoire retentée avec succès), donc toujours
// correct même si la connexion était déjà "active" (no-op sur status).
func (s *Store) MarkConnectionSyncSuccess(ctx context.Context, id uuid.UUID, syncedAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE eb_connections
		SET status = 'active', last_error = NULL, sync_retryable = false,
		    sync_failure_count = 0, last_sync_at = $2, updated_at = NOW()
		WHERE id = $1
	`, id, syncedAt)
	if err != nil {
		return fmt.Errorf("repository: marquage succès sync connexion: %w", err)
	}
	return nil
}

// GetConnection lit une connexion par id.
func (s *Store) GetConnection(ctx context.Context, id uuid.UUID) (*models.EBConnection, error) {
	var c models.EBConnection
	err := s.pool.QueryRow(ctx, `
		SELECT id, entity_id, aspsp_name, aspsp_country, COALESCE(display_name, ''),
		       status, eb_session_id_enc, valid_until, authorized_at, last_sync_at,
		       COALESCE(last_error, ''), sync_retryable, sync_failure_count, created_at, updated_at
		FROM eb_connections WHERE id = $1
	`, id).Scan(
		&c.ID, &c.EntityID, &c.ASPSPName, &c.ASPSPCountry, &c.DisplayName,
		&c.Status, &c.EBSessionIDEnc, &c.ValidUntil, &c.AuthorizedAt, &c.LastSyncAt,
		&c.LastError, &c.SyncRetryable, &c.SyncFailureCount, &c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrConnectionNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: lecture connexion: %w", err)
	}
	return &c, nil
}

// ListSyncableConnections (2026-08-04, ex-ListActiveConnections) renvoie les
// connexions à synchroniser lors d'une sync automatique (nocturne OU
// déclenchement manuel global bank_sync, cf. internal/services/sync) :
// toutes les "active", PLUS les "error" dont sync_retryable est vrai — une
// erreur HTTP Enable Banking transitoire (4xx/5xx hors 401/403) ne sort plus
// définitivement une connexion du périmètre de la sync jusqu'à réactivation
// manuelle (bug prod du 2026-08-04, CA/BoursoBank : deux incidents en 48h où
// l'erreur passagère se résolvait d'elle-même quelques heures plus tard).
// Une "error" non-retryable (ou "expired"/"revoked"/"pending") reste
// exclue, comme avant ce correctif.
func (s *Store) ListSyncableConnections(ctx context.Context) ([]models.EBConnection, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, entity_id, aspsp_name, aspsp_country, COALESCE(display_name, ''),
		       status, eb_session_id_enc, valid_until, authorized_at, last_sync_at,
		       COALESCE(last_error, ''), sync_retryable, sync_failure_count, created_at, updated_at
		FROM eb_connections
		WHERE status = 'active' OR (status = 'error' AND sync_retryable)
		ORDER BY created_at
	`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste connexions synchronisables: %w", err)
	}
	defer rows.Close()

	var out []models.EBConnection
	for rows.Next() {
		var c models.EBConnection
		if err := rows.Scan(
			&c.ID, &c.EntityID, &c.ASPSPName, &c.ASPSPCountry, &c.DisplayName,
			&c.Status, &c.EBSessionIDEnc, &c.ValidUntil, &c.AuthorizedAt, &c.LastSyncAt,
			&c.LastError, &c.SyncRetryable, &c.SyncFailureCount, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("repository: scan connexion synchronisable: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ConnectionSummary est une connexion enrichie du nombre de comptes rattachés
// — forme consommée par GET /api/v1/connections (front /reglages).
//
// AccountsWithHistoryCount (ajout du 2026-08-03, suppression définitive) :
// nombre de comptes de cette connexion qui ont au moins une transaction
// enregistrée — le front s'en sert pour annoncer, AVANT confirmation d'une
// suppression, combien de comptes seront détachés (historique préservé)
// contre combien seront supprimés (AccountsCount - AccountsWithHistoryCount,
// aucune transaction à perdre).
type ConnectionSummary struct {
	models.EBConnection
	AccountsCount            int `json:"accounts_count"`
	AccountsWithHistoryCount int `json:"accounts_with_history_count"`
}

// ListConnections renvoie toutes les connexions (tout statut confondu, plus
// récentes en premier) avec leur nombre de comptes rattachés.
func (s *Store) ListConnections(ctx context.Context) ([]ConnectionSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.entity_id, c.aspsp_name, c.aspsp_country, COALESCE(c.display_name, ''),
		       c.status, c.valid_until, c.authorized_at, c.last_sync_at, COALESCE(c.last_error, ''),
		       c.created_at, c.updated_at,
		       COUNT(a.id),
		       COUNT(a.id) FILTER (WHERE EXISTS (SELECT 1 FROM transactions t WHERE t.account_id = a.id))
		FROM eb_connections c
		LEFT JOIN accounts a ON a.connection_id = c.id
		GROUP BY c.id
		ORDER BY c.created_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("repository: liste connexions: %w", err)
	}
	defer rows.Close()

	var out []ConnectionSummary
	for rows.Next() {
		var cs ConnectionSummary
		if err := rows.Scan(
			&cs.ID, &cs.EntityID, &cs.ASPSPName, &cs.ASPSPCountry, &cs.DisplayName,
			&cs.Status, &cs.ValidUntil, &cs.AuthorizedAt, &cs.LastSyncAt, &cs.LastError,
			&cs.CreatedAt, &cs.UpdatedAt, &cs.AccountsCount, &cs.AccountsWithHistoryCount,
		); err != nil {
			return nil, fmt.Errorf("repository: scan résumé connexion: %w", err)
		}
		out = append(out, cs)
	}
	return out, rows.Err()
}

// DeleteConnectionCascade supprime DÉFINITIVEMENT une connexion et ses
// eb_authorizations (demande explicite de l’utilisateur : "supprimer la ligne,
// pas juste révoquer"). Principe produit — on ne perd JAMAIS d'historique
// financier : pour chaque compte rattaché,
//   - SANS transaction  -> supprimé (et ses balance_snapshots)
//   - AVEC transactions -> détaché (connection_id = NULL, is_active = false),
//     jamais supprimé
//
// Tout dans une seule transaction SQL. ErrConnectionNotFound si id est
// inconnu (le DELETE final affecterait sinon silencieusement 0 ligne).
func (s *Store) DeleteConnectionCascade(ctx context.Context, id uuid.UUID) (err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("repository: begin suppression connexion: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	var exists bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM eb_connections WHERE id = $1)`, id).Scan(&exists); err != nil {
		return fmt.Errorf("repository: vérification existence connexion: %w", err)
	}
	if !exists {
		err = ErrConnectionNotFound
		return err
	}

	rows, queryErr := tx.Query(ctx, `
		SELECT a.id, EXISTS(SELECT 1 FROM transactions t WHERE t.account_id = a.id)
		FROM accounts a WHERE a.connection_id = $1
	`, id)
	if queryErr != nil {
		err = fmt.Errorf("repository: liste comptes à traiter: %w", queryErr)
		return err
	}
	type acctToProcess struct {
		id      uuid.UUID
		hasTxns bool
	}
	var accounts []acctToProcess
	for rows.Next() {
		var a acctToProcess
		if scanErr := rows.Scan(&a.id, &a.hasTxns); scanErr != nil {
			rows.Close()
			err = fmt.Errorf("repository: scan compte à traiter: %w", scanErr)
			return err
		}
		accounts = append(accounts, a)
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		err = rowsErr
		return err
	}

	for _, a := range accounts {
		if a.hasTxns {
			if _, err = tx.Exec(ctx, `UPDATE accounts SET connection_id = NULL, is_active = false WHERE id = $1`, a.id); err != nil {
				err = fmt.Errorf("repository: détachement compte %s: %w", a.id, err)
				return err
			}
			continue
		}
		if _, err = tx.Exec(ctx, `DELETE FROM balance_snapshots WHERE account_id = $1`, a.id); err != nil {
			err = fmt.Errorf("repository: suppression balance_snapshots compte %s: %w", a.id, err)
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM accounts WHERE id = $1`, a.id); err != nil {
			err = fmt.Errorf("repository: suppression compte %s: %w", a.id, err)
			return err
		}
	}

	if _, err = tx.Exec(ctx, `DELETE FROM eb_authorizations WHERE connection_id = $1`, id); err != nil {
		err = fmt.Errorf("repository: suppression autorisations: %w", err)
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM eb_connections WHERE id = $1`, id); err != nil {
		err = fmt.Errorf("repository: suppression connexion: %w", err)
		return err
	}

	if err = tx.Commit(ctx); err != nil {
		err = fmt.Errorf("repository: commit suppression connexion: %w", err)
		return err
	}
	return nil
}

// CountActiveConnections sert fire_eb_connections_active.
func (s *Store) CountActiveConnections(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM eb_connections WHERE status = 'active'`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("repository: comptage connexions actives: %w", err)
	}
	return n, nil
}

// BankingStats ne sélectionne aucun identifiant de banque.
func (s *Store) BankingStats(ctx context.Context) (map[string]int, int64, error) {
	rows, err := s.pool.Query(ctx, `
 SELECT status, count(*), coalesce(extract(epoch from min(valid_until))::bigint,0)
 FROM eb_connections GROUP BY status`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	counts := map[string]int{}
	var earliest int64
	for rows.Next() {
		var status string
		var count int
		var expiry int64
		if err := rows.Scan(&status, &count, &expiry); err != nil {
			return nil, 0, err
		}
		counts[status] = count
		if (status == "active" || status == "expiring") && expiry > 0 && (earliest == 0 || expiry < earliest) {
			earliest = expiry
		}
	}
	return counts, earliest, rows.Err()
}

func (s *Store) ResetConnectionSyncFailure(ctx context.Context, id uuid.UUID) error {
	ct, err := s.pool.Exec(ctx, "UPDATE eb_connections SET sync_retryable=TRUE,sync_failure_count=0,updated_at=NOW() WHERE id=$1", id)
	if err == nil && ct.RowsAffected() == 0 {
		return ErrConnectionNotFound
	}
	return err
}
