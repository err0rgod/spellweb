// Package store implements the SQLite persistence layer for spellweb: API
// tokens, the audit log, the global web cast daily counter, and per-token
// daily cast counters.
//
// Only SHA-256 hashes of tokens are stored. Token plaintext is returned once
// at creation and is never persisted or logged.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite database/sql driver
)

// MaxTokenNameLen bounds the length of a token display name.
const MaxTokenNameLen = 64

// TokenPrefix is the fixed prefix of every plaintext spellweb token.
const TokenPrefix = "sw_"

// Sentinel errors returned by the store.
var (
	// ErrTokenNotFound is returned when a token does not exist or when a
	// plaintext token does not match any stored hash.
	ErrTokenNotFound = errors.New("store: token not found")
	// ErrTokenRevoked is returned by AuthenticateToken when the matching
	// token has been revoked.
	ErrTokenRevoked = errors.New("store: token revoked")
	// ErrInvalidInput is returned when a caller supplies invalid token
	// metadata, such as an empty name or a negative quota.
	ErrInvalidInput = errors.New("store: invalid input")
)

// Token is a spellweb API token. TokenHash is never serialized. Token holds
// the plaintext value only on the value returned by CreateToken; all other
// reads leave it empty.
type Token struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Token      string  `json:"token,omitempty"`
	TokenHash  string  `json:"-"`
	CreatedAt  string  `json:"created_at"`
	RevokedAt  *string `json:"revoked_at,omitempty"`
	DailyCasts int     `json:"daily_casts"`
	PerMin     int     `json:"per_min"`
	LastUsedAt *string `json:"last_used_at,omitempty"`
}

