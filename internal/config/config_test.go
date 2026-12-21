package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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

	t.Setenv("SESSION_SECRET", "9f4b2c8e1d7a60534829c1e0f7a5b3d2")
	t.Setenv("KEY_ENCRYPTION_KEY", "a1b2c3d4e5f60718293a4b5c6d7e8f901234567890abcdef1234567890abcdef")
	t.Setenv("OTP_PEPPER", "short-pepper")
	t.Setenv("BASE_URL", "https://vote.example.org")
	t.Setenv("EMAIL_FROM", "no-reply@vote.example.org")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when OTP_PEPPER is too short in production")
	}

	t.Setenv("OTP_PEPPER", "3c7e9a1b5d2f48609182736455abcedf")
	t.Setenv("EMAIL_PROVIDER", "console")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when EMAIL_PROVIDER=console in production")
	}
}

func TestLoadRejectsPlaceholdersAndUnsafeProdSettings(t *testing.T) {
	setValidProd := func() {
		t.Setenv("CHAGUZI_ENV", "production")
		t.Setenv("DATABASE_URL", "postgres://user:pass@db.example.org:5432/chaguzi?sslmode=require")
		t.Setenv("SESSION_SECRET", "9f4b2c8e1d7a60534829c1e0f7a5b3d2")
		t.Setenv("KEY_ENCRYPTION_KEY", "a1b2c3d4e5f60718293a4b5c6d7e8f901234567890abcdef1234567890abcdef")
		t.Setenv("OTP_PEPPER", "3c7e9a1b5d2f48609182736455abcedf")
		t.Setenv("BASE_URL", "https://vote.example.org")
		t.Setenv("EMAIL_PROVIDER", "brevo")
		t.Setenv("BREVO_API_KEY", "xkeysib-prod-valid")
		t.Setenv("EMAIL_FROM", "no-reply@vote.example.org")
		t.Setenv("ANALYTICS_URL", "")
		t.Setenv("ANALYTICS_API_SECRET", "")
	}

	setValidProd()
	if _, err := Load(); err != nil {
		t.Fatalf("expected valid prod config to load, got %v", err)
	}

	setValidProd()
	t.Setenv("SESSION_SECRET", "change-this-to-at-least-32-random-characters-in-prod")
	if _, err := Load(); err == nil {
		t.Fatal("expected placeholder SESSION_SECRET to be rejected in production")
	}

	setValidProd()
	t.Setenv("KEY_ENCRYPTION_KEY", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	if _, err := Load(); err == nil {
		t.Fatal("expected placeholder KEY_ENCRYPTION_KEY to be rejected in production")
	}

	setValidProd()
	t.Setenv("OTP_PEPPER", "change-this-otp-pepper-in-production")
	if _, err := Load(); err == nil {
		t.Fatal("expected placeholder OTP_PEPPER to be rejected in production")
	}

	setValidProd()
	t.Setenv("BASE_URL", "http://localhost:8080")
	if _, err := Load(); err == nil {
		t.Fatal("expected localhost BASE_URL to be rejected in production")
	}

	setValidProd()
	t.Setenv("EMAIL_FROM", "no-reply@chaguzi.local")
	if _, err := Load(); err == nil {
		t.Fatal("expected .local EMAIL_FROM to be rejected in production")
	}

	setValidProd()
	t.Setenv("ANALYTICS_URL", "https://analytics.internal")
	t.Setenv("ANALYTICS_API_SECRET", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected ANALYTICS_URL without ANALYTICS_API_SECRET to be rejected in production")
	}
}

func TestLoadOperationalOverridesAndClamping(t *testing.T) {
	t.Setenv("CHAGUZI_ENV", "development")
	t.Setenv("HOST", "127.0.0.1")
	t.Setenv("HTTP_READ_TIMEOUT_SECONDS", "45")
	t.Setenv("HTTP_WRITE_TIMEOUT_SECONDS", "999") // clamped to 300
	t.Setenv("HTTP_IDLE_TIMEOUT_SECONDS", "2")    // clamped to 10
	t.Setenv("SHUTDOWN_TIMEOUT_SECONDS", "20")
	t.Setenv("ADMIN_SESSION_HOURS", "12")
	t.Setenv("VOTER_SESSION_MINUTES", "45")
	t.Setenv("OTP_TTL_MINUTES", "15")
	t.Setenv("TENANT_CACHE_TTL_SECONDS", "60")
	t.Setenv("ANALYTICS_TIMEOUT_SECONDS", "8")
	t.Setenv("ANALYTICS_CACHE_TTL_MINUTES", "25")
	t.Setenv("DEFAULT_PHONE_COUNTRY_CODE", "+256")
	t.Setenv("BREVO_API_URL", "https://custom.brevo.local/email")
	t.Setenv("TURNSTILE_VERIFY_URL", "https://custom.turnstile.local/verify")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Host != "127.0.0.1" ||
		cfg.HTTPReadTimeout != 45*time.Second ||
		cfg.HTTPWriteTimeout != 300*time.Second ||
		cfg.HTTPIdleTimeout != 10*time.Second ||
		cfg.ShutdownTimeout != 20*time.Second ||
		cfg.AdminSessionTTL != 12*time.Hour ||
		cfg.VoterSessionTTL != 45*time.Minute ||
		cfg.OTPTTL != 15*time.Minute ||
		cfg.TenantCacheTTL != 60*time.Second ||
		cfg.AnalyticsTimeout != 8*time.Second ||
		cfg.AnalyticsCacheTTL != 25*time.Minute ||
		cfg.DefaultPhoneCountryCode != "256" ||
		cfg.BrevoAPIURL != "https://custom.brevo.local/email" ||
		cfg.TurnstileVerifyURL != "https://custom.turnstile.local/verify" {
		t.Fatalf("unexpected overridden config values: %+v", cfg)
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
