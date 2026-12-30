// Package fx récupère et persiste les taux de change quotidiens de fire V2 —
// source unique : Frankfurter (https://api.frankfurter.app), qui republie les
// taux de référence quotidiens de la Banque centrale européenne, gratuit et
// sans clé d'API. Contrat vérifié manuellement le 2026-08-03 :
//
//	curl -sL 'https://api.frankfurter.app/latest?base=EUR'
//	{"amount":1.0,"base":"EUR","date":"2026-07-31","rates":{"USD":1.1485,"GBP":0.85573,...}}
//
// (curl SANS -L renvoie un 301 Cloudflare — net/http suit les redirections
// par défaut, aucune configuration spéciale n'est nécessaire côté client Go.)
//
// Le VND (dong vietnamien) est absent de la réponse — confirmé par ce même
// appel (aucune clé "VND" dans "rates") : la BCE ne publie pas ce taux de
// référence. C'est un cas NORMAL, pas une erreur — cf. Runner.execute, qui ne
// lève jamais d'erreur pour une devise manquante du référentiel.
package fx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// BaseURL est l'hôte de l'API Frankfurter.
const BaseURL = "https://api.frankfurter.app"

// httpDoer est l'interface minimale de *http.Client, injectable dans les tests.
type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client interroge l'API Frankfurter.
type Client struct {
	http    httpDoer
	baseURL string
}

// NewClient construit un Client avec un *http.Client à timeout raisonnable
// (l'API Frankfurter n'exige aucune authentification).
func NewClient() *Client {
	return &Client{
		http:    &http.Client{Timeout: 15 * time.Second},
		baseURL: BaseURL,
	}
}

// LatestResponse est le corps JSON renvoyé par GET /latest?base=EUR — voir le
// contrat vérifié en tête de fichier. Rates associe chaque code devise ISO
// 4217 (3 lettres) au nombre d'unités de cette devise pour 1 unité de Base
// ("combien de dollars pour 1 euro", PAS l'inverse) : cf. Runner.execute pour
// la conversion vers la convention (base=devise, quote=EUR) de fx_rates.
type LatestResponse struct {
	Amount float64            `json:"amount"`
	Base   string             `json:"base"`
	Date   string             `json:"date"` // YYYY-MM-DD
	Rates  map[string]float64 `json:"rates"`
}

// Latest appelle GET /latest?base=<base> (base="EUR" en V2 — fire ne convertit
// que vers/depuis l'euro pour l'instant).
func (c *Client) Latest(ctx context.Context, base string) (*LatestResponse, error) {
	q := url.Values{"base": {base}}
	reqURL := c.baseURL + "/latest?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("fx: construction requête: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "FireBudget")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fx: appel Frankfurter: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fx: Frankfurter a répondu %d", resp.StatusCode)
	}

	var out LatestResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("fx: décodage réponse Frankfurter: %w", err)
	}
	return &out, nil
}
