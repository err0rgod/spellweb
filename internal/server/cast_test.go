package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func castRequest(content string) map[string]any {
	return map[string]any{
		"goal":     "undo last commit",
		"messages": []Message{{Role: "user", Content: content}},
	}
}

func TestV1CastForwardsGoalAndMessages(t *testing.T) {
	fp := newFakeProvider(t)
	env := newTestEnv(t, func(cfg *Config, opts *Options) { cfg.LLMBaseURL = fp.baseURL() })
	tok := env.createToken("cli", 5, 10)
	// Shape sent by the CLI agent server client: a goal plus a system and a
	// user message carrying the spellbook context.
	body := map[string]any{
		"goal": "undo last commit",
		"messages": []Message{
			{Role: "system", Content: "you are a grounded cast agent"},
			{Role: "user", Content: "Goal: undo last commit\nEntries: ..."},
		},
	}
	res := env.do("POST", "/v1/cast", body, bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	msgs := fp.requests[0].Body["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 forwarded messages, got %d", len(msgs))
	}
	first := msgs[0].(map[string]any)
	if first["role"] != "system" || first["content"] != "you are a grounded cast agent" {
		t.Fatalf("system message not forwarded verbatim: %v", first)
	}
}

func TestV1CastSuccess(t *testing.T) {
	fp := newFakeProvider(t)
	env := newTestEnv(t, func(cfg *Config, opts *Options) { cfg.LLMBaseURL = fp.baseURL() })
	tok := env.createToken("cli", 5, 10)

	res := env.do("POST", "/v1/cast", castRequest("hello"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if body["content"] != "hello from provider" {
		t.Fatalf("content = %v", body["content"])
	}
	if body["model"] != "test-model" {
		t.Fatalf("model = %v", body["model"])
	}
	if len(fp.requests) != 1 {
		t.Fatalf("expected 1 provider request, got %d", len(fp.requests))
	}
	req := fp.requests[0]
	if req.Path != "/v1/chat/completions" || req.Method != http.MethodPost {
		t.Fatalf("unexpected provider call: %+v", req)
	}
	if req.Auth != "Bearer sk-test-provider-key" {
		t.Fatalf("provider auth header wrong: %q", req.Auth)
	}
	if req.Model != "test-model" {
		t.Fatalf("provider model = %q", req.Model)
	}
	if req.Body["temperature"].(float64) != 0 || req.Body["max_tokens"].(float64) != 2000 {
		t.Fatalf("unexpected sampling params: %v", req.Body)
	}
	msgs, ok := req.Body["messages"].([]any)
	if !ok || len(msgs) != 1 {
		t.Fatalf("messages not forwarded: %v", req.Body["messages"])
	}
	// Audit row recorded with token id and status 200.
	rows, err := env.store.ListAudit(10, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Action != "cast" || rows[0].Status != 200 || rows[0].RemoteIP == "" {
		t.Fatalf("unexpected audit rows: %+v", rows)
	}
	if rows[0].Detail != "ok" {
		t.Fatalf("audit detail = %q", rows[0].Detail)
	}
}

func TestV1CastModelHint(t *testing.T) {
	fp := newFakeProvider(t)
	env := newTestEnv(t, func(cfg *Config, opts *Options) { cfg.LLMBaseURL = fp.baseURL() })
	tok := env.createToken("cli", 5, 10)
	reqBody := map[string]any{
		"messages": []Message{{Role: "user", Content: "hi"}},
		"model":    "expensive-model",
	}
	res := env.do("POST", "/v1/cast", reqBody, bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if fp.requests[0].Model != "test-model" {
		t.Fatalf("non-matching model hint must be ignored, got %q", fp.requests[0].Model)
	}
	// A hint that matches the configured model is accepted and still maps to it.
	reqBody["model"] = "test-model"
	res = env.do("POST", "/v1/cast", reqBody, bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("matching hint status = %d", res.StatusCode)
	}
}

func TestV1CastBadAndMissingTokens(t *testing.T) {
	env := newTestEnv(t, nil)
	// Missing Authorization header.
	res := env.do("POST", "/v1/cast", castRequest("hi"), nil)
	body := env.json(res)
	if res.StatusCode != http.StatusUnauthorized || body["error"] == "" {
		t.Fatalf("missing token status=%d body=%v", res.StatusCode, body)
	}
	// Malformed header.
	res = env.do("POST", "/v1/cast", castRequest("hi"), map[string]string{"Authorization": "Basic abc"})
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("malformed header status = %d", res.StatusCode)
	}
	// Invalid token.
	res = env.do("POST", "/v1/cast", castRequest("hi"), bearer("sw_invalid-token"))
	body = env.json(res)
	if res.StatusCode != http.StatusUnauthorized || !strings.Contains(body["error"].(string), "invalid") {
		t.Fatalf("invalid token status=%d body=%v", res.StatusCode, body)
	}
	// Audit rows exist for these failed attempts.
	rows, err := env.store.ListAudit(10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 3 {
		t.Fatalf("expected audit rows for failed attempts, got %d", len(rows))
	}
	// Ensure no token plaintext ever appeared in audit details.
	for _, r := range rows {
		if strings.Contains(r.Detail, "sw_") {
			t.Fatalf("audit detail leaked token: %q", r.Detail)
		}
	}
}

func TestV1CastRevokedToken(t *testing.T) {
	env := newTestEnv(t, nil)
	tok := env.createToken("revoked", 5, 10)
	if err := env.store.RevokeToken(tok.ID); err != nil {
		t.Fatal(err)
	}
	res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body["error"].(string), "revoked") {
		t.Fatalf("revoked token status=%d body=%v", res.StatusCode, body)
	}
	rows, err := env.store.ListAudit(5, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != http.StatusForbidden {
		t.Fatalf("expected revoked audit row, got %+v", rows)
	}
}

func TestV1CastRateLimit(t *testing.T) {
	fp := newFakeProvider(t)
	now := time.Unix(5000, 0)
	var mu sync.Mutex
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.LLMBaseURL = fp.baseURL()
		opts.Now = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		}
	})
	tok := env.createToken("limited", 100, 2)
	for i := 0; i < 2; i++ {
		res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("request %d status = %d", i+1, res.StatusCode)
		}
	}
	res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusTooManyRequests || body["error"] == "" {
		t.Fatalf("rate limit status=%d body=%v", res.StatusCode, body)
	}
	// Quota was not charged for the rate-limited attempt; refund behavior of
	// failed attempts keeps the daily counter at 2.
	mu.Lock()
	now = now.Add(31 * time.Second)
	mu.Unlock()
	res = env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("after refill status = %d", res.StatusCode)
	}
}

