package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"spellweb/internal/store"
)

// Server holds the HTTP handlers, storage, spell runner, and in-memory rate
// limiting state. Create one with New and serve it with Handler.
type Server struct {
	cfg    Config
	db     *store.Store
	runner *Runner
	logger *log.Logger
	http   *http.Client

	limiter *rateLimiter
	now     func() time.Time

	telemetrySalt      string
	telemetryLimiter   *rateLimiter
	telemetryMu        sync.Mutex
	lastTelemetryPurge time.Time

	sem   chan struct{}
	mu    sync.RWMutex
	mux   http.Handler
	pages *pages
}

// Options customizes a Server beyond Config. All fields are optional.
type Options struct {
	// Store is the persistence layer. When nil, New opens one in cfg.DataDir.
	Store *store.Store
	// Runner invokes the spell CLI. When nil, New creates a real Runner from
	// cfg.
	Runner *Runner
	// Logger receives operational log lines. Defaults to the stdlib logger.
	Logger *log.Logger
	// HTTPClient is used for upstream provider calls. Defaults to a client
	// without redirects and with a bounded connection pool.
	HTTPClient *http.Client
	// Now returns the current time; used for daily counters and tests.
	Now func() time.Time
}

// New validates cfg, wires dependencies, and returns a ready Server. When
// opts.Store is nil the caller owns the opened store via Server.Close.
func New(cfg Config, opts Options) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	db := opts.Store
	ownsStore := false
	if db == nil {
		var err error
		db, err = store.Init(cfg.DataDir)
		if err != nil {
			return nil, err
		}
		ownsStore = true
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	runner := opts.Runner
	if runner == nil {
		var castEnv []string
		if cfg.ProviderKey != "" {
			castEnv = append(castEnv,
				"TOKENHARBOR_API_KEY="+cfg.ProviderKey,
				"SPELL_LLM_BASE_URL="+cfg.LLMBaseURL,
				"SPELL_LLM_MODEL="+cfg.LLMModel,
				"SPELL_LLM_FALLBACK_MODEL="+strings.TrimSpace(cfg.LLMFallbackModel),
				// Force direct provider mode so a user config file cannot make
				// the child call back into a cast proxy.
				"SPELL_CAST_MODE=direct",
			)
		}
		runner = NewRunner(cfg.SpellBin, PacksPath(cfg.DataDir), cfg.Packs, castEnv, logger.Printf)
	}
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: cfg.ProviderTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				MaxIdleConns:          32,
				MaxIdleConnsPerHost:   8,
				IdleConnTimeout:       60 * time.Second,
				ResponseHeaderTimeout: cfg.ProviderTimeout,
			},
		}
	}
	pages, err := parsePages()
	if err != nil {
		if ownsStore {
			db.Close()
		}
		return nil, err
	}
	telemetrySalt := ""
	if cfg.Telemetry {
		telemetrySalt, err = db.TelemetrySalt()
		if err != nil {
			if ownsStore {
				db.Close()
			}
			return nil, err
		}
	}
	limiter := newRateLimiter()
	limiter.now = now
	telemetryLimiter := newRateLimiter()
	telemetryLimiter.now = now
	s := &Server{
		cfg:              cfg,
		db:               db,
		runner:           runner,
		logger:           logger,
		http:             client,
		limiter:          limiter,
		now:              now,
		telemetrySalt:    telemetrySalt,
		telemetryLimiter: telemetryLimiter,
		sem:              make(chan struct{}, cfg.GlobalMaxInflight),
		pages:            pages,
	}
	s.mux = s.routes()
	return s, nil
}

// EnsurePacks runs `spell add <packs>` once at startup. It tolerates the
// "bootstrap" and "up-to-date" outcomes reported by the CLI and returns a
// descriptive error only when the command fails outright. It uses the
// runner's packs directory, creating it when missing.
func (s *Server) EnsurePacks(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return s.runner.EnsurePacks(pctx)
}

