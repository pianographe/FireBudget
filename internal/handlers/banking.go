// banking.go implémente le flow de consentement Enable Banking V1 : liste
// des ASPSP, création de connexion (démarrage du consentement), callback
// OAuth, révocation, liste des connexions.
package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pianographe/firebudget/internal/services/scheduler"

	"github.com/google/uuid"

	"github.com/pianographe/firebudget/apperror"
	"github.com/pianographe/firebudget/internal/config"
	"github.com/pianographe/firebudget/internal/middleware"
	"github.com/pianographe/firebudget/internal/repository"
	"github.com/pianographe/firebudget/internal/services/enablebanking"
)

// stateExpiry est la durée de validité d'un state de consentement en attente
// (spec : "expires_at = now+15min").
const stateExpiry = 15 * time.Minute

// consentValidityDays est le PLAFOND MAISON demandé à Enable Banking pour
// l'accès (spec initiale : "access.valid_until = now + 180 jours"). Certaines
// banques REJETTENT purement et simplement une demande au-delà de leur
// propre plafond au lieu de la raboter (vécu en prod le 2026-08-02, échec
// silencieux côté banque) — resolveConsentValidity borne donc cette valeur
// par le maximum_consent_validity de l'ASPSP quand il est connu (correctif
// défensif du 2026-08-03).
const consentValidityDays = 180

// degraded503 répond 503 SERVICE_DEGRADED si repo est nil (mode dégradé —
// base ou intégration bancaire indisponible) ; renvoie true si la requête a
// été traitée (l'appelant doit alors s'arrêter).
func degraded503(w http.ResponseWriter, r *http.Request, unavailable bool) bool {
	if !unavailable {
		return false
	}
	apperror.Write(w, apperror.New(apperror.KindInternal, "SERVICE_DEGRADED",
		"fonctionnalité bancaire indisponible (mode dégradé)", nil), middleware.RequestIDFrom(r.Context()))
	return true
}

// ListASPSPsHandler : GET /api/v1/banking/aspsps?country=FR.
func ListASPSPsHandler(client BankingEBClient, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, client == nil) {
			return
		}
		country := r.URL.Query().Get("country")
		if country == "" {
			country = "FR"
		}
		// Cache 24h côté client (cf. enablebanking.Client.ListASPSPsCached) :
		// c'est cet appel, fait pour peupler l'UI de /reglages, qui prime
		// aussi le cache consommé juste après par CreateConnectionHandler pour
		// résoudre maximum_consent_validity.
		aspsps, err := client.ListASPSPsCached(r.Context(), country)
		if err != nil {
			logger.Error("banking: liste ASPSP échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "ASPSPS_UNAVAILABLE",
				"liste des banques indisponible", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		writeData(w, aspsps)
	}
}

type createConnectionRequest struct {
	ASPSPName  string `json:"aspsp_name"`
	EntitySlug string `json:"entity_slug"`
	// PSUType est optionnel (spec 2026-08-03) : n'a d'effet que si l'ASPSP
	// supporte À LA FOIS "personal" et "business" (cf. resolvePSUType) —
	// ignoré si l'ASPSP n'en supporte qu'un seul, qui s'impose automatiquement.
	PSUType string `json:"psu_type,omitempty"`
}

type createConnectionResponse struct {
	AuthURL string `json:"auth_url"`
}

