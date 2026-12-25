package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"spellweb/internal/store"
)

func TestTelemetryConfigDefaultsAndOverrides(t *testing.T) {
	cfg, err := LoadConfigFrom(func(string) string { return "" })
	if err != nil {
		t.Fatalf("LoadConfigFrom defaults: %v", err)
	}
	if !cfg.Telemetry || cfg.TelemetryRetentionDays != DefaultTelemetryRetentionDays {
		t.Fatalf("telemetry defaults wrong: %+v", cfg)
	}
	env := map[string]string{
		"SPELLWEB_TELEMETRY":                "0",
		"SPELLWEB_TELEMETRY_RETENTION_DAYS": "30",
	}
	cfg, err = LoadConfigFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("LoadConfigFrom overrides: %v", err)
	}
	if cfg.Telemetry || cfg.TelemetryRetentionDays != 30 {
		t.Fatalf("telemetry overrides wrong: %+v", cfg)
	}
	if _, err := LoadConfigFrom(func(k string) string {
		if k == "SPELLWEB_TELEMETRY_RETENTION_DAYS" {
			return "many"
		}
		return ""
	}); err == nil || !strings.Contains(err.Error(), "SPELLWEB_TELEMETRY_RETENTION_DAYS") {
		t.Fatalf("invalid telemetry retention error = %v", err)
	}
}

func TestTelemetryRecordsHostedSearchAndHomeSearch(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.Telemetry = true
		cfg.TelemetryRetentionDays = 30
	})
	headers := map[string]string{
		"User-Agent":         "SpellTestAgent/1.0",
		"X-Spellweb-Surface": "web",
		"Accept-Language":    "en-US",
	}
	res := env.do("GET", "/api/search?q=undo+commit&tool=git", nil, headers)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("api search status = %d", res.StatusCode)
	}
	events, err := env.store.ListTelemetry(10, "search")
	if err != nil {
		t.Fatalf("ListTelemetry: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 search event, got %d: %+v", len(events), events)
	}
	e := events[0]
	if e.Event != "search" || e.Surface != "web" || e.Endpoint != "/api/search" || e.AuthMode != "anonymous" {
		t.Fatalf("unexpected search telemetry identity: %+v", e)
	}
	if e.Query != "undo commit" || e.ToolFilter != "git" || e.ResultCount != 2 {
		t.Fatalf("unexpected search telemetry payload: %+v", e)
	}
	if len(e.TopEntries) != 2 || e.TopEntries[0] != "git:commit" || e.TopEntries[1] != "git:push" {
		t.Fatalf("unexpected top entries: %+v", e.TopEntries)
	}
	if !e.Success || e.Status != http.StatusOK || e.VisitorHash == "" || e.UserAgent != "SpellTestAgent/1.0" {
		t.Fatalf("missing search telemetry fields: %+v", e)
	}
	firstHash := e.VisitorHash

	res = env.do("GET", "/?q=undo", nil, map[string]string{
		"User-Agent":      "SpellTestAgent/1.0",
		"Accept-Language": "en-US",
	})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("home search status = %d", res.StatusCode)
	}
	events, err = env.store.ListTelemetry(10, "search")
	if err != nil {
		t.Fatalf("ListTelemetry after home: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 search events, got %d: %+v", len(events), events)
	}
	home := events[0]
	if home.Surface != "web" || home.Endpoint != "/" || home.Query != "undo" || home.ResultCount != 2 || !home.Success {
		t.Fatalf("unexpected home search telemetry: %+v", home)
	}
	if home.VisitorHash != firstHash {
		t.Fatalf("same visitor on same day got different hashes: %q != %q", home.VisitorHash, firstHash)
	}
}

func TestTelemetryDisabledByDefault(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/api/search?q=undo", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("search status = %d", res.StatusCode)
	}
	res = env.do("POST", "/api/telemetry", map[string]any{"event": "search_click", "query": "undo"}, map[string]string{"X-Spellweb-Surface": "web"})
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("disabled telemetry client event status = %d, want 204", res.StatusCode)
	}
	events, err := env.store.ListTelemetry(10, "")
	if err != nil {
		t.Fatalf("ListTelemetry: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("telemetry should be disabled by default in Config, got %+v", events)
	}
}