// Close releases resources owned by the server (the store when New opened
// it). It is safe to call more than once.
func (s *Server) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// Handler returns the root http.Handler with all middleware applied.
func (s *Server) Handler() http.Handler {
	return securityHeaders(s.loggingMiddleware(s.recoverMiddleware(s.mux)))
}

// routes registers every route on a fresh ServeMux. Go 1.22+ patterns are
// used, so r.PathValue yields decoded path parameters.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)

	mux.HandleFunc("GET /api/config", s.handleAPIConfig)
	mux.HandleFunc("GET /api/tools", s.handleAPITools)
	mux.HandleFunc("GET /api/search", s.handleAPISearch)
	mux.HandleFunc("GET /api/complete", s.handleAPIComplete)
	mux.HandleFunc("GET /api/tool/{tool}", s.handleAPITool)
	mux.HandleFunc("GET /api/command/{id...}", s.handleAPICommand)
	mux.HandleFunc("POST /api/cast", s.handleAPICast)
	mux.HandleFunc("POST /api/telemetry", s.handleAPITelemetry)

	mux.HandleFunc("POST /v1/cast", s.handleV1Cast)

	mux.HandleFunc("POST /admin/tokens", s.adminAuth(s.handleAdminCreateToken))
	mux.HandleFunc("GET /admin/tokens", s.adminAuth(s.handleAdminListTokens))
	mux.HandleFunc("DELETE /admin/tokens/{id}", s.adminAuth(s.handleAdminRevokeToken))
	mux.HandleFunc("GET /admin/audit", s.adminAuth(s.handleAdminAudit))
	mux.HandleFunc("GET /admin/stats", s.adminAuth(s.handleAdminStats))
	mux.HandleFunc("GET /admin/telemetry", s.adminAuth(s.handleAdminTelemetry))
	mux.HandleFunc("GET /admin/telemetry/summary", s.adminAuth(s.handleAdminTelemetrySummary))

	mux.HandleFunc("GET /tools", s.handleToolsPage)
	mux.HandleFunc("GET /tools/{tool}", s.handleToolPage)
	mux.HandleFunc("GET /command/{id...}", s.handleCommandPage)
	mux.HandleFunc("GET /install", s.handleInstallPage)
	mux.HandleFunc("GET /docs", s.handleDocsPage)
	mux.HandleFunc("GET /privacy", s.handlePrivacyPage)
	mux.HandleFunc("GET /robots.txt", s.handleRobots)
	mux.Handle("GET /static/", staticHandler())

	mux.HandleFunc("GET /", s.handleHome)

	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	mux.HandleFunc("GET /v1/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	mux.HandleFunc("POST /v1/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	return mux
}

func (s *Server) today() string {
	return s.now().UTC().Format("2006-01-02")
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// spellError maps a spell runner failure to a 503 JSON response. An unknown
// tool or entry is reported as 404 by the callers before calling this.
func (s *Server) spellError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		s.logger.Printf("spell timeout on %s %s: %v", r.Method, r.URL.Path, err)
		writeError(w, http.StatusServiceUnavailable, "spellbook query timed out")
		return
	}
	s.logger.Printf("spell failure on %s %s: %v", r.Method, r.URL.Path, err)
	writeError(w, http.StatusServiceUnavailable, "spellbook service unavailable")
}

// providerError is returned when an upstream chat completion fails. Status
// is the HTTP status to send to the client; Detail is safe to log and never
// contains the API key. Retryable reports whether a fallback model may be
// attempted after this failure.
type providerError struct {
	Status    int
	Detail    string
	Public    string
	Retryable bool
}

func (e *providerError) Error() string { return e.Detail }

