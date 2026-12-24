package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAdminStatsDisabledAndAuth(t *testing.T) {
	disabled := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.AdminToken = ""
	})
	res := disabled.do("GET", "/admin/stats", nil, bearer(testAdminToken))
	body := disabled.json(res)
	if res.StatusCode != http.StatusNotFound || body["error"] == "" {
		t.Fatalf("disabled admin stats status=%d body=%v", res.StatusCode, body)
	}

	env := newTestEnv(t, nil)
	for _, headers := range []map[string]string{
		nil,
		{"Authorization": "Bearer wrong-token"},
		{"Authorization": "Basic " + testAdminToken},
	} {
		res := env.do("GET", "/admin/stats", nil, headers)
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("headers=%v: status = %d", headers, res.StatusCode)
		}
	}

	res = env.do("GET", "/admin/stats", nil, bearer(testAdminToken))
	if ct := res.Header.Get("Cache-Control"); ct != "no-store" {
		t.Fatalf("admin stats Cache-Control = %q", ct)
	}
	body = env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("admin stats status=%d body=%v", res.StatusCode, body)
	}
	required := []string{
		"day", "web_casts_today", "web_daily_cap", "global_max_inflight",
		"tokens_total", "tokens_active", "tokens_revoked",
		"audit_today_ok", "audit_today_failed",
	}
	for _, key := range required {
		if _, ok := body[key]; !ok {
			t.Fatalf("admin stats missing %q: %v", key, body)
		}
	}
	day, _ := body["day"].(string)
	if day != env.srv.today() {
		t.Fatalf("day = %q want %q", day, env.srv.today())
	}
	if _, err := time.Parse("2006-01-02", day); err != nil {
		t.Fatalf("day %q is not YYYY-MM-DD: %v", day, err)
	}
	for _, key := range []string{
		"web_casts_today", "tokens_total", "tokens_active", "tokens_revoked",
		"audit_today_ok", "audit_today_failed",
	} {
		if body[key].(float64) != 0 {
			t.Fatalf("%s = %v, want 0", key, body[key])
		}
	}
}

func TestAdminStatsCountsAfterCasts(t *testing.T) {
	fp := newFakeProvider(t)
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.LLMBaseURL = fp.baseURL()
		cfg.WebCast = true
		cfg.WebDailyCap = 7
		cfg.GlobalMaxInflight = 3
		cfg.WebPerMin = 10
	})
	active := env.createToken("active", 5, 10)
	revoked := env.createToken("revoked", 5, 10)
	if err := env.store.RevokeToken(revoked.ID); err != nil {
		t.Fatal(err)
	}

	// One anonymous successful cast.
	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo last commit"}, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("anonymous cast status = %d", res.StatusCode)
	}
	// One token-authenticated /api/cast and one token-authenticated /v1/cast.
	res = env.do("POST", "/api/cast", map[string]any{"goal": "undo last commit"}, bearer(active.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("token api cast status = %d", res.StatusCode)
	}
	res = env.do("POST", "/v1/cast", castRequest("hi"), bearer(active.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("token v1 cast status = %d", res.StatusCode)
	}
	// One failed anonymous request for the audit failure counter.
	res = env.do("POST", "/api/cast", map[string]any{"goal": ""}, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad anonymous cast status = %d", res.StatusCode)
	}

	res = env.do("GET", "/admin/stats", nil, bearer(testAdminToken))
	raw := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("admin stats status=%d body=%s", res.StatusCode, raw)
	}
	if strings.Contains(raw, "sk-test-provider-key") || strings.Contains(raw, active.Token) || strings.Contains(raw, revoked.Token) {
		t.Fatal("admin stats leaked a secret")
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	want := map[string]float64{
		"web_casts_today":     1,
		"web_daily_cap":       7,
		"global_max_inflight": 3,
		"tokens_total":        2,
		"tokens_active":       1,
		"tokens_revoked":      1,
		"audit_today_ok":      3,
		"audit_today_failed":  1,
	}
	for key, value := range want {
		if got, ok := body[key].(float64); !ok || got != value {
			t.Fatalf("%s = %v, want %v (body=%v)", key, body[key], value, body)
		}
	}
	if body["day"] != env.srv.today() {
		t.Fatalf("day = %v want %q", body["day"], env.srv.today())
	}
}
