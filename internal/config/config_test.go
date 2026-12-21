package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsInDevelopment(t *testing.T) {
	t.Setenv("CHAGUZI_ENV", "development")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("SESSION_SECRET", "")
	t.Setenv("KEY_ENCRYPTION_KEY", "")
	t.Setenv("EMAIL_PROVIDER", "console")
	t.Setenv("STORAGE_PROVIDER", "local")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected development config to load, got error: %v", err)
	}
	if len(cfg.KeyEncryptionKey) != 32 {
		t.Fatalf("expected 32-byte KEK, got %d", len(cfg.KeyEncryptionKey))
	}
	if cfg.CookieSecure {
		t.Fatalf("expected CookieSecure=false in development")
	}
}

func TestLoadRequiresSecretsInProduction(t *testing.T) {
	t.Setenv("CHAGUZI_ENV", "production")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("SESSION_SECRET", "")

	if _, err := Load(); err == nil {
		t.Fatal("expected error when DATABASE_URL is missing in production")
	}

	t.Setenv("DATABASE_URL", "postgres://user:pass@localhost:5432/chaguzi")
	t.Setenv("SESSION_SECRET", "short")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when SESSION_SECRET is too short")
	}

	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("KEY_ENCRYPTION_KEY", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	t.Setenv("OTP_PEPPER", "short-pepper")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when OTP_PEPPER is too short in production")
	}

	t.Setenv("OTP_PEPPER", "0123456789abcdef0123456789abcdef")
	t.Setenv("EMAIL_PROVIDER", "console")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when EMAIL_PROVIDER=console in production")
	}
}

func TestLoadValidatesProviders(t *testing.T) {
	t.Setenv("CHAGUZI_ENV", "development")
	t.Setenv("EMAIL_PROVIDER", "resend")
	t.Setenv("RESEND_API_KEY", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when RESEND_API_KEY is missing")
	}

	t.Setenv("EMAIL_PROVIDER", "brevo")
	t.Setenv("BREVO_API_KEY", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when BREVO_API_KEY is missing")
	}

	t.Setenv("EMAIL_PROVIDER", "console")
	t.Setenv("STORAGE_PROVIDER", "s3")
	t.Setenv("S3_BUCKET", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when S3 settings are missing")
	}
}

func TestLoadDotEnvReadsMissingVarsWithoutOverwriting(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	content := "# comment\nCHAGUZI_TEST_DOTENV=from_file\nCHAGUZI_TEST_QUOTED=\"quoted val\"\nCHAGUZI_TEST_OVERRIDE=from_file\n"
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp .env: %v", err)
	}

	t.Setenv("CHAGUZI_TEST_OVERRIDE", "from_env")
	t.Cleanup(func() {
		_ = os.Unsetenv("CHAGUZI_TEST_DOTENV")
		_ = os.Unsetenv("CHAGUZI_TEST_QUOTED")
	})

	loadDotEnv(envPath)

	if got := os.Getenv("CHAGUZI_TEST_DOTENV"); got != "from_file" {
		t.Fatalf("expected CHAGUZI_TEST_DOTENV=from_file, got %q", got)
	}
	if got := os.Getenv("CHAGUZI_TEST_QUOTED"); got != "quoted val" {
		t.Fatalf("expected unquoted value, got %q", got)
	}
	if got := os.Getenv("CHAGUZI_TEST_OVERRIDE"); got != "from_env" {
		t.Fatalf("expected existing env var to take precedence, got %q", got)
	}
}
