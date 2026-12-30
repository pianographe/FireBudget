package enablebanking

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newTestClient construit un *Client pointant vers un httptest.Server, avec
// sleep neutralisé (pas d'attente réelle du backoff dans les tests).
func newTestClient(t *testing.T, serverURL string) *Client {
	t.Helper()
	tokens, err := newTokenSource(testAppID, testPrivateKeyPEM(t))
	if err != nil {
		t.Fatalf("newTokenSource: %v", err)
	}
	return &Client{
		http:    http.DefaultClient,
		tokens:  tokens,
		logger:  slog.New(slog.NewTextHandler(discardWriter{}, nil)),
		version: "test",
		baseURL: serverURL,
		sleep:   func(context.Context, time.Duration) error { return nil },
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestClient_GetApplication_SendsBearerJWT(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/application" {
			t.Errorf("path = %q, want /application", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(Application{Name: "fire", Kid: testAppID, Active: true})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	app, err := c.GetApplication(context.Background())
	if err != nil {
		t.Fatalf("GetApplication: %v", err)
	}
	if app.Name != "fire" {
		t.Errorf("app.Name = %q, want fire", app.Name)
	}
	if !strings.HasPrefix(gotAuth, "Bearer ") {
		t.Fatalf("Authorization = %q, want préfixe 'Bearer '", gotAuth)
	}
	if parts := strings.Split(strings.TrimPrefix(gotAuth, "Bearer "), "."); len(parts) != 3 {
		t.Errorf("JWT envoyé mal formé: %d segments, want 3", len(parts))
	}
}

func TestClient_GetTransactions_PaginatesThreePages(t *testing.T) {
	pages := [][]Transaction{
		{{EntryReference: "1", BookingDate: "2026-08-01", TransactionAmount: AmountType{Amount: "10.00", Currency: "EUR"}}},
		{{EntryReference: "2", BookingDate: "2026-08-02", TransactionAmount: AmountType{Amount: "20.00", Currency: "EUR"}}},
		{{EntryReference: "3", BookingDate: "2026-08-03", TransactionAmount: AmountType{Amount: "30.00", Currency: "EUR"}}},
	}
	var calls int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := atomic.AddInt32(&calls, 1) - 1
		if int(i) >= len(pages) {
			t.Fatalf("appel inattendu au-delà de %d pages", len(pages))
		}
		ck := r.URL.Query().Get("continuation_key")
		wantCK := ""
		if i > 0 {
			wantCK = "page" + string(rune('0'+i))
		}
		if ck != wantCK {
			t.Errorf("page %d: continuation_key reçu = %q, want %q", i, ck, wantCK)
		}
		resp := TransactionsPage{Transactions: pages[i]}
		if i < int32(len(pages)-1) {
			resp.ContinuationKey = "page" + string(rune('0'+i+1))
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	got, err := c.GetTransactions(context.Background(), "acc-uid", "2026-01-01")
	if err != nil {
		t.Fatalf("GetTransactions: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}
	if calls != 3 {
		t.Errorf("calls = %d, want 3 (une par page)", calls)
	}
	if got[0].EntryReference != "1" || got[1].EntryReference != "2" || got[2].EntryReference != "3" {
		t.Errorf("ordre des transactions incorrect: %+v", got)
	}
}

// TestClient_GetTransactions_BoundedAtMaxPages (F5, revue adversariale) : un
// ASPSP dont continuation_key ne se stabilise jamais ne doit jamais
// transformer une sync en boucle illimitée — erreur explicite passé
// maxTransactionPages, jamais un blocage silencieux.
func TestClient_GetTransactions_BoundedAtMaxPages(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		// Renvoie TOUJOURS un continuation_key différent : ne se stabilise jamais.
		_ = json.NewEncoder(w).Encode(TransactionsPage{
			Transactions:    []Transaction{{BookingDate: "2026-08-01", TransactionAmount: AmountType{Amount: "1.00", Currency: "EUR"}}},
			ContinuationKey: "toujours-une-suite",
		})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.GetTransactions(context.Background(), "acc-uid", "2026-01-01")
	if err == nil {
		t.Fatal("pagination sans fin : erreur attendue, got nil")
	}
	if got := atomic.LoadInt32(&calls); got != int32(maxTransactionPages) {
		t.Errorf("calls = %d, want %d (borne défensive)", got, maxTransactionPages)
	}
}

// TestClient_ListASPSPsCached_ReusesResultWithinTTL vérifie que deux appels
// rapprochés (même pays) n'entraînent qu'UN seul aller-retour réseau — le
// cache 24h évite de refrapper Enable Banking pour chaque POST /connections
// alors que /reglages vient de charger la même liste.
func TestClient_ListASPSPsCached_ReusesResultWithinTTL(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_ = json.NewEncoder(w).Encode(aspspsResponse{ASPSPs: []ASPSP{{Name: "Boursorama", Country: "FR"}}})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	fixedNow := time.Date(2026, 8, 3, 10, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return fixedNow }

	if _, err := c.ListASPSPsCached(context.Background(), "FR"); err != nil {
		t.Fatalf("1er appel: %v", err)
	}
	if _, err := c.ListASPSPsCached(context.Background(), "FR"); err != nil {
		t.Fatalf("2e appel: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("calls = %d, want 1 (2e appel servi depuis le cache)", got)
	}
}

// TestClient_ListASPSPsCached_RefetchesAfterTTLExpiry vérifie qu'un appel
// après expiration du TTL (24h) redéclenche bien un aller-retour réseau.
func TestClient_ListASPSPsCached_RefetchesAfterTTLExpiry(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_ = json.NewEncoder(w).Encode(aspspsResponse{ASPSPs: []ASPSP{{Name: "Boursorama", Country: "FR"}}})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	now := time.Date(2026, 8, 3, 10, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	if _, err := c.ListASPSPsCached(context.Background(), "FR"); err != nil {
		t.Fatalf("1er appel: %v", err)
	}
	now = now.Add(25 * time.Hour) // au-delà du TTL 24h
	if _, err := c.ListASPSPsCached(context.Background(), "FR"); err != nil {
		t.Fatalf("2e appel (après TTL): %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("calls = %d, want 2 (cache expiré, 2e aller-retour attendu)", got)
	}
}

// TestClient_ListASPSPsCached_ExposesMaximumConsentValidity (correctif
// défensif 2026-08-03) : le champ maximum_consent_validity doit traverser le
// décodage JSON tel quel (entier, secondes) — vérifié par WebFetch le
// 2026-08-03 sur https://enablebanking.com/docs/api/reference/.
func TestClient_ListASPSPsCached_ExposesMaximumConsentValidity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"aspsps":[{"name":"Boursorama","country":"FR","maximum_consent_validity":7776000}]}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	aspsps, err := c.ListASPSPsCached(context.Background(), "FR")
	if err != nil {
		t.Fatalf("ListASPSPsCached: %v", err)
	}
	if len(aspsps) != 1 {
		t.Fatalf("len(aspsps) = %d, want 1", len(aspsps))
	}
	const wantSeconds = 90 * 24 * 3600 // 7776000s = 90 jours
	if aspsps[0].MaximumConsentValiditySeconds != wantSeconds {
		t.Errorf("MaximumConsentValiditySeconds = %d, want %d", aspsps[0].MaximumConsentValiditySeconds, wantSeconds)
	}
}

func TestClient_Backoff_429ThenSuccess(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(Application{Name: "fire"})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	app, err := c.GetApplication(context.Background())
	if err != nil {
		t.Fatalf("GetApplication: %v (want succès après retry 429)", err)
	}
	if app.Name != "fire" {
		t.Errorf("app.Name = %q, want fire", app.Name)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2 (1 échec 429 + 1 succès)", calls)
	}
}

func TestClient_400_NoRetry(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.GetApplication(context.Background())
	if err == nil {
		t.Fatal("400 : erreur attendue, got nil")
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1 (aucun retry sur 4xx != 429)", calls)
	}
}

func TestClient_401_ReturnsErrUnauthorized(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.GetBalances(context.Background(), "acc-uid")
	if err == nil {
		t.Fatal("401 : erreur attendue, got nil")
	}
	if !errors.Is(err, ErrUnauthorized) {
		t.Errorf("errors.Is(err, ErrUnauthorized) = false, want true (err=%v)", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1 (401 n'est pas retryable)", calls)
	}
}

func TestClient_5xx_RetriesUpToMaxAttempts(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.GetApplication(context.Background())
	if err == nil {
		t.Fatal("500 persistant : erreur attendue, got nil")
	}
	if calls != int32(maxAttempts) {
		t.Errorf("calls = %d, want %d (toutes les tentatives épuisées)", calls, maxAttempts)
	}
}
