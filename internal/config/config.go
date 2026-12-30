// Package config charge la configuration du serveur FireBudget depuis
// l'environnement, avec lecture des secrets Docker via les variables *_FILE
// (préfixe FIRE_, indirection FIRE_X_FILE → chemin vers un fichier, dont le
// contenu trimé prime sur toute variable en clair équivalente).
package config

import (
	"os"
	"strconv"
	"strings"
)

// Degraded reflète l'état dégradé du service constaté au démarrage (cf.
// cmd/server/main.go). Aucun flag à true n'empêche l'app de démarrer : elle
// sert le front dans tous les cas, et /api/health répond "degraded" avec le
// détail plutôt que de refuser de répondre.
type Degraded struct {
	Banking  bool `json:"banking"`  // secrets Enable Banking absents (FIRE_EB_APP_ID/FIRE_EB_PRIVATE_KEY)
	Database bool `json:"database"` // DSN absent ou base injoignable après toutes les tentatives de connexion
}

// Config contient la configuration runtime du serveur.
type Config struct {
	HTTPAddr    string // Adresse d'écoute HTTP publique (FIRE_HTTP_ADDR, défaut ":8080")
	MetricsAddr string // Adresse d'écoute du serveur /metrics Prometheus, réseau interne (FIRE_METRICS_ADDR, défaut ":9091")
	StaticDir   string // Répertoire du build statique SvelteKit (FIRE_STATIC_DIR, défaut "/app/static")

	DatabaseDSN  string // DSN PostgreSQL (résolu depuis FIRE_DATABASE_DSN_FILE)
	SecretboxKey string // Clé de chiffrement au repos (résolue depuis FIRE_SECRETBOX_KEY_FILE)
	EBAppID      string // Identifiant application Enable Banking (résolu depuis FIRE_EB_APP_ID_FILE)
	EBPrivateKey string // Clé privée Enable Banking (résolue depuis FIRE_EB_PRIVATE_KEY_FILE)

	// EBRedirectURL est l'URL de callback déclarée chez Enable Banking
	// (FIRE_EB_REDIRECT_URL, défaut local).
	EBRedirectURL string

	// PublicBaseURL est l'origine publique de FireBudget (FIRE_PUBLIC_BASE_URL,
	// défaut local), utilisée par middleware.OriginCheck (F2, défense
	// CSRF minimale sur les endpoints mutateurs V1).
	PublicBaseURL string

	// AllowedUser/AllowedEmail sont l'identité unique autorisée par le middleware
	// d'identité (en-têtes Remote-User/Remote-Email posés par Authelia derrière Traefik).
	AllowedUser  string // FIRE_ALLOWED_USER, défaut "user"
	AllowedEmail string // FIRE_ALLOWED_EMAIL, défaut "user@example.com"

	// Env vaut "development" ou "production" (FIRE_ENV, défaut "production"). Seul
	// "development" active le fallback FIRE_DEV_USER du middleware d'identité.
	Env string

	// DevUser, si posé ET Env == "development", fait passer le middleware d'identité
	// sans en-têtes Remote-User/Remote-Email (test local sans Authelia). Ignoré en
	// production, même si la variable est présente par erreur.
	DevUser string

	// ReviewMinAmount/ReviewMaxAgeDays (politique "révision par exception",
	// 2026-08-06) : une transaction booked non catégorisée par une règle est
	// classée automatiquement "divers"/"divers revenus" (categorized_by='auto')
	// si son montant absolu est SOUS ce seuil OU si elle est plus ANCIENNE que
	// ce nombre de jours — seul le résidu (significatif ET récent) part en
	// revue humaine. ReviewMinAmount reste une chaîne (comme les autres montants
	// dans fire, cf. models.Transaction.Amount) : c'est
	// internal/services/rules qui la parse en centimes, ce package config
	// n'a pas à connaître cette représentation.
	ReviewMinAmount  string // FIRE_REVIEW_MIN_AMOUNT, défaut "20"
	ReviewMaxAgeDays int    // FIRE_REVIEW_MAX_AGE_DAYS, défaut 120

	// ReviewMajorAmount (correctif 2026-08-07, "Divers" resserré) : au-delà de
	// ce montant absolu, une transaction booked non matchée part TOUJOURS en
	// revue, quel que soit son âge — l'ancienneté seule ne suffit plus à
	// classer "divers" un GROS montant (bug prod : vieux virements non
	// appariés de plusieurs milliers d'euros comptés en dépenses). Même
	// représentation string que ReviewMinAmount (rules.ParseAmountCents).
	ReviewMajorAmount string // FIRE_REVIEW_MAJOR_AMOUNT, défaut "500"
}

