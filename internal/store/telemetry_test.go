package store

import (
	"errors"
	"testing"
)

func TestTelemetrySaltStable(t *testing.T) {
	s, _ := openTestStore(t)
	first, err := s.TelemetrySalt()
	if err != nil {
		t.Fatalf("TelemetrySalt: %v", err)
	}
	if len(first) != 64 {
		t.Fatalf("salt length = %d, want 64", len(first))
	}
	second, err := s.TelemetrySalt()
	if err != nil {
		t.Fatalf("second TelemetrySalt: %v", err)
	}
	if first != second {
		t.Fatal("telemetry salt changed between calls")
	}
}

func TestRecordListAndPurgeTelemetry(t *testing.T) {
	s, _ := openTestStore(t)
	first, err := s.RecordTelemetry(TelemetryEvent{
		TS: "2026-12-01T10:00:00Z", Event: "search", Surface: "web", Endpoint: "/",
		Query: "old query", ResultCount: 1, TopEntries: []string{"git:commit"},
		Success: true, Status: 200, DurationMS: 12,
	})
	if err != nil {
		t.Fatalf("RecordTelemetry first: %v", err)
	}
	if first.ID == 0 {
		t.Fatal("telemetry ID was not assigned")
	}
	second, err := s.RecordTelemetry(TelemetryEvent{
		Event: "cast", Surface: "web", Endpoint: "/api/cast", AuthMode: "anonymous",
		Query: "undo last commit", ResultCount: 1, TopEntries: []string{"git:commit"},
		SelectedArgv: []string{"git", "commit", "--amend"}, Success: true, Status: 200,
		Model: "test-model", DurationMS: 25,
	})
	if err != nil {
		t.Fatalf("RecordTelemetry second: %v", err)
	}
	if second.TS == "" {
		t.Fatal("default telemetry TS is empty")
	}

	all, err := s.ListTelemetry(10, "")
	if err != nil {
		t.Fatalf("ListTelemetry: %v", err)
	}
	if len(all) != 2 || all[0].ID != second.ID || all[1].ID != first.ID {
		t.Fatalf("unexpected telemetry order: %+v", all)
	}
	if len(all[0].TopEntries) != 1 || all[0].TopEntries[0] != "git:commit" {
		t.Fatalf("top entries not round-tripped: %+v", all[0].TopEntries)
	}
	if len(all[0].SelectedArgv) != 3 || all[0].SelectedArgv[1] != "commit" {
		t.Fatalf("selected argv not round-tripped: %+v", all[0].SelectedArgv)
	}

	searches, err := s.ListTelemetry(10, "search")
	if err != nil {
		t.Fatalf("ListTelemetry filter: %v", err)
	}
	if len(searches) != 1 || searches[0].Event != "search" {
		t.Fatalf("unexpected filtered telemetry: %+v", searches)
	}

	if _, err := s.RecordTelemetry(TelemetryEvent{Event: "   "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty event: expected ErrInvalidInput, got %v", err)
	}
	if _, err := s.ListTelemetry(1, string(make([]byte, 65))); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long event filter: expected ErrInvalidInput, got %v", err)
	}
	if _, err := s.PurgeTelemetryBefore("not-a-day"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad purge cutoff: expected ErrInvalidInput, got %v", err)
	}

	purged, err := s.PurgeTelemetryBefore("2026-12-10")
	if err != nil {
		t.Fatalf("PurgeTelemetryBefore: %v", err)
	}
	if purged != 1 {
		t.Fatalf("purged = %d, want 1", purged)
	}
	remaining, err := s.ListTelemetry(10, "")
	if err != nil {
		t.Fatalf("ListTelemetry after purge: %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != second.ID {
		t.Fatalf("unexpected telemetry after purge: %+v", remaining)
	}
}

func TestTelemetrySummary(t *testing.T) {
	s, _ := openTestStore(t)
	events := []TelemetryEvent{
		{TS: "2026-12-24T10:00:00Z", Event: "search", Query: "undo last commit", ResultCount: 2, Success: true, Status: 200},
		{TS: "2026-12-24T10:01:00Z", Event: "search", Query: "undo last commit", ResultCount: 1, Success: true, Status: 200},
		{TS: "2026-12-24T10:02:00Z", Event: "search", Query: "unknown thing", ResultCount: 0, Success: true, Status: 200},
		{TS: "2026-12-24T10:03:00Z", Event: "search_click", Query: "undo last commit", ClickedEntry: "git:commit", Success: true, Status: 204},
		{TS: "2026-12-24T10:04:00Z", Event: "cast", Query: "undo last commit", Success: true, Status: 200, Model: "model-a"},
		{TS: "2026-12-24T10:05:00Z", Event: "cast", Query: "undo last commit", Success: true, Status: 200, Model: "model-b"},
		{TS: "2026-12-24T10:06:00Z", Event: "cast", Query: "bad goal", Success: false, Status: 400},
		{TS: "2026-12-24T10:07:00Z", Event: "cast_copy", Query: "undo last commit", ClickedEntry: "git:commit", Success: true, Status: 204},
		{TS: "2026-12-20T10:00:00Z", Event: "search", Query: "old search", ResultCount: 1, Success: true, Status: 200},
	}
	for _, event := range events {
		if _, err := s.RecordTelemetry(event); err != nil {
			t.Fatalf("RecordTelemetry %s: %v", event.Event, err)
		}
	}
	summary, err := s.TelemetrySummary("2026-12-24", 10)
	if err != nil {
		t.Fatalf("TelemetrySummary: %v", err)
	}
	if summary.Searches != 3 || summary.ZeroResultSearches != 1 || summary.SearchClicks != 1 {
		t.Fatalf("search summary wrong: %+v", summary)
	}
	if summary.Casts != 3 || summary.CastSuccesses != 2 || summary.CastFailures != 1 || summary.CastCopies != 1 {
		t.Fatalf("cast summary wrong: %+v", summary)
	}
	if len(summary.TopSearches) == 0 || summary.TopSearches[0].Term != "undo last commit" || summary.TopSearches[0].Count != 2 {
		t.Fatalf("top searches wrong: %+v", summary.TopSearches)
	}
	if len(summary.ZeroResultQueries) != 1 || summary.ZeroResultQueries[0].Term != "unknown thing" {
		t.Fatalf("zero result queries wrong: %+v", summary.ZeroResultQueries)
	}
	if len(summary.TopCastGoals) == 0 || summary.TopCastGoals[0].Term != "undo last commit" || summary.TopCastGoals[0].Count != 2 {
		t.Fatalf("top cast goals wrong: %+v", summary.TopCastGoals)
	}
	if len(summary.TopClickedEntries) != 1 || summary.TopClickedEntries[0].Term != "git:commit" || summary.TopClickedEntries[0].Count != 2 {
		t.Fatalf("top clicked entries wrong: %+v", summary.TopClickedEntries)
	}
	if len(summary.Models) != 2 {
		t.Fatalf("models summary wrong: %+v", summary.Models)
	}
	if _, err := s.TelemetrySummary("bad", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad summary day: expected ErrInvalidInput, got %v", err)
	}
}
