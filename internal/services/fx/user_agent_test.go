package fx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestClient_Latest_UserAgentAnonyme : aucune identité ne part vers l'API tierce.
func TestClient_Latest_UserAgentAnonyme(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"amount":1.0,"base":"EUR","date":"2026-07-31","rates":{}}`))
	}))
	defer srv.Close()

	c := &Client{http: srv.Client(), baseURL: srv.URL}
	if _, err := c.Latest(context.Background(), "EUR"); err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if got != "FireBudget" {
		t.Errorf("User-Agent = %q, want %q (sans nom de personne)", got, "FireBudget")
	}
}
