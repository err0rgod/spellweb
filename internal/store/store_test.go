package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Init(dir)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

func TestInitCreatesDatabase(t *testing.T) {
	s, dir := openTestStore(t)
	if s == nil {
		t.Fatal("nil store")
	}
	if _, err := os.Stat(filepath.Join(dir, "spellweb.db")); err != nil {
		t.Fatalf("database file missing: %v", err)
	}
}

func TestInitRejectsEmptyDir(t *testing.T) {
	if _, err := Init("   "); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
}

func TestCreateListAuthenticateRevoke(t *testing.T) {
	s, _ := openTestStore(t)
	tok, err := s.CreateToken("cli-laptop", 50, 6)
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	if !strings.HasPrefix(tok.Token, TokenPrefix) {
		t.Fatalf("token %q missing prefix", tok.Token)
	}
	if len(tok.Token) < 40 {
		t.Fatalf("token too short: %d", len(tok.Token))
	}
	if tok.ID == "" {
		t.Fatal("empty id")
	}
	if tok.TokenHash != hashToken(tok.Token) {
		t.Fatal("stored hash does not match token")
	}

	list, err := s.ListTokens()
	if err != nil {
		t.Fatalf("ListTokens: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 token, got %d", len(list))
	}
	if list[0].Token != "" {
		t.Fatalf("ListTokens leaked plaintext")
	}
	if _, err := s.CreateToken("second", 1, 1); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListTokens()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range all {
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "token_hash") || strings.Contains(string(raw), "sw_") {
			t.Fatalf("token JSON leaked secret material: %s", raw)
		}
	}
	if _, err := s.db.Exec(`DELETE FROM tokens WHERE name = 'second'`); err != nil {
		t.Fatal(err)
	}
	if list[0].Name != "cli-laptop" || list[0].DailyCasts != 50 || list[0].PerMin != 6 {
		t.Fatalf("unexpected listed token: %+v", list[0])
	}

	auth, err := s.AuthenticateToken(tok.Token)
	if err != nil {
		t.Fatalf("AuthenticateToken: %v", err)
	}
	if auth.ID != tok.ID {
		t.Fatalf("auth id mismatch: %s != %s", auth.ID, tok.ID)
	}
	if auth.LastUsedAt == nil {
		t.Fatal("last_used_at not set")
	}
	if auth.Token != "" {
		t.Fatal("AuthenticateToken leaked plaintext")
	}

	if err := s.RevokeToken(tok.ID); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	revoked, err := s.AuthenticateToken(tok.Token)
	if !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("expected ErrTokenRevoked, got %v", err)
	}
	if revoked == nil || revoked.RevokedAt == nil {
		t.Fatal("expected revoked token with revoked_at")
	}
	// Revoking again is idempotent.
	if err := s.RevokeToken(tok.ID); err != nil {
		t.Fatalf("second RevokeToken: %v", err)
	}
	if err := s.RevokeToken("tok_missing"); !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("expected ErrTokenNotFound, got %v", err)
	}
}

func TestAuthenticateUnknownToken(t *testing.T) {
	s, _ := openTestStore(t)
	if _, err := s.AuthenticateToken("sw_not-a-real-token"); !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("expected ErrTokenNotFound, got %v", err)
	}
}

func TestCreateTokenValidation(t *testing.T) {
	s, _ := openTestStore(t)
	cases := []struct {
		name      string
		daily     int
		perMin    int
		wantError bool
	}{
		{"", 1, 1, true},
		{"   ", 1, 1, true},
		{strings.Repeat("a", MaxTokenNameLen+1), 1, 1, true},
		{"ok", -1, 1, true},
		{"ok", 1, -1, true},
		{"zero quotas", 0, 0, false},
		{strings.Repeat("a", MaxTokenNameLen), 1, 1, false},
	}
	for _, tc := range cases {
		_, err := s.CreateToken(tc.name, tc.daily, tc.perMin)
		if tc.wantError && !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("name=%q daily=%d perMin=%d: expected ErrInvalidInput, got %v", tc.name, tc.daily, tc.perMin, err)
		}
		if !tc.wantError && err != nil {
			t.Fatalf("name=%q: unexpected error %v", tc.name, err)
		}
	}
}

