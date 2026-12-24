package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"spellweb/internal/store"
)

func TestAdminRoutesDisabledWithoutToken(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) { cfg.AdminToken = "" })
	cases := []struct {
		method string
		path   string
		body   any
	}{
		{"POST", "/admin/tokens", map[string]any{"name": "x"}},
		{"GET", "/admin/tokens", nil},
		{"DELETE", "/admin/tokens/tok_x", nil},
		{"GET", "/admin/audit", nil},
		{"GET", "/admin/stats", nil},
	}
	for _, tc := range cases {
		res := env.do(tc.method, tc.path, tc.body, bearer("admin-test-token-123456"))
		body := env.json(res)
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s: status = %d body=%v", tc.method, tc.path, res.StatusCode, body)
		}
		if body["error"] == "" {
			t.Fatalf("%s %s: missing error message", tc.method, tc.path)
		}
	}
}

func TestAdminAuthRejectsBadCredentials(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, headers := range []map[string]string{
		nil,
		{"Authorization": "Bearer wrong-token"},
		{"Authorization": "Basic " + testAdminToken},
	} {
		res := env.do("GET", "/admin/tokens", nil, headers)
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("headers=%v: status = %d", headers, res.StatusCode)
		}
	}
}

func TestAdminCreateListRevokeToken(t *testing.T) {
	env := newTestEnv(t, nil)
	admin := bearer(testAdminToken)

	res := env.do("POST", "/admin/tokens", map[string]any{"name": "laptop", "daily_casts": 12, "per_min": 3}, admin)
	body := env.json(res)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create status=%d body=%v", res.StatusCode, body)
	}
	plaintext, _ := body["token"].(string)
	if !strings.HasPrefix(plaintext, "sw_") {
		t.Fatalf("plaintext token missing prefix: %v", body["token"])
	}
	id, _ := body["id"].(string)
	if id == "" || body["name"] != "laptop" {
		t.Fatalf("unexpected create response: %v", body)
	}
	if body["daily_casts"].(float64) != 12 || body["per_min"].(float64) != 3 {
		t.Fatalf("quota fields wrong: %v", body)
	}
	if _, ok := body["token_hash"]; ok {
		t.Fatal("create response must not include token_hash")
	}

	// List must not include plaintext or hashes.
	res = env.do("GET", "/admin/tokens", nil, admin)
	raw := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", res.StatusCode)
	}
	if strings.Contains(raw, plaintext) {
		t.Fatal("token list leaked plaintext")
	}
	if strings.Contains(raw, "token_hash") || strings.Contains(raw, "sw_") {
		t.Fatalf("token list leaked hash material: %s", raw)
	}
	var listed struct {
		Tokens []map[string]any `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(raw), &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed.Tokens) != 1 || listed.Tokens[0]["id"] != id {
		t.Fatalf("unexpected tokens: %v", listed.Tokens)
	}

	// The token works for /v1/cast auth.
	fp := newFakeProvider(t)
	env.srv.cfg.LLMBaseURL = fp.baseURL()
	env.srv.http = &http.Client{}
	res = env.do("POST", "/v1/cast", castRequest("hi"), bearer(plaintext))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("created token should authenticate, status = %d", res.StatusCode)
	}

	// Revoke.
	res = env.do("DELETE", "/admin/tokens/"+id, nil, admin)
	body = env.json(res)
	if res.StatusCode != http.StatusOK || body["revoked"] != true {
		t.Fatalf("revoke status=%d body=%v", res.StatusCode, body)
	}
	res = env.do("POST", "/v1/cast", castRequest("hi"), bearer(plaintext))
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked token must fail with 403, status = %d", res.StatusCode)
	}
	// Revoking an unknown token is 404.
	res = env.do("DELETE", "/admin/tokens/tok_missing", nil, admin)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("revoke unknown status = %d", res.StatusCode)
	}
}

func TestAdminCreateTokenDefaultsAndValidation(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.DefaultDailyCasts = 20
		cfg.DefaultPerMin = 4
	})
	admin := bearer(testAdminToken)
	res := env.do("POST", "/admin/tokens", map[string]any{"name": "defaults"}, admin)
	body := env.json(res)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status=%d body=%v", res.StatusCode, body)
	}
	if body["daily_casts"].(float64) != 20 || body["per_min"].(float64) != 4 {
		t.Fatalf("defaults not applied: %v", body)
	}
	// Bad name.
	res = env.do("POST", "/admin/tokens", map[string]any{"name": ""}, admin)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty name status = %d", res.StatusCode)
	}
	// Negative quotas.
	res = env.do("POST", "/admin/tokens", map[string]any{"name": "x", "daily_casts": -1}, admin)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative daily status = %d", res.StatusCode)
	}
	res = env.do("POST", "/admin/tokens", map[string]any{"name": "x", "per_min": -1}, admin)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative per_min status = %d", res.StatusCode)
	}
	// Invalid JSON.
	res = env.do("POST", "/admin/tokens", "{oops", admin)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid json status = %d", res.StatusCode)
	}
	// Oversized admin body.
	big := `{"name":"` + strings.Repeat("x", maxAdminBody+50) + `"}`
	res = env.do("POST", "/admin/tokens", big, admin)
	body = env.json(res)
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized admin body status=%d body=%v", res.StatusCode, body)
	}
}

func TestAdminAudit(t *testing.T) {
	env := newTestEnv(t, nil)
	admin := bearer(testAdminToken)
	tok := env.createToken("audited", 10, 10)
	for i := 0; i < 3; i++ {
		if _, err := env.store.RecordAudit(storeAudit(tok.ID, i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.store.RecordAudit(storeAudit("tok_other", 9)); err != nil {
		t.Fatal(err)
	}
	res := env.do("GET", "/admin/audit?limit=2", nil, admin)
	if ct := res.Header.Get("Cache-Control"); ct != "no-store" {
		t.Fatalf("admin Cache-Control = %q", ct)
	}
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%v", res.StatusCode, body)
	}
	entries := body["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries with limit=2, got %d", len(entries))
	}
	first := entries[0].(map[string]any)
	if first["id"].(float64) <= entries[1].(map[string]any)["id"].(float64) {
		t.Fatalf("entries not ordered newest first: %v", entries)
	}
	res = env.do("GET", "/admin/audit?token_id="+tok.ID, nil, admin)
	body = env.json(res)
	filtered := body["entries"].([]any)
	if len(filtered) != 3 {
		t.Fatalf("expected 3 entries for token, got %d", len(filtered))
	}
	for _, item := range filtered {
		if item.(map[string]any)["token_id"] != tok.ID {
			t.Fatalf("filter leaked other token: %v", item)
		}
	}
	res = env.do("GET", "/admin/audit?limit=abc", nil, admin)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad limit status = %d", res.StatusCode)
	}
	res = env.do("GET", "/admin/audit?limit=9999", nil, admin)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("too large limit status = %d", res.StatusCode)
	}
}

func storeAudit(tokenID string, status int) store.AuditEntry {
	return store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "test", Status: status, RemoteIP: "127.0.0.1"}
}
