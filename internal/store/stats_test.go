package store

import (
	"errors"
	"testing"
	"time"
)

func TestWebCastCount(t *testing.T) {
	s, _ := openTestStore(t)
	count, err := s.WebCastCount("2026-12-24")
	if err != nil || count != 0 {
		t.Fatalf("initial count = %d err=%v", count, err)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := s.IncrementWebCast("2026-12-24", 10); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := s.IncrementWebCast("2026-12-25", 10); err != nil {
		t.Fatal(err)
	}
	count, err = s.WebCastCount("2026-12-24")
	if err != nil || count != 2 {
		t.Fatalf("day count = %d err=%v", count, err)
	}
	count, err = s.WebCastCount("2026-12-25")
	if err != nil || count != 1 {
		t.Fatalf("next day count = %d err=%v", count, err)
	}
	count, err = s.WebCastCount("2026-12-26")
	if err != nil || count != 0 {
		t.Fatalf("missing day count = %d err=%v", count, err)
	}
	for _, day := range []string{"", "2026-2-3", "2026-13-01", "2026-12-24T00:00:00Z"} {
		if _, err := s.WebCastCount(day); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("day %q: expected ErrInvalidInput, got %v", day, err)
		}
	}
}

func TestTokenCounts(t *testing.T) {
	s, _ := openTestStore(t)
	total, active, revoked, err := s.TokenCounts()
	if err != nil || total != 0 || active != 0 || revoked != 0 {
		t.Fatalf("initial counts = %d %d %d err=%v", total, active, revoked, err)
	}
	first, err := s.CreateToken("first", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateToken("second", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(first.ID); err != nil {
		t.Fatal(err)
	}
	total, active, revoked, err = s.TokenCounts()
	if err != nil || total != 2 || active != 1 || revoked != 1 {
		t.Fatalf("counts after revoke = %d %d %d err=%v", total, active, revoked, err)
	}
	if _, err := s.CreateToken("third", 1, 1); err != nil {
		t.Fatal(err)
	}
	total, active, revoked, err = s.TokenCounts()
	if err != nil || total != 3 || active != 2 || revoked != 1 {
		t.Fatalf("counts after create = %d %d %d err=%v", total, active, revoked, err)
	}
}

func TestAuditCounts(t *testing.T) {
	s, _ := openTestStore(t)
	fixed := time.Date(2026, 12, 24, 10, 30, 0, 123456789, time.UTC)
	s.now = func() time.Time { return fixed }
	for _, status := range []int{200, 202, 400, 403, 500} {
		if _, err := s.RecordAudit(AuditEntry{Action: "cast", Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RecordAudit(AuditEntry{TS: "2026-12-25T00:00:00Z", Action: "cast", Status: 200}); err != nil {
		t.Fatal(err)
	}
	ok, failed, err := s.AuditCounts("2026-12-24")
	if err != nil || ok != 2 || failed != 3 {
		t.Fatalf("day counts ok=%d failed=%d err=%v", ok, failed, err)
	}
	ok, failed, err = s.AuditCounts("2026-12-25")
	if err != nil || ok != 1 || failed != 0 {
		t.Fatalf("next day counts ok=%d failed=%d err=%v", ok, failed, err)
	}
	ok, failed, err = s.AuditCounts("2026-12-26")
	if err != nil || ok != 0 || failed != 0 {
		t.Fatalf("empty day counts ok=%d failed=%d err=%v", ok, failed, err)
	}
	for _, day := range []string{"", "2026-2-3", "2026-12-24T00:00:00Z"} {
		if _, _, err := s.AuditCounts(day); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("day %q: expected ErrInvalidInput, got %v", day, err)
		}
	}
}
