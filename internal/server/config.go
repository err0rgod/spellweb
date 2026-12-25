// Package server implements the spellweb HTTP server: the public JSON API,
// server-rendered HTML pages backed by the spell CLI, token-authenticated
// cast proxy, admin endpoints, rate limits, quotas, and audit logging.
package server

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Default configuration values. They match docs/design.md.
const (
	DefaultAddr                   = "127.0.0.1:8080"
	DefaultDataDir                = "./spellweb-data"
	DefaultSpellBin               = "spell"
	DefaultPacks                  = "git,curl,gh,docker"
	DefaultLLMBaseURL             = "https://tokenharbor.ai/v1"
	DefaultLLMModel               = "deepseek-v4.1-flash:free"
	DefaultFallbackLLMModel       = "deepseek-v4-flash:free"
	DefaultDailyCasts             = 50
	DefaultPerMin                 = 6
	DefaultGlobalMaxInflight      = 4
	DefaultWebDailyCap            = 200
	DefaultTelemetryRetentionDays = 90
)

// Tunables that are not exposed as environment variables. They have sane
// production defaults and exist as fields so tests can shorten waits.
const (
	defaultProviderTimeout = 30 * time.Second
	defaultCastTimeout     = 90 * time.Second
	defaultQueryTimeout    = 15 * time.Second
	defaultCompleteTimeout = 5 * time.Second
	defaultGlobalWait      = 2 * time.Second
	defaultWebPerMin       = 6
)

// Config holds the runtime configuration for spellweb. Load it with
// LoadConfig or LoadConfigFrom.
type Config struct {
	// Addr is the TCP listen address (SPELLWEB_ADDR).
	Addr string
	// DataDir holds spellweb.db and the packs/ directory (SPELLWEB_DATA_DIR).
	DataDir string
	// AdminToken enables /admin routes when non-empty (SPELLWEB_ADMIN_TOKEN).
	AdminToken string
	// SpellBin is the spell CLI binary path or name (SPELLWEB_SPELL_BIN).
	SpellBin string
	// Packs are tool pack IDs ensured at startup (SPELLWEB_PACKS).
	Packs []string
	// ProviderKey is the server-held LLM API key (TOKENHARBOR_API_KEY).
	// Cast is disabled when it is empty.
	ProviderKey string
	// LLMBaseURL is the OpenAI-compatible provider base URL
	// (SPELL_LLM_BASE_URL), without a trailing slash.
	LLMBaseURL string
	// LLMModel is the model used for casts (SPELL_LLM_MODEL).
	LLMModel string
	// LLMFallbackModel is an optional second model tried once when the
	// primary model fails with a retryable provider error
	// (SPELL_LLM_FALLBACK_MODEL). Empty disables fallback. A value equal to
	// LLMModel also disables the retry because duplicates are skipped.
	LLMFallbackModel string
	// DefaultDailyCasts is the default per-token daily quota
	// (SPELLWEB_DEFAULT_DAILY_CASTS).
	DefaultDailyCasts int
	// DefaultPerMin is the default per-token per-minute limit
	// (SPELLWEB_DEFAULT_PER_MIN).
	DefaultPerMin int
	// GlobalMaxInflight bounds concurrent cast requests
	// (SPELLWEB_GLOBAL_MAX_INFLIGHT).
	GlobalMaxInflight int
	// WebCast enables POST /api/cast when true (SPELLWEB_WEB_CAST=1).
	WebCast bool
	// TrustProxy makes the server use the X-Real-IP or X-Forwarded-For
	// header from a loopback reverse proxy (SPELLWEB_TRUST_PROXY=1) for
	// client IP attribution and per-IP rate limits.
	TrustProxy bool
	// WebDailyCap is the global daily cap for web casts
	// (SPELLWEB_WEB_DAILY_CAP).
	WebDailyCap int
	// Telemetry enables hosted product telemetry for website search and cast
	// requests (SPELLWEB_TELEMETRY, enabled by default). Set it to 0 to
	// disable telemetry collection.
	Telemetry bool
	// TelemetryRetentionDays is how many UTC days of telemetry rows are kept
	// (SPELLWEB_TELEMETRY_RETENTION_DAYS, default 90).
	TelemetryRetentionDays int

	// ProviderTimeout bounds one upstream chat completion call.
	ProviderTimeout time.Duration
	// CastTimeout bounds one `spell cast` subprocess call.
	CastTimeout time.Duration
	// QueryTimeout bounds spell list/search/tool/entry subprocess calls.
	QueryTimeout time.Duration
	// CompleteTimeout bounds `spell complete` subprocess calls.
	CompleteTimeout time.Duration
	// GlobalWait is how long a cast waits for a global concurrency slot
	// before returning 429.
	GlobalWait time.Duration
	// WebPerMin is the per-IP per-minute limit for POST /api/cast.
	WebPerMin int
}

// LoadConfig reads configuration from the process environment.
func LoadConfig() (Config, error) {
	return LoadConfigFrom(os.Getenv)
}