// AuditEntry is one row of the audit log. Detail must never contain secrets,
// tokens, or provider API keys.
type AuditEntry struct {
	ID         int64  `json:"id"`
	TS         string `json:"ts"`
	TokenID    string `json:"token_id"`
	Action     string `json:"action"`
	Detail     string `json:"detail"`
	Status     int    `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	RemoteIP   string `json:"remote_ip"`
}

// TelemetryEvent is one product telemetry row for a hosted search or cast
// request. Query holds the search text or cast goal after secret redaction.
// TopEntries and SelectedArgv are stored as JSON arrays and never contain
// tokens, authorization headers, or provider API keys.
type TelemetryEvent struct {
	ID           int64    `json:"id"`
	TS           string   `json:"ts"`
	Event        string   `json:"event"`
	Surface      string   `json:"surface"`
	Endpoint     string   `json:"endpoint"`
	AuthMode     string   `json:"auth_mode"`
	TokenID      string   `json:"token_id,omitempty"`
	VisitorHash  string   `json:"visitor_hash,omitempty"`
	UserAgent    string   `json:"user_agent,omitempty"`
	Query        string   `json:"query,omitempty"`
	ToolFilter   string   `json:"tool_filter,omitempty"`
	ResultCount  int      `json:"result_count"`
	TopEntries   []string `json:"top_entries,omitempty"`
	ClickedEntry string   `json:"clicked_entry,omitempty"`
	SelectedArgv []string `json:"selected_argv,omitempty"`
	Position     int      `json:"position,omitempty"`
	Success      bool     `json:"success"`
	Status       int      `json:"status"`
	DurationMS   int64    `json:"duration_ms"`
	Model        string   `json:"model,omitempty"`
	Detail       string   `json:"detail,omitempty"`
}

// TelemetryTerm is one counted term in a telemetry summary.
type TelemetryTerm struct {
	Term  string `json:"term"`
	Count int    `json:"count"`
}

// TelemetrySummary aggregates telemetry rows since a UTC YYYY-MM-DD day.
type TelemetrySummary struct {
	Since              string          `json:"since"`
	Searches           int             `json:"searches"`
	ZeroResultSearches int             `json:"zero_result_searches"`
	SearchClicks       int             `json:"search_clicks"`
	Casts              int             `json:"casts"`
	CastSuccesses      int             `json:"cast_successes"`
	CastFailures       int             `json:"cast_failures"`
	CastCopies         int             `json:"cast_copies"`
	TopSearches        []TelemetryTerm `json:"top_searches"`
	ZeroResultQueries  []TelemetryTerm `json:"zero_result_queries"`
	TopCastGoals       []TelemetryTerm `json:"top_cast_goals"`
	TopClickedEntries  []TelemetryTerm `json:"top_clicked_entries"`
	Models             []TelemetryTerm `json:"models"`
}

// Store wraps the SQLite database. All access is serialized through a single
// connection, which together with WAL and a busy timeout keeps concurrent
// HTTP handlers safe.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS tokens (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	created_at TEXT NOT NULL,
	revoked_at TEXT,
	daily_casts INTEGER NOT NULL DEFAULT 0,
	per_min INTEGER NOT NULL DEFAULT 0,
	last_used_at TEXT
);
CREATE TABLE IF NOT EXISTS audit (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	token_id TEXT,
	action TEXT NOT NULL,
	detail TEXT,
	status INTEGER NOT NULL,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	remote_ip TEXT
);
CREATE INDEX IF NOT EXISTS idx_audit_token_id ON audit(token_id);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit(ts);
CREATE TABLE IF NOT EXISTS web_casts (
	day TEXT PRIMARY KEY,
	count INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS casts_per_day (
	token_id TEXT NOT NULL,
	day TEXT NOT NULL,
	count INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (token_id, day)
);
CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS telemetry_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts TEXT NOT NULL,
	event TEXT NOT NULL,
	surface TEXT NOT NULL DEFAULT '',
	endpoint TEXT NOT NULL DEFAULT '',
	auth_mode TEXT NOT NULL DEFAULT '',
	token_id TEXT NOT NULL DEFAULT '',
	visitor_hash TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	query TEXT NOT NULL DEFAULT '',
	tool_filter TEXT NOT NULL DEFAULT '',
	result_count INTEGER NOT NULL DEFAULT 0,
	top_entries TEXT NOT NULL DEFAULT '',
	clicked_entry TEXT NOT NULL DEFAULT '',
	selected_argv TEXT NOT NULL DEFAULT '',
	position INTEGER NOT NULL DEFAULT 0,
	success INTEGER NOT NULL DEFAULT 1,
	status INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	model TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_telemetry_ts ON telemetry_events(ts);
CREATE INDEX IF NOT EXISTS idx_telemetry_event_ts ON telemetry_events(event, ts);
CREATE INDEX IF NOT EXISTS idx_telemetry_visitor ON telemetry_events(visitor_hash, ts);
`

// Init opens (creating if needed) the SQLite database at
// <dataDir>/spellweb.db, applies the schema, and returns a ready Store. The
// caller must Close the store when done.
func Init(dataDir string) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("%w: data directory is empty", ErrInvalidInput)
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("store: resolve data dir: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o700); err != nil {
		return nil, fmt.Errorf("store: create data dir: %w", err)
	}
	dbPath := filepath.Join(absDir, "spellweb.db")
	u := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(dbPath)}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	u.RawQuery = q.Encode()

	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("store: open database: %w", err)
	}
	// A single connection serializes writes and removes SQLITE_BUSY races
	// between goroutines. WAL still lets readers proceed without blocking the
	// writer if the pool size is raised later.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: ping database: %w", err)
	}
	s := &Store{db: db, now: time.Now}
	if err := s.Init(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Init applies the database schema. Init is idempotent and is called by
// Init(dataDir) during open.
func (s *Store) Init(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("store: not open")
	}
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("store: apply schema: %w", err)
	}
	return nil
}

// Close releases the underlying database connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) timestamp() string {
	return s.now().UTC().Format(time.RFC3339Nano)
}

func hashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

