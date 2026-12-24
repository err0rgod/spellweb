package server

import (
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func providerSuccess(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"`+content+`"}}]}`)
}

func TestV1CastFallbackOnRetryableProviderFailure(t *testing.T) {
	cases := []struct {
		name    string
		primary func(http.ResponseWriter, *http.Request)
	}{
		{"status 400", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "bad", http.StatusBadRequest) }},
		{"status 429", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "slow", http.StatusTooManyRequests) }},
		{"status 500", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "oops", http.StatusInternalServerError) }},
		{"status 503", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusServiceUnavailable) }},
		{"invalid json", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "not json") }},
		{"no choices", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"choices":[]}`) }},
		{"empty content", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"   "}}]}`)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fp := newFakeProvider(t)
			fallbackCalled := false
			fp.handler = func(w http.ResponseWriter, r *http.Request) {
				model := fp.requests[len(fp.requests)-1].Model
				if model == "primary-model" {
					tc.primary(w, r)
					return
				}
				if model == "fallback-model" {
					fallbackCalled = true
					providerSuccess(w, "from fallback")
					return
				}
				http.Error(w, "unexpected model", http.StatusBadRequest)
			}
			env := newTestEnv(t, func(cfg *Config, opts *Options) {
				cfg.LLMBaseURL = fp.baseURL()
				cfg.LLMModel = "primary-model"
				cfg.LLMFallbackModel = "fallback-model"
			})
			tok := env.createToken("cli", 5, 10)
			res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
			body := env.json(res)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status = %d body=%v", res.StatusCode, body)
			}
			if body["content"] != "from fallback" || body["model"] != "fallback-model" {
				t.Fatalf("expected fallback content and model, got %v", body)
			}
			if !fallbackCalled {
				t.Fatal("fallback handler was not called")
			}
			if len(fp.requests) != 2 {
				t.Fatalf("expected 2 provider requests, got %d", len(fp.requests))
			}
			if fp.requests[0].Model != "primary-model" || fp.requests[1].Model != "fallback-model" {
				t.Fatalf("unexpected model order: %q then %q", fp.requests[0].Model, fp.requests[1].Model)
			}
			if strings.Contains(env.logs.String(), "sk-test-provider-key") {
				t.Fatal("logs leaked provider key")
			}
			rows, err := env.store.ListAudit(10, tok.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].Detail != "ok" || rows[0].Status != http.StatusOK {
				t.Fatalf("unexpected audit rows: %+v", rows)
			}
			if strings.Contains(rows[0].Detail, "sk-test-provider-key") {
				t.Fatal("audit leaked provider key")
			}
		})
	}
}

func TestV1CastFallbackOnProviderTimeout(t *testing.T) {
	fp := newFakeProvider(t)
	fp.handler = func(w http.ResponseWriter, r *http.Request) {
		model := fp.requests[len(fp.requests)-1].Model
		if model == "primary-model" {
			select {
			case <-r.Context().Done():
			case <-time.After(500 * time.Millisecond):
			}
			return
		}
		providerSuccess(w, "after timeout")
	}
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.LLMBaseURL = fp.baseURL()
		cfg.LLMModel = "primary-model"
		cfg.LLMFallbackModel = "fallback-model"
		cfg.ProviderTimeout = 80 * time.Millisecond
	})
	tok := env.createToken("cli", 5, 10)
	res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if body["content"] != "after timeout" || body["model"] != "fallback-model" {
		t.Fatalf("unexpected body: %v", body)
	}
	if len(fp.requests) != 2 {
		t.Fatalf("expected 2 provider attempts, got %d", len(fp.requests))
	}
}

func TestV1CastFallbackOnTransportErrorRedactsKey(t *testing.T) {
	fp := newFakeProvider(t)
	calls := 0
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("dial failed for sk-test-provider-key")
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.LLMBaseURL = fp.baseURL()
		cfg.LLMModel = "primary-model"
		cfg.LLMFallbackModel = "fallback-model"
		opts.HTTPClient = &http.Client{Transport: transport}
	})
	tok := env.createToken("cli", 5, 10)
	res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if body["content"] != "hello from provider" || body["model"] != "fallback-model" {
		t.Fatalf("unexpected body: %v", body)
	}
	if len(fp.requests) != 1 || fp.requests[0].Model != "fallback-model" {
		t.Fatalf("unexpected provider requests: %+v", fp.requests)
	}
	if strings.Contains(env.logs.String(), "sk-test-provider-key") {
		t.Fatal("logs leaked provider key")
	}
	rows, err := env.store.ListAudit(10, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || strings.Contains(rows[0].Detail, "sk-test-provider-key") {
		t.Fatalf("audit leaked provider key or missing row: %+v", rows)
	}
}

func TestV1CastNoFallbackOnPrimarySuccess(t *testing.T) {
	fp := newFakeProvider(t)
	fp.handler = func(w http.ResponseWriter, r *http.Request) {
		model := fp.requests[len(fp.requests)-1].Model
		if model != "primary-model" {
			http.Error(w, "unexpected model", http.StatusBadRequest)
			return
		}
		providerSuccess(w, "from primary")
	}
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.LLMBaseURL = fp.baseURL()
		cfg.LLMModel = "primary-model"
		cfg.LLMFallbackModel = "fallback-model"
	})
	tok := env.createToken("cli", 5, 10)
	res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if body["content"] != "from primary" || body["model"] != "primary-model" {
		t.Fatalf("unexpected body: %v", body)
	}
	if len(fp.requests) != 1 {
		t.Fatalf("expected 1 provider request, got %d", len(fp.requests))
	}
}

func TestV1CastNoFallbackOnCredentialRejection(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			fp := newFakeProvider(t)
			fallbackCalled := false
			fp.handler = func(w http.ResponseWriter, r *http.Request) {
				model := fp.requests[len(fp.requests)-1].Model
				if model == "fallback-model" {
					fallbackCalled = true
					providerSuccess(w, "should not happen")
					return
				}
				http.Error(w, "denied", status)
			}
			env := newTestEnv(t, func(cfg *Config, opts *Options) {
				cfg.LLMBaseURL = fp.baseURL()
				cfg.LLMModel = "primary-model"
				cfg.LLMFallbackModel = "fallback-model"
			})
			tok := env.createToken("cli", 5, 10)
			res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
			body := env.json(res)
			if res.StatusCode != http.StatusBadGateway {
				t.Fatalf("status = %d body=%v", res.StatusCode, body)
			}
			if fallbackCalled {
				t.Fatal("fallback must not be attempted after 401/403")
			}
			if len(fp.requests) != 1 {
				t.Fatalf("expected 1 provider request, got %d", len(fp.requests))
			}
			msg, _ := body["error"].(string)
			if !strings.Contains(strings.ToLower(msg), "credential") {
				t.Fatalf("unexpected public error: %q", msg)
			}
			if strings.Contains(msg, "sk-test-provider-key") {
				t.Fatal("public error leaked provider key")
			}
		})
	}
}

func TestV1CastSkipsDuplicateOrEmptyFallback(t *testing.T) {
	cases := []struct {
		name     string
		fallback string
	}{
		{"same as primary", "same-model"},
		{"empty", ""},
		{"whitespace only", "   "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fp := newFakeProvider(t)
			fp.handler = func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "oops", http.StatusInternalServerError)
			}
			env := newTestEnv(t, func(cfg *Config, opts *Options) {
				cfg.LLMBaseURL = fp.baseURL()
				cfg.LLMModel = "same-model"
				cfg.LLMFallbackModel = tc.fallback
			})
			tok := env.createToken("cli", 5, 10)
			res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
			body := env.json(res)
			if res.StatusCode != http.StatusBadGateway {
				t.Fatalf("status = %d body=%v", res.StatusCode, body)
			}
			if len(fp.requests) != 1 {
				t.Fatalf("expected 1 provider request, got %d", len(fp.requests))
			}
			if strings.Contains(body["error"].(string), "sk-test-provider-key") {
				t.Fatal("public error leaked provider key")
			}
		})
	}
}

func TestV1CastBothAttemptsFailReturnsFallbackError(t *testing.T) {
	cases := []struct {
		name       string
		fallback   func(http.ResponseWriter, *http.Request)
		wantStatus int
		wantError  string
	}{
		{
			name:       "fallback rate limited",
			fallback:   func(w http.ResponseWriter, r *http.Request) { http.Error(w, "slow", http.StatusTooManyRequests) },
			wantStatus: http.StatusTooManyRequests,
			wantError:  "provider rate limit reached",
		},
		{
			name:       "fallback rejects credentials",
			fallback:   func(w http.ResponseWriter, r *http.Request) { http.Error(w, "denied", http.StatusUnauthorized) },
			wantStatus: http.StatusBadGateway,
			wantError:  "provider rejected the server credentials",
		},
		{
			name: "fallback returns empty content",
			fallback: func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, `{"choices":[{"message":{"content":""}}]}`)
			},
			wantStatus: http.StatusBadGateway,
			wantError:  "provider request failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fp := newFakeProvider(t)
			fp.handler = func(w http.ResponseWriter, r *http.Request) {
				model := fp.requests[len(fp.requests)-1].Model
				if model == "primary-model" {
					http.Error(w, "oops", http.StatusInternalServerError)
					return
				}
				tc.fallback(w, r)
			}
			env := newTestEnv(t, func(cfg *Config, opts *Options) {
				cfg.LLMBaseURL = fp.baseURL()
				cfg.LLMModel = "primary-model"
				cfg.LLMFallbackModel = "fallback-model"
			})
			tok := env.createToken("cli", 5, 10)
			res := env.do("POST", "/v1/cast", castRequest("hi"), bearer(tok.Token))
			body := env.json(res)
			if res.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d want %d body=%v", res.StatusCode, tc.wantStatus, body)
			}
			msg, _ := body["error"].(string)
			if !strings.Contains(msg, tc.wantError) {
				t.Fatalf("error = %q want substring %q", msg, tc.wantError)
			}
			if strings.Contains(msg, "sk-test-provider-key") {
				t.Fatal("public error leaked provider key")
			}
			if len(fp.requests) != 2 {
				t.Fatalf("expected 2 provider requests, got %d", len(fp.requests))
			}
			if strings.Contains(env.logs.String(), "sk-test-provider-key") {
				t.Fatal("logs leaked provider key")
			}
			rows, err := env.store.ListAudit(10, tok.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].Status != tc.wantStatus {
				t.Fatalf("unexpected audit rows: %+v", rows)
			}
			if strings.Contains(rows[0].Detail, "sk-test-provider-key") {
				t.Fatal("audit leaked provider key")
			}
		})
	}
}

func TestCallProviderDoesNotRetryRequestConstructionError(t *testing.T) {
	calls := 0
	s := &Server{
		cfg: Config{
			LLMBaseURL:       "://bad",
			LLMModel:         "primary-model",
			LLMFallbackModel: "fallback-model",
			ProviderKey:      "sk-test-provider-key",
			ProviderTimeout:  time.Second,
		},
		http: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			return nil, errors.New("transport should not be called")
		})},
	}
	content, model, perr := s.callProvider(t.Context(), "primary-model", []Message{{Role: "user", Content: "hi"}})
	if perr == nil {
		t.Fatalf("expected error, got content=%q model=%q", content, model)
	}
	if perr.Retryable || perr.Detail != "build request failed" || perr.Status != http.StatusBadGateway {
		t.Fatalf("unexpected error: %+v", perr)
	}
	if calls != 0 {
		t.Fatalf("transport called %d times for invalid request", calls)
	}
}

func TestFallbackModelInCastEnvironmentAndParentStripped(t *testing.T) {
	cfg := defaultTestConfig(t)
	cfg.LLMFallbackModel = "  fallback-model  "
	srv, err := New(cfg, Options{Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()
	found := false
	for _, kv := range srv.runner.CastEnv {
		if kv == "SPELL_LLM_FALLBACK_MODEL=fallback-model" {
			found = true
		}
	}
	if !found {
		t.Fatalf("cast env missing fallback model: %v", srv.runner.CastEnv)
	}
	r := NewRunner("spell", t.TempDir(), nil, nil, nil)
	r.BaseEnv = []string{"SPELL_LLM_FALLBACK_MODEL=parent-decoy", "SPELL_LLM_MODEL=parent-model"}
	for _, kv := range r.baseEnv() {
		if strings.HasPrefix(kv, "SPELL_LLM_FALLBACK_MODEL=") {
			t.Fatalf("parent fallback model leaked into base env: %v", r.baseEnv())
		}
	}
}