func TestV1CastDailyQuotaExceeded(t *testing.T) {
	fp := newFakeProvider(t)
	env := newTestEnv(t, func(cfg *Config, opts *Options) { cfg.LLMBaseURL = fp.baseURL() })
	tok := env.createToken("quota", 2, 100)
	for i := 0; i < 2; i++ {
		res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("request %d status = %d", i+1, res.StatusCode)
		}
	}
	res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body["error"].(string), "quota") {
		t.Fatalf("quota status=%d body=%v", res.StatusCode, body)
	}
	// Another token still has its own quota.
	other := env.createToken("other", 2, 100)
	res = env.do("POST", "/v1/cast", castRequest("hi"), bearer(other.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("other token status = %d", res.StatusCode)
	}
}

func TestV1CastProviderFailures(t *testing.T) {
	cases := []struct {
		name     string
		handler  func(w http.ResponseWriter, r *http.Request)
		wantCode int
	}{
		{"unauthorized", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "bad key", http.StatusUnauthorized) }, http.StatusBadGateway},
		{"forbidden", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "nope", http.StatusForbidden) }, http.StatusBadGateway},
		{"rate limited", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "slow down", http.StatusTooManyRequests) }, http.StatusTooManyRequests},
		{"server error", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "oops", http.StatusInternalServerError) }, http.StatusBadGateway},
		{"invalid json", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "not json") }, http.StatusBadGateway},
		{"no choices", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"choices":[]}`) }, http.StatusBadGateway},
		{"oversized", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			chunk := strings.Repeat("a", 1<<20)
			for i := 0; i < 5; i++ {
				if _, err := io.WriteString(w, chunk); err != nil {
					return
				}
			}
		}, http.StatusBadGateway},
		{"timeout", func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(300 * time.Millisecond)
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"late"}}]}`)
		}, http.StatusGatewayTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fp := newFakeProvider(t)
			fp.handler = tc.handler
			env := newTestEnv(t, func(cfg *Config, opts *Options) {
				cfg.LLMBaseURL = fp.baseURL()
				if tc.name == "timeout" {
					cfg.ProviderTimeout = 50 * time.Millisecond
					opts.HTTPClient = &http.Client{Timeout: cfg.ProviderTimeout}
				}
			})
			tok := env.createToken("cli", 5, 10)
			res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
			body := env.json(res)
			if res.StatusCode != tc.wantCode {
				t.Fatalf("status = %d want %d body=%v", res.StatusCode, tc.wantCode, body)
			}
			if strings.Contains(body["error"].(string), "sk-test-provider-key") {
				t.Fatal("provider key leaked in error")
			}
			// Failed provider calls must not consume the daily quota.
			allowed, count, err := env.store.IncrementTokenCast(tok.ID, env.srv.today(), 5)
			if err != nil {
				t.Fatal(err)
			}
			if !allowed || count != 1 {
				t.Fatalf("quota should be refunded after provider failure, count=%d", count)
			}
		})
	}
}