func randomBytes(n int) ([]byte, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func randomTokenPlaintext() (string, error) {
	raw, err := randomBytes(32)
	if err != nil {
		return "", err
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

func randomTokenID() (string, error) {
	raw, err := randomBytes(12)
	if err != nil {
		return "", err
	}
	return "tok_" + hex.EncodeToString(raw), nil
}

// CreateToken creates a new active token and returns it with the plaintext
// Token field populated. The plaintext is shown once and cannot be recovered
// later because only its SHA-256 hash is stored. The name must be non-empty
// and at most MaxTokenNameLen characters after trimming; dailyCasts and perMin
// must be non-negative.
func (s *Store) CreateToken(name string, dailyCasts, perMin int) (Token, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Token{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if len(name) > MaxTokenNameLen {
		return Token{}, fmt.Errorf("%w: name must be at most %d characters", ErrInvalidInput, MaxTokenNameLen)
	}
	if dailyCasts < 0 {
		return Token{}, fmt.Errorf("%w: daily_casts must be >= 0", ErrInvalidInput)
	}
	if perMin < 0 {
		return Token{}, fmt.Errorf("%w: per_min must be >= 0", ErrInvalidInput)
	}
	plaintext, err := randomTokenPlaintext()
	if err != nil {
		return Token{}, fmt.Errorf("store: generate token: %w", err)
	}
	id, err := randomTokenID()
	if err != nil {
		return Token{}, fmt.Errorf("store: generate token id: %w", err)
	}
	createdAt := s.timestamp()
	hash := hashToken(plaintext)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO tokens (id, name, token_hash, created_at, revoked_at, daily_casts, per_min, last_used_at) VALUES (?, ?, ?, ?, NULL, ?, ?, NULL)`,
		id, name, hash, createdAt, dailyCasts, perMin,
	); err != nil {
		return Token{}, fmt.Errorf("store: insert token: %w", err)
	}
	tok := Token{
		ID:         id,
		Name:       name,
		TokenHash:  hash,
		CreatedAt:  createdAt,
		DailyCasts: dailyCasts,
		PerMin:     perMin,
	}
	tok.Token = plaintext
	return tok, nil
}

// ListTokens returns all tokens ordered by creation time (newest first). The
// returned values never include the plaintext token or the hash.
func (s *Store) ListTokens() ([]Token, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, token_hash, created_at, revoked_at, daily_casts, per_min, last_used_at FROM tokens ORDER BY created_at DESC, rowid DESC`)
	if err != nil {
		return nil, fmt.Errorf("store: list tokens: %w", err)
	}
	defer rows.Close()
	tokens := make([]Token, 0)
	for rows.Next() {
		tok, err := scanToken(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan token: %w", err)
		}
		tokens = append(tokens, tok)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate tokens: %w", err)
	}
	return tokens, nil
}

// RevokeToken marks the token with the given id as revoked. Revoking an
// already revoked token is a no-op. ErrTokenNotFound is returned when no
// token has that id.
func (s *Store) RevokeToken(id string) error {
	if strings.TrimSpace(id) == "" {
		return ErrTokenNotFound
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	revokedAt := s.timestamp()
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, revokedAt, id)
	if err != nil {
		return fmt.Errorf("store: revoke token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: revoke token: %w", err)
	}
	if n > 0 {
		return nil
	}
	var exists int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM tokens WHERE id = ?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTokenNotFound
	}
	if err != nil {
		return fmt.Errorf("store: check token: %w", err)
	}
	// Already revoked: idempotent success.
	return nil
}

// AuthenticateToken looks up a plaintext token by its SHA-256 hash using a
// constant-time comparison. On success it updates last_used_at and returns
// the token. It returns ErrTokenNotFound for unknown tokens and
// ErrTokenRevoked (with the revoked token) for revoked ones.
func (s *Store) AuthenticateToken(plaintext string) (*Token, error) {
	sum := hashToken(plaintext)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	row := s.db.QueryRowContext(ctx,
		`SELECT id, name, token_hash, created_at, revoked_at, daily_casts, per_min, last_used_at FROM tokens WHERE token_hash = ?`, sum)
	tok, err := scanTokenPtr(row)
	if errors.Is(err, sql.ErrNoRows) {
		// Perform a comparison against a dummy hash so unknown-token lookups
		// take the same code path as known-token comparisons.
		dummy := hashToken("sw_dummy")
		subtle.ConstantTimeCompare([]byte(dummy), []byte(sum))
		return nil, ErrTokenNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: lookup token: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(tok.TokenHash), []byte(sum)) != 1 {
		return nil, ErrTokenNotFound
	}
	if tok.RevokedAt != nil {
		return tok, ErrTokenRevoked
	}
	now := s.timestamp()
	if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE id = ?`, now, tok.ID); err != nil {
		return nil, fmt.Errorf("store: update last_used_at: %w", err)
	}
	tok.LastUsedAt = &now
	return tok, nil
}

// IncrementWebCast atomically increments the web cast counter for day when
// it is below cap. It returns whether the cast is allowed and the count for
// day after the call (the new count on success, the current count on denial).
// A cap of zero or less denies every cast.
func (s *Store) IncrementWebCast(day string, cap int) (bool, int, error) {
	if strings.TrimSpace(day) == "" {
		return false, 0, fmt.Errorf("%w: day is required", ErrInvalidInput)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, fmt.Errorf("store: begin web cast: %w", err)
	}
	defer tx.Rollback()
	var count int
	err = tx.QueryRowContext(ctx, `SELECT count FROM web_casts WHERE day = ?`, day).Scan(&count)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, 0, fmt.Errorf("store: read web casts: %w", err)
	}
	if count >= cap {
		return false, count, nil
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO web_casts (day, count) VALUES (?, 1) ON CONFLICT(day) DO UPDATE SET count = count + 1`, day,
	); err != nil {
		return false, 0, fmt.Errorf("store: increment web casts: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, 0, fmt.Errorf("store: commit web casts: %w", err)
	}
	return true, count + 1, nil
}

// WebCastCount returns the stored global web cast count for day (UTC
// YYYY-MM-DD). A day without casts returns 0. An invalid day returns
// ErrInvalidInput.
func (s *Store) WebCastCount(day string) (int, error) {
	if _, _, err := dayRange(day); err != nil {
		return 0, err
	}
	day = strings.TrimSpace(day)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT count FROM web_casts WHERE day = ?`, day).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: read web casts: %w", err)
	}
	return count, nil
}

// TokenCounts returns the total, active, and revoked token counts. A token is
// active when revoked_at is NULL.
func (s *Store) TokenCounts() (total, active, revoked int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	row := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*),
		        COALESCE(SUM(CASE WHEN revoked_at IS NULL THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN revoked_at IS NOT NULL THEN 1 ELSE 0 END), 0)
		 FROM tokens`)
	if err := row.Scan(&total, &active, &revoked); err != nil {
		return 0, 0, 0, fmt.Errorf("store: count tokens: %w", err)
	}
	return total, active, revoked, nil
}

// AuditCounts returns the number of successful (2xx) and failed (all other
// statuses) audit rows recorded on day in UTC (YYYY-MM-DD). Audit timestamps
// are stored as UTC RFC3339Nano strings, so the day range compares the leading
// YYYY-MM-DD prefix. An invalid day returns ErrInvalidInput.
func (s *Store) AuditCounts(day string) (ok, failed int, err error) {
	start, end, err := dayRange(day)
	if err != nil {
		return 0, 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	row := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(CASE WHEN status >= 200 AND status < 300 THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(CASE WHEN status < 200 OR status >= 300 THEN 1 ELSE 0 END), 0)
		 FROM audit
		 WHERE ts >= ? AND ts < ?`, start, end)
	if err := row.Scan(&ok, &failed); err != nil {
		return 0, 0, fmt.Errorf("store: count audit: %w", err)
	}
	return ok, failed, nil
}

// dayRange validates a UTC YYYY-MM-DD day and returns the inclusive start and
// exclusive next-day strings used to bound timestamp range queries.
func dayRange(day string) (start, end string, err error) {
	day = strings.TrimSpace(day)
	t, parseErr := time.Parse("2006-01-02", day)
	if parseErr != nil || t.Format("2006-01-02") != day {
		return "", "", fmt.Errorf("%w: day must be YYYY-MM-DD", ErrInvalidInput)
	}
	return day, t.AddDate(0, 0, 1).Format("2006-01-02"), nil
}

// DecrementWebCast refunds one web cast for day when the counter is positive.
// It is used when a counted cast fails before producing a result.
func (s *Store) DecrementWebCast(day string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, `UPDATE web_casts SET count = count - 1 WHERE day = ? AND count > 0`, day); err != nil {
		return fmt.Errorf("store: decrement web casts: %w", err)
	}
	return nil
}

// IncrementTokenCast atomically increments the per-token daily cast counter
// for tokenID on day when it is below cap. It returns whether the cast is
// allowed and the count after the call (new count on success, current count
// on denial). A cap of zero or less denies every cast.
func (s *Store) IncrementTokenCast(tokenID, day string, cap int) (bool, int, error) {
	if strings.TrimSpace(tokenID) == "" {
		return false, 0, fmt.Errorf("%w: token id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(day) == "" {
		return false, 0, fmt.Errorf("%w: day is required", ErrInvalidInput)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, fmt.Errorf("store: begin token cast: %w", err)
	}
	defer tx.Rollback()
	var count int
	err = tx.QueryRowContext(ctx, `SELECT count FROM casts_per_day WHERE token_id = ? AND day = ?`, tokenID, day).Scan(&count)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, 0, fmt.Errorf("store: read token casts: %w", err)
	}
	if count >= cap {
		return false, count, nil
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO casts_per_day (token_id, day, count) VALUES (?, ?, 1) ON CONFLICT(token_id, day) DO UPDATE SET count = count + 1`,
		tokenID, day,
	); err != nil {
		return false, 0, fmt.Errorf("store: increment token casts: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, 0, fmt.Errorf("store: commit token casts: %w", err)
	}
	return true, count + 1, nil
}

// DecrementTokenCast refunds one reserved cast for tokenID on day when the
// counter is positive. It is used when a cast fails before returning a reply.
func (s *Store) DecrementTokenCast(tokenID, day string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.db.ExecContext(ctx,
		`UPDATE casts_per_day SET count = count - 1 WHERE token_id = ? AND day = ? AND count > 0`, tokenID, day,
	); err != nil {
		return fmt.Errorf("store: decrement token casts: %w", err)
	}
	return nil
}

// RecordAudit inserts an audit row. If entry.TS is empty the current UTC time
// is used. It returns the entry with its assigned ID and TS populated.
func (s *Store) RecordAudit(entry AuditEntry) (AuditEntry, error) {
	if entry.TS == "" {
		entry.TS = s.timestamp()
	}
	if strings.TrimSpace(entry.Action) == "" {
		return AuditEntry{}, fmt.Errorf("%w: action is required", ErrInvalidInput)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO audit (ts, token_id, action, detail, status, duration_ms, remote_ip) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		entry.TS, entry.TokenID, entry.Action, entry.Detail, entry.Status, entry.DurationMS, entry.RemoteIP,
	)
	if err != nil {
		return AuditEntry{}, fmt.Errorf("store: insert audit: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return AuditEntry{}, fmt.Errorf("store: audit id: %w", err)
	}
	entry.ID = id
	return entry, nil
}

// ListAudit returns audit rows ordered newest first. limit defaults to 100
// when non-positive and is capped at 500. When tokenID is non-empty only rows
// for that token are returned.
func (s *Store) ListAudit(limit int, tokenID string) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	query := `SELECT id, ts, COALESCE(token_id, ''), COALESCE(action, ''), COALESCE(detail, ''), COALESCE(status, 0), COALESCE(duration_ms, 0), COALESCE(remote_ip, '') FROM audit`
	var args []any
	if tokenID != "" {
		query += ` WHERE token_id = ?`
		args = append(args, tokenID)
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list audit: %w", err)
	}
	defer rows.Close()
	entries := make([]AuditEntry, 0)
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.TS, &e.TokenID, &e.Action, &e.Detail, &e.Status, &e.DurationMS, &e.RemoteIP); err != nil {
			return nil, fmt.Errorf("store: scan audit: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate audit: %w", err)
	}
	return entries, nil
}

// TelemetrySalt returns the stable per-database HMAC key used to derive
// rotating visitor hashes. The value is generated once and stored in the
// settings table; it is never exposed through the API or logs.
func (s *Store) TelemetrySalt() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const key = "telemetry_salt"
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if err == nil && value != "" {
		return value, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: read telemetry salt: %w", err)
	}
	raw, err := randomBytes(32)
	if err != nil {
		return "", fmt.Errorf("store: generate telemetry salt: %w", err)
	}
	value = hex.EncodeToString(raw)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO NOTHING`, key, value,
	); err != nil {
		return "", fmt.Errorf("store: store telemetry salt: %w", err)
	}
	// Re-read so concurrent writers converge on the stored value.
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value); err != nil {
		return "", fmt.Errorf("store: reload telemetry salt: %w", err)
	}
	return value, nil
}

func encodeTelemetryStrings(values []string) string {
	if len(values) == 0 {
		return ""
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return ""
	}
	return string(raw)
}

func decodeTelemetryStrings(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil
	}
	return values
}

// RecordTelemetry inserts one product telemetry row. If entry.TS is empty the
// current UTC time is used. Event must be non-empty and at most 64 characters.
func (s *Store) RecordTelemetry(entry TelemetryEvent) (TelemetryEvent, error) {
	entry.Event = strings.TrimSpace(entry.Event)
	if entry.Event == "" || len(entry.Event) > 64 {
		return TelemetryEvent{}, fmt.Errorf("%w: telemetry event must be 1 to 64 characters", ErrInvalidInput)
	}
	if entry.TS == "" {
		entry.TS = s.timestamp()
	}
	success := 0
	if entry.Success {
		success = 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(ctx, `INSERT INTO telemetry_events
		(ts, event, surface, endpoint, auth_mode, token_id, visitor_hash, user_agent, query, tool_filter,
		 result_count, top_entries, clicked_entry, selected_argv, position, success, status, duration_ms, model, detail)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.TS, entry.Event, entry.Surface, entry.Endpoint, entry.AuthMode, entry.TokenID,
		entry.VisitorHash, entry.UserAgent, entry.Query, entry.ToolFilter, entry.ResultCount,
		encodeTelemetryStrings(entry.TopEntries), entry.ClickedEntry, encodeTelemetryStrings(entry.SelectedArgv),
		entry.Position, success, entry.Status, entry.DurationMS, entry.Model, entry.Detail,
	)
	if err != nil {
		return TelemetryEvent{}, fmt.Errorf("store: insert telemetry: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return TelemetryEvent{}, fmt.Errorf("store: telemetry id: %w", err)
	}
	entry.ID = id
	return entry, nil
}

