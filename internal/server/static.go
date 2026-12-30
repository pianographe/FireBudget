// Package server fournit le handler de fichiers statiques et les en-têtes de
// sécurité pour le front SvelteKit prérendu de fire (pattern academie).
package server

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// StaticHandler sert les fichiers de staticDir avec repli SPA sur 200.html
// pour toute route inconnue du système de fichiers (adapter-static, fallback
// "200.html" — pas "index.html" : l'accueil ("/") est lui-même prérendu en
// build/index.html, et adapter-static refuse un fallback qui collide avec une
// page déjà prérendue).
func StaticHandler(staticDir string, logger *slog.Logger) http.Handler {
	fallback := filepath.Join(staticDir, "200.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "méthode non autorisée", http.StatusMethodNotAllowed)
			return
		}
		clean := filepath.Clean(r.URL.Path)

		// Bloque toute tentative de traversée de répertoire.
		if strings.Contains(clean, "..") {
			http.Error(w, "requête invalide", http.StatusBadRequest)
			return
		}

		candidate := filepath.Join(staticDir, clean)
		info, err := os.Stat(candidate)
		if err == nil && info.IsDir() {
			candidate = filepath.Join(candidate, "index.html")
			info, err = os.Stat(candidate)
		}

		if err != nil || info.IsDir() {
			// Route inconnue du système de fichiers : repli SPA (200, l'app gère la 404 client).
			if _, ferr := os.Stat(fallback); ferr != nil {
				logger.Error("fallback SPA introuvable", "path", fallback, "err", ferr)
				http.NotFound(w, r)
				return
			}
			setCache(w, clean, fallback)
			http.ServeFile(w, r, fallback)
			return
		}

		// S'assure que le fichier reste dans staticDir (défense en profondeur,
		// filepath.Clean+Join devrait déjà l'empêcher).
		if rel, relErr := filepath.Rel(staticDir, candidate); relErr != nil || strings.HasPrefix(rel, "..") {
			http.Error(w, "requête invalide", http.StatusBadRequest)
			return
		}

		setCache(w, clean, candidate)
		http.ServeFile(w, r, candidate)
	})
}

// setCache choisit l'en-tête Cache-Control selon l'URL demandée et le fichier servi.
func setCache(w http.ResponseWriter, urlPath, filePath string) {
	switch {
	case strings.HasPrefix(urlPath, "/_app/immutable/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case strings.HasSuffix(filePath, ".html"):
		w.Header().Set("Cache-Control", "no-cache")
	default:
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
}

// cspHeader ne porte QUE les directives sans impact sur les scripts/styles —
// dont frame-ancestors, qui n'est pas pris en compte en <meta> et doit donc
// vivre ici. La politique complète des scripts/styles est portée par la
// <meta> injectée par SvelteKit (mode hash, cf. web/svelte.config.js) : un
// default-src/script-src posé ICI bloquerait le script inline d'hydratation
// de SvelteKit (aucun hash connu côté Go) et romprait toute la page (G1).
const cspHeader = "frame-ancestors 'none'; base-uri 'self'; object-src 'none'"

// SecurityHeaders applique les en-têtes de sécurité de base
// (conventions API §2.6) à TOUTE la surface (front ET /api/*, cf.
// internal/handlers/router.go) — pas seulement au statique.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", cspHeader)
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