func TestTelemetryRecordsCastsAndRedactsSecrets(t *testing.T) {
	fp := newFakeProvider(t)
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.Telemetry = true
		cfg.TelemetryRetentionDays = 30
		cfg.WebCast = true
		cfg.WebPerMin = 100
		cfg.LLMBaseURL = fp.baseURL()
	})
	tok := env.createToken("cli", 20, 50)

	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo last commit"}, map[string]string{"X-Spellweb-Surface": "web"})
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("anonymous cast status = %d", res.StatusCode)
	}
	res = env.do("POST", "/api/cast", map[string]any{"goal": "sk-or-secretvalue123 undo last commit"}, bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("token cast status = %d", res.StatusCode)
	}
	res = env.do("POST", "/v1/cast", castRequest("sk-or-secretvalue456 undo last commit"), bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("v1 cast status = %d", res.StatusCode)
	}

	events, err := env.store.ListTelemetry(10, "cast")
	if err != nil {
		t.Fatalf("ListTelemetry: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 cast events, got %d: %+v", len(events), events)
	}
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{tok.Token, "sk-test-provider-key", "secretvalue123", "secretvalue456"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("telemetry leaked secret %q: %s", secret, raw)
		}
	}

	v1 := events[0]
	if v1.Endpoint != "/v1/cast" || v1.AuthMode != "token" || v1.TokenID != tok.ID || v1.Model != "test-model" {
		t.Fatalf("unexpected v1 cast telemetry: %+v", v1)
	}
	if v1.Query != "[redacted] undo last commit" || !v1.Success || v1.Status != http.StatusOK {
		t.Fatalf("unexpected v1 cast payload: %+v", v1)
	}

	tokenCast := events[1]
	if tokenCast.Endpoint != "/api/cast" || tokenCast.AuthMode != "token" || tokenCast.TokenID != tok.ID {
		t.Fatalf("unexpected token api cast telemetry: %+v", tokenCast)
	}
	if tokenCast.Query != "[redacted] undo last commit" || tokenCast.ResultCount != 1 ||
		len(tokenCast.TopEntries) != 1 || tokenCast.TopEntries[0] != "git:commit" {
		t.Fatalf("unexpected token api cast payload: %+v", tokenCast)
	}

	anonymous := events[2]
	if anonymous.Endpoint != "/api/cast" || anonymous.Surface != "web" || anonymous.AuthMode != "anonymous" || anonymous.TokenID != "" {
		t.Fatalf("unexpected anonymous cast telemetry: %+v", anonymous)
	}
	if anonymous.Query != "undo last commit" || anonymous.Model != "deepseek-v4.1-flash:free" ||
		anonymous.ResultCount != 1 || anonymous.TopEntries[0] != "git:commit" || !anonymous.Success {
		t.Fatalf("unexpected anonymous cast payload: %+v", anonymous)
	}
}

func TestTelemetryRecordsFailedCast(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.Telemetry = true
		cfg.TelemetryRetentionDays = 30
		cfg.WebCast = true
		cfg.WebPerMin = 100
	})
	env.fake.castErr = errors.New("boom")
	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo last commit"}, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("failed cast status = %d", res.StatusCode)
	}
	events, err := env.store.ListTelemetry(10, "cast")
	if err != nil {
		t.Fatalf("ListTelemetry: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 failed cast event, got %d", len(events))
	}
	e := events[0]
	if e.Success || e.Status != http.StatusServiceUnavailable || e.Detail != "cast failed" || e.Query != "undo last commit" {
		t.Fatalf("unexpected failed cast telemetry: %+v", e)
	}
}

func TestTelemetryPurgesOldRowsOnFirstEvent(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.Telemetry = true
		cfg.TelemetryRetentionDays = 30
	})
	if _, err := env.store.RecordTelemetry(store.TelemetryEvent{
		TS: "2020-01-01T00:00:00Z", Event: "search", Query: "ancient", Success: true, Status: 200,
	}); err != nil {
		t.Fatalf("seed old telemetry: %v", err)
	}
	res := env.do("GET", "/api/search?q=undo", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("search status = %d", res.StatusCode)
	}
	events, err := env.store.ListTelemetry(10, "")
	if err != nil {
		t.Fatalf("ListTelemetry: %v", err)
	}
	for _, e := range events {
		if e.Query == "ancient" {
			t.Fatalf("old telemetry row was not purged: %+v", events)
		}
	}
	if len(events) != 1 || events[0].Query != "undo" {
		t.Fatalf("unexpected telemetry after purge: %+v", events)
	}
}

func TestAPITelemetryClientEvents(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.Telemetry = true
		cfg.TelemetryRetentionDays = 30
	})
	webHeaders := map[string]string{"X-Spellweb-Surface": "web", "User-Agent": "SpellTestAgent/1.0"}
	res := env.do("POST", "/api/telemetry", map[string]any{
		"event": "search_click", "query": "undo", "entry_id": "git:commit", "position": 2,
	}, webHeaders)
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("search_click status = %d, want 204", res.StatusCode)
	}
	res = env.do("POST", "/api/telemetry", map[string]any{
		"event": "cast_copy", "query": "undo last commit", "entry_id": "git:commit", "position": 1,
	}, webHeaders)
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("cast_copy status = %d, want 204", res.StatusCode)
	}
	clicks, err := env.store.ListTelemetry(10, "search_click")
	if err != nil {
		t.Fatalf("ListTelemetry: %v", err)
	}
	if len(clicks) != 1 {
		t.Fatalf("expected 1 click event, got %d", len(clicks))
	}
	c := clicks[0]
	if c.Surface != "web" || c.Endpoint != "/api/telemetry" || c.Query != "undo" || c.ClickedEntry != "git:commit" ||
		c.Position != 2 || c.Status != http.StatusNoContent || !c.Success || c.VisitorHash == "" {
		t.Fatalf("unexpected click telemetry: %+v", c)
	}
	copies, err := env.store.ListTelemetry(10, "cast_copy")
	if err != nil || len(copies) != 1 || copies[0].ClickedEntry != "git:commit" {
		t.Fatalf("unexpected copy telemetry: %+v err=%v", copies, err)
	}

	bad := []struct {
		name string
		body any
		want int
	}{
		{"unknown event", map[string]any{"event": "pageview"}, http.StatusBadRequest},
		{"long query", map[string]any{"event": "cast_copy", "query": strings.Repeat("x", maxGoalChars+1)}, http.StatusBadRequest},
		{"bad position", map[string]any{"event": "cast_copy", "position": -1}, http.StatusBadRequest},
		{"long entry", map[string]any{"event": "cast_copy", "entry_id": strings.Repeat("x", maxTelemetryEntryChars+1)}, http.StatusBadRequest},
		{"bad body", "{oops", http.StatusBadRequest},
	}
	for _, tc := range bad {
		res := env.do("POST", "/api/telemetry", tc.body, webHeaders)
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatalf("%s: status = %d, want %d", tc.name, res.StatusCode, tc.want)
		}
	}
}