// CreateConnectionHandler : POST /api/v1/connections.
func CreateConnectionHandler(repo BankingRepo, client BankingEBClient, cfg *config.Config, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil || client == nil) {
			return
		}

		var req createConnectionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ASPSPName == "" || req.EntitySlug == "" {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_BODY",
				"aspsp_name et entity_slug requis", nil), requestID)
			return
		}

		ctx := r.Context()
		entityID, err := repo.GetEntityBySlug(ctx, req.EntitySlug)
		if err != nil {
			if errors.Is(err, repository.ErrEntityNotFound) {
				apperror.Write(w, apperror.New(apperror.KindBadRequest, "UNKNOWN_ENTITY",
					"entity_slug inconnu", nil), requestID)
				return
			}
			logger.Error("banking: résolution entité échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		const country = "FR" // fire ne gère que des ASPSP français en V1 (BoursoBank en premier)
		conn, err := repo.CreateConnection(ctx, entityID, req.ASPSPName, country)
		if err != nil {
			logger.Error("banking: création connexion échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		state, err := randomStateHex()
		if err != nil {
			logger.Error("banking: génération state échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}
		expiresAt := time.Now().Add(stateExpiry)
		if err := repo.CreateAuthorization(ctx, conn.ID, state, expiresAt); err != nil {
			logger.Error("banking: création autorisation échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		// ASPSP dispo via le cache 24h (déjà chargé par ListASPSPsHandler pour
		// l'UI) : une erreur ici n'empêche PAS de continuer, elle fait juste
		// retomber sur le plafond maison 180j (comportement V1 initial).
		aspsps, aspspErr := client.ListASPSPsCached(ctx, country)
		if aspspErr != nil {
			logger.Warn("banking: liste ASPSP indisponible pour résoudre le plafond de consentement, 180j par défaut", "aspsp", req.ASPSPName, "err", aspspErr)
			aspsps = nil
		}
		consentValidity, capped := resolveConsentValidity(aspsps, req.ASPSPName)
		logger.Info("banking: durée de consentement retenue", "aspsp", req.ASPSPName,
			"days", int(consentValidity/(24*time.Hour)), "capped_by_aspsp", capped)

		psuType := resolvePSUType(aspsps, req.ASPSPName, req.PSUType)
		logger.Info("banking: psu_type retenu", "aspsp", req.ASPSPName, "psu_type", psuType, "requested", req.PSUType)

		authResp, err := client.StartAuth(ctx, enablebanking.StartAuthRequest{
			ASPSP:       enablebanking.ASPSP{Name: req.ASPSPName, Country: country},
			State:       state,
			RedirectURL: cfg.EBRedirectURL,
			Access: enablebanking.Access{
				ValidUntil:   time.Now().Add(consentValidity).Format(time.RFC3339),
				Balances:     true,
				Transactions: true,
			},
			PSUType: psuType,
		})
		if err != nil {
			logger.Error("banking: démarrage autorisation EB échoué", "aspsp", req.ASPSPName, "err", err)
			if setErr := repo.SetConnectionStatus(ctx, conn.ID, "error", "démarrage autorisation Enable Banking échoué"); setErr != nil {
				logger.Error("banking: mise à jour statut connexion échouée", "err", setErr)
			}
			apperror.Write(w, apperror.New(apperror.KindInternal, "EB_START_AUTH_FAILED",
				"démarrage de l'autorisation bancaire échoué", err), requestID)
			return
		}

		writeData(w, createConnectionResponse{AuthURL: authResp.URL})
	}
}

// resolveConsentValidity choisit la durée de consentement à demander à
// Enable Banking : min(consentValidityDays, maximum_consent_validity de
// l'ASPSP nommé aspspName si présent et positif dans aspsps). Fonction PURE
// (aucun I/O) exprès, pour rester testable sans mock — cf. banking_test.go.
//
// capped indique si le plafond ASPSP a réellement réduit la valeur (pour le
// log INFO de l'appelant) : false si l'ASPSP est absent de aspsps, si
// maximum_consent_validity n'est pas renseigné (0 — ne JAMAIS le traiter
// comme "valide 0 seconde", cf. commentaire sur enablebanking.ASPSP), ou s'il
// est de toute façon >= 180j (le plafond maison gagne alors, sans rapport
// avec l'ASPSP).
func resolveConsentValidity(aspsps []enablebanking.ASPSP, aspspName string) (validity time.Duration, capped bool) {
	validity = consentValidityDays * 24 * time.Hour
	for _, a := range aspsps {
		if a.Name != aspspName {
			continue
		}
		if a.MaximumConsentValiditySeconds > 0 {
			aspspCap := time.Duration(a.MaximumConsentValiditySeconds) * time.Second
			if aspspCap < validity {
				return aspspCap, true
			}
		}
		return validity, false
	}
	return validity, false
}

// defaultPSUType est le repli quand l'ASPSP est absent de la liste, ou quand
// elle en supporte les deux ET qu'aucun choix explicite n'a été demandé.
const defaultPSUType = "personal"

// resolvePSUType choisit le psu_type à envoyer à Enable Banking (spec
// 2026-08-03, déblocage Swan — 422 sur /auth pour une banque business-only
// forcée en "personal") : si l'ASPSP ne supporte qu'UN type (psu_types de
// GET /aspsps), celui-ci s'impose automatiquement, quoi que le client ait
// demandé. S'il en supporte deux (ou que la liste est absente/vide pour cet
// ASPSP), le choix demandé (requested) est respecté s'il est valide, sinon
// defaultPSUType ("personal"). Fonction PURE, testable sans mock.
func resolvePSUType(aspsps []enablebanking.ASPSP, aspspName, requested string) string {
	validRequested := requested == "personal" || requested == "business"

	for _, a := range aspsps {
		if a.Name != aspspName {
			continue
		}
		switch len(a.PSUTypes) {
		case 1:
			return a.PSUTypes[0] // un seul type supporté : s'impose, ignore requested
		case 0:
			// Pas d'info exploitable : comportement de repli standard ci-dessous.
		default:
			if validRequested {
				return requested
			}
			return defaultPSUType
		}
		break
	}

	if validRequested {
		return requested
	}
	return defaultPSUType
}

// randomStateHex génère un state de 32 octets aléatoires (64 caractères hex).
func randomStateHex() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("génération state: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// CallbackHandler : GET /api/v1/banking/callback?code=&state=. Redirige
// TOUJOURS vers /reglages (jamais de réponse JSON — c'est le navigateur de
// l’utilisateur qui revient de la banque). error générique sans distinguer
// state inconnu/expiré/déjà consommé dans la réponse HTTP (spec) — le détail
// atterrit uniquement dans les logs serveur.
func CallbackHandler(repo BankingRepo, client BankingEBClient, box Secretbox, syncTrigger SyncTrigger, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if repo == nil || client == nil || box == nil {
			http.Redirect(w, r, "/reglages?error=indisponible", http.StatusFound)
			return
		}

		ctx := r.Context()
		code := r.URL.Query().Get("code")
		state := r.URL.Query().Get("state")
		if code == "" || state == "" {
			logger.Warn("banking: callback sans code/state")
			http.Redirect(w, r, "/reglages?error=parametres_manquants", http.StatusFound)
			return
		}

		auth, err := repo.GetAuthorizationByState(ctx, state)
		if err != nil {
			logger.Warn("banking: callback state inconnu")
			http.Redirect(w, r, "/reglages?error=autorisation_invalide", http.StatusFound)
			return
		}
		if auth.ConsumedAt != nil {
			logger.Warn("banking: callback state déjà consommé", "authorization_id", auth.ID)
			http.Redirect(w, r, "/reglages?error=autorisation_invalide", http.StatusFound)
			return
		}
		if time.Now().After(auth.ExpiresAt) {
			logger.Warn("banking: callback state expiré", "authorization_id", auth.ID)
			http.Redirect(w, r, "/reglages?error=autorisation_invalide", http.StatusFound)
			return
		}

		// State valide en apparence : le consommer ATOMIQUEMENT (M1) AVANT tout
		// appel EB. consumed = false signifie qu'une autre requête concurrente
		// (rejeu, double clic, onglet dupliqué) a gagné la course entre la
		// lecture ci-dessus et cet UPDATE — dans ce cas, on s'arrête ICI : aucun
		// appel EB, aucun SetConnectionStatus, la requête perdante n'a par
		// définition rien à faire de plus.
		consumed, err := repo.ConsumeAuthorization(ctx, auth.ID)
		if err != nil {
			logger.Error("banking: consommation autorisation échouée", "err", err)
			http.Redirect(w, r, "/reglages?error=autorisation_invalide", http.StatusFound)
			return
		}
		if !consumed {
			logger.Warn("banking: state déjà consommé par une requête concurrente (course évitée, M1)", "authorization_id", auth.ID)
			http.Redirect(w, r, "/reglages?error=autorisation_invalide", http.StatusFound)
			return
		}

		conn, err := repo.GetConnection(ctx, auth.ConnectionID)
		if err != nil {
			logger.Error("banking: connexion introuvable après validation state", "err", err)
			http.Redirect(w, r, "/reglages?error=connexion_introuvable", http.StatusFound)
			return
		}

		session, err := client.CreateSession(ctx, code)
		if err != nil {
			logger.Error("banking: création session EB échouée", "connection_id", conn.ID, "err", err)
			_ = repo.SetConnectionStatus(ctx, conn.ID, "error", "création de session Enable Banking échouée")
			http.Redirect(w, r, "/reglages?error=session_echouee", http.StatusFound)
			return
		}

		// F3-nuit (2026-08-03) : une session AUTHORIZED avec 0 compte rattaché est
		// un échec SILENCIEUX côté banque (souvent : comptes non liés à
		// l'application dans le portail Enable Banking en production restreinte).
		// Ne JAMAIS activer une connexion sans aucun compte exploitable — mieux
		// vaut un statut "error" explicite qu'une connexion "active" fantôme que
		// la sync ne pourra jamais peupler.
		if len(session.Accounts) == 0 {
			const noAccountsMsg = "session autorisée mais aucun compte accessible — vérifier que les comptes de cette banque sont liés à l'application dans le portail Enable Banking (production restreinte)"
			logger.Error("banking: session sans aucun compte accessible", "connection_id", conn.ID, "aspsp", conn.ASPSPName)
			if setErr := repo.SetConnectionStatus(ctx, conn.ID, "error", noAccountsMsg); setErr != nil {
				logger.Error("banking: mise à jour statut (aucun compte) échouée", "connection_id", conn.ID, "err", setErr)
			}
			http.Redirect(w, r, "/reglages?error=aucun_compte", http.StatusFound)
			return
		}

		validUntil, err := time.Parse(time.RFC3339, session.Access.ValidUntil)
		if err != nil {
			logger.Error("banking: valid_until EB illisible", "connection_id", conn.ID, "err", err)
			_ = repo.SetConnectionStatus(ctx, conn.ID, "error", "échéance de consentement illisible")
			http.Redirect(w, r, "/reglages?error=session_echouee", http.StatusFound)
			return
		}

		sessionIDEnc, err := box.Seal([]byte(session.SessionID))
		if err != nil {
			logger.Error("banking: chiffrement session_id échoué", "connection_id", conn.ID, "err", err)
			_ = repo.SetConnectionStatus(ctx, conn.ID, "error", "chiffrement de session échoué")
			http.Redirect(w, r, "/reglages?error=session_echouee", http.StatusFound)
			return
		}

		if err := repo.ActivateConnection(ctx, conn.ID, sessionIDEnc, validUntil); err != nil {
			logger.Error("banking: activation connexion échouée", "connection_id", conn.ID, "err", err)
			http.Redirect(w, r, "/reglages?error=session_echouee", http.StatusFound)
			return
		}

		upsertAccounts(ctx, repo, logger, conn.ID, conn.EntityID, conn.ASPSPName, session.Accounts)

		if n, err := repo.CountActiveConnections(ctx); err == nil {
			middleware.EBConnectionsActive.Set(float64(n))
		}

		// TriggerForConnection passe par le même verrou single-flight que le job
		// planifié bank_sync (M3) : si une sync (planifiée ou manuelle) est déjà
		// en cours, celle-ci est simplement sautée — pas d'échec, la sync
		// planifiée du lendemain (ou un déclenchement manuel) rattrapera ce
		// compte. Le déclenchement lui-même est déjà asynchrone (le scheduler
		// lance sa propre goroutine) : pas de `go` explicite ici.
		if _, err := syncTrigger.TriggerForConnection(ctx, conn.ID); err != nil {
			logger.Warn("banking: sync post-callback non déclenchée (sync déjà en cours ou erreur de préparation)", "connection_id", conn.ID, "err", err)
		}

		http.Redirect(w, r, "/reglages?connected="+url.QueryEscape(conn.ASPSPName), http.StatusFound)
	}
}

// upsertAccounts upserte chaque compte renvoyé par Enable Banking : IBAN si
// présent (clé uq_accounts_iban), sinon (connection_id, eb_account_uid). Une
// erreur sur UN compte est journalisée mais n'interrompt pas les autres — le
// consentement est déjà acquis, mieux vaut rattacher ce qui peut l'être.
func upsertAccounts(ctx context.Context, repo BankingRepo, logger *slog.Logger, connectionID, entityID uuid.UUID, bank string, accounts []enablebanking.AccountResource) {
	for _, acc := range accounts {
		const kindHeuristic = "checking" // spec : "IBAN → checking par défaut"
		var id uuid.UUID
		var err error
		if acc.AccountID.IBAN != "" {
			var changed bool
			id, changed, err = repo.UpsertAccountByIBAN(ctx, entityID, connectionID, acc.UID, acc.Name, acc.AccountID.IBAN, acc.Currency, kindHeuristic)
			if err == nil && changed {
				logger.Info("banking: entité de rattachement du compte modifiée", "account_id", id, "connection_id", connectionID, "entity_id", entityID)
			}
		} else {
			id, err = repo.UpsertAccountByConnUID(ctx, entityID, connectionID, acc.UID, acc.Name, acc.Currency, kindHeuristic)
		}
		if err != nil {
			logger.Error("banking: upsert compte échoué", "connection_id", connectionID, "err", err)
			continue
		}
		if strings.Contains(strings.ToLower(bank), "bourso") && strings.HasPrefix(strings.ToLower(acc.Name), "carte visa ultim") {
			if err := repo.MarkAccountMirror(ctx, id); err != nil {
				logger.Error("banking: marquage du miroir échoué", "account_id", id, "err", err)
			}
		}
	}
}

// revokeEBSessionBestEffort déchiffre et révoque la session Enable Banking
// d'une connexion, sans jamais faire échouer l'appelant : une révocation EB
// qui échoue (session déjà expirée côté banque, panne réseau...) ne doit
// bloquer ni la révocation locale ni la suppression définitive.
func revokeEBSessionBestEffort(ctx context.Context, client BankingEBClient, box Secretbox, logger *slog.Logger, connectionID uuid.UUID, sessionIDEnc []byte) {
	if len(sessionIDEnc) == 0 {
		return
	}
	plain, err := box.Open(sessionIDEnc)
	if err != nil {
		logger.Error("banking: déchiffrement session_id échoué (révocation EB best-effort)", "connection_id", connectionID, "err", err)
		return
	}
	if err := client.DeleteSession(ctx, string(plain)); err != nil {
		logger.Warn("banking: révocation EB best-effort échouée", "connection_id", connectionID, "err", err)
	}
}

// RevokeConnectionHandler : POST /api/v1/connections/{id}/revoke. Révoque la
// session Enable Banking (best-effort) et marque la connexion "revoked" —
// la ligne eb_connections et ses comptes/transactions restent en base
// (contrairement à DeleteConnectionHandler, suppression définitive).
func RevokeConnectionHandler(repo BankingRepo, client BankingEBClient, box Secretbox, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil || client == nil || box == nil) {
			return
		}

		id, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), requestID)
			return
		}

		ctx := r.Context()
		conn, err := repo.GetConnection(ctx, id)
		if err != nil {
			if errors.Is(err, repository.ErrConnectionNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "CONNECTION_NOT_FOUND", "connexion introuvable", nil), requestID)
				return
			}
			logger.Error("banking: lecture connexion échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		revokeEBSessionBestEffort(ctx, client, box, logger, id, conn.EBSessionIDEnc)

		if err := repo.SetConnectionStatus(ctx, id, "revoked", ""); err != nil {
			logger.Error("banking: mise à jour statut révoqué échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		if n, err := repo.CountActiveConnections(ctx); err == nil {
			middleware.EBConnectionsActive.Set(float64(n))
		}

		writeData(w, map[string]string{"status": "revoked"})
	}
}

// DeleteConnectionHandler : DELETE /api/v1/connections/{id}. Suppression
// DÉFINITIVE (demande explicite de l’utilisateur, 2026-08-03 : "supprimer la
// ligne, pas juste révoquer") — révoque la session EB best-effort, puis
// délègue à repository.Store.DeleteConnectionCascade (comptes sans
// transaction supprimés, comptes avec historique détachés et préservés).
func DeleteConnectionHandler(repo BankingRepo, client BankingEBClient, box Secretbox, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requestID := middleware.RequestIDFrom(r.Context())
		if degraded503(w, r, repo == nil || client == nil || box == nil) {
			return
		}

		id, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), requestID)
			return
		}

		ctx := r.Context()
		conn, err := repo.GetConnection(ctx, id)
		if err != nil {
			if errors.Is(err, repository.ErrConnectionNotFound) {
				apperror.Write(w, apperror.New(apperror.KindNotFound, "CONNECTION_NOT_FOUND", "connexion introuvable", nil), requestID)
				return
			}
			logger.Error("banking: lecture connexion échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		revokeEBSessionBestEffort(ctx, client, box, logger, id, conn.EBSessionIDEnc)

		if err := repo.DeleteConnectionCascade(ctx, id); err != nil {
			if errors.Is(err, repository.ErrConnectionNotFound) {
				// Course : supprimée entre le GetConnection ci-dessus et maintenant.
				apperror.Write(w, apperror.New(apperror.KindNotFound, "CONNECTION_NOT_FOUND", "connexion introuvable", nil), requestID)
				return
			}
			logger.Error("banking: suppression définitive connexion échouée", "connection_id", id, "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), requestID)
			return
		}

		if n, err := repo.CountActiveConnections(ctx); err == nil {
			middleware.EBConnectionsActive.Set(float64(n))
		}

		writeData(w, map[string]string{"status": "deleted"})
	}
}

// ListConnectionsHandler : GET /api/v1/connections.
func ListConnectionsHandler(repo BankingRepo, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil) {
			return
		}
		conns, err := repo.ListConnections(r.Context())
		if err != nil {
			logger.Error("banking: liste connexions échouée", "err", err)
			apperror.Write(w, apperror.New(apperror.KindInternal, "INTERNAL_ERROR", "erreur interne", err), middleware.RequestIDFrom(r.Context()))
			return
		}
		if conns == nil {
			conns = []repository.ConnectionSummary{}
		}
		writeData(w, conns)
	}
}

