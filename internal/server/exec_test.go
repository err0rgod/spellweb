package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("SPELLWEB_TEST_FAKE_SPELL") == "1" {
		os.Exit(fakeSpellProcess(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeSpellProcess emulates the spell CLI when the test binary is invoked as
// a subprocess with SPELLWEB_TEST_FAKE_SPELL=1. This exercises the real
// defaultExec path (argv execution, environment, timeout, output bounds)
// without depending on an installed spell binary.
func fakeSpellProcess(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "no args")
		return 2
	}
	switch args[0] {
	case "add":
		fmt.Println("  git          bootstrap")
		fmt.Println("  gh           installed")
		return 0
	case "list":
		if os.Getenv("SPELL_PACKS_DIR") == "" {
			fmt.Fprintln(os.Stderr, "SPELL_PACKS_DIR is not set")
			return 3
		}
		fmt.Println(`[{"tool":"git","name":"git","version":"2.47.0","entries":2,"bootstrap":true,"installed":false},{"tool":"gh","name":"gh","version":"2.60.0","entries":1,"installed":true}]`)
		return 0
	case "tool":
		if len(args) >= 2 && args[1] == "hang" {
			time.Sleep(5 * time.Second)
			return 0
		}
		summary := "Record changes"
		if mark := os.Getenv("SPELLWEB_TEST_FAKE_TOOL_MARK"); mark != "" {
			summary += " " + mark
		}
		fmt.Printf(`{"tool":{"id":"git","name":"git","version":"2.47.0","entry_count":1},"groups":[{"name":"commit","count":1}],"entries":[{"id":"git:commit","tool":"git","path":["commit"],"summary":%q}]}`, summary)
		return 0
	case "complete":
		fmt.Println(`[{"text":"commit","append":"mit","display":"git commit","description":"Record changes","kind":"command","entry_id":"git:commit"}]`)
		return 0
	case "cast":
		if os.Getenv("TOKENHARBOR_API_KEY") != "provider-child-key" {
			fmt.Fprintln(os.Stderr, "provider key missing in cast env")
			return 4
		}
		if os.Getenv("SPELL_LLM_MODEL") != "child-model" || os.Getenv("SPELL_LLM_BASE_URL") != "https://child.test/v1" {
			fmt.Fprintln(os.Stderr, "llm env missing in cast env")
			return 5
		}
		if os.Getenv("SPELL_CAST_MODE") != "direct" {
			fmt.Fprintln(os.Stderr, "cast mode not forced to direct")
			return 6
		}
		fmt.Println(`{"goal":"undo","proposals":[],"note":"","retrieved":0,"model":"child-model"}`)
		return 0
	case "fail":
		fmt.Fprintln(os.Stderr, "boom on stderr")
		return 7
	case "big":
		fmt.Println(strings.Repeat("x", 64))
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unexpected args: %v\n", args)
		return 9
	}
}

// childRunner builds a real-subprocess Runner whose BaseEnv is minimal so
// parent provider variables cannot leak into the child.
func childRunner(t *testing.T, extraBase ...string) *Runner {
	t.Helper()
	base := []string{"SPELLWEB_TEST_FAKE_SPELL=1"}
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		switch key {
		case "PATH", "Path", "SYSTEMROOT", "TEMP", "TMP", "HOME", "USERPROFILE":
			base = append(base, kv)
		}
	}
	base = append(base, extraBase...)
	castEnv := []string{
		"TOKENHARBOR_API_KEY=" + "provider-child-key",
		"SPELL_LLM_BASE_URL=https://child.test/v1",
		"SPELL_LLM_MODEL=child-model",
		"SPELL_CAST_MODE=direct",
	}
	r := NewRunner(os.Args[0], PacksPath(t.TempDir()), []string{"git", "gh"}, castEnv, nil)
	r.BaseEnv = base
	return r
}

