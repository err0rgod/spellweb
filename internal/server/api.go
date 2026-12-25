package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"spellweb/internal/store"
)

// maxSearchLimit bounds the /api/search limit parameter.
const maxSearchLimit = 50

// maxQueryChars bounds all free-text query inputs forwarded to spell.
const maxQueryChars = 512

// maxGoalChars bounds cast/goal inputs.
const maxGoalChars = 4000

// maxLineChars bounds the completion line forwarded to spell.
const maxLineChars = 2048

// maxCompleteCursor bounds the completion cursor parameter.
const maxCompleteCursor = 4096

// errSpellNotFound is returned by lookup helpers when a tool or entry does
// not exist in the spellbook.
var errSpellNotFound = errors.New("spellbook item not found")

// toolDetailCached is a tiny per-request cache to avoid repeated identical
// subprocess calls while rendering one page.
type detailCache struct {
	items map[string]*ToolDetail
	errs  map[string]error
}

func newDetailCache() *detailCache {
	return &detailCache{items: make(map[string]*ToolDetail), errs: make(map[string]error)}
}

// installedTools returns the installed tools for ctx using the configured
// query timeout.
func (s *Server) installedTools(ctx context.Context) ([]ToolInfo, error) {
	return s.runner.InstalledTools(ctx, s.cfg.QueryTimeout)
}

// toolNameMap builds a lookup from tool ID (lowercase) and name to display
// name. It returns an empty map when the tool list cannot be loaded.
func (s *Server) toolNameMap(ctx context.Context) map[string]string {
	out := make(map[string]string)
	tools, err := s.installedTools(ctx)
	if err != nil {
		return out
	}
	for _, t := range tools {
		name := t.Name
		if name == "" {
			name = t.Tool
		}
		out[strings.ToLower(t.Tool)] = name
		if t.Name != "" {
			out[strings.ToLower(t.Name)] = name
		}
		for _, alias := range t.Aliases {
			if alias != "" {
				out[strings.ToLower(alias)] = name
			}
		}
	}
	return out
}

// toolDetail fetches and caches tool detail payloads for one request. It
// returns errSpellNotFound when the tool is not installed.
func (s *Server) toolDetail(ctx context.Context, cache *detailCache, tool string, installed []ToolInfo) (*ToolDetail, error) {
	key := strings.ToLower(strings.TrimSpace(tool))
	if key == "" {
		return nil, errSpellNotFound
	}
	if cache != nil {
		if d, ok := cache.items[key]; ok {
			return d, nil
		}
		if err, ok := cache.errs[key]; ok {
			return nil, err
		}
	}
	if installed == nil {
		var err error
		installed, err = s.installedTools(ctx)
		if err != nil {
			if cache != nil {
				cache.errs[key] = err
			}
			return nil, err
		}
	}
	canonical, ok := matchInstalledTool(installed, key)
	if !ok {
		if cache != nil {
			cache.errs[key] = errSpellNotFound
		}
		return nil, errSpellNotFound
	}
	detail, err := s.runner.ToolDetail(ctx, s.cfg.QueryTimeout, canonical.Tool)
	if err != nil {
		if cache != nil {
			cache.errs[key] = err
		}
		return nil, err
	}
	if detail.Tool.Tool == "" {
		detail.Tool = canonical
	} else {
		// The CLI tool overview does not repeat every field that
		// `spell list --json` reports (summary, aliases, bootstrap state);
		// fill gaps from the list entry.
		if detail.Tool.Summary == "" {
			detail.Tool.Summary = canonical.Summary
		}
		if len(detail.Tool.Aliases) == 0 && len(canonical.Aliases) > 0 {
			detail.Tool.Aliases = canonical.Aliases
		}
		if detail.Tool.Name == "" {
			detail.Tool.Name = canonical.Name
		}
		detail.Tool.Bootstrap = canonical.Bootstrap
		detail.Tool.Installed = canonical.Installed
		// Neither `spell list` nor `spell tool` carries a pack summary, so
		// fall back to the root command's summary when there is one.
		if detail.Tool.Summary == "" {
			for _, e := range detail.Entries {
				if len(e.Path) == 0 && e.Summary != "" {
					detail.Tool.Summary = e.Summary
					break
				}
			}
		}
	}
	detail.Tool.normalize()
	if cache != nil {
		cache.items[key] = detail
	}
	return detail, nil
}