func TestVisitorHashIsDayScoped(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.Telemetry = true
		cfg.TelemetryRetentionDays = 30
	})
	day := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	env.srv.now = func() time.Time { return day }
	req := httptest.NewRequest("GET", "/api/search?q=undo", nil)
	req.RemoteAddr = "203.0.113.5:4321"
	req.Header.Set("User-Agent", "Agent/1")
	req.Header.Set("Accept-Language", "en")
	first := env.srv.visitorHash(req)
	if first == "" {
		t.Fatal("visitor hash is empty")
	}
	if again := env.srv.visitorHash(req); again != first {
		t.Fatalf("visitor hash changed within the same day: %q != %q", again, first)
	}
	req.Header.Set("User-Agent", "Agent/2")
	if other := env.srv.visitorHash(req); other == first {
		t.Fatal("visitor hash ignored user agent change")
	}
	req.Header.Set("User-Agent", "Agent/1")
	env.srv.now = func() time.Time { return day.AddDate(0, 0, 1) }
	if next := env.srv.visitorHash(req); next == first {
		t.Fatal("visitor hash did not rotate on the next UTC day")
	}
}

func TestAdminTelemetryAndSummary(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.Telemetry = true
		cfg.TelemetryRetentionDays = 30
	})
	admin := bearer(testAdminToken)

	res := env.do("GET", "/api/search?q=undo+commit", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("search status = %d", res.StatusCode)
	}
	res = env.do("POST", "/api/telemetry", map[string]any{"event": "search_click", "query": "undo commit", "entry_id": "git:commit", "position": 1}, map[string]string{"X-Spellweb-Surface": "web"})
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("click status = %d", res.StatusCode)
	}

	res = env.do("GET", "/admin/telemetry?limit=10", nil, admin)
	if ct := res.Header.Get("Cache-Control"); ct != "no-store" {
		t.Fatalf("admin telemetry Cache-Control = %q", ct)
	}
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("admin telemetry status = %d body=%v", res.StatusCode, body)
	}
	events, ok := body["events"].([]any)
	if !ok || len(events) != 2 {
		t.Fatalf("expected 2 telemetry events, got %v", body["events"])
	}
	res = env.do("GET", "/admin/telemetry?event=search_click&limit=10", nil, admin)
	body = env.json(res)
	if res.StatusCode != http.StatusOK || len(body["events"].([]any)) != 1 {
		t.Fatalf("filtered admin telemetry status=%d body=%v", res.StatusCode, body)
	}

	res = env.do("GET", "/admin/telemetry/summary?days=7&limit=5", nil, admin)
	body = env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("admin telemetry summary status=%d body=%v", res.StatusCode, body)
	}
	if body["searches"].(float64) != 1 || body["search_clicks"].(float64) != 1 {
		t.Fatalf("unexpected telemetry summary: %v", body)
	}
	if top, ok := body["top_searches"].([]any); !ok || len(top) != 1 {
		t.Fatalf("unexpected top_searches: %v", body["top_searches"])
	}

	for _, tc := range []struct {
		path string
		want int
	}{
		{"/admin/telemetry?limit=0", http.StatusBadRequest},
		{"/admin/telemetry?limit=9999", http.StatusBadRequest},
		{"/admin/telemetry/summary?days=0", http.StatusBadRequest},
		{"/admin/telemetry/summary?days=999", http.StatusBadRequest},
		{"/admin/telemetry/summary?limit=0", http.StatusBadRequest},
	} {
		res := env.do("GET", tc.path, nil, admin)
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Fatalf("%s: status = %d, want %d", tc.path, res.StatusCode, tc.want)
		}
	}

	disabled := newTestEnv(t, func(cfg *Config, opts *Options) { cfg.AdminToken = "" })
	res = disabled.do("GET", "/admin/telemetry", nil, admin)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled admin telemetry status = %d, want 404", res.StatusCode)
	}
	res = disabled.do("GET", "/admin/telemetry/summary", nil, admin)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled admin telemetry summary status = %d, want 404", res.StatusCode)
	}
	res = env.do("GET", "/admin/telemetry", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated admin telemetry status = %d, want 401", res.StatusCode)
	}
}