func TestDefaultExecListAndPacksEnv(t *testing.T) {
	r := childRunner(t)
	ctx := context.Background()
	if err := r.EnsurePacks(ctx); err != nil {
		t.Fatalf("EnsurePacks: %v", err)
	}
	tools, err := r.InstalledTools(ctx, 5*time.Second)
	if err != nil {
		t.Fatalf("InstalledTools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("expected git and gh, got %+v", tools)
	}
	if tools[0].Tool != "git" || !tools[0].Bootstrap || tools[0].Installed {
		t.Fatalf("unexpected git tool: %+v", tools[0])
	}
	if tools[1].Tool != "gh" || !tools[1].Installed {
		t.Fatalf("unexpected gh tool: %+v", tools[1])
	}
	if tools[0].EntryCount != 2 || tools[1].EntryCount != 1 {
		t.Fatalf("entry counts wrong: %+v", tools)
	}
}

func TestDefaultExecToolDetailComplete(t *testing.T) {
	r := childRunner(t)
	r.BaseEnv = append(r.BaseEnv, "SPELLWEB_TEST_FAKE_TOOL_MARK=from-env")
	ctx := context.Background()
	detail, err := r.ToolDetail(ctx, 5*time.Second, "git")
	if err != nil {
		t.Fatalf("ToolDetail: %v", err)
	}
	if detail.Tool.Tool != "git" || detail.Tool.Entries != 1 || len(detail.Entries) != 1 {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if !strings.Contains(detail.Entries[0].Summary, "from-env") {
		t.Fatalf("child environment not propagated: %q", detail.Entries[0].Summary)
	}
	sugs, err := r.Complete(ctx, 5*time.Second, "git com", 7)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if len(sugs) != 1 || sugs[0].Text != "commit" {
		t.Fatalf("unexpected suggestions: %+v", sugs)
	}
}

func TestDefaultExecCastEnvIsolation(t *testing.T) {
	// Parent environment contains a decoy provider key that must be stripped
	// and replaced by the configured cast env.
	r := childRunner(t,
		"TOKENHARBOR_API_KEY=decoy-parent-key",
		"SPELL_LLM_MODEL=decoy-model",
		"SPELL_LLM_BASE_URL=https://decoy.test/v1",
		"SPELL_CAST_MODE=server",
		"SPELL_CAST_SERVER_URL=https://decoy.test",
	)
	ctx := context.Background()
	if _, err := r.ListTools(ctx, 5*time.Second); err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	res, err := r.Cast(ctx, 5*time.Second, "undo")
	if err != nil {
		t.Fatalf("Cast: %v", err)
	}
	if res.Model != "child-model" {
		t.Fatalf("model = %q", res.Model)
	}
	if res.Proposals == nil {
		t.Fatal("proposals must be a non-nil empty slice")
	}
}

func TestDefaultExecFailureAndTimeout(t *testing.T) {
	r := childRunner(t)
	ctx := context.Background()
	_, err := r.exec(ctx, nil, "fail")
	if err == nil {
		t.Fatal("expected error for failing command")
	}
	if !strings.Contains(err.Error(), "boom on stderr") {
		t.Fatalf("error should include stderr excerpt: %v", err)
	}
	start := time.Now()
	_, err = r.ToolDetail(ctx, 100*time.Millisecond, "hang")
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("timeout took too long: %s", elapsed)
	}
}

func TestDefaultExecBoundedOutput(t *testing.T) {
	r := childRunner(t)
	r.maxOutput = 16
	out, err := r.exec(context.Background(), nil, "big")
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if len(out) > 16 {
		t.Fatalf("output not bounded: %d bytes", len(out))
	}
	// Truncated list JSON must surface as a parse error, not a panic.
	r.maxOutput = 10
	if _, err := r.ListTools(context.Background(), 5*time.Second); err == nil {
		t.Fatal("expected list to fail with a 10-byte cap")
	}
}

func TestServerWithRealSubprocessRunner(t *testing.T) {
	// End to end through the HTTP layer with a real child process for every
	// spell call, using the fake provider for web cast.
	fp := newFakeProvider(t)
	r := childRunner(t)
	cfg := defaultTestConfig(t)
	cfg.LLMBaseURL = fp.baseURL()
	cfg.WebCast = true
	cfg.WebPerMin = 10
	cfg.Packs = []string{"git", "gh"}
	opts := Options{Runner: r, Logger: log.New(io.Discard, "", 0)}
	srv, err := New(cfg, opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer srv.Close()
	if err := srv.EnsurePacks(context.Background()); err != nil {
		t.Fatalf("EnsurePacks: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	res, err := http.Get(ts.URL + "/api/tools")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"bootstrap":true`) || !strings.Contains(string(raw), `"tool":"gh"`) {
		t.Fatalf("api/tools status=%d body=%s", res.StatusCode, raw)
	}

	res, err = http.Get(ts.URL + "/api/tool/git")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"tool":"git"`) || !strings.Contains(string(raw), `"entries":1`) {
		t.Fatalf("api/tool status=%d body=%s", res.StatusCode, raw)
	}

	res, err = http.Post(ts.URL+"/api/cast", "application/json", strings.NewReader(`{"goal":"undo"}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"model":"child-model"`) {
		t.Fatalf("api/cast status=%d body=%s", res.StatusCode, raw)
	}
}

func TestSpellErrorMapping(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.listErr = fmt.Errorf("wrapped: %w", context.DeadlineExceeded)
	res := env.do("GET", "/api/tools", nil, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("timeout status = %d body=%v", res.StatusCode, body)
	}
	if !strings.Contains(body["error"].(string), "timed out") {
		t.Fatalf("expected timeout message, got %v", body["error"])
	}
	env.fake.listErr = errors.New("some failure with internal/path")
	res = env.do("GET", "/api/tools", nil, nil)
	body = env.json(res)
	if res.StatusCode != http.StatusServiceUnavailable || strings.Contains(body["error"].(string), "internal/path") {
		t.Fatalf("status=%d body=%v", res.StatusCode, body)
	}
}