// matchInstalledTool resolves a tool identifier, name, or alias against the
// installed tool list.
func matchInstalledTool(tools []ToolInfo, key string) (ToolInfo, bool) {
	key = strings.ToLower(strings.TrimSpace(key))
	for _, t := range tools {
		if strings.ToLower(t.Tool) == key || strings.ToLower(t.Name) == key {
			return t, true
		}
	}
	for _, t := range tools {
		for _, alias := range t.Aliases {
			if strings.ToLower(alias) == key {
				return t, true
			}
		}
	}
	return ToolInfo{}, false
}

// splitEntryID splits a spellbook entry ID such as "git:commit" into the tool
// ID and the remaining path tokens.
func splitEntryID(id string) (tool string, path []string, ok bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return "", nil, false
	}
	parts := strings.Split(id, ":")
	tool = strings.TrimSpace(parts[0])
	if tool == "" {
		return "", nil, false
	}
	for _, p := range parts[1:] {
		if p == "" {
			continue
		}
		path = append(path, p)
	}
	return tool, path, true
}

// resolveEntry resolves an entry ID to its full Entry and owning ToolInfo by
// looking up the path in the tool detail payload and then fetching the entry.
// It returns errSpellNotFound for unknown IDs or tools.
func (s *Server) resolveEntry(ctx context.Context, id string, cache *detailCache) (*Entry, ToolInfo, error) {
	tool, _, ok := splitEntryID(id)
	if !ok {
		return nil, ToolInfo{}, errSpellNotFound
	}
	installed, err := s.installedTools(ctx)
	if err != nil {
		return nil, ToolInfo{}, err
	}
	detail, err := s.toolDetail(ctx, cache, tool, installed)
	if err != nil {
		return nil, ToolInfo{}, err
	}
	var found *EntrySummary
	for i := range detail.Entries {
		if detail.Entries[i].ID == id {
			found = &detail.Entries[i]
			break
		}
	}
	if found == nil {
		return nil, ToolInfo{}, errSpellNotFound
	}
	entry, err := s.runner.EntryByPath(ctx, s.cfg.QueryTimeout, detail.Tool.Tool, found.Path)
	if err != nil {
		return nil, ToolInfo{}, err
	}
	if entry.ID == "" {
		entry.ID = found.ID
	}
	if entry.Tool == "" {
		entry.Tool = detail.Tool.Tool
	}
	return entry, detail.Tool, nil
}

// APIConfig is the public capability payload for the web frontend.
type APIConfig struct {
	CastEnabled bool `json:"cast_enabled"`
}

// handleAPIConfig serves GET /api/config for static frontend clients that
// need to know whether hosted web cast is available.
func (s *Server) handleAPIConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, APIConfig{
		CastEnabled: s.cfg.WebCast && s.cfg.ProviderKey != "",
	})
}

// handleAPITools serves GET /api/tools with installed and bootstrap tools
// only. Bootstrap packs (git, curl) are embedded in the spell binary and are
// always available even though the CLI reports installed=false for them.
func (s *Server) handleAPITools(w http.ResponseWriter, r *http.Request) {
	tools, err := s.installedTools(r.Context())
	if err != nil {
		s.spellError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": tools})
}

// handleAPISearch serves GET /api/search?q=&limit=&tool=.
func (s *Server) handleAPISearch(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > maxQueryChars {
		writeError(w, http.StatusBadRequest, "query is too long")
		return
	}
	limit := 10
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if n > maxSearchLimit {
			n = maxSearchLimit
		}
		limit = n
	}
	tool := strings.TrimSpace(r.URL.Query().Get("tool"))
	if len(tool) > 64 {
		writeError(w, http.StatusBadRequest, "tool filter is too long")
		return
	}
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"query": "", "hits": []APISearchHit{}})
		return
	}
	hits, err := s.searchHits(r.Context(), q, limit, tool)
	if err != nil {
		s.recordTelemetry(r, store.TelemetryEvent{
			Event:      "search",
			Surface:    requestSurface(r, "api"),
			Endpoint:   "/api/search",
			AuthMode:   "anonymous",
			Query:      q,
			ToolFilter: tool,
			Success:    false,
			Status:     http.StatusServiceUnavailable,
			DurationMS: msSince(start),
			Detail:     "search failed",
		})
		s.spellError(w, r, err)
		return
	}
	s.recordTelemetry(r, store.TelemetryEvent{
		Event:       "search",
		Surface:     requestSurface(r, "api"),
		Endpoint:    "/api/search",
		AuthMode:    "anonymous",
		Query:       q,
		ToolFilter:  tool,
		ResultCount: len(hits),
		TopEntries:  searchEntryIDs(hits),
		Success:     true,
		Status:      http.StatusOK,
		DurationMS:  msSince(start),
	})
	writeJSON(w, http.StatusOK, map[string]any{"query": q, "hits": hits})
}

