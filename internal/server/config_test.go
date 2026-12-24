package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestConfigDefaults(t *testing.T) {
	cfg, err := LoadConfigFrom(func(string) string { return "" })
	if err != nil {
		t.Fatalf("LoadConfigFrom: %v", err)
	}
	if cfg.Addr != DefaultAddr || cfg.DataDir != DefaultDataDir || cfg.SpellBin != DefaultSpellBin {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if strings.Join(cfg.Packs, ",") != DefaultPacks {
		t.Fatalf("packs = %v", cfg.Packs)
	}
	if cfg.LLMBaseURL != DefaultLLMBaseURL || cfg.LLMModel != DefaultLLMModel || cfg.LLMFallbackModel != DefaultFallbackLLMModel {
		t.Fatalf("llm defaults wrong: %+v", cfg)
	}
	if cfg.DefaultDailyCasts != DefaultDailyCasts || cfg.DefaultPerMin != DefaultPerMin {
		t.Fatalf("quota defaults wrong: %+v", cfg)
	}
	if cfg.GlobalMaxInflight != DefaultGlobalMaxInflight || cfg.WebDailyCap != DefaultWebDailyCap || cfg.WebCast {
		t.Fatalf("limits defaults wrong: %+v", cfg)
	}
	if cfg.ProviderKey != "" || cfg.AdminToken != "" {
		t.Fatal("secrets should default to empty")
	}
	if cfg.ProviderTimeout != defaultProviderTimeout || cfg.CastTimeout != defaultCastTimeout {
		t.Fatalf("timeouts wrong: %+v", cfg)
	}
}

func TestConfigFromEnv(t *testing.T) {
	env := map[string]string{
		"SPELLWEB_ADDR":                "0.0.0.0:9000",
		"SPELLWEB_DATA_DIR":            "/var/lib/spellweb",
		"SPELLWEB_ADMIN_TOKEN":         "admintok",
		"SPELLWEB_SPELL_BIN":           "/usr/local/bin/spell",
		"SPELLWEB_PACKS":               " git , gh ,git,, ",
		"TOKENHARBOR_API_KEY":          "provider-key-value",
		"SPELL_LLM_BASE_URL":           "https://api.example.test/v1/",
		"SPELL_LLM_MODEL":              "other-model",
		"SPELL_LLM_FALLBACK_MODEL":     "  fallback-model  ",
		"SPELLWEB_DEFAULT_DAILY_CASTS": "7",
		"SPELLWEB_DEFAULT_PER_MIN":     "3",
		"SPELLWEB_GLOBAL_MAX_INFLIGHT": "9",
		"SPELLWEB_WEB_CAST":            "1",
		"SPELLWEB_WEB_DAILY_CAP":       "11",
	}
	cfg, err := LoadConfigFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("LoadConfigFrom: %v", err)
	}
	if cfg.Addr != "0.0.0.0:9000" || cfg.DataDir != "/var/lib/spellweb" || cfg.AdminToken != "admintok" {
		t.Fatalf("basic env wrong: %+v", cfg)
	}
	if cfg.SpellBin != "/usr/local/bin/spell" || strings.Join(cfg.Packs, ",") != "git,gh" {
		t.Fatalf("spell env wrong: %+v", cfg)
	}
	if cfg.ProviderKey != "provider-key-value" || cfg.LLMBaseURL != "https://api.example.test/v1" || cfg.LLMModel != "other-model" || cfg.LLMFallbackModel != "fallback-model" {
		t.Fatalf("llm env wrong: %+v", cfg)
	}
	if cfg.DefaultDailyCasts != 7 || cfg.DefaultPerMin != 3 || cfg.GlobalMaxInflight != 9 || cfg.WebDailyCap != 11 || !cfg.WebCast {
		t.Fatalf("numeric env wrong: %+v", cfg)
	}
}

func TestConfigRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		key string
		val string
	}{
		{"SPELLWEB_DEFAULT_DAILY_CASTS", "abc"},
		{"SPELLWEB_DEFAULT_DAILY_CASTS", "-1"},
		{"SPELLWEB_DEFAULT_PER_MIN", "many"},
		{"SPELLWEB_DEFAULT_PER_MIN", "-5"},
		{"SPELLWEB_GLOBAL_MAX_INFLIGHT", "0"},
		{"SPELLWEB_GLOBAL_MAX_INFLIGHT", "four"},
		{"SPELLWEB_WEB_DAILY_CAP", "nope"},
		{"SPELLWEB_WEB_DAILY_CAP", "-3"},
		{"SPELL_LLM_BASE_URL", "ftp://example.test"},
		{"SPELL_LLM_BASE_URL", "not a url"},
	}
	for _, tc := range cases {
		_, err := LoadConfigFrom(func(k string) string {
			if k == tc.key {
				return tc.val
			}
			return ""
		})
		if err == nil {
			t.Fatalf("%s=%q: expected error", tc.key, tc.val)
		}
		if !strings.Contains(err.Error(), tc.key) {
			t.Fatalf("%s=%q: error should name the variable, got %v", tc.key, tc.val, err)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	cfg := defaultTestConfig(t)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default test config should validate: %v", err)
	}
	bad := cfg
	bad.GlobalMaxInflight = 0
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for zero inflight")
	}
	bad = cfg
	bad.ProviderKey = "k"
	bad.LLMBaseURL = "::::"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for bad provider URL")
	}
	// An empty fallback disables fallback and equal primary/fallback values
	// are allowed because the provider call skips duplicate attempts.
	for _, fallback := range []string{"", "test-model"} {
		ok := cfg
		ok.ProviderKey = "k"
		ok.LLMBaseURL = "https://provider.test/v1"
		ok.LLMModel = "test-model"
		ok.LLMFallbackModel = fallback
		if err := ok.Validate(); err != nil {
			t.Fatalf("fallback %q should validate: %v", fallback, err)
		}
	}
}

func TestFakeSpellEnvironmentAndArgv(t *testing.T) {
	f := fixture()
	f.addEntry(Entry{ID: "git:commit", Tool: "git", Path: []string{"commit"}, Summary: "Record"})

	providerKey := "provider-" + "secret-key"
	runner := NewRunner("spell", "/tmp/packs", []string{"git", "docker"}, []string{"TOKENHARBOR_API_KEY=" + providerKey}, nil)
	runner.Exec = f.exec
	if err := runner.EnsurePacks(t.Context()); err != nil {
		t.Fatalf("EnsurePacks: %v", err)
	}
	last := f.calls[len(f.calls)-1]
	if strings.Join(last, " ") != "add git docker" {
		t.Fatalf("unexpected add args: %v", last)
	}
	env := f.envs[len(f.envs)-1]
	foundPacks := false
	for _, kv := range env {
		if kv == "SPELL_PACKS_DIR=/tmp/packs" {
			foundPacks = true
		}
		if strings.HasPrefix(kv, "TOKENHARBOR_API_KEY=") {
			t.Fatal("provider key leaked into non-cast invocation")
		}
	}
	if !foundPacks {
		t.Fatal("SPELL_PACKS_DIR not set for spawn")
	}

	// Cast must set the provider environment and use the --json flag before
	// the goal.
	f.castResult = CastResult{Goal: "g", Proposals: []CastProposal{}}
	if _, err := runner.Cast(t.Context(), time.Second, "undo last commit"); err != nil {
		t.Fatalf("Cast: %v", err)
	}
	last = f.calls[len(f.calls)-1]
	if strings.Join(last, "|") != "cast|--json|undo last commit" {
		t.Fatalf("unexpected cast args: %v", last)
	}
	env = f.envs[len(f.envs)-1]
	foundKey := false
	for _, kv := range env {
		if kv == "TOKENHARBOR_API_KEY="+providerKey {
			foundKey = true
		}
	}
	if !foundKey {
		t.Fatal("provider key missing from cast env")
	}

	// Search args.
	f.searchHits = []SearchHit{{EntryID: "git:commit", Tool: "git", Score: 1}}
	if _, err := runner.Search(t.Context(), time.Second, "undo", 7, "git"); err != nil {
		t.Fatalf("Search: %v", err)
	}
	last = f.calls[len(f.calls)-1]
	if strings.Join(last, "|") != "--json|-n|7|-t|git|undo" {
		t.Fatalf("unexpected search args: %v", last)
	}
	// Entry by path uses <tool> <path...> --json.
	if _, err := runner.EntryByPath(t.Context(), time.Second, "git", []string{"commit"}); err != nil {
		t.Fatalf("EntryByPath: %v", err)
	}
	last = f.calls[len(f.calls)-1]
	if strings.Join(last, "|") != "git|commit|--json" {
		t.Fatalf("unexpected entry args: %v", last)
	}
}

func TestEnsurePacksToleratesOutcomes(t *testing.T) {
	f := fixture()
	runner := NewRunner("spell", t.TempDir(), []string{"git", "gh"}, nil, nil)
	runner.Exec = f.exec
	if err := runner.EnsurePacks(t.Context()); err != nil {
		t.Fatalf("EnsurePacks should tolerate bootstrap/up-to-date output: %v", err)
	}
	f.failAdd = true
	if err := runner.EnsurePacks(t.Context()); err == nil {
		t.Fatal("expected error when spell add fails")
	}
}

