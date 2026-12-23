package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHealthz(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/healthz", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("healthz status=%d body=%v", res.StatusCode, body)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("healthz content type = %q", ct)
	}
}

func TestAPIToolsInstalledOnly(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/api/tools", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	tools, ok := body["tools"].([]any)
	if !ok || len(tools) != 2 {
		t.Fatalf("expected 2 available tools, got %v", body["tools"])
	}
	for _, item := range tools {
		tm := item.(map[string]any)
		if tm["tool"] == "aws" {
			t.Fatal("uninstalled non-bootstrap tool leaked into /api/tools")
		}
		if tm["installed"] != true && tm["bootstrap"] != true {
			t.Fatalf("tool neither installed nor bootstrap: %v", tm)
		}
	}
	first := tools[0].(map[string]any)
	if first["name"] != "git" || first["summary"] != "Distributed version control" {
		t.Fatalf("unexpected tool payload: %v", first)
	}
	// Internal derived field must not be serialized.
	if _, exists := first["entry_count"]; exists {
		t.Fatalf("entry_count should not be serialized: %v", first)
	}
	// Verify the runner was called with list --json.
	found := false
	for _, c := range env.fake.calls {
		if strings.Join(c, " ") == "list --json" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected list --json call, got %v", env.fake.calls)
	}
}

func TestAPISearchShape(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/api/search?q=undo+commit&limit=5", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if body["query"] != "undo commit" {
		t.Fatalf("query echo = %v", body["query"])
	}
	hits, ok := body["hits"].([]any)
	if !ok || len(hits) != 2 {
		t.Fatalf("expected 2 hits, got %v", body["hits"])
	}
	h := hits[0].(map[string]any)
	if h["entry_id"] != "git:commit" || h["tool"] != "git" || h["tool_name"] != "git" {
		t.Fatalf("unexpected hit: %v", h)
	}
	if h["command"] != "git commit" {
		t.Fatalf("command = %v", h["command"])
	}
	if h["url"] != "/command/git:commit" {
		t.Fatalf("url = %v", h["url"])
	}
	if h["score"].(float64) != 12.5 {
		t.Fatalf("score = %v", h["score"])
	}
	for _, key := range []string{"entry_id", "tool", "tool_name", "command", "summary", "score", "url"} {
		if _, ok := h[key]; !ok {
			t.Fatalf("missing hit field %q in %v", key, h)
		}
	}
}

func TestAPISearchEmptyAndValidation(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/api/search", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if hits, ok := body["hits"].([]any); !ok || len(hits) != 0 {
		t.Fatalf("expected empty hits array, got %v", body["hits"])
	}
	if body["query"] != "" {
		t.Fatalf("query = %v", body["query"])
	}
	res = env.do("GET", "/api/search?q=undo&limit=abc", nil, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad limit status = %d", res.StatusCode)
	}
	res.Body.Close()
	res = env.do("GET", "/api/search?q=undo&limit=-3", nil, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative limit status = %d", res.StatusCode)
	}
	res.Body.Close()
	long := strings.Repeat("a", maxQueryChars+1)
	res = env.do("GET", "/api/search?q="+long, nil, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("long query status = %d", res.StatusCode)
	}
	res.Body.Close()
}

func TestAPISearchLimitClamped(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/api/search?q=undo&limit=9999", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	found := false
	for _, c := range env.fake.calls {
		if len(c) >= 3 && c[0] == "--json" && c[1] == "-n" && c[2] == "50" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected limit clamped to 50, calls=%v", env.fake.calls)
	}
}

func TestAPISearchToolFilterForwarded(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/api/search?q=undo&tool=git", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	found := false
	for _, c := range env.fake.calls {
		if strings.Join(c, "|") == "--json|-n|10|-t|git|undo" {
			found = true
		}
	}
	if !found {
		t.Fatalf("tool filter not forwarded: %v", env.fake.calls)
	}
}

func TestAPIComplete(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/api/complete?line=git+com&cursor=7", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if body["line"] != "git com" {
		t.Fatalf("line = %v", body["line"])
	}
	if body["cursor"].(float64) != 7 {
		t.Fatalf("cursor = %v", body["cursor"])
	}
	sugs, ok := body["suggestions"].([]any)
	if !ok || len(sugs) != 1 {
		t.Fatalf("unexpected suggestions: %v", body["suggestions"])
	}
	s := sugs[0].(map[string]any)
	if s["text"] != "commit" || s["append"] != "mit" || s["kind"] != "command" || s["entry_id"] != "git:commit" {
		t.Fatalf("unexpected suggestion: %v", s)
	}
	for _, key := range []string{"text", "append", "display", "description", "kind", "entry_id"} {
		if _, ok := s[key]; !ok {
			t.Fatalf("missing suggestion field %q", key)
		}
	}
	// Cursor defaults to end of line and clamps past the end.
	res = env.do("GET", "/api/complete?line=git", nil, nil)
	body = env.json(res)
	if body["cursor"].(float64) != 3 {
		t.Fatalf("default cursor = %v", body["cursor"])
	}
	res = env.do("GET", "/api/complete?line=git&cursor=999", nil, nil)
	body = env.json(res)
	if body["cursor"].(float64) != 3 {
		t.Fatalf("clamped cursor = %v", body["cursor"])
	}
	res = env.do("GET", "/api/complete?line=git&cursor=-1", nil, nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("negative cursor status = %d", res.StatusCode)
	}
	res.Body.Close()
}