// ListTelemetry returns telemetry rows ordered newest first. limit defaults to
// 100 when non-positive and is capped at 500. When event is non-empty only
// rows for that event are returned.
func (s *Store) ListTelemetry(limit int, event string) ([]TelemetryEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	event = strings.TrimSpace(event)
	if len(event) > 64 {
		return nil, fmt.Errorf("%w: telemetry event filter is too long", ErrInvalidInput)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	query := `SELECT id, ts, event, surface, endpoint, auth_mode, token_id, visitor_hash, user_agent,
		query, tool_filter, result_count, top_entries, clicked_entry, selected_argv, position,
		success, status, duration_ms, model, detail
		FROM telemetry_events`
	var args []any
	if event != "" {
		query += ` WHERE event = ?`
		args = append(args, event)
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list telemetry: %w", err)
	}
	defer rows.Close()
	events := make([]TelemetryEvent, 0)
	for rows.Next() {
		e, err := scanTelemetry(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan telemetry: %w", err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate telemetry: %w", err)
	}
	return events, nil
}

func scanTelemetry(sc rowScanner) (TelemetryEvent, error) {
	var e TelemetryEvent
	var success int
	var topEntries, selectedArgv string
	if err := sc.Scan(&e.ID, &e.TS, &e.Event, &e.Surface, &e.Endpoint, &e.AuthMode, &e.TokenID,
		&e.VisitorHash, &e.UserAgent, &e.Query, &e.ToolFilter, &e.ResultCount, &topEntries,
		&e.ClickedEntry, &selectedArgv, &e.Position, &success, &e.Status, &e.DurationMS,
		&e.Model, &e.Detail); err != nil {
		return TelemetryEvent{}, err
	}
	e.Success = success != 0
	e.TopEntries = decodeTelemetryStrings(topEntries)
	e.SelectedArgv = decodeTelemetryStrings(selectedArgv)
	return e, nil
}

// PurgeTelemetryBefore deletes telemetry rows with timestamps before the UTC
// YYYY-MM-DD cutoff and returns the number of deleted rows.
func (s *Store) PurgeTelemetryBefore(cutoff string) (int64, error) {
	cutoff = strings.TrimSpace(cutoff)
	if _, _, err := dayRange(cutoff); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := s.db.ExecContext(ctx, `DELETE FROM telemetry_events WHERE ts < ?`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("store: purge telemetry: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: purge telemetry rows: %w", err)
	}
	return n, nil
}

// TelemetrySummary aggregates telemetry rows with ts on or after the UTC
// YYYY-MM-DD since day. limit bounds each top-N list and defaults to 20 when
// non-positive, capped at 100.
func (s *Store) TelemetrySummary(since string, limit int) (TelemetrySummary, error) {
	since = strings.TrimSpace(since)
	if _, _, err := dayRange(since); err != nil {
		return TelemetrySummary{}, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	summary := TelemetrySummary{
		Since:             since,
		TopSearches:       []TelemetryTerm{},
		ZeroResultQueries: []TelemetryTerm{},
		TopCastGoals:      []TelemetryTerm{},
		TopClickedEntries: []TelemetryTerm{},
		Models:            []TelemetryTerm{},
	}
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(CASE WHEN event = 'search' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN event = 'search' AND result_count = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN event = 'search_click' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN event = 'cast' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN event = 'cast' AND success = 1 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN event = 'cast' AND success = 0 THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN event = 'cast_copy' THEN 1 ELSE 0 END), 0)
		FROM telemetry_events WHERE ts >= ?`, since).Scan(
		&summary.Searches, &summary.ZeroResultSearches, &summary.SearchClicks,
		&summary.Casts, &summary.CastSuccesses, &summary.CastFailures, &summary.CastCopies,
	)
	if err != nil {
		return TelemetrySummary{}, fmt.Errorf("store: telemetry summary counts: %w", err)
	}
	queries := []struct {
		dst   *[]TelemetryTerm
		query string
		args  []any
	}{
		{&summary.TopSearches, `SELECT query, COUNT(*) AS n FROM telemetry_events
			WHERE ts >= ? AND event = 'search' AND query <> '' GROUP BY query ORDER BY n DESC, query ASC LIMIT ?`, []any{since, limit}},
		{&summary.ZeroResultQueries, `SELECT query, COUNT(*) AS n FROM telemetry_events
			WHERE ts >= ? AND event = 'search' AND result_count = 0 AND query <> '' GROUP BY query ORDER BY n DESC, query ASC LIMIT ?`, []any{since, limit}},
		{&summary.TopCastGoals, `SELECT query, COUNT(*) AS n FROM telemetry_events
			WHERE ts >= ? AND event = 'cast' AND query <> '' GROUP BY query ORDER BY n DESC, query ASC LIMIT ?`, []any{since, limit}},
		{&summary.TopClickedEntries, `SELECT clicked_entry, COUNT(*) AS n FROM telemetry_events
			WHERE ts >= ? AND event IN ('search_click', 'cast_copy') AND clicked_entry <> '' GROUP BY clicked_entry ORDER BY n DESC, clicked_entry ASC LIMIT ?`, []any{since, limit}},
		{&summary.Models, `SELECT model, COUNT(*) AS n FROM telemetry_events
			WHERE ts >= ? AND event = 'cast' AND model <> '' GROUP BY model ORDER BY n DESC, model ASC LIMIT ?`, []any{since, limit}},
	}
	for _, q := range queries {
		items, err := s.topTelemetryTerms(ctx, q.query, q.args...)
		if err != nil {
			return TelemetrySummary{}, err
		}
		*q.dst = items
	}
	return summary, nil
}

func (s *Store) topTelemetryTerms(ctx context.Context, query string, args ...any) ([]TelemetryTerm, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: telemetry summary query: %w", err)
	}
	defer rows.Close()
	terms := make([]TelemetryTerm, 0)
	for rows.Next() {
		var t TelemetryTerm
		if err := rows.Scan(&t.Term, &t.Count); err != nil {
			return nil, fmt.Errorf("store: scan telemetry term: %w", err)
		}
		terms = append(terms, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate telemetry terms: %w", err)
	}
	return terms, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanToken(sc rowScanner) (Token, error) {
	var tok Token
	var revokedAt, lastUsedAt sql.NullString
	if err := sc.Scan(&tok.ID, &tok.Name, &tok.TokenHash, &tok.CreatedAt, &revokedAt, &tok.DailyCasts, &tok.PerMin, &lastUsedAt); err != nil {
		return Token{}, err
	}
	if revokedAt.Valid {
		v := revokedAt.String
		tok.RevokedAt = &v
	}
	if lastUsedAt.Valid {
		v := lastUsedAt.String
		tok.LastUsedAt = &v
	}
	return tok, nil
}

func scanTokenPtr(sc rowScanner) (*Token, error) {
	tok, err := scanToken(sc)
	if err != nil {
		return nil, err
	}
	return &tok, nil
}
