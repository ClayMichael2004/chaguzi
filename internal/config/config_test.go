package config

import (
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