// searchHits runs a spell search and converts the raw hits into the shared
// APISearchHit shape used by both the JSON API and the server-rendered home
// page fallback.
func (s *Server) searchHits(ctx context.Context, q string, limit int, tool string) ([]APISearchHit, error) {
	toolNames := s.toolNameMap(ctx)
	hits, err := s.runner.Search(ctx, s.cfg.QueryTimeout, q, limit, tool)
	if err != nil {
		return nil, err
	}
	out := make([]APISearchHit, 0, len(hits))
	for _, h := range hits {
		if strings.TrimSpace(h.EntryID) == "" {
			continue
		}
		hitTool := strings.TrimSpace(h.Tool)
		name := toolNames[strings.ToLower(hitTool)]
		if name == "" {
			name = strings.TrimSpace(h.ToolName)
		}
		if name == "" {
			name = hitTool
		}
		path := h.Path
		if path == nil {
			path = []string{}
		}
		out = append(out, APISearchHit{
			EntryID:  h.EntryID,
			Tool:     hitTool,
			ToolName: name,
			Path:     path,
			Command:  commandLine(name, path),
			Summary:  h.Summary,
			Score:    h.Score,
			URL:      "/command/" + url.PathEscape(h.EntryID),
		})
	}
	return out, nil
}

// handleAPIComplete serves GET /api/complete?line=&cursor=.
func (s *Server) handleAPIComplete(w http.ResponseWriter, r *http.Request) {
	line := r.URL.Query().Get("line")
	if len(line) > maxLineChars {
		writeError(w, http.StatusBadRequest, "line is too long")
		return
	}
	cursor := len(line)
	if raw := strings.TrimSpace(r.URL.Query().Get("cursor")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > maxCompleteCursor {
			writeError(w, http.StatusBadRequest, "cursor must be a non-negative integer")
			return
		}
		cursor = n
	}
	if cursor > len(line) {
		cursor = len(line)
	}
	suggestions, err := s.runner.Complete(r.Context(), s.cfg.CompleteTimeout, line, cursor)
	if err != nil {
		s.spellError(w, r, err)
		return
	}
	if suggestions == nil {
		suggestions = []Completion{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"line": line, "cursor": cursor, "suggestions": suggestions})
}

// handleAPITool serves GET /api/tool/{tool}.
func (s *Server) handleAPITool(w http.ResponseWriter, r *http.Request) {
	tool := strings.TrimSpace(r.PathValue("tool"))
	if tool == "" {
		writeError(w, http.StatusBadRequest, "tool is required")
		return
	}
	cache := newDetailCache()
	installed, err := s.installedTools(r.Context())
	if err != nil {
		s.spellError(w, r, err)
		return
	}
	detail, err := s.toolDetail(r.Context(), cache, tool, installed)
	if err != nil {
		s.writeLookupError(w, r, err)
		return
	}
	groups := detail.Groups
	if groups == nil {
		groups = []ToolGroup{}
	}
	entries := detail.Entries
	if entries == nil {
		entries = []EntrySummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tool":    detail.Tool,
		"groups":  groups,
		"entries": entries,
	})
}

// handleAPICommand serves GET /api/command/{id}.
func (s *Server) handleAPICommand(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "entry id is required")
		return
	}
	entry, tool, err := s.resolveEntry(r.Context(), id, newDetailCache())
	if err != nil {
		s.writeLookupError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entryWithToolName{Entry: entry, ToolName: displayToolName(tool)})
}

// entryWithToolName is the /api/command/{id} payload: the full entry object
// plus tool_name.
type entryWithToolName struct {
	*Entry
	ToolName string `json:"tool_name"`
}

func displayToolName(t ToolInfo) string {
	if t.Name != "" {
		return t.Name
	}
	return t.Tool
}

