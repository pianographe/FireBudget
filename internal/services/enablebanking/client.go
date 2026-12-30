package enablebanking

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// BaseURL est l'hôte de production de l'API Enable Banking (pas d'environnement
// sandbox distinct utilisé par fire — BoursoBank/prod uniquement).
const BaseURL = "https://api.enablebanking.com"

// retryDelays : backoff appliqué sur 429/5xx, jamais sur un autre statut 4xx
// (spec : "1s/4s/16s, 3 essais, jamais sur 4xx≠429") — 1 tentative initiale
// + 3 retries espacés de ces délais = maxAttempts (4) tentatives au total.
var retryDelays = [3]time.Duration{1 * time.Second, 4 * time.Second, 16 * time.Second}

// maxAttempts = 1 tentative initiale + len(retryDelays) retries.
const maxAttempts = 1 + len(retryDelays)

// httpDoer est l'interface minimale de *http.Client, injectable dans les tests.
type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client est le client HTTP de l'API Enable Banking.
type Client struct {
	http    httpDoer
	tokens  *tokenSource
	logger  *slog.Logger
	version string
	baseURL string

	// sleep est injectable dans les tests pour ne pas attendre réellement les
	// délais de backoff (1s/4s/16s rendrait la suite de tests interminable).
	sleep func(context.Context, time.Duration) error

	// aspspCache mémorise la dernière réponse GET /aspsps par pays (TTL
	// aspspCacheTTL) — évite de re-frapper l'API à chaque POST /connections
	// pour lire maximum_consent_validity, alors que la liste ASPSP vient déjà
	// d'être chargée pour l'UI de /reglages (cf. ListASPSPsCached).
	aspspCacheMu sync.Mutex
	aspspCache   map[string]aspspCacheEntry
	// now est injectable dans les tests (TTL du cache) ; time.Now en production.
	now func() time.Time
}

type aspspCacheEntry struct {
	aspsps    []ASPSP
	fetchedAt time.Time
}

// aspspCacheTTL : 24h suffit très largement — la liste ASPSP et leurs
// plafonds de consentement changent à l'échelle de semaines/mois, pas d'heures.
const aspspCacheTTL = 24 * time.Hour

// NewClient construit un Client à partir de l'app_id et de la clé privée PEM
// Enable Banking (secrets fire_eb_app_id / fire_eb_private_key). version sert
// de User-Agent (fire/<version>).
func NewClient(appID, privateKeyPEM, version string, logger *slog.Logger) (*Client, error) {
	tokens, err := newTokenSource(appID, privateKeyPEM)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{
		http:    &http.Client{Timeout: 30 * time.Second},
		tokens:  tokens,
		logger:  logger,
		version: version,
		baseURL: BaseURL,
		sleep:   ctxSleep,
		now:     time.Now,
	}, nil
}

func ctxSleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// GetApplication appelle GET /application — sert de test de credentials (un
// app_id/clé privée invalides échouent ici avec un 401).
func (c *Client) GetApplication(ctx context.Context) (*Application, error) {
	var out Application
	if err := c.doJSON(ctx, http.MethodGet, "/application", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListASPSPs appelle GET /aspsps?country=... (country vide = tous pays).
func (c *Client) ListASPSPs(ctx context.Context, country string) ([]ASPSP, error) {
	q := url.Values{}
	if country != "" {
		q.Set("country", country)
	}
	var out aspspsResponse
	if err := c.doJSON(ctx, http.MethodGet, "/aspsps", q, nil, &out); err != nil {
		return nil, err
	}
	return out.ASPSPs, nil
}

// ListASPSPsCached est ListASPSPs avec un cache mémoire par pays (TTL
// aspspCacheTTL = 24h) : GET /aspsps/aspsp?country=FR est déjà appelé pour
// peupler l'UI de /reglages, et POST /connections en a de nouveau besoin
// juste après (résolution de maximum_consent_validity, cf.
// internal/handlers/banking.go resolveConsentValidity) — inutile de refaire
// l'aller-retour réseau à quelques secondes/minutes d'intervalle.
func (c *Client) ListASPSPsCached(ctx context.Context, country string) ([]ASPSP, error) {
	now := time.Now
	if c.now != nil { // nil si le Client est construit à la main (tests) sans passer par NewClient
		now = c.now
	}

	c.aspspCacheMu.Lock()
	entry, ok := c.aspspCache[country]
	c.aspspCacheMu.Unlock()
	if ok && now().Sub(entry.fetchedAt) < aspspCacheTTL {
		return entry.aspsps, nil
	}

	aspsps, err := c.ListASPSPs(ctx, country)
	if err != nil {
		return nil, err
	}

	c.aspspCacheMu.Lock()
	if c.aspspCache == nil {
		c.aspspCache = make(map[string]aspspCacheEntry)
	}
	c.aspspCache[country] = aspspCacheEntry{aspsps: aspsps, fetchedAt: now()}
	c.aspspCacheMu.Unlock()

	return aspsps, nil
}

// StartAuth appelle POST /auth : démarre un flux de consentement DSP2, renvoie
// l'URL vers laquelle rediriger l'utilisateur.
func (c *Client) StartAuth(ctx context.Context, req StartAuthRequest) (*StartAuthResponse, error) {
	var out StartAuthResponse
	if err := c.doJSON(ctx, http.MethodPost, "/auth", nil, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateSession appelle POST /sessions avec le code d'autorisation reçu sur
// le callback OAuth — échange le code contre une session active (comptes
// inclus avec leur IBAN).
func (c *Client) CreateSession(ctx context.Context, code string) (*Session, error) {
	var out Session
	if err := c.doJSON(ctx, http.MethodPost, "/sessions", nil, CreateSessionRequest{Code: code}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetSession appelle GET /sessions/{id}.
func (c *Client) GetSession(ctx context.Context, sessionID string) (*SessionDetail, error) {
	var out SessionDetail
	path := "/sessions/" + url.PathEscape(sessionID)
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSession appelle DELETE /sessions/{id} — révoque la session côté
// Enable Banking. Appelant "best-effort" : la connexion locale doit être
// marquée revoked même si cet appel échoue (banque déjà indisponible, session
// déjà expirée côté EB, etc.).
func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	path := "/sessions/" + url.PathEscape(sessionID)
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil, &deleteSessionResponse{})
}

// GetBalances appelle GET /accounts/{accountUID}/balances.
func (c *Client) GetBalances(ctx context.Context, accountUID string) ([]Balance, error) {
	var out balancesResponse
	path := "/accounts/" + url.PathEscape(accountUID) + "/balances"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Balances, nil
}

// GetTransactionsPage appelle une seule page de GET /accounts/{accountUID}/transactions.
// continuationKey vide = première page.
func (c *Client) GetTransactionsPage(ctx context.Context, accountUID, dateFrom, continuationKey string) (*TransactionsPage, error) {
	q := url.Values{}
	if dateFrom != "" {
		q.Set("date_from", dateFrom)
	}
	if continuationKey != "" {
		q.Set("continuation_key", continuationKey)
	}
	var out TransactionsPage
	path := "/accounts/" + url.PathEscape(accountUID) + "/transactions"
	if err := c.doJSON(ctx, http.MethodGet, path, q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// maxTransactionPages borne défensivement la boucle de pagination (F5, revue
// adversariale) : un bug côté ASPSP (continuation_key qui ne se stabilise
// jamais, boucle infinie) ne doit jamais transformer une sync en fuite
// mémoire/CPU illimitée. 1000 pages est très largement au-dessus de tout
// usage réel (fenêtre deep 730j, même à 50 tx/jour ça tiendrait en <40 pages).
const maxTransactionPages = 1000

// GetTransactions boucle sur GetTransactionsPage jusqu'à épuisement du
// continuation_key et renvoie l'ensemble des transactions (booked + pending
// mélangées, tri/filtrage laissés à l'appelant — cf. internal/services/sync).
func (c *Client) GetTransactions(ctx context.Context, accountUID, dateFrom string) ([]Transaction, error) {
	var all []Transaction
	continuationKey := ""
	for page := 0; page < maxTransactionPages; page++ {
		p, err := c.GetTransactionsPage(ctx, accountUID, dateFrom, continuationKey)
		if err != nil {
			return nil, err
		}
		all = append(all, p.Transactions...)
		if p.ContinuationKey == "" {
			return all, nil
		}
		continuationKey = p.ContinuationKey
	}
	return nil, fmt.Errorf("enablebanking: pagination transactions au-delà de %d pages (continuation_key ne se stabilise pas)", maxTransactionPages)
}

// doJSON exécute une requête JSON authentifiée avec retry/backoff, et
// décode la réponse dans out (ignoré si nil).
func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	var bodyBytes []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("enablebanking: encodage requête: %w", err)
		}
		bodyBytes = b
	}

	fullURL := c.baseURL + path
	if len(query) > 0 {
		fullURL += "?" + query.Encode()
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			delay := retryDelays[attempt-1]
			c.logger.Warn("enablebanking: nouvelle tentative après échec", "attempt", attempt, "path", path, "delay", delay)
			if err := c.sleep(ctx, delay); err != nil {
				return err
			}
		}

		status, respBody, err := c.attempt(ctx, method, fullURL, bodyBytes)
		if err != nil {
			lastErr = err
			continue // erreur réseau/transport : on retente (comportement 5xx-like)
		}

		if status >= 200 && status < 300 {
			if out != nil && len(respBody) > 0 {
				if err := json.Unmarshal(respBody, out); err != nil {
					return fmt.Errorf("enablebanking: décodage réponse %s: %w", path, err)
				}
			}
			return nil
		}

		apiErr := newAPIError(status)
		if status == 429 || status >= 500 {
			lastErr = apiErr
			c.logger.Warn("enablebanking: réponse retryable", "path", path, "status", status)
			continue
		}
		// 4xx != 429 : jamais de retry (spec).
		c.logger.Error("enablebanking: réponse d'erreur non retryable", "path", path, "status", status)
		return apiErr
	}
	return fmt.Errorf("enablebanking: échec après %d tentatives: %w", maxAttempts, lastErr)
}

// attempt effectue une unique tentative HTTP (sans retry) et renvoie le
// statut + corps bruts. N'inclut JAMAIS le JWT, le code d'autorisation, un
// session_id ou le payload de requête/réponse dans les logs — seuls
// méthode/chemin/statut sont journalisés (ici et dans doJSON).
func (c *Client) attempt(ctx context.Context, method, fullURL string, bodyBytes []byte) (int, []byte, error) {
	var bodyReader io.Reader
	if bodyBytes != nil {
		bodyReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("enablebanking: construction requête: %w", err)
	}

	token, err := c.tokens.Token()
	if err != nil {
		return 0, nil, fmt.Errorf("enablebanking: génération JWT: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if bodyBytes != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "FireBudget/"+c.version)

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("enablebanking: requête HTTP: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20)) // 4 MiB, borne défensive
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("enablebanking: lecture réponse: %w", err)
	}
	return resp.StatusCode, respBody, nil
}