func TestListTokensOrder(t *testing.T) {
	s, _ := openTestStore(t)
	a, err := s.CreateToken("first", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateToken("second", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.ListTokens()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != b.ID || list[1].ID != a.ID {
		t.Fatalf("expected newest first [%s %s], got %+v", b.ID, a.ID, list)
	}
}

func TestIncrementWebCastCap(t *testing.T) {
	s, _ := openTestStore(t)
	for i := 1; i <= 3; i++ {
		allowed, count, err := s.IncrementWebCast("2026-12-23", 3)
		if err != nil {
			t.Fatalf("IncrementWebCast: %v", err)
		}
		if !allowed || count != i {
			t.Fatalf("call %d: allowed=%v count=%d", i, allowed, count)
		}
	}
	allowed, count, err := s.IncrementWebCast("2026-12-23", 3)
	if err != nil {
		t.Fatalf("IncrementWebCast at cap: %v", err)
	}
	if allowed || count != 3 {
		t.Fatalf("expected denial at cap, got allowed=%v count=%d", allowed, count)
	}
	// Another day has its own counter.
	allowed, count, err = s.IncrementWebCast("2026-12-24", 3)
	if err != nil || !allowed || count != 1 {
		t.Fatalf("next day: allowed=%v count=%d err=%v", allowed, count, err)
	}
	if err := s.DecrementWebCast("2026-12-23"); err != nil {
		t.Fatalf("DecrementWebCast: %v", err)
	}
	allowed, count, err = s.IncrementWebCast("2026-12-23", 3)
	if err != nil || !allowed || count != 3 {
		t.Fatalf("after refund: allowed=%v count=%d err=%v", allowed, count, err)
	}
	if _, _, err := s.IncrementWebCast("", 1); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty day, got %v", err)
	}
}

func TestIncrementWebCastZeroCap(t *testing.T) {
	s, _ := openTestStore(t)
	allowed, count, err := s.IncrementWebCast("2026-12-23", 0)
	if err != nil {
		t.Fatal(err)
	}
	if allowed || count != 0 {
		t.Fatalf("expected denial with zero cap, got allowed=%v count=%d", allowed, count)
	}
}

func TestIncrementTokenCastCap(t *testing.T) {
	s, _ := openTestStore(t)
	tok, err := s.CreateToken("t", 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		allowed, count, err := s.IncrementTokenCast(tok.ID, "2026-12-23", tok.DailyCasts)
		if err != nil || !allowed || count != i {
			t.Fatalf("call %d: allowed=%v count=%d err=%v", i, allowed, count, err)
		}
	}
	allowed, count, err := s.IncrementTokenCast(tok.ID, "2026-12-23", tok.DailyCasts)
	if err != nil {
		t.Fatal(err)
	}
	if allowed || count != 2 {
		t.Fatalf("expected quota denial, got allowed=%v count=%d", allowed, count)
	}
	// Different day resets.
	allowed, count, err = s.IncrementTokenCast(tok.ID, "2026-12-24", tok.DailyCasts)
	if err != nil || !allowed || count != 1 {
		t.Fatalf("next day: allowed=%v count=%d err=%v", allowed, count, err)
	}
	// Refund one on the first day, then a new cast is allowed.
	if err := s.DecrementTokenCast(tok.ID, "2026-12-23"); err != nil {
		t.Fatal(err)
	}
	allowed, count, err = s.IncrementTokenCast(tok.ID, "2026-12-23", tok.DailyCasts)
	if err != nil || !allowed || count != 2 {
		t.Fatalf("after refund: allowed=%v count=%d err=%v", allowed, count, err)
	}
}

func TestAuditOrderAndFilter(t *testing.T) {
	s, _ := openTestStore(t)
	for i := 1; i <= 5; i++ {
		entry, err := s.RecordAudit(AuditEntry{TokenID: "tok_a", Action: "cast", Status: 200, DurationMS: int64(i), RemoteIP: "127.0.0.1"})
		if err != nil {
			t.Fatalf("RecordAudit: %v", err)
		}
		if entry.ID == 0 || entry.TS == "" {
			t.Fatalf("entry not populated: %+v", entry)
		}
	}
	if _, err := s.RecordAudit(AuditEntry{TokenID: "tok_b", Action: "cast", Status: 429}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordAudit(AuditEntry{TokenID: "tok_b", Action: ""}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty action, got %v", err)
	}
	all, err := s.ListAudit(100, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 6 {
		t.Fatalf("expected 6 rows, got %d", len(all))
	}
	for i := 0; i < len(all)-1; i++ {
		if all[i].ID <= all[i+1].ID {
			t.Fatalf("audit rows not newest first: %d then %d", all[i].ID, all[i+1].ID)
		}
	}
	limited, err := s.ListAudit(2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 2 || limited[0].ID != all[0].ID {
		t.Fatalf("limit not applied: %+v", limited)
	}
	onlyB, err := s.ListAudit(100, "tok_b")
	if err != nil {
		t.Fatal(err)
	}
	if len(onlyB) != 1 || onlyB[0].TokenID != "tok_b" {
		t.Fatalf("filter failed: %+v", onlyB)
	}
	defaulted, err := s.ListAudit(0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(defaulted) != 6 {
		t.Fatalf("default limit should include all 6 rows, got %d", len(defaulted))
	}
}

func TestConcurrentAuthAndCast(t *testing.T) {
	s, _ := openTestStore(t)
	tok, err := s.CreateToken("concurrent", 100, 10)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers*4)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 4; j++ {
				if _, err := s.AuthenticateToken(tok.Token); err != nil {
					errs <- err
					return
				}
				if _, _, err := s.IncrementTokenCast(tok.ID, "2026-12-23", tok.DailyCasts); err != nil {
					errs <- err
					return
				}
				if _, err := s.RecordAudit(AuditEntry{TokenID: tok.ID, Action: "cast", Status: 200}); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent error: %v", err)
	}
	rows, err := s.ListAudit(500, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != workers*4 {
		t.Fatalf("expected %d audit rows, got %d", workers*4, len(rows))
	}
	allowed, count, err := s.IncrementTokenCast(tok.ID, "2026-12-23", workers*4)
	if err != nil {
		t.Fatal(err)
	}
	if allowed {
		t.Fatalf("expected cap reached, got allowed with count %d", count)
	}
	if count != workers*4 {
		t.Fatalf("expected count %d, got %d", workers*4, count)
	}
}