func TestV1CastProviderUnreachable(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.LLMBaseURL = "http://127.0.0.1:1/v1"
		cfg.ProviderTimeout = 500 * time.Millisecond
	})
	tok := env.createToken("cli", 5, 10)
	res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if strings.Contains(body["error"].(string), "127.0.0.1") {
		t.Fatalf("internal endpoint leaked: %v", body["error"])
	}
}

func TestV1CastBodyValidation(t *testing.T) {
	fp := newFakeProvider(t)
	env := newTestEnv(t, func(cfg *Config, opts *Options) { cfg.LLMBaseURL = fp.baseURL() })
	tok := env.createToken("cli", 5, 10)

	// Oversized body returns 413.
	big := `{"messages":[{"role":"user","content":"` + strings.Repeat("a", maxCastBody+100) + `"}]}`
	res := env.do("POST", "/v1/cast", big, bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status=%d body=%v", res.StatusCode, body)
	}

	// Invalid JSON.
	res = env.do("POST", "/v1/cast", "{not json", bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid JSON status = %d", res.StatusCode)
	}
	// Empty messages.
	res = env.do("POST", "/v1/cast", map[string]any{"messages": []Message{}}, bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty messages status = %d", res.StatusCode)
	}
	// Invalid role.
	res = env.do("POST", "/v1/cast", map[string]any{"messages": []Message{{Role: "tool", Content: "x"}}}, bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid role status = %d", res.StatusCode)
	}
	// Too many messages.
	many := make([]Message, 41)
	for i := range many {
		many[i] = Message{Role: "user", Content: "x"}
	}
	res = env.do("POST", "/v1/cast", map[string]any{"messages": many}, bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("too many messages status = %d", res.StatusCode)
	}
	// Message content too large.
	tooBig := []Message{{Role: "user", Content: strings.Repeat("b", maxCastMessageBytes+1)}}
	res = env.do("POST", "/v1/cast", map[string]any{"messages": tooBig}, bearer(tok.Token))
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("large message status = %d", res.StatusCode)
	}
	// No provider call was made for any rejected request.
	if len(fp.requests) != 0 {
		t.Fatalf("provider should not be called on bad requests, got %d calls", len(fp.requests))
	}
	// Quota remains intact after validation failures.
	allowed, _, err := env.store.IncrementTokenCast(tok.ID, env.srv.today(), 5)
	if err != nil || !allowed {
		t.Fatalf("quota unexpectedly consumed: allowed=%v err=%v", allowed, err)
	}
}

func TestV1CastMissingProviderKey(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) { cfg.ProviderKey = "" })
	tok := env.createToken("cli", 5, 10)
	res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if !strings.Contains(strings.ToLower(body["error"].(string)), "provider key") {
		t.Fatalf("expected clear disabled message, got %v", body["error"])
	}
}

func TestV1CastGlobalConcurrencyLimit(t *testing.T) {
	fp := newFakeProvider(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	fp.handler = func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.LLMBaseURL = fp.baseURL()
		cfg.GlobalMaxInflight = 1
		cfg.GlobalWait = 100 * time.Millisecond
	})
	tok := env.createToken("cli", 5, 100)

	firstDone := make(chan int, 1)
	go func() {
		res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
		res.Body.Close()
		firstDone <- res.StatusCode
	}()
	<-started
	res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second concurrent cast status=%d body=%v", res.StatusCode, body)
	}
	close(release)
	if code := <-firstDone; code != http.StatusOK {
		t.Fatalf("first cast status = %d", code)
	}
	// The rejected concurrent attempt must not consume quota.
	_, count, err := env.store.IncrementTokenCast(tok.ID, env.srv.today(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("expected only the successful cast counted, count=%d", count)
	}
}

func TestV1CastAuditOnBadRequest(t *testing.T) {
	env := newTestEnv(t, nil)
	tok := env.createToken("cli", 5, 10)
	res := env.do("POST", "/v1/cast", "{bad", bearer(tok.Token))
	res.Body.Close()
	rows, err := env.store.ListAudit(10, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != http.StatusBadRequest {
		t.Fatalf("expected audit row for bad request, got %+v", rows)
	}
	raw, _ := json.Marshal(rows[0])
	if strings.Contains(string(raw), tok.Token) {
		t.Fatal("audit row leaked token")
	}
}
