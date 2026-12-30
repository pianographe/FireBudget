package fx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient_Latest_ParsesResponse(t *testing.T) {
	// Contrat vérifié le 2026-08-03 (curl -sL contre l'API réelle), rejoué ici
	// via httptest — VND absent volontairement (cf. TestClient_Latest_MissingCurrency).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("base"); got != "EUR" {
			t.Errorf("base = %q, want EUR", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"amount":1.0,"base":"EUR","date":"2026-07-31","rates":{"USD":1.1485,"GBP":0.85573}}`))
	}))
	defer srv.Close()

	c := &Client{http: srv.Client(), baseURL: srv.URL}
	resp, err := c.Latest(context.Background(), "EUR")
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if resp.Base != "EUR" || resp.Date != "2026-07-31" {
		t.Errorf("Base/Date = %q/%q, want EUR/2026-07-31", resp.Base, resp.Date)
	}
	if len(resp.Rates) != 2 || resp.Rates["USD"] != 1.1485 || resp.Rates["GBP"] != 0.85573 {
		t.Errorf("Rates = %+v, want {USD:1.1485 GBP:0.85573}", resp.Rates)
	}
}

// TestClient_Latest_MissingCurrency documente le cas normal (spec V2) : le
// VND (dong vietnamien) est absent du référentiel BCE — Frankfurter ne le
// renvoie tout simplement pas dans "rates", ce n'est jamais une erreur HTTP.
func TestClient_Latest_MissingCurrency(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"amount":1.0,"base":"EUR","date":"2026-07-31","rates":{"USD":1.1485}}`))
	}))
	defer srv.Close()

	c := &Client{http: srv.Client(), baseURL: srv.URL}
	resp, err := c.Latest(context.Background(), "EUR")
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if _, ok := resp.Rates["VND"]; ok {
		t.Error("VND présent dans rates alors qu'il devrait être absent (référentiel BCE)")
	}
	if _, ok := resp.Rates["USD"]; !ok {
		t.Error("USD absent, want présent")
	}
}

func TestClient_Latest_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	c := &Client{http: srv.Client(), baseURL: srv.URL}
	if _, err := c.Latest(context.Background(), "EUR"); err == nil {
		t.Error("Latest: err = nil, want une erreur sur 503")
	}
}

func TestClient_Latest_InvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`not json`))
	}))
	defer srv.Close()

	c := &Client{http: srv.Client(), baseURL: srv.URL}
	if _, err := c.Latest(context.Background(), "EUR"); err == nil {
		t.Error("Latest: err = nil, want une erreur de décodage")
	}
}