// handleV1Cast authenticates a token, enforces limits and quotas, forwards
// the messages to the provider, and audits the attempt.
func (s *Server) handleV1Cast(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	w = rec
	ip := s.clientIP(r)

	telemetryEvent := store.TelemetryEvent{
		Event:    "cast",
		Surface:  "api",
		Endpoint: "/v1/cast",
		AuthMode: "anonymous",
	}
	var telemetryQuery, telemetryDetail, telemetryModel string
	defer func() {
		telemetryEvent.Query = telemetryQuery
		telemetryEvent.Detail = telemetryDetail
		telemetryEvent.Model = telemetryModel
		telemetryEvent.Status = rec.status
		if telemetryEvent.Status == 0 {
			telemetryEvent.Status = http.StatusOK
		}
		telemetryEvent.Success = telemetryEvent.Status >= 200 && telemetryEvent.Status < 300
		telemetryEvent.DurationMS = msSince(start)
		s.recordTelemetry(r, telemetryEvent)
	}()

	plaintext, ok := bearerToken(r)
	if !ok {
		telemetryDetail = "missing or invalid bearer token"
		writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
		s.audit(store.AuditEntry{TokenID: "", Action: "cast", Detail: "missing token", Status: http.StatusUnauthorized, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	telemetryEvent.AuthMode = "token"
	tok, err := s.db.AuthenticateToken(plaintext)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrTokenRevoked):
			telemetryEvent.TokenID = tokenIDOf(tok)
			telemetryDetail = "revoked token"
			writeError(w, http.StatusForbidden, "token has been revoked")
			s.audit(store.AuditEntry{TokenID: tokenIDOf(tok), Action: "cast", Detail: "revoked token", Status: http.StatusForbidden, DurationMS: msSince(start), RemoteIP: ip})
		case errors.Is(err, store.ErrTokenNotFound):
			telemetryDetail = "invalid token"
			writeError(w, http.StatusUnauthorized, "invalid token")
			s.audit(store.AuditEntry{TokenID: "", Action: "cast", Detail: "invalid token", Status: http.StatusUnauthorized, DurationMS: msSince(start), RemoteIP: ip})
		default:
			telemetryDetail = "auth error"
			s.logger.Printf("auth error: %v", err)
			writeError(w, http.StatusInternalServerError, "internal server error")
			s.audit(store.AuditEntry{Action: "cast", Detail: "auth error", Status: http.StatusInternalServerError, DurationMS: msSince(start), RemoteIP: ip})
		}
		return
	}
	tokenID := tok.ID
	telemetryEvent.TokenID = tokenID

	if s.cfg.ProviderKey == "" {
		telemetryDetail = "provider key not configured"
		writeError(w, http.StatusServiceUnavailable, "cast is disabled on this server: provider key is not configured")
		s.audit(store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "provider key not configured", Status: http.StatusServiceUnavailable, DurationMS: msSince(start), RemoteIP: ip})
		return
	}

	var body struct {
		Goal     string    `json:"goal"`
		Messages []Message `json:"messages"`
		Model    string    `json:"model"`
	}
	if !decodeBody(w, r, maxCastBody, &body) {
		telemetryDetail = "bad request body"
		s.audit(store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "bad request body", Status: http.StatusBadRequest, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	messages, err := validateCastRequest(body.Messages)
	if err != nil {
		telemetryDetail = "invalid messages"
		writeError(w, http.StatusBadRequest, err.Error())
		s.audit(store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "invalid messages", Status: http.StatusBadRequest, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	telemetryQuery = lastUserMessageQuery(messages)

	// Per-token per-minute token bucket.
	if !s.limiter.allowToken(tokenID, tok.PerMin) {
		telemetryDetail = "rate limited"
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded; try again shortly")
		s.audit(store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "rate limited", Status: http.StatusTooManyRequests, DurationMS: msSince(start), RemoteIP: ip})
		return
	}

	// Per-token daily quota. Reserve a cast now; refund it if the provider
	// call does not return a reply.
	day := s.today()
	allowed, _, err := s.db.IncrementTokenCast(tokenID, day, tok.DailyCasts)
	if err != nil {
		telemetryDetail = "quota store error"
		s.logger.Printf("quota error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		s.audit(store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "quota store error", Status: http.StatusInternalServerError, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	if !allowed {
		telemetryDetail = "quota exceeded"
		writeError(w, http.StatusForbidden, "daily cast quota exceeded")
		s.audit(store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "quota exceeded", Status: http.StatusForbidden, DurationMS: msSince(start), RemoteIP: ip})
		return
	}

	release, ok := s.acquireGlobal(r.Context())
	if !ok {
		tokenRefund := s.db.DecrementTokenCast(tokenID, day)
		if tokenRefund != nil {
			s.logger.Printf("quota refund error: %v", tokenRefund)
		}
		telemetryDetail = "global concurrency limit"
		writeError(w, http.StatusTooManyRequests, "too many concurrent cast requests; try again shortly")
		s.audit(store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "global concurrency limit", Status: http.StatusTooManyRequests, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	defer release()

	model := s.cfg.LLMModel
	if strings.TrimSpace(body.Model) == s.cfg.LLMModel {
		model = strings.TrimSpace(body.Model)
	}
	resp, usedModel, perr := s.callProvider(r.Context(), model, messages)
	if perr != nil {
		_ = s.db.DecrementTokenCast(tokenID, day)
		status := http.StatusBadGateway
		public := "provider request failed"
		if perr.Status != 0 {
			status = perr.Status
		}
		if perr.Public != "" {
			public = perr.Public
		}
		telemetryDetail = "provider error: " + perr.Detail
		s.logger.Printf("provider error status=%d detail=%s", perr.Status, perr.Detail)
		writeError(w, status, public)
		s.audit(store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "provider error: " + perr.Detail, Status: status, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	telemetryModel = usedModel
	telemetryDetail = "ok"
	writeJSON(w, http.StatusOK, map[string]string{"content": resp, "model": usedModel})
	s.audit(store.AuditEntry{TokenID: tokenID, Action: "cast", Detail: "ok", Status: http.StatusOK, DurationMS: msSince(start), RemoteIP: ip})
}

func tokenIDOf(tok *store.Token) string {
	if tok == nil {
		return ""
	}
	return tok.ID
}

func msSince(start time.Time) int64 {
	d := time.Since(start)
	if d < 0 {
		return 0
	}
	return d.Milliseconds()
}

// audit records an audit row, logging rather than failing the request when
// the insert fails.
func (s *Server) audit(entry store.AuditEntry) {
	if _, err := s.db.RecordAudit(entry); err != nil {
		s.logger.Printf("audit error: %v", err)
	}
}

// callProvider posts an OpenAI-compatible chat completion and extracts the
// first choice's message content. It tries model first and, when that fails
// with a retryable provider error and a distinct fallback model is configured,
// tries the fallback once. It returns the reply text and the actual model that
// produced it, so handlers report the successful model. The returned error is
// always a *providerError with a client-safe status and no secret material;
// when both attempts fail it is the fallback attempt's error.
func (s *Server) callProvider(ctx context.Context, model string, messages []Message) (string, string, *providerError) {
	primary := strings.TrimSpace(model)
	if primary == "" {
		primary = strings.TrimSpace(s.cfg.LLMModel)
	}
	content, perr := s.callProviderModel(ctx, primary, messages)
	if perr == nil {
		return content, primary, nil
	}
	fallback := strings.TrimSpace(s.cfg.LLMFallbackModel)
	if !perr.Retryable || fallback == "" || fallback == primary || ctx.Err() != nil {
		return "", "", perr
	}
	content, ferr := s.callProviderModel(ctx, fallback, messages)
	if ferr == nil {
		return content, fallback, nil
	}
	return "", "", ferr
}

// callProviderModel performs one upstream chat completion attempt for model.
// Each failure is classified as retryable or not so callProvider only retries
// transient provider failures and never retries credential rejection or local
// request construction errors.
func (s *Server) callProviderModel(ctx context.Context, model string, messages []Message) (string, *providerError) {
	payload := struct {
		Model       string    `json:"model"`
		Messages    []Message `json:"messages"`
		Temperature float64   `json:"temperature"`
		MaxTokens   int       `json:"max_tokens"`
	}{
		Model:       model,
		Messages:    messages,
		Temperature: 0,
		MaxTokens:   2000,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", &providerError{Status: http.StatusBadGateway, Detail: "encode request failed", Public: "provider request failed"}
	}
	cctx, cancel := context.WithTimeout(ctx, s.cfg.ProviderTimeout)
	defer cancel()
	endpoint := strings.TrimRight(s.cfg.LLMBaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return "", &providerError{Status: http.StatusBadGateway, Detail: "build request failed", Public: "provider request failed"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.ProviderKey)

	res, err := s.http.Do(req)
	if err != nil {
		if errors.Is(cctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return "", &providerError{Status: http.StatusGatewayTimeout, Detail: "provider timeout", Public: "provider timed out", Retryable: true}
		}
		return "", &providerError{Status: http.StatusBadGateway, Detail: sanitizeProviderError(err.Error(), s.cfg.ProviderKey), Public: "provider request failed", Retryable: true}
	}
	defer res.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(res.Body, maxProviderResponse+1))
	if readErr != nil {
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return "", &providerError{Status: http.StatusGatewayTimeout, Detail: "provider timeout while reading response", Public: "provider timed out", Retryable: true}
		}
		return "", &providerError{Status: http.StatusBadGateway, Detail: "provider response read failed", Public: "provider request failed", Retryable: true}
	}
	if len(raw) > maxProviderResponse {
		return "", &providerError{Status: http.StatusBadGateway, Detail: "provider response too large", Public: "provider request failed", Retryable: true}
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return "", &providerError{Status: http.StatusBadGateway, Detail: "provider rejected credentials", Public: "provider rejected the server credentials"}
	case res.StatusCode == http.StatusTooManyRequests:
		return "", &providerError{Status: http.StatusTooManyRequests, Detail: "provider rate limited", Public: "provider rate limit reached; try again shortly", Retryable: true}
	case res.StatusCode < 200 || res.StatusCode >= 300:
		return "", &providerError{Status: http.StatusBadGateway, Detail: "provider status " + strconv.Itoa(res.StatusCode), Public: "provider request failed", Retryable: true}
	}
	var completion struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &completion); err != nil {
		return "", &providerError{Status: http.StatusBadGateway, Detail: "provider returned invalid JSON", Public: "provider request failed", Retryable: true}
	}
	if len(completion.Choices) == 0 {
		return "", &providerError{Status: http.StatusBadGateway, Detail: "provider returned no choices", Public: "provider request failed", Retryable: true}
	}
	content := completion.Choices[0].Message.Content
	if strings.TrimSpace(content) == "" {
		return "", &providerError{Status: http.StatusBadGateway, Detail: "provider returned empty content", Public: "provider request failed", Retryable: true}
	}
	return content, nil
}

// maxProviderResponse bounds the provider response body read.
const maxProviderResponse = 4 << 20 // 4 MiB

// sanitizeProviderError removes the API key from a transport error string.
func sanitizeProviderError(msg, key string) string {
	if key != "" {
		msg = strings.ReplaceAll(msg, key, "[redacted]")
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}

// Message is one OpenAI-compatible chat message.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// maxCastMessages bounds the number of messages accepted per cast request.
const maxCastMessages = 40

// maxCastMessageBytes bounds the byte length of one message content.
const maxCastMessageBytes = 32000

// validateCastRequest checks message count, roles, and content sizes and
// returns a normalized copy. An error message is safe to return to clients.
func validateCastRequest(messages []Message) ([]Message, error) {
	if len(messages) == 0 {
		return nil, errors.New("messages must contain at least one message")
	}
	if len(messages) > maxCastMessages {
		return nil, errors.New("too many messages: maximum is 40")
	}
	out := make([]Message, 0, len(messages))
	for i, m := range messages {
		switch m.Role {
		case "system", "user", "assistant":
		default:
			return nil, errors.New("invalid message role at index " + strconv.Itoa(i) + ": must be system, user, or assistant")
		}
		if len(m.Content) > maxCastMessageBytes {
			return nil, errors.New("message content too large at index " + strconv.Itoa(i) + ": maximum is 32000 bytes")
		}
		out = append(out, m)
	}
	return out, nil
}
