// Package enablebanking est le client HTTP de l'API Enable Banking
// (https://enablebanking.com/docs/api/reference/), utilisé par fire pour le
// flux de consentement DSP2 et la synchronisation des comptes/transactions.
//
// Authentification vérifiée par WebFetch le 2026-08-03 sur
// https://enablebanking.com/docs/api/quick-start/ (pas de page /docs/api/authentication/,
// 404) : chaque requête porte "Authorization: Bearer <jwt>" où le JWT est
// signé RS256 par la clé privée de l'application, avec :
//   - header : {"typ":"JWT","alg":"RS256","kid":<application id>}
//   - claims : iss="enablebanking.com" (fixe), aud="api.enablebanking.com" (fixe),
//     iat=maintenant, exp=iat+3600 (TTL 1h, valeur documentée verbatim).
package enablebanking

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"sync"
	"time"
)

const (
	jwtIssuer   = "enablebanking.com"
	jwtAudience = "api.enablebanking.com"
	tokenTTL    = time.Hour
	// refreshSkew : le token est régénéré dès qu'il expire dans moins de 5 min,
	// pour ne jamais risquer d'envoyer un JWT expiré (spec : "cache avec
	// régénération à T-5 min").
	refreshSkew = 5 * time.Minute
)

type jwtHeader struct {
	Typ string `json:"typ"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type jwtClaims struct {
	Iss string `json:"iss"`
	Aud string `json:"aud"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
}

// tokenSource génère et met en cache le JWT RS256 utilisé pour authentifier
// chaque appel à l'API Enable Banking. Thread-safe (mutex) : le *Client
// partage une seule instance entre toutes les goroutines appelantes (sync
// planifiée + requêtes HTTP utilisateur peuvent se chevaucher).
//
// Ne journalise JAMAIS le JWT généré (ni en cas de succès, ni en cas d'erreur
// de signature) — cf. contrainte slog du package client.go.
type tokenSource struct {
	appID      string
	privateKey *rsa.PrivateKey

	mu        sync.Mutex
	cached    string
	expiresAt time.Time
	nowFunc   func() time.Time // injecté dans les tests, time.Now en production
}

func newTokenSource(appID, privateKeyPEM string) (*tokenSource, error) {
	key, err := parseRSAPrivateKey(privateKeyPEM)
	if err != nil {
		return nil, err
	}
	return &tokenSource{appID: appID, privateKey: key, nowFunc: time.Now}, nil
}

// parseRSAPrivateKey accepte les deux encodages PEM courants pour une clé RSA
// (PKCS1 "RSA PRIVATE KEY" et PKCS8 "PRIVATE KEY" — Enable Banking ne
// documente pas lequel il délivre au téléchargement, donc les deux sont
// tentés dans l'ordre).
func parseRSAPrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("clé privée Enable Banking: PEM invalide")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	keyAny, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("clé privée Enable Banking: PEM ni PKCS1 ni PKCS8 valide: %w", err)
	}
	rsaKey, ok := keyAny.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("clé privée Enable Banking: pas une clé RSA")
	}
	return rsaKey, nil
}

// Token renvoie un JWT valide (Authorization: Bearer <token>), régénéré si le
// cache est vide ou expire dans moins de refreshSkew.
func (ts *tokenSource) Token() (string, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	now := ts.nowFunc()
	if ts.cached != "" && now.Before(ts.expiresAt.Add(-refreshSkew)) {
		return ts.cached, nil
	}

	tok, exp, err := ts.generate(now)
	if err != nil {
		return "", err
	}
	ts.cached = tok
	ts.expiresAt = exp
	return tok, nil
}

func (ts *tokenSource) generate(now time.Time) (token string, expiresAt time.Time, err error) {
	iat := now
	exp := now.Add(tokenTTL)

	headerJSON, err := json.Marshal(jwtHeader{Typ: "JWT", Alg: "RS256", Kid: ts.appID})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("encodage header JWT: %w", err)
	}
	claimsJSON, err := json.Marshal(jwtClaims{Iss: jwtIssuer, Aud: jwtAudience, Iat: iat.Unix(), Exp: exp.Unix()})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("encodage claims JWT: %w", err)
	}

	signingInput := base64URLEncode(headerJSON) + "." + base64URLEncode(claimsJSON)

	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, ts.privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", time.Time{}, fmt.Errorf("signature JWT RS256: %w", err)
	}

	return signingInput + "." + base64URLEncode(sig), exp, nil
}

func base64URLEncode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}
