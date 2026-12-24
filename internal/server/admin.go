package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"spellweb/internal/store"
)

// adminAuth guards /admin routes. When the admin token is unset it responds
// 404 so the routes are not discoverable; a missing or wrong bearer token
// responds 401 (wrong credentials are compared in constant time).
func (s *Server) adminAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.AdminToken == "" {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		token, ok := bearerToken(r)
		if !ok || !constantTimeEqual(token, s.cfg.AdminToken) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="spellweb-admin"`)
			writeError(w, http.StatusUnauthorized, "admin authentication required")
			return
		}
		next(w, r)
	}
}

// handleAdminCreateToken serves POST /admin/tokens. Omitted quotas fall back
// to the configured defaults.
func (s *Server) handleAdminCreateToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name       string `json:"name"`
		DailyCasts *int   `json:"daily_casts"`
		PerMin     *int   `json:"per_min"`
	}
	if !decodeBody(w, r, maxAdminBody, &body) {
		return
	}
	daily := s.cfg.DefaultDailyCasts
	if body.DailyCasts != nil {
		daily = *body.DailyCasts
	}
	perMin := s.cfg.DefaultPerMin
	if body.PerMin != nil {
		perMin = *body.PerMin
	}
	if daily < 0 || daily > 1_000_000 {
		writeError(w, http.StatusBadRequest, "daily_casts must be between 0 and 1000000")
		return
	}
	if perMin < 0 || perMin > 10_000 {
		writeError(w, http.StatusBadRequest, "per_min must be between 0 and 10000")
		return
	}
	tok, err := s.db.CreateToken(body.Name, daily, perMin)
	if err != nil {
		if errors.Is(err, store.ErrInvalidInput) {
			writeError(w, http.StatusBadRequest, "invalid token name: must be 1 to 64 characters")
			return
		}
		s.logger.Printf("create token error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusCreated, tok)
}

// handleAdminListTokens serves GET /admin/tokens without hashes or plaintext.
func (s *Server) handleAdminListTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.db.ListTokens()
	if err != nil {
		s.logger.Printf("list tokens error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

// handleAdminRevokeToken serves DELETE /admin/tokens/{id}.
func (s *Server) handleAdminRevokeToken(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "token id is required")
		return
	}
	err := s.db.RevokeToken(id)
	if err != nil {
		if errors.Is(err, store.ErrTokenNotFound) {
			writeError(w, http.StatusNotFound, "token not found")
			return
		}
		s.logger.Printf("revoke token error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "id": id})
}

// handleAdminAudit serves GET /admin/audit?limit=100&token_id=.
func (s *Server) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 500 {
			writeError(w, http.StatusBadRequest, "limit must be an integer between 1 and 500")
			return
		}
		limit = n
	}
	tokenID := strings.TrimSpace(r.URL.Query().Get("token_id"))
	if len(tokenID) > 64 {
		writeError(w, http.StatusBadRequest, "token_id is too long")
		return
	}
	entries, err := s.db.ListAudit(limit, tokenID)
	if err != nil {
		s.logger.Printf("list audit error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// handleAdminStats serves GET /admin/stats with operational counters for the
// current UTC day and the configured cast limits. It never returns tokens,
// hashes, provider keys, or audit details.
func (s *Server) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	day := s.today()
	webCasts, err := s.db.WebCastCount(day)
	if err != nil {
		s.logger.Printf("admin stats web cast error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	total, active, revoked, err := s.db.TokenCounts()
	if err != nil {
		s.logger.Printf("admin stats token count error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	auditOK, auditFailed, err := s.db.AuditCounts(day)
	if err != nil {
		s.logger.Printf("admin stats audit count error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"day":                 day,
		"web_casts_today":     webCasts,
		"web_daily_cap":       s.cfg.WebDailyCap,
		"global_max_inflight": s.cfg.GlobalMaxInflight,
		"tokens_total":        total,
		"tokens_active":       active,
		"tokens_revoked":      revoked,
		"audit_today_ok":      auditOK,
		"audit_today_failed":  auditFailed,
	})
}