// LoadConfigFrom reads configuration using getenv. Invalid numeric values,
// malformed URLs, and empty required addresses produce descriptive errors.
func LoadConfigFrom(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	get := func(key, def string) string {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			return def
		}
		return v
	}
	cfg := Config{
		Addr:             get("SPELLWEB_ADDR", DefaultAddr),
		DataDir:          strings.TrimSpace(getenv("SPELLWEB_DATA_DIR")),
		AdminToken:       strings.TrimSpace(getenv("SPELLWEB_ADMIN_TOKEN")),
		SpellBin:         get("SPELLWEB_SPELL_BIN", DefaultSpellBin),
		ProviderKey:      strings.TrimSpace(getenv("TOKENHARBOR_API_KEY")),
		LLMBaseURL:       strings.TrimRight(get("SPELL_LLM_BASE_URL", DefaultLLMBaseURL), "/"),
		LLMModel:         get("SPELL_LLM_MODEL", DefaultLLMModel),
		LLMFallbackModel: get("SPELL_LLM_FALLBACK_MODEL", DefaultFallbackLLMModel),
		ProviderTimeout:  defaultProviderTimeout,
		CastTimeout:      defaultCastTimeout,
		QueryTimeout:     defaultQueryTimeout,
		CompleteTimeout:  defaultCompleteTimeout,
		GlobalWait:       defaultGlobalWait,
		WebPerMin:        defaultWebPerMin,
	}
	if cfg.DataDir == "" {
		cfg.DataDir = DefaultDataDir
	}
	if cfg.Addr == "" {
		return Config{}, fmt.Errorf("SPELLWEB_ADDR must not be empty")
	}
	u, err := url.Parse(cfg.LLMBaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Config{}, fmt.Errorf("SPELL_LLM_BASE_URL must be an http or https URL, got %q", cfg.LLMBaseURL)
	}
	if cfg.LLMModel == "" {
		return Config{}, fmt.Errorf("SPELL_LLM_MODEL must not be empty")
	}

	if raw := strings.TrimSpace(getenv("SPELLWEB_PACKS")); raw == "" {
		cfg.Packs = splitPacks(DefaultPacks)
	} else {
		cfg.Packs = splitPacks(raw)
	}

	var perr error
	if cfg.DefaultDailyCasts, perr = envNonNegativeInt(getenv, "SPELLWEB_DEFAULT_DAILY_CASTS", DefaultDailyCasts); perr != nil {
		return Config{}, perr
	}
	if cfg.DefaultPerMin, perr = envNonNegativeInt(getenv, "SPELLWEB_DEFAULT_PER_MIN", DefaultPerMin); perr != nil {
		return Config{}, perr
	}
	if cfg.GlobalMaxInflight, perr = envPositiveInt(getenv, "SPELLWEB_GLOBAL_MAX_INFLIGHT", DefaultGlobalMaxInflight); perr != nil {
		return Config{}, perr
	}
	if cfg.WebDailyCap, perr = envNonNegativeInt(getenv, "SPELLWEB_WEB_DAILY_CAP", DefaultWebDailyCap); perr != nil {
		return Config{}, perr
	}
	if cfg.TelemetryRetentionDays, perr = envPositiveInt(getenv, "SPELLWEB_TELEMETRY_RETENTION_DAYS", DefaultTelemetryRetentionDays); perr != nil {
		return Config{}, perr
	}
	cfg.Telemetry = true
	if raw := strings.TrimSpace(getenv("SPELLWEB_TELEMETRY")); raw != "" {
		cfg.Telemetry = parseBoolFlag(raw)
	}
	cfg.WebCast = parseBoolFlag(getenv("SPELLWEB_WEB_CAST"))
	cfg.TrustProxy = parseBoolFlag(getenv("SPELLWEB_TRUST_PROXY"))
	return cfg, nil
}

// Validate checks the config for internal consistency. LoadConfig already
// validates environment values; Validate is used by New for configs built in
// code and tests.
func (c Config) Validate() error {
	if strings.TrimSpace(c.Addr) == "" {
		return errors.New("config: Addr must not be empty")
	}
	if strings.TrimSpace(c.DataDir) == "" {
		return errors.New("config: DataDir must not be empty")
	}
	if strings.TrimSpace(c.SpellBin) == "" {
		return errors.New("config: SpellBin must not be empty")
	}
	if c.GlobalMaxInflight <= 0 {
		return errors.New("config: GlobalMaxInflight must be positive")
	}
	if c.DefaultDailyCasts < 0 {
		return errors.New("config: DefaultDailyCasts must be >= 0")
	}
	if c.DefaultPerMin < 0 {
		return errors.New("config: DefaultPerMin must be >= 0")
	}
	if c.WebDailyCap < 0 {
		return errors.New("config: WebDailyCap must be >= 0")
	}
	if c.TelemetryRetentionDays < 0 {
		return errors.New("config: TelemetryRetentionDays must be >= 0")
	}
	if c.Telemetry && c.TelemetryRetentionDays <= 0 {
		return errors.New("config: TelemetryRetentionDays must be positive when Telemetry is enabled")
	}
	if c.ProviderTimeout <= 0 {
		return errors.New("config: ProviderTimeout must be positive")
	}
	if c.CastTimeout <= 0 {
		return errors.New("config: CastTimeout must be positive")
	}
	if c.QueryTimeout <= 0 {
		return errors.New("config: QueryTimeout must be positive")
	}
	if c.CompleteTimeout <= 0 {
		return errors.New("config: CompleteTimeout must be positive")
	}
	if c.GlobalWait <= 0 {
		return errors.New("config: GlobalWait must be positive")
	}
	if c.WebPerMin <= 0 {
		return errors.New("config: WebPerMin must be positive")
	}
	if c.ProviderKey != "" {
		u, err := url.Parse(c.LLMBaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("config: LLMBaseURL must be an http or https URL, got %q", c.LLMBaseURL)
		}
		if strings.TrimSpace(c.LLMModel) == "" {
			return errors.New("config: LLMModel must not be empty")
		}
	}
	return nil
}

func splitPacks(raw string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, part := range strings.Split(raw, ",") {
		id := strings.ToLower(strings.TrimSpace(part))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func parseBoolFlag(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envNonNegativeInt(getenv func(string) string, key string, def int) (int, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer, got %q", key, raw)
	}
	return n, nil
}

func envPositiveInt(getenv func(string) string, key string, def int) (int, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", key, raw)
	}
	return n, nil
}