// Load lit la configuration depuis l'environnement. Ne panique jamais : un secret
// absent laisse le champ correspondant vide, à charge de l'appelant de dégrader
// proprement (cf. Degraded dans main.go).
func Load() *Config {
	cfg := &Config{
		HTTPAddr:          envOr("FIRE_HTTP_ADDR", ":8080"),
		MetricsAddr:       envOr("FIRE_METRICS_ADDR", ":9091"),
		StaticDir:         envOr("FIRE_STATIC_DIR", "/app/static"),
		AllowedUser:       envOr("FIRE_ALLOWED_USER", "user"),
		AllowedEmail:      envOr("FIRE_ALLOWED_EMAIL", "user@example.com"),
		Env:               envOr("FIRE_ENV", "production"),
		DevUser:           envOr("FIRE_DEV_USER", ""),
		EBRedirectURL:     envOr("FIRE_EB_REDIRECT_URL", "http://localhost:8080/api/v1/banking/callback"),
		PublicBaseURL:     envOr("FIRE_PUBLIC_BASE_URL", "http://localhost:8080"),
		ReviewMinAmount:   envOr("FIRE_REVIEW_MIN_AMOUNT", "20"),
		ReviewMaxAgeDays:  intEnvOr("FIRE_REVIEW_MAX_AGE_DAYS", 120),
		ReviewMajorAmount: envOr("FIRE_REVIEW_MAJOR_AMOUNT", "500"),
	}

	cfg.DatabaseDSN = secretOrEnv("FIRE_DATABASE_DSN_FILE", "FIRE_DATABASE_DSN")
	cfg.SecretboxKey = secretOrEnv("FIRE_SECRETBOX_KEY_FILE", "FIRE_SECRETBOX_KEY")
	cfg.EBAppID = secretOrEnv("FIRE_EB_APP_ID_FILE", "FIRE_EB_APP_ID")
	cfg.EBPrivateKey = secretOrEnv("FIRE_EB_PRIVATE_KEY_FILE", "FIRE_EB_PRIVATE_KEY")
	return cfg
}

// IsDevelopment indique si l'environnement autorise le fallback FIRE_DEV_USER.
func (c *Config) IsDevelopment() bool {
	return c.Env == "development"
}

// BankingConfigured indique si les deux secrets Enable Banking sont présents.
// L'absence de l'un ou l'autre suffit à considérer l'intégration bancaire dégradée.
func (c *Config) BankingConfigured() bool {
	return c.EBAppID != "" && c.EBPrivateKey != ""
}

// BankingWireable indique si TOUT ce qu'il faut pour câbler le flow bancaire
// V1 est présent : les secrets Enable Banking (BankingConfigured) ET la clé
// de chiffrement au repos (FIRE_SECRETBOX_KEY_FILE, sans laquelle
// eb_connections.eb_session_id_enc ne peut pas être écrit). Distinct de
// BankingConfigured (qui reste le signal historique de Degraded.Banking,
// cf. cmd/server/main.go) : un secretbox absent ne change pas la sémantique
// V0 de /api/health, mais empêche cmd/server/main.go de câbler
// handlers.Deps.Repo/EBClient/Secretbox (les handlers V1 répondent alors 503
// SERVICE_DEGRADED plutôt qu'un nil-deref).
func (c *Config) BankingWireable() bool {
	return c.BankingConfigured() && c.SecretboxKey != ""
}

// secretOrEnv lit le contenu du fichier pointé par la variable fileKey (trimé),
// et se replie sur la variable envKey en clair si le fichier est absent/illisible
// ou si fileKey n'est pas positionnée.
func secretOrEnv(fileKey, envKey string) string {
	if v := readSecretFile(os.Getenv(fileKey)); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv(envKey))
}

// readSecretFile lit un fichier secret Docker et renvoie son contenu nettoyé,
// ou une chaîne vide si le chemin est vide ou le fichier illisible.
func readSecretFile(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	b, err := os.ReadFile(path) // #nosec G304 -- chemin issu d'une variable d'env de confiance
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// intEnvOr lit une variable d'environnement entière, ou renvoie fallback si
// absente/invalide — jamais d'erreur fatale pour un réglage optionnel.
func intEnvOr(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}