func TestRateLimiterTokenBucket(t *testing.T) {
	now := time.Unix(1000, 0)
	rl := newRateLimiter()
	rl.now = func() time.Time { return now }
	if !rl.allowToken("tok1", 2) || !rl.allowToken("tok1", 2) {
		t.Fatal("first two requests should pass")
	}
	if rl.allowToken("tok1", 2) {
		t.Fatal("third request in same instant should be limited")
	}
	// After 30 seconds at 2/min exactly one token refills.
	now = now.Add(30 * time.Second)
	if !rl.allowToken("tok1", 2) {
		t.Fatal("request after refill should pass")
	}
	if rl.allowToken("tok1", 2) {
		t.Fatal("second request after one-token refill should be limited")
	}
	// Independent keys do not interfere.
	if !rl.allowToken("tok2", 2) {
		t.Fatal("other token should have its own bucket")
	}
	// Zero limit denies.
	if rl.allowToken("tok3", 0) {
		t.Fatal("zero perMin should deny")
	}
}

func TestRateLimiterIPPruning(t *testing.T) {
	now := time.Unix(2000, 0)
	rl := newRateLimiter()
	rl.now = func() time.Time { return now }
	rl.maxEntries = 2
	rl.allowIP("10.0.0.1", 5)
	rl.allowIP("10.0.0.2", 5)
	now = now.Add(30 * time.Minute)
	rl.allowIP("10.0.0.3", 5)
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.ipMap) != 1 {
		t.Fatalf("expected stale entries pruned, got %d", len(rl.ipMap))
	}
}

func TestSecurityHeadersAnd404(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/healthz", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d", res.StatusCode)
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("X-Frame-Options") != "DENY" || res.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("wrong security header values: %v", res.Header)
	}
	res.Body.Close()
	// Cache-Control no-store on /api.
	res = env.do("GET", "/api/tools", nil, nil)
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("/api Cache-Control = %q", res.Header.Get("Cache-Control"))
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("/api Content-Type = %q", ct)
	}
	res.Body.Close()
	res = env.do("GET", "/v1/cast", nil, nil)
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("/v1 Cache-Control = %q", res.Header.Get("Cache-Control"))
	}
	res.Body.Close()
	res = env.do("GET", "/does-not-exist", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusNotFound || body["error"] == "" {
		t.Fatalf("unknown route status=%d body=%v", res.StatusCode, body)
	}
}

func TestRecoveryMiddlewareHidesPanic(t *testing.T) {
	e := newTestEnv(t, nil)
	handler := e.srv.recoverMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom with internal detail")
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "boom") || strings.Contains(rec.Body.String(), "internal detail") {
		t.Fatalf("panic detail leaked: %s", rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] != "internal server error" {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestLoggingRedactsSecrets(t *testing.T) {
	env := newTestEnv(t, nil)
	tok := env.createToken("logger", 10, 10)
	res := env.do("POST", "/v1/cast", map[string]any{"messages": []Message{{Role: "user", Content: "hi"}}}, bearer(tok.Token))
	res.Body.Close()
	logs := env.logs.String()
	if strings.Contains(logs, tok.Token) {
		t.Fatal("log leaked token plaintext")
	}
	if strings.Contains(logs, "Authorization") || strings.Contains(logs, "Bearer") {
		t.Fatal("log leaked authorization header")
	}
	if !strings.Contains(logs, "POST /v1/cast") {
		t.Fatalf("expected request log line, got %q", logs)
	}
}

func TestSpellFailureReturns503(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.listErr = errors.New("binary not found")
	res := env.do("GET", "/api/tools", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if body["error"] == "" {
		t.Fatal("expected error message")
	}
	if strings.Contains(body["error"].(string), "binary not found") {
		t.Fatalf("internal error leaked: %v", body["error"])
	}
}

func TestDefaultExecMissingBinary(t *testing.T) {
	runner := NewRunner("definitely-not-a-real-spell-binary-xyz", t.TempDir(), []string{"git"}, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := runner.ListTools(ctx, time.Second); err == nil {
		t.Fatal("expected error for missing binary")
	}
}

func TestBinaryOverreadLimitBuffer(t *testing.T) {
	b := &limitedBuffer{limit: 4}
	if _, err := b.Write([]byte("abcdefgh")); err != nil {
		t.Fatal(err)
	}
	if b.String() != "abcd" {
		t.Fatalf("limitedBuffer = %q", b.String())
	}
}
