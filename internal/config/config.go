package config

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds validated runtime configuration for Chaguzi.
type Config struct {
	Env                string
	Port               string
	BaseURL            string
	MediaBaseURL       string
	DatabaseURL        string
	RedisURL           string
	SessionSecret      []byte
	KeyEncryptionKey   []byte // 32-byte AES-256 key
	OTPPepper          []byte
	EmailProvider       string // "console", "resend", "brevo"
	ResendAPIKey        string
	BrevoAPIKey         string
	BrevoSMSSender      string
	EmailFrom           string
	EmailFromName       string
	SetupAccessCode     string
	StorageProvider    string // "local", "s3"
	LocalStorageDir    string
	S3Bucket           string
	S3Region           string
	S3Endpoint         string
	S3AccessKey        string
	S3SecretKey        string
	TurnstileSiteKey   string
	TurnstileSecretKey string
	CookieSecure        bool
	TrustProxyHeaders   bool
	MaintenanceMode     bool
	PIIPurgeInterval    time.Duration
	DBMaxConns          int
	MaxInFlightRequests int
	VoterIPRateLimit    int64
	AllowedHosts        []string
	AnalyticsURL        string
	AnalyticsAPISecret  string
}

// Load reads configuration from environment variables (and an optional .env file) and validates required security parameters.
func Load() (*Config, error) {
	loadDotEnv(".env")
	env := getEnv("CHAGUZI_ENV", "development")
	port := getEnv("PORT", "8080")
	baseURL := strings.TrimRight(getEnv("BASE_URL", "http://localhost:"+port), "/")
	mediaBaseURL := strings.TrimRight(getEnv("MEDIA_BASE_URL", baseURL+"/media"), "/")

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" && env == "production" {
		return nil, errors.New("DATABASE_URL is required in production")
	}

	sessionSecret := os.Getenv("SESSION_SECRET")
	if sessionSecret == "" {
		if env == "production" {
			return nil, errors.New("SESSION_SECRET is required in production")
		}
		sessionSecret = "dev-only-session-secret-change-me-32bytes"
	}
	if len(sessionSecret) < 32 {
		return nil, errors.New("SESSION_SECRET must be at least 32 characters")
	}

	kekRaw := os.Getenv("KEY_ENCRYPTION_KEY")
	var kek []byte
	if kekRaw == "" {
		if env == "production" {
			return nil, errors.New("KEY_ENCRYPTION_KEY is required in production")
		}
		sum := sha256.Sum256([]byte("dev-only-chaguzi-kek-do-not-use-in-prod"))
		kek = sum[:]
	} else {
		var err error
		kek, err = decodeKey32(kekRaw)
		if err != nil {
			return nil, fmt.Errorf("invalid KEY_ENCRYPTION_KEY: %w", err)
		}
	}

	otpPepper := os.Getenv("OTP_PEPPER")
	if otpPepper == "" {
		if env == "production" {
			return nil, errors.New("OTP_PEPPER is required in production")
		}
		otpPepper = "dev-only-otp-pepper-change-in-prod"
	}
	if env == "production" && len(otpPepper) < 32 {
		return nil, errors.New("OTP_PEPPER must be at least 32 characters in production")
	}

	emailProvider := strings.ToLower(getEnv("EMAIL_PROVIDER", "console"))
	switch emailProvider {
	case "console", "resend", "brevo":
	default:
		return nil, fmt.Errorf("unsupported EMAIL_PROVIDER %q", emailProvider)
	}
	if env == "production" && emailProvider == "console" {
		return nil, errors.New("EMAIL_PROVIDER=console is not permitted in production; configure resend or brevo")
	}

	storageProvider := strings.ToLower(getEnv("STORAGE_PROVIDER", "local"))
	switch storageProvider {
	case "local", "s3":
	default:
		return nil, fmt.Errorf("unsupported STORAGE_PROVIDER %q", storageProvider)
	}

	purgeMinutes := getEnvInt("PII_PURGE_INTERVAL_MINUTES", 60)
	dbMaxConns := clampInt(getEnvInt("DB_MAX_CONNS", 30), 5, 200)
	maxInFlight := clampInt(getEnvInt("MAX_INFLIGHT_REQUESTS", 1024), 64, 10000)
	voterIPLimit := int64(clampInt(getEnvInt("VOTER_IP_RATE_LIMIT", 1500), 40, 10000))
	var allowedHosts []string
	if rawHosts := strings.TrimSpace(os.Getenv("ALLOWED_HOSTS")); rawHosts != "" {
		for _, h := range strings.Split(rawHosts, ",") {
			if clean := strings.ToLower(strings.TrimSpace(h)); clean != "" {
				allowedHosts = append(allowedHosts, clean)
			}
		}
	}

	cfg := &Config{
		Env:                 env,
		Port:                port,
		BaseURL:             baseURL,
		MediaBaseURL:        mediaBaseURL,
		DatabaseURL:         dbURL,
		RedisURL:            os.Getenv("REDIS_URL"),
		SessionSecret:       []byte(sessionSecret),
		KeyEncryptionKey:    kek,
		OTPPepper:           []byte(otpPepper),
		EmailProvider:       emailProvider,
		ResendAPIKey:        os.Getenv("RESEND_API_KEY"),
		BrevoAPIKey:         os.Getenv("BREVO_API_KEY"),
		BrevoSMSSender:      getEnv("BREVO_SMS_SENDER", "Chaguzi"),
		EmailFrom:           getEnv("EMAIL_FROM", "no-reply@chaguzi.local"),
		EmailFromName:       getEnv("EMAIL_FROM_NAME", "Chaguzi Voting Portal"),
		SetupAccessCode:     strings.TrimSpace(os.Getenv("SETUP_ACCESS_CODE")),
		StorageProvider:     storageProvider,
		LocalStorageDir:     getEnv("LOCAL_STORAGE_DIR", "./local_media"),
		S3Bucket:            os.Getenv("S3_BUCKET"),
		S3Region:            getEnv("S3_REGION", "auto"),
		S3Endpoint:          os.Getenv("S3_ENDPOINT"),
		S3AccessKey:         os.Getenv("S3_ACCESS_KEY"),
		S3SecretKey:         os.Getenv("S3_SECRET_KEY"),
		TurnstileSiteKey:    os.Getenv("TURNSTILE_SITE_KEY"),
		TurnstileSecretKey:  os.Getenv("TURNSTILE_SECRET_KEY"),
		CookieSecure:        getEnvBool("COOKIE_SECURE", env == "production"),
		TrustProxyHeaders:   getEnvBool("TRUST_PROXY_HEADERS", env == "production"),
		MaintenanceMode:     getEnvBool("MAINTENANCE_MODE", false),
		PIIPurgeInterval:    time.Duration(purgeMinutes) * time.Minute,
		DBMaxConns:          dbMaxConns,
		MaxInFlightRequests: maxInFlight,
		VoterIPRateLimit:    voterIPLimit,
		AllowedHosts:        allowedHosts,
		AnalyticsURL:        strings.TrimRight(os.Getenv("ANALYTICS_URL"), "/"),
		AnalyticsAPISecret:  strings.TrimSpace(os.Getenv("ANALYTICS_API_SECRET")),
	}

	if cfg.EmailProvider == "resend" && cfg.ResendAPIKey == "" {
		return nil, errors.New("RESEND_API_KEY is required when EMAIL_PROVIDER=resend")
	}
	if cfg.EmailProvider == "brevo" && cfg.BrevoAPIKey == "" {
		return nil, errors.New("BREVO_API_KEY is required when EMAIL_PROVIDER=brevo")
	}
	if cfg.StorageProvider == "s3" && (cfg.S3Bucket == "" || cfg.S3AccessKey == "" || cfg.S3SecretKey == "") {
		return nil, errors.New("S3_BUCKET, S3_ACCESS_KEY, and S3_SECRET_KEY are required when STORAGE_PROVIDER=s3")
	}

	return cfg, nil
}

func clampInt(v, minVal, maxVal int) int {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func decodeKey32(raw string) ([]byte, error) {
	if len(raw) == 64 {
		b, err := hex.DecodeString(raw)
		if err == nil && len(b) == 32 {
			return b, nil
		}
	}
	if len(raw) == 32 {
		return []byte(raw), nil
	}
	return nil, errors.New("expected 64-char hex or 32-byte raw key")
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

func getEnvInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if key != "" {
			if _, exists := os.LookupEnv(key); !exists {
				_ = os.Setenv(key, val)
			}
		}
	}
}