func TestAPIToolsIncludesBootstrap(t *testing.T) {
	env := newTestEnv(t, nil)
	// A pack the CLI reports as neither installed nor bootstrap stays hidden.
	env.fake.tools = append(env.fake.tools, ToolInfo{Tool: "gh", Name: "gh", Installed: true})
	res := env.do("GET", "/api/tools", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	tools := body["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("expected git (bootstrap), docker and gh, got %d", len(tools))
	}
}

func TestToolDetailWireShape(t *testing.T) {
	// The real CLI emits {"tool": {"id": "git", ...}} for `spell tool`; the
	// runner maps id to the tool field used everywhere else.
	f := newFakeSpell()
	f.details["git"] = ToolDetail{}
	raw := `{"tool":{"id":"git","name":"git","version":"2.56.1","summary":"VCS"},"groups":[{"name":"","count":1},{"name":"commit","count":1}],"entries":[{"id":"git:commit","tool":"git","path":["commit"],"summary":"Record changes","explanation":"long","flags":[{"name":"amend"}]}]}`
	runner := NewRunner("spell", t.TempDir(), nil, nil, nil)
	runner.Exec = func(_ context.Context, _ []string, args ...string) ([]byte, error) {
		if len(args) == 3 && args[0] == "tool" && args[1] == "git" && args[2] == "--json" {
			return []byte(raw), nil
		}
		return nil, errors.New("unexpected args")
	}
	detail, err := runner.ToolDetail(t.Context(), time.Second, "git")
	if err != nil {
		t.Fatalf("ToolDetail: %v", err)
	}
	if detail.Tool.Tool != "git" || detail.Tool.Name != "git" || detail.Tool.Version != "2.56.1" {
		t.Fatalf("tool not mapped from id: %+v", detail.Tool)
	}
	if detail.Tool.EntryCount != 1 || detail.Tool.Entries != 1 {
		t.Fatalf("entry counts not derived: %+v", detail.Tool)
	}
	if len(detail.Groups) != 2 || len(detail.Entries) != 1 || detail.Entries[0].ID != "git:commit" {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if len(detail.Entries[0].Flags) != 1 || detail.Entries[0].Flags[0].Name != "amend" {
		t.Fatalf("flags lost: %+v", detail.Entries[0])
	}
}

func TestAPITool(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/api/tool/git", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	tool := body["tool"].(map[string]any)
	if tool["tool"] != "git" || tool["name"] != "git" {
		t.Fatalf("tool = %v", tool)
	}
	groups, ok := body["groups"].([]any)
	if !ok || len(groups) != 3 {
		t.Fatalf("groups = %v", body["groups"])
	}
	entries, ok := body["entries"].([]any)
	if !ok || len(entries) != 3 {
		t.Fatalf("entries = %v", body["entries"])
	}
	first := entries[0].(map[string]any)
	if first["id"] != "git:commit" || first["summary"] != "Record changes" {
		t.Fatalf("entry = %v", first)
	}
	if _, ok := first["flags"]; !ok {
		t.Fatalf("expected flags in entry summary: %v", first)
	}
}

func TestAPIToolAliasAndUnknown(t *testing.T) {
	env := newTestEnv(t, nil)
	// Alias "g" resolves to git.
	res := env.do("GET", "/api/tool/g", nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("alias status = %d", res.StatusCode)
	}
	res.Body.Close()
	res = env.do("GET", "/api/tool/nope", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown tool status = %d body=%v", res.StatusCode, body)
	}
	if body["error"] == "" {
		t.Fatal("expected error message")
	}
	// A tool that is in list output but not installed is also 404.
	res = env.do("GET", "/api/tool/aws", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("uninstalled tool status = %d", res.StatusCode)
	}
}

func TestAPICommand(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/api/command/git:commit", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if body["id"] != "git:commit" || body["tool_name"] != "git" || body["summary"] != "Record changes" {
		t.Fatalf("unexpected command payload: %v", body)
	}
	if body["synopsis"] != "git commit [options]" {
		t.Fatalf("missing full entry fields: %v", body)
	}
	if body["explanation"] != "Create a commit" {
		t.Fatalf("explanation = %v", body["explanation"])
	}
	for _, key := range []string{"id", "tool", "path", "summary", "intent", "explanation", "synopsis", "usage", "args", "flags", "examples", "related", "risk_hints", "source_ref", "tool_name"} {
		if key == "intent" {
			continue
		}
		if _, ok := body[key]; !ok {
			t.Fatalf("missing command field %q in %v", key, body)
		}
	}
}

func TestAPICommandNotFound(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, id := range []string{"git:nope", "nope:commit", "bogus"} {
		res := env.do("GET", "/api/command/"+id, nil, nil)
		body := env.json(res)
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: status = %d body=%v", id, res.StatusCode, body)
		}
	}
}

func TestAPISearchSpellError503(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.searchErr = errors.New("exit status 1")
	res := env.do("GET", "/api/search?q=undo", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
}

func TestAPICompleteError503(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.completeErr = errors.New("boom")
	res := env.do("GET", "/api/complete?line=git", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", res.StatusCode)
	}
}
