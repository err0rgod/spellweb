package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestAPICastTokenAuthWorksWhenWebCastDisabled(t *testing.T) {
	env := newTestEnv(t, nil) // WebCast false
	tok := env.createToken("cli", 5, 10)
	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo last commit"}, bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%v", res.StatusCode, body)
	}
	if body["goal"] != "undo last commit" {
		t.Fatalf("goal = %v", body["goal"])
	}
	rows, err := env.store.ListAudit(10, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Action != "cast" || rows[0].Status != http.StatusOK {
		t.Fatalf("unexpected audit rows: %+v", rows)
	}
}

func TestAPICastTokenQuotaAndRateLimit(t *testing.T) {
	env := newTestEnv(t, nil)
	tok := env.createToken("limited", 2, 2)
	for i := 0; i < 2; i++ {
		res := env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, bearer(tok.Token))
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("request %d status = %d", i+1, res.StatusCode)
		}
	}
	// Third call within the minute is rate limited.
	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusTooManyRequests || !strings.Contains(body["error"].(string), "rate") {
		t.Fatalf("rate limit status=%d body=%v", res.StatusCode, body)
	}
	// A fresh token has its own quota.
	other := env.createToken("other", 1, 10)
	res = env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, bearer(other.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("other token status = %d", res.StatusCode)
	}
	res = env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, bearer(other.Token))
	body = env.json(res)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body["error"].(string), "quota") {
		t.Fatalf("quota status=%d body=%v", res.StatusCode, body)
	}
}

func TestAPICastBadTokens(t *testing.T) {
	env := newTestEnv(t, nil)
	// Malformed authorization headers must not fall back to anonymous web cast.
	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, map[string]string{"Authorization": "Basic abc"})
	body := env.json(res)
	if res.StatusCode != http.StatusUnauthorized || body["error"] == "" {
		t.Fatalf("malformed header status=%d body=%v", res.StatusCode, body)
	}
	// Invalid bearer token.
	res = env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, bearer("sw_invalid-token"))
	body = env.json(res)
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body["error"].(string), "invalid") {
		t.Fatalf("invalid token status=%d body=%v", res.StatusCode, body)
	}
	// Revoked bearer token.
	tok := env.createToken("revoked", 5, 10)
	if err := env.store.RevokeToken(tok.ID); err != nil {
		t.Fatal(err)
	}
	res = env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, bearer(tok.Token))
	body = env.json(res)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body["error"].(string), "revoked") {
		t.Fatalf("revoked token status=%d body=%v", res.StatusCode, body)
	}
}
