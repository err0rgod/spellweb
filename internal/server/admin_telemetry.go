package server

import (
	"net/http"
	"strconv"
	"strings"
)

// handleAdminTelemetry serves GET /admin/telemetry?limit=100&event=. Rows are
// newest first and every row is protected by the admin bearer token.
func (s *Server) handleAdminTelemetry(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 500 {
			writeError(w, http.StatusBadRequest, "limit must be an integer between 1 and 500")
			return
		}
		limit = n
	}
	event := strings.TrimSpace(r.URL.Query().Get("event"))
	if len(event) > 64 {
		writeError(w, http.StatusBadRequest, "event filter is too long")
		return
	}
	events, err := s.db.ListTelemetry(limit, event)
	if err != nil {
		s.logger.Printf("list telemetry error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

// handleAdminTelemetrySummary serves GET /admin/telemetry/summary?days=7&limit=20
// with aggregate counts and top terms for recent product telemetry.
func (s *Server) handleAdminTelemetrySummary(w http.ResponseWriter, r *http.Request) {
	days := 7
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 365 {
			writeError(w, http.StatusBadRequest, "days must be an integer between 1 and 365")
			return
		}
		days = n
	}
	limit := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 100 {
			writeError(w, http.StatusBadRequest, "limit must be an integer between 1 and 100")
			return
		}
		limit = n
	}
	since := s.now().UTC().AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	summary, err := s.db.TelemetrySummary(since, limit)
	if err != nil {
		s.logger.Printf("telemetry summary error: %v", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, summary)
}
