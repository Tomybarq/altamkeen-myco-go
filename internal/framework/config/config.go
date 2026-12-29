// Package config loads application configuration from a .env file (if present)
// and the process environment. Environment variables always win over .env.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config is the root configuration object, resolved once at boot.
type Config struct {
	App        AppConfig
	DB         DBConfig
	Supabase   SupabaseConfig
	Redis      RedisConfig
	ClickHouse ClickHouseConfig
	Telemetry  TelemetryConfig
	Mail       MailConfig
}

type AppConfig struct {
	Name     string
	Env      string
	Debug    bool
	URL      string
	Port     int
	Key      string
	Locale   string
	Timezone string
	// CookieSecure marks session/CSRF cookies Secure. It defaults to true
	// unless APP_ENV=local, and can be overridden with COOKIE_SECURE.
	CookieSecure bool
}

type DBConfig struct {
	DSN             string
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
}

// SupabaseConfig holds the non-secret project coordinates used by the app.
// SecretKey is server-side only and must never be exposed to clients or logs.
type SupabaseConfig struct {
	URL            string
	PublishableKey string
	JWKSURL        string
	SecretKey      string
}

type RedisConfig struct {
	Addr     string
	Password string
	DB       int
	Prefix   string
}

type ClickHouseConfig struct {
	Addr     string
	Database string
	Username string
	Password string
	Timeout  time.Duration
}

type TelemetryConfig struct {
	ServiceName  string
	LogLevel     string
	OTLPEndpoint string
	MetricsOn    bool
}

type MailConfig struct {
	Host string
	Port int
	From string
}

// Load reads APP_ENV_FILE (default ".env") when it exists, then overlays the
// process environment and validates the result.
func Load() (*Config, error) {
	if err := loadDotEnv(env("APP_ENV_FILE", ".env")); err != nil {
		return nil, err
	}

	appEnv := env("APP_ENV", "local")
	cfg := &Config{
		App: AppConfig{
			Name:         env("APP_NAME", "myco"),
			Env:          appEnv,
			Debug:        envBool("APP_DEBUG", true),
			URL:          env("APP_URL", "http://localhost:8080"),
			Port:         envInt("APP_PORT", 8080),
			Key:          env("APP_KEY", "base64:ZGV2LW9ubHkta2V5LW5vdC1mb3ItcHJvZHVjdGlvbi0wMDA="),
			Locale:       env("APP_LOCALE", "en"),
			Timezone:     env("APP_TIMEZONE", "UTC"),
			CookieSecure: envBool("COOKIE_SECURE", appEnv != "local"),
		},
		DB: DBConfig{
			DSN:             env("DATABASE_URL", "postgres://myco:myco@localhost:5432/myco?sslmode=disable"),
			MaxOpenConns:    envInt("DB_MAX_OPEN_CONNS", 25),
			MaxIdleConns:    envInt("DB_MAX_IDLE_CONNS", 10),
			ConnMaxLifetime: envDuration("DB_CONN_MAX_LIFETIME", 30*time.Minute),
		},
		Supabase: SupabaseConfig{
			URL:            env("SUPABASE_URL", ""),
			PublishableKey: env("SUPABASE_PUBLISHABLE_KEY", ""),
			JWKSURL:        env("SUPABASE_JWKS_URL", ""),
			SecretKey:      env("SUPABASE_SECRET_KEY", ""),
		},
		Redis: RedisConfig{
			Addr:     env("REDIS_ADDR", "localhost:6379"),
			Password: env("REDIS_PASSWORD", ""),
			DB:       envInt("REDIS_DB", 0),
			Prefix:   env("REDIS_PREFIX", "myco:"),
		},
		ClickHouse: ClickHouseConfig{
			Addr:     env("CLICKHOUSE_ADDR", "localhost:9000"),
			Database: env("CLICKHOUSE_DATABASE", "analytics"),
			Username: env("CLICKHOUSE_USER", "default"),
			Password: env("CLICKHOUSE_PASSWORD", ""),
			Timeout:  envDuration("CLICKHOUSE_TIMEOUT", 10*time.Second),
		},
		Telemetry: TelemetryConfig{
			ServiceName:  env("OTEL_SERVICE_NAME", "myco"),
			LogLevel:     env("LOG_LEVEL", "info"),
			OTLPEndpoint: env("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
			MetricsOn:    envBool("METRICS_ENABLED", true),
		},
		Mail: MailConfig{
			Host: env("MAIL_HOST", "localhost"),
			Port: envInt("MAIL_PORT", 1025),
			From: env("MAIL_FROM", "noreply@myco.local"),
		},
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate enforces invariants that must hold for the process to start.
func (c *Config) Validate() error {
	if c.App.Port < 1 || c.App.Port > 65535 {
		return fmt.Errorf("config: APP_PORT %d out of range", c.App.Port)
	}
	if c.App.Env == "production" {
		if strings.Contains(c.App.Key, "ZGV2LW9ubHk") {
			return errors.New("config: APP_KEY must be set in production")
		}
		if c.DB.DSN == "" {
			return errors.New("config: DATABASE_URL is required")
		}
	}
	if c.ClickHouse.Addr == "" {
		return errors.New("config: CLICKHOUSE_ADDR is required")
	}
	if c.Supabase.URL != "" && !validHTTPURL(c.Supabase.URL) {
		return errors.New("config: SUPABASE_URL must be a valid http(s) URL")
	}
	if c.Supabase.JWKSURL != "" && !validHTTPURL(c.Supabase.JWKSURL) {
		return errors.New("config: SUPABASE_JWKS_URL must be a valid http(s) URL")
	}
	return nil
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// IsProduction reports whether the app runs in the production environment.
func (c *Config) IsProduction() bool { return c.App.Env == "production" }

// loadDotEnv parses a simple KEY=VALUE file. Missing files are ignored so the
// process can run with only environment variables (containers, CI).
func loadDotEnv(path string) error {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("config: open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if k == "" {
			continue
		}
		if _, exists := os.LookupEnv(k); !exists {
			if err := os.Setenv(k, v); err != nil {
				return fmt.Errorf("config: set %s: %w", k, err)
			}
		}
	}
	return sc.Err()
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envInt(key string, def int) int {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func envDuration(key string, def time.Duration) time.Duration {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}
