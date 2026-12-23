package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"spellweb/internal/store"
)

const testAdminToken = "admin-test-token-123456"

// testEnv bundles a running test server and its dependencies.
type testEnv struct {
	t      *testing.T
	srv    *Server
	store  *store.Store
	fake   *fakeSpell
	http   *httptest.Server
	client *http.Client
	logs   *bytes.Buffer
	now    time.Time
}

func defaultTestConfig(t *testing.T) Config {
	t.Helper()
	return Config{
		Addr:              "127.0.0.1:0",
		DataDir:           t.TempDir(),
		AdminToken:        testAdminToken,
		SpellBin:          "spell",
		Packs:             []string{"git", "docker"},
		ProviderKey:       "sk-test-provider-key",
		LLMBaseURL:        "https://provider.test/v1",
		LLMModel:          "test-model",
		DefaultDailyCasts: 50,
		DefaultPerMin:     6,
		GlobalMaxInflight: 4,
		WebCast:           false,
		WebDailyCap:       200,
		ProviderTimeout:   5 * time.Second,
		CastTimeout:       10 * time.Second,
		QueryTimeout:      5 * time.Second,
		CompleteTimeout:   5 * time.Second,
		GlobalWait:        200 * time.Millisecond,
		WebPerMin:         20,
	}
}

// newTestEnv builds a Server with a temp SQLite store and a fake spell
// executor, then mounts it on an httptest.Server.
func newTestEnv(t *testing.T, mutate func(*Config, *Options)) *testEnv {
	t.Helper()
	cfg := defaultTestConfig(t)
	fake := fixture()
	logs := &bytes.Buffer{}
	opts := Options{
		Runner: NewRunner("spell", PacksPath(cfg.DataDir), cfg.Packs, nil, func(string, ...any) {}),
		Logger: log.New(logs, "", 0),
	}
	if mutate != nil {
		mutate(&cfg, &opts)
	}
	if opts.Runner == nil {
		opts.Runner = NewRunner("spell", PacksPath(cfg.DataDir), cfg.Packs, nil, func(string, ...any) {})
	}
	if opts.Runner.Exec == nil {
		opts.Runner.Exec = fake.exec
	}
	srv, err := New(cfg, opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})
	return &testEnv{t: t, srv: srv, store: srv.db, fake: fake, http: ts, client: ts.Client(), logs: logs}
}

func (e *testEnv) do(method, path string, body any, headers map[string]string) *http.Response {
	e.t.Helper()
	var reader io.Reader
	switch v := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(v)
	case []byte:
		reader = bytes.NewReader(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.http.URL+path, reader)
	if err != nil {
		e.t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	return res
}

func (e *testEnv) json(res *http.Response) map[string]any {
	e.t.Helper()
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatalf("read body: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		e.t.Fatalf("decode body %q: %v", raw, err)
	}
	return out
}

func (e *testEnv) text(res *http.Response) string {
	e.t.Helper()
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatalf("read body: %v", err)
	}
	return string(raw)
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

// createToken makes a token directly through the store.
func (e *testEnv) createToken(name string, daily, perMin int) store.Token {
	e.t.Helper()
	tok, err := e.store.CreateToken(name, daily, perMin)
	if err != nil {
		e.t.Fatalf("CreateToken: %v", err)
	}
	return tok
}

// fakeProvider is an OpenAI-compatible provider stub.
type fakeProvider struct {
	t        *testing.T
	server   *httptest.Server
	requests []providerRequest
	handler  func(w http.ResponseWriter, r *http.Request)
}

type providerRequest struct {
	Path   string
	Auth   string
	Model  string
	Body   map[string]any
	Method string
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	fp := &fakeProvider{t: t}
	fp.handler = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"test-model","choices":[{"message":{"role":"assistant","content":"hello from provider"}}]}`)
	}
	fp.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var parsed map[string]any
		_ = json.Unmarshal(raw, &parsed)
		model, _ := parsed["model"].(string)
		fp.requests = append(fp.requests, providerRequest{
			Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Model: model,
			Body: parsed, Method: r.Method,
		})
		fp.handler(w, r)
	}))
	t.Cleanup(fp.server.Close)
	return fp
}

func (fp *fakeProvider) baseURL() string { return fp.server.URL + "/v1" }
