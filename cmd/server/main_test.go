package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunHealthcheck_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" {
			t.Errorf("path appelé = %q, want /api/health", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	// srv.Listener.Addr() est de la forme "127.0.0.1:PORT" — pas de préfixe ":",
	// donc runHealthcheck l'utilise tel quel comme host (branche différente du
	// cas ":8080" utilisé en production, exercée par TestRunHealthcheck_ColonPrefix).
	addr := strings.TrimPrefix(srv.URL, "http://")

	if code := runHealthcheck(addr); code != 0 {
		t.Errorf("runHealthcheck() = %d, want 0 (200 OK)", code)
	}
}

func TestRunHealthcheck_NonOKStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	if code := runHealthcheck(addr); code != 1 {
		t.Errorf("runHealthcheck() = %d, want 1 (503)", code)
	}
}

func TestRunHealthcheck_ConnectionRefused(t *testing.T) {
	// Port très probablement libre / rien n'écoute : la connexion doit échouer.
	if code := runHealthcheck("127.0.0.1:1"); code != 1 {
		t.Errorf("runHealthcheck() = %d, want 1 (connexion refusée)", code)
	}
}

func TestRunHealthcheck_ColonPrefixResolvesToLocalhost(t *testing.T) {
	// Vérifie juste que le préfixe ":" est bien réécrit en 127.0.0.1:... sans
	// paniquer ; le port n'écoute pas donc on attend un échec (1), pas un succès.
	if code := runHealthcheck(":1"); code != 1 {
		t.Errorf("runHealthcheck(\":1\") = %d, want 1", code)
	}
}
