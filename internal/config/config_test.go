package config

import (
	"os"
	"path/filepath"
	"testing"
)

// clearFireEnv efface toutes les variables FIRE_* connues avant chaque test,
// pour ne pas dépendre de l'environnement du lanceur de tests.
func clearFireEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"FIRE_HTTP_ADDR", "FIRE_METRICS_ADDR", "FIRE_STATIC_DIR",
		"FIRE_DATABASE_DSN_FILE", "FIRE_DATABASE_DSN",
		"FIRE_SECRETBOX_KEY_FILE", "FIRE_SECRETBOX_KEY",
		"FIRE_EB_APP_ID_FILE", "FIRE_EB_APP_ID",
		"FIRE_EB_PRIVATE_KEY_FILE", "FIRE_EB_PRIVATE_KEY",
		"FIRE_ALLOWED_USER", "FIRE_ALLOWED_EMAIL",
		"FIRE_ENV", "FIRE_DEV_USER",
	}
	for _, k := range keys {
		t.Setenv(k, "")
	}
}

func TestLoad_Defaults(t *testing.T) {
	clearFireEnv(t)

	cfg := Load()

	if cfg.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want :8080", cfg.HTTPAddr)
	}
	if cfg.MetricsAddr != ":9091" {
		t.Errorf("MetricsAddr = %q, want :9091", cfg.MetricsAddr)
	}
	if cfg.AllowedUser != "user" {
		t.Errorf("AllowedUser = %q, want user", cfg.AllowedUser)
	}
	if cfg.AllowedEmail != "user@example.com" {
		t.Errorf("AllowedEmail = %q, want user@example.com", cfg.AllowedEmail)
	}
	if cfg.Env != "production" {
		t.Errorf("Env = %q, want production", cfg.Env)
	}
	if cfg.DatabaseDSN != "" {
		t.Errorf("DatabaseDSN = %q, want empty", cfg.DatabaseDSN)
	}
	if cfg.BankingConfigured() {
		t.Error("BankingConfigured() = true, want false (aucun secret EB positionné)")
	}
}

func TestLoad_SecretFileIndirection(t *testing.T) {
	clearFireEnv(t)

	dir := t.TempDir()
	dsnPath := filepath.Join(dir, "dsn")
	if err := os.WriteFile(dsnPath, []byte("  postgres://fire:pw@fire-postgres:5432/fire  \n"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	t.Setenv("FIRE_DATABASE_DSN_FILE", dsnPath)

	cfg := Load()

	want := "postgres://fire:pw@fire-postgres:5432/fire"
	if cfg.DatabaseDSN != want {
		t.Errorf("DatabaseDSN = %q, want %q (fichier lu et trimé)", cfg.DatabaseDSN, want)
	}
}

func TestLoad_SecretFileMissing_FallsBackEmpty(t *testing.T) {
	clearFireEnv(t)

	t.Setenv("FIRE_SECRETBOX_KEY_FILE", "/does/not/exist")

	cfg := Load()

	if cfg.SecretboxKey != "" {
		t.Errorf("SecretboxKey = %q, want empty (fichier absent, pas de panic)", cfg.SecretboxKey)
	}
}

func TestBankingConfigured_RequiresBothSecrets(t *testing.T) {
	clearFireEnv(t)

	dir := t.TempDir()
	appIDPath := filepath.Join(dir, "eb_app_id")
	if err := os.WriteFile(appIDPath, []byte("app-123"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	t.Setenv("FIRE_EB_APP_ID_FILE", appIDPath)
	// FIRE_EB_PRIVATE_KEY_FILE volontairement absent : Banking doit rester dégradé.

	cfg := Load()

	if cfg.BankingConfigured() {
		t.Error("BankingConfigured() = true avec un seul des deux secrets EB présents, want false")
	}

	keyPath := filepath.Join(dir, "eb_private_key")
	if err := os.WriteFile(keyPath, []byte("-----BEGIN KEY-----"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	t.Setenv("FIRE_EB_PRIVATE_KEY_FILE", keyPath)

	cfg = Load()
	if !cfg.BankingConfigured() {
		t.Error("BankingConfigured() = false avec les deux secrets EB présents, want true")
	}
}

func TestIsDevelopment(t *testing.T) {
	clearFireEnv(t)
	t.Setenv("FIRE_ENV", "development")

	cfg := Load()
	if !cfg.IsDevelopment() {
		t.Error("IsDevelopment() = false avec FIRE_ENV=development, want true")
	}

	clearFireEnv(t)
	cfg = Load()
	if cfg.IsDevelopment() {
		t.Error("IsDevelopment() = true par défaut (production), want false")
	}
}
