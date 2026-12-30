package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
}

func TestRequireIdentity_HealthExempt(t *testing.T) {
	h := RequireIdentity("alice", "user@example.com", "production", "")(okHandler())

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("/api/health sans identité : status = %d, want 200 (exempté)", rec.Code)
	}
}

func TestRequireIdentity_MissingHeaders_401(t *testing.T) {
	h := RequireIdentity("alice", "user@example.com", "production", "")(okHandler())

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("sans en-têtes : status = %d, want 401", rec.Code)
	}
	assertErrorCode(t, rec, "IDENTITY_REQUIRED")
}

func TestRequireIdentity_WrongUser_403(t *testing.T) {
	h := RequireIdentity("alice", "user@example.com", "production", "")(okHandler())

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Remote-User", "intrus")
	req.Header.Set("Remote-Email", "user@example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("mauvais utilisateur : status = %d, want 403", rec.Code)
	}
	assertErrorCode(t, rec, "IDENTITY_MISMATCH")
}

func TestRequireIdentity_WrongEmail_403(t *testing.T) {
	h := RequireIdentity("alice", "user@example.com", "production", "")(okHandler())

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Remote-User", "alice")
	req.Header.Set("Remote-Email", "autre@example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("mauvais email : status = %d, want 403", rec.Code)
	}
	assertErrorCode(t, rec, "IDENTITY_MISMATCH")
}

func TestRequireIdentity_ValidHeaders_200(t *testing.T) {
	h := RequireIdentity("alice", "user@example.com", "production", "")(okHandler())

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Remote-User", "alice")
	req.Header.Set("Remote-Email", "user@example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("identité correcte : status = %d, want 200", rec.Code)
	}
}

func TestRequireIdentity_DevFallback_OnlyInDevelopment(t *testing.T) {
	// En développement avec FIRE_DEV_USER positionné : passe sans en-têtes.
	hDev := RequireIdentity("alice", "user@example.com", "development", "alice")(okHandler())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	hDev.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("dev fallback : status = %d, want 200", rec.Code)
	}

	// Même FIRE_DEV_USER, mais env=production : le fallback doit être ignoré (401).
	hProd := RequireIdentity("alice", "user@example.com", "production", "alice")(okHandler())
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	rec2 := httptest.NewRecorder()
	hProd.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("dev fallback en production : status = %d, want 401 (jamais de repli hors development)", rec2.Code)
	}
}

func assertErrorCode(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("réponse non-JSON: %v (body=%s)", err, rec.Body.String())
	}
	if body.Code != want {
		t.Errorf("code = %q, want %q", body.Code, want)
	}
}