func commandLine(toolName string, path []string) string {
	if len(path) == 0 {
		return toolName
	}
	return toolName + " " + strings.Join(path, " ")
}

// writeLookupError maps lookup errors to 404 or 503 responses.
func (s *Server) writeLookupError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errSpellNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	s.spellError(w, r, err)
}

// handleAPICast serves POST /api/cast for the web app and hosted CLI cast.
//
// Requests with an Authorization: Bearer <spellweb token> header are
// authenticated and use the token's per-minute limit and daily quota; this
// works even when SPELLWEB_WEB_CAST is disabled. Requests without an
// Authorization header are anonymous: they require SPELLWEB_WEB_CAST=1, are
// rate limited per IP, and share the server-wide daily web cast cap.
func (s *Server) handleAPICast(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w}
	w = rec
	ip := s.clientIP(r)
	tokenAuth := strings.TrimSpace(r.Header.Get("Authorization")) != ""
	authMode := "anonymous"
	if tokenAuth {
		authMode = "token"
	}
	action := "web_cast"
	if tokenAuth {
		action = "cast"
	}
	var tokenID string
	var tok *store.Token
	telemetryEvent := store.TelemetryEvent{
		Event:    "cast",
		Surface:  requestSurface(r, "api"),
		Endpoint: "/api/cast",
		AuthMode: authMode,
	}
	var telemetryQuery, telemetryDetail, telemetryModel string
	var telemetryProposals []CastProposal
	defer func() {
		telemetryEvent.TokenID = tokenID
		telemetryEvent.Query = telemetryQuery
		telemetryEvent.Detail = telemetryDetail
		telemetryEvent.Model = telemetryModel
		if len(telemetryProposals) > 0 {
			telemetryEvent.ResultCount = len(telemetryProposals)
			telemetryEvent.TopEntries = proposalEntryIDs(telemetryProposals)
		}
		telemetryEvent.Status = rec.status
		if telemetryEvent.Status == 0 {
			telemetryEvent.Status = http.StatusOK
		}
		telemetryEvent.Success = telemetryEvent.Status >= 200 && telemetryEvent.Status < 300
		telemetryEvent.DurationMS = msSince(start)
		s.recordTelemetry(r, telemetryEvent)
	}()
	if tokenAuth {
		plaintext, ok := bearerToken(r)
		if !ok {
			telemetryDetail = "missing or invalid bearer token"
			writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
			s.audit(store.AuditEntry{Action: action, Detail: "malformed authorization header", Status: http.StatusUnauthorized, DurationMS: msSince(start), RemoteIP: ip})
			return
		}
		var err error
		tok, err = s.db.AuthenticateToken(plaintext)
		if err != nil {
			switch {
			case errors.Is(err, store.ErrTokenRevoked):
				telemetryDetail = "revoked token"
				writeError(w, http.StatusForbidden, "token has been revoked")
				s.audit(store.AuditEntry{TokenID: tokenIDOf(tok), Action: action, Detail: "revoked token", Status: http.StatusForbidden, DurationMS: msSince(start), RemoteIP: ip})
			case errors.Is(err, store.ErrTokenNotFound):
				telemetryDetail = "invalid token"
				writeError(w, http.StatusUnauthorized, "invalid token")
				s.audit(store.AuditEntry{Action: action, Detail: "invalid token", Status: http.StatusUnauthorized, DurationMS: msSince(start), RemoteIP: ip})
			default:
				telemetryDetail = "auth error"
				s.logger.Printf("auth error: %v", err)
				writeError(w, http.StatusInternalServerError, "internal server error")
				s.audit(store.AuditEntry{Action: action, Detail: "auth error", Status: http.StatusInternalServerError, DurationMS: msSince(start), RemoteIP: ip})
			}
			return
		}
		tokenID = tok.ID
	} else if !s.cfg.WebCast {
		telemetryDetail = "web cast disabled"
		writeError(w, http.StatusForbidden, "web cast is disabled on this server")
		return
	}

	if tokenAuth {
		if !s.limiter.allowToken(tokenID, tok.PerMin) {
			telemetryDetail = "rate limited"
			writeError(w, http.StatusTooManyRequests, "rate limit exceeded; try again shortly")
			s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: "rate limited", Status: http.StatusTooManyRequests, DurationMS: msSince(start), RemoteIP: ip})
			return
		}
	} else if !s.limiter.allowIP(ip, s.cfg.WebPerMin) {
		telemetryDetail = "rate limited"
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded; try again shortly")
		s.audit(store.AuditEntry{Action: action, Detail: "rate limited", Status: http.StatusTooManyRequests, DurationMS: msSince(start), RemoteIP: ip})
		return
	}

	var body struct {
		Goal string `json:"goal"`
	}
	if !decodeBody(w, r, maxCastBody, &body) {
		telemetryDetail = "bad request body"
		s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: "bad request body", Status: http.StatusBadRequest, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	goal := strings.TrimSpace(body.Goal)
	telemetryQuery = goal
	if goal == "" {
		telemetryDetail = "empty goal"
		writeError(w, http.StatusBadRequest, "goal is required")
		s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: "empty goal", Status: http.StatusBadRequest, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	if len(goal) > maxGoalChars {
		telemetryDetail = "goal too long"
		writeError(w, http.StatusBadRequest, "goal is too long")
		s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: "goal too long", Status: http.StatusBadRequest, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	if s.cfg.ProviderKey == "" {
		telemetryDetail = "provider key not configured"
		writeError(w, http.StatusServiceUnavailable, "cast is disabled on this server: provider key is not configured")
		s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: "provider key not configured", Status: http.StatusServiceUnavailable, DurationMS: msSince(start), RemoteIP: ip})
		return
	}

	day := s.today()
	var refund func()
	var webCount int
	if tokenAuth {
		allowed, _, err := s.db.IncrementTokenCast(tokenID, day, tok.DailyCasts)
		if err != nil {
			telemetryDetail = "quota store error"
			s.logger.Printf("quota error: %v", err)
			writeError(w, http.StatusInternalServerError, "internal server error")
			s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: "quota store error", Status: http.StatusInternalServerError, DurationMS: msSince(start), RemoteIP: ip})
			return
		}
		if !allowed {
			telemetryDetail = "quota exceeded"
			writeError(w, http.StatusForbidden, "daily cast quota exceeded")
			s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: "quota exceeded", Status: http.StatusForbidden, DurationMS: msSince(start), RemoteIP: ip})
			return
		}
		refund = func() { _ = s.db.DecrementTokenCast(tokenID, day) }
	} else {
		allowed, count, err := s.db.IncrementWebCast(day, s.cfg.WebDailyCap)
		if err != nil {
			telemetryDetail = "web cast counter error"
			s.logger.Printf("web cast counter error: %v", err)
			writeError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		if !allowed {
			telemetryDetail = "daily web cap reached"
			writeError(w, http.StatusTooManyRequests, "daily web cast cap reached; try again tomorrow")
			s.audit(store.AuditEntry{Action: action, Detail: "daily web cap reached", Status: http.StatusTooManyRequests, DurationMS: msSince(start), RemoteIP: ip})
			return
		}
		webCount = count
		refund = func() { _ = s.db.DecrementWebCast(day) }
	}

	release, ok := s.acquireGlobal(r.Context())
	if !ok {
		refund()
		telemetryDetail = "global concurrency limit"
		writeError(w, http.StatusTooManyRequests, "too many concurrent cast requests; try again shortly")
		s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: "global concurrency limit", Status: http.StatusTooManyRequests, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	defer release()

	result, err := s.runner.Cast(r.Context(), s.cfg.CastTimeout, goal)
	if err != nil {
		refund()
		status := http.StatusServiceUnavailable
		msg := "cast is unavailable right now"
		telemetryDetail = "cast failed"
		if errors.Is(err, context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
			msg = "cast timed out"
			telemetryDetail = "cast timed out"
		}
		s.logger.Printf("web cast failure: %v", err)
		writeError(w, status, msg)
		s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: "spell cast failed", Status: status, DurationMS: msSince(start), RemoteIP: ip})
		return
	}
	if result.Proposals == nil {
		result.Proposals = []CastProposal{}
	}
	if result.Goal == "" {
		result.Goal = goal
	}
	telemetryProposals = result.Proposals
	telemetryModel = result.Model
	telemetryDetail = "ok"
	writeJSON(w, http.StatusOK, result)
	detail := "ok"
	if !tokenAuth {
		detail = "ok count=" + strconv.Itoa(webCount)
	}
	s.audit(store.AuditEntry{TokenID: tokenID, Action: action, Detail: detail, Status: http.StatusOK, DurationMS: msSince(start), RemoteIP: ip})
}
