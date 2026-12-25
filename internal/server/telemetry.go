package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"spellweb/internal/store"
)

// Telemetry collection limits. Product telemetry covers only hosted website
// search and cast requests; offline CLI commands and direct-mode casts that
// use a caller-supplied provider key never reach this server.
const (
	telemetryEventsPerMin  = 120
	maxTelemetryBody       = 8 << 10
	maxTelemetryUAChars    = 256
	maxTelemetryEntryChars = 256
	telemetryPurgeInterval = 6 * time.Hour
	maxTelemetryTopEntries = 10
)

// telemetrySecretPatterns redact common credential shapes before a query or
// goal is persisted for product analytics. Authorization headers and provider
// keys are never read into telemetry; this is defense in depth for secrets a
// user might paste into a search query or cast goal.
var telemetrySecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`sw_[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]+`),
}

// truncateUTF8 returns s unchanged when it fits max bytes, otherwise the
// longest prefix that does not split a UTF-8 rune.
func truncateUTF8(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// redactTelemetryText removes common secret shapes from free-text telemetry.
func redactTelemetryText(s string) string {
	for _, re := range telemetrySecretPatterns {
		s = re.ReplaceAllString(s, "[redacted]")
	}
	return s
}

// requestSurface collapses the optional client surface hint to a small fixed
// set. The header is a hint only; browsers cannot use it to bypass any auth.
func requestSurface(r *http.Request, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("X-Spellweb-Surface"))) {
	case "web":
		return "web"
	case "api", "cli":
		return "api"
	default:
		return fallback
	}
}

// visitorHash returns a day-scoped pseudonymous identifier derived from the
// client IP, user agent, and Accept-Language. The HMAC key lives in the
// database and is never exposed. The same visitor maps to the same hash on
// one UTC day and receives a different hash on the next day.
func (s *Server) visitorHash(r *http.Request) string {
	if s.telemetrySalt == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(s.telemetrySalt))
	parts := []string{
		s.today(),
		s.clientIP(r),
		truncateUTF8(strings.TrimSpace(r.UserAgent()), maxTelemetryUAChars),
		truncateUTF8(strings.TrimSpace(r.Header.Get("Accept-Language")), 64),
	}
	for _, part := range parts {
		_, _ = mac.Write([]byte(part))
		_, _ = mac.Write([]byte{0})
	}
	sum := mac.Sum(nil)
	return hex.EncodeToString(sum[:16])
}

// maybePurgeTelemetry removes events older than the configured retention
// window at most once per purge interval. Failures never affect requests.
func (s *Server) maybePurgeTelemetry() {
	if s.cfg.TelemetryRetentionDays <= 0 || s.db == nil {
		return
	}
	s.telemetryMu.Lock()
	now := s.now()
	if !s.lastTelemetryPurge.IsZero() && now.Sub(s.lastTelemetryPurge) < telemetryPurgeInterval {
		s.telemetryMu.Unlock()
		return
	}
	s.lastTelemetryPurge = now
	s.telemetryMu.Unlock()
	cutoff := now.UTC().AddDate(0, 0, -s.cfg.TelemetryRetentionDays).Format("2006-01-02")
	if _, err := s.db.PurgeTelemetryBefore(cutoff); err != nil {
		s.logger.Printf("telemetry purge error: %v", err)
	}
}