// writeData sérialise data au format enveloppe {"data": ...} standard
// (conventions API §2.3, type dataEnvelope défini dans admin.go),
// 200 OK, Cache-Control: no-store.
func writeData(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(dataEnvelope{Data: data})
}

func RetryConnectionHandler(repo BankingRepo, trigger SyncTrigger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if degraded503(w, r, repo == nil || trigger == nil) {
			return
		}
		ctx := r.Context()
		rid := middleware.RequestIDFrom(ctx)
		id, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			apperror.Write(w, apperror.New(apperror.KindBadRequest, "INVALID_ID", "identifiant invalide", nil), rid)
			return
		}
		conn, err := repo.GetConnection(ctx, id)
		if errors.Is(err, repository.ErrConnectionNotFound) {
			apperror.Write(w, apperror.New(apperror.KindNotFound, "CONNECTION_NOT_FOUND", "connexion introuvable", nil), rid)
			return
		}
		if err != nil {
			internalFailure(w, r, err)
			return
		}
		if conn.Status == "expired" {
			apperror.Write(w, apperror.New(apperror.KindConflict, "CONNECTION_EXPIRED", "nouveau consentement nécessaire : reconnecter la banque", nil), rid)
			return
		}
		if err = repo.ResetConnectionSyncFailure(ctx, id); errors.Is(err, repository.ErrConnectionNotFound) {
			apperror.Write(w, apperror.New(apperror.KindNotFound, "CONNECTION_NOT_FOUND", "connexion introuvable", nil), rid)
			return
		} else if err != nil {
			internalFailure(w, r, err)
			return
		}
		job, err := trigger.TriggerForConnection(ctx, id)
		if errors.Is(err, scheduler.ErrJobAlreadyRunning) {
			apperror.Write(w, apperror.New(apperror.KindConflict, "JOB_ALREADY_RUNNING", "Une synchronisation est déjà en cours.", nil), rid)
			return
		}
		if err != nil {
			internalFailure(w, r, err)
			return
		}
		writeData(w, map[string]string{"job_id": job.String()})
	}
}