// recordTelemetry fills server-derived fields and persists one telemetry
// event. It never fails or changes the HTTP response and never logs query
// text, goals, tokens, or provider keys.
func (s *Server) recordTelemetry(r *http.Request, event store.TelemetryEvent) {
	if !s.cfg.Telemetry || s.db == nil || event.Event == "" {
		return
	}
	event.VisitorHash = s.visitorHash(r)
	if event.UserAgent == "" {
		event.UserAgent = truncateUTF8(strings.TrimSpace(r.UserAgent()), maxTelemetryUAChars)
	}
	if event.Surface == "" {
		event.Surface = requestSurface(r, "api")
	}
	if event.Query != "" {
		event.Query = truncateUTF8(redactTelemetryText(event.Query), maxGoalChars)
	}
	if event.ToolFilter != "" {
		event.ToolFilter = truncateUTF8(redactTelemetryText(event.ToolFilter), 64)
	}
	if event.ClickedEntry != "" {
		event.ClickedEntry = truncateUTF8(event.ClickedEntry, maxTelemetryEntryChars)
	}
	if event.Detail != "" {
		event.Detail = truncateUTF8(redactTelemetryText(event.Detail), 200)
	}
	if len(event.TopEntries) > maxTelemetryTopEntries {
		event.TopEntries = event.TopEntries[:maxTelemetryTopEntries]
	}
	if len(event.SelectedArgv) > 32 {
		event.SelectedArgv = event.SelectedArgv[:32]
	}
	s.maybePurgeTelemetry()
	if _, err := s.db.RecordTelemetry(event); err != nil {
		s.logger.Printf("telemetry store error: %v", err)
	}
}

// searchEntryIDs returns the top result entry IDs for telemetry storage.
func searchEntryIDs(hits []APISearchHit) []string {
	ids := make([]string, 0, len(hits))
	for _, h := range hits {
		if len(ids) >= maxTelemetryTopEntries {
			break
		}
		if id := strings.TrimSpace(h.EntryID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// proposalEntryIDs returns the validated spellbook entry IDs for proposals,
// capped for telemetry storage.
func proposalEntryIDs(proposals []CastProposal) []string {
	ids := make([]string, 0, len(proposals))
	for _, p := range proposals {
		if len(ids) >= maxTelemetryTopEntries {
			break
		}
		if id := strings.TrimSpace(p.EntryID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// lastUserMessageQuery extracts the most recent user message content for
// /v1/cast telemetry. It is redacted and truncated when persisted.
func lastUserMessageQuery(messages []Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return strings.TrimSpace(messages[i].Content)
		}
	}
	return ""
}

// handleAPITelemetry serves POST /api/telemetry for lightweight client-side
// website events such as result clicks and cast step copies. It accepts only
// known event names, is rate limited per IP, and returns 204 when telemetry is
// disabled so clients can fire and forget.
func (s *Server) handleAPITelemetry(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Telemetry {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	start := time.Now()
	ip := s.clientIP(r)
	if !s.telemetryLimiter.allowIP(ip, telemetryEventsPerMin) {
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded; try again shortly")
		return
	}
	var body struct {
		Event    string `json:"event"`
		Query    string `json:"query"`
		EntryID  string `json:"entry_id"`
		Position int    `json:"position"`
	}
	if !decodeBody(w, r, maxTelemetryBody, &body) {
		return
	}
	event := strings.TrimSpace(body.Event)
	switch event {
	case "search_click", "cast_copy":
	default:
		writeError(w, http.StatusBadRequest, "unknown telemetry event")
		return
	}
	query := strings.TrimSpace(body.Query)
	if len(query) > maxGoalChars {
		writeError(w, http.StatusBadRequest, "query is too long")
		return
	}
	entryID := strings.TrimSpace(body.EntryID)
	if len(entryID) > maxTelemetryEntryChars {
		writeError(w, http.StatusBadRequest, "entry_id is too long")
		return
	}
	if body.Position < 0 || body.Position > 10000 {
		writeError(w, http.StatusBadRequest, "position is out of range")
		return
	}
	s.recordTelemetry(r, store.TelemetryEvent{
		Event:        event,
		Surface:      requestSurface(r, "web"),
		Endpoint:     "/api/telemetry",
		AuthMode:     "anonymous",
		Query:        query,
		ClickedEntry: entryID,
		Position:     body.Position,
		Success:      true,
		Status:       http.StatusNoContent,
		DurationMS:   msSince(start),
	})
	w.WriteHeader(http.StatusNoContent)
}
