package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestWebCastDisabledByDefault(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo last commit"}, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d body=%v", res.StatusCode, body)
	}
	if !strings.Contains(strings.ToLower(body["error"].(string)), "disabled") {
		t.Fatalf("unexpected error: %v", body["error"])
	}
}

func TestWebCastSuccess(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.WebCast = true
		cfg.WebDailyCap = 2
		cfg.WebPerMin = 10
	})
	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo last commit"}, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d body=%v", res.StatusCode, body)
	}
	if body["goal"] != "undo last commit" {
		t.Fatalf("goal = %v", body["goal"])
	}
	proposals, ok := body["proposals"].([]any)
	if !ok || len(proposals) != 1 {
		t.Fatalf("proposals = %v", body["proposals"])
	}
	p := proposals[0].(map[string]any)
	if p["tool"] != "git" || p["entry_id"] != "git:commit" || p["destructive"] != false {
		t.Fatalf("proposal shape wrong: %v", p)
	}
	argv := p["argv"].([]any)
	if len(argv) != 4 || argv[0] != "git" {
		t.Fatalf("argv = %v", argv)
	}
	// The fake recorded a cast invocation with the goal after --json.
	found := false
	for _, c := range env.fake.calls {
		if len(c) == 3 && c[0] == "cast" && c[1] == "--json" && c[2] == "undo last commit" {
			found = true
		}
	}
	if !found {
		t.Fatalf("cast not invoked as expected: %v", env.fake.calls)
	}
	// Audit row for web cast.
	rows, err := env.store.ListAudit(10, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Action != "web_cast" || rows[0].Status != 200 {
		t.Fatalf("unexpected audit rows: %+v", rows)
	}
}

func TestWebCastGlobalDailyCap(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.WebCast = true
		cfg.WebDailyCap = 1
		cfg.WebPerMin = 10
	})
	res := env.do("POST", "/api/cast", map[string]any{"goal": "first"}, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d", res.StatusCode)
	}
	res = env.do("POST", "/api/cast", map[string]any{"goal": "second"}, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second status=%d body=%v", res.StatusCode, body)
	}
	if !strings.Contains(strings.ToLower(body["error"].(string)), "cap") {
		t.Fatalf("unexpected error: %v", body["error"])
	}
}

func TestWebCastFailureRefundsDailyCap(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.WebCast = true
		cfg.WebDailyCap = 1
		cfg.WebPerMin = 10
	})
	env.fake.castErr = errFakeCast
	res := env.do("POST", "/api/cast", map[string]any{"goal": "first"}, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("failed cast status = %d", res.StatusCode)
	}
	env.fake.castErr = nil
	res = env.do("POST", "/api/cast", map[string]any{"goal": "second"}, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("cast after failed attempt should be allowed, status = %d", res.StatusCode)
	}
}

type staticErr string

func (e staticErr) Error() string { return string(e) }

const errFakeCast = staticErr("cast failed")

func TestWebCastValidation(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.WebCast = true
		cfg.WebPerMin = 10
	})
	cases := []struct {
		name string
		body any
		want int
	}{
		{"empty goal", map[string]any{"goal": "   "}, http.StatusBadRequest},
		{"long goal", map[string]any{"goal": strings.Repeat("x", maxGoalChars+1)}, http.StatusBadRequest},
		{"invalid json", "{nope", http.StatusBadRequest},
		{"oversized body", `{"goal":"` + strings.Repeat("y", maxCastBody+10) + `"}`, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		res := env.do("POST", "/api/cast", tc.body, nil)
		if res.StatusCode != tc.want {
			body := env.text(res)
			t.Fatalf("%s: status=%d want %d body=%s", tc.name, res.StatusCode, tc.want, body)
		}
		res.Body.Close()
	}
}

func TestWebCastRateLimitPerIP(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.WebCast = true
		cfg.WebPerMin = 2
	})
	for i := 0; i < 2; i++ {
		res := env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, nil)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("request %d status = %d", i+1, res.StatusCode)
		}
	}
	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("rate limit status=%d body=%v", res.StatusCode, body)
	}
}

func TestWebCastMissingProviderKey(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.WebCast = true
		cfg.ProviderKey = ""
		cfg.WebPerMin = 10
	})
	res := env.do("POST", "/api/cast", map[string]any{"goal": "undo"}, nil)
	body := env.json(res)
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%v", res.StatusCode, body)
	}
	if !strings.Contains(strings.ToLower(body["error"].(string)), "provider key") {
		t.Fatalf("unexpected error: %v", body["error"])
	}
}

func TestHomePageRendering(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/?q=undo+last+commit", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type = %q", ct)
	}
	for _, want := range []string{
		"<h1>A grounded command companion.</h1>",
		`class="band hero hero-compact"`,
		`<span>spell</span></a>`,
		"data-search-form",
		`aria-label="Ask for a command"`,
		`value="undo last commit"`,
		"data-results",
		"<h2>Results</h2>",
		`href="/command/git:commit"`,
		"git commit",
		"Record changes",
		`<h2 id="install-title">Install the CLI</h2>`,
		"curl -fsSL https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.sh | sh",
		"irm https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.ps1 | iex",
		`data-copy-target="#install-unix"`,
		`data-copy-target="#install-win"`,
		">Tools</a>",
		"https://github.com/spell-cli/spell",
		">Privacy</a>",
		">GitHub</a>",
		`href="/install"`,
		`href="/docs"`,
		`href="/static/style.css?v=`,
		`src="/static/app.js?v=`,
		`id="demos"`,
		`/static/demos/demo.mp4`,
		`/static/demos/demo-poster.png`,
		`data-example-fill="undo last commit"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("home page missing %q", want)
		}
	}
	if strings.Contains(html, "data-cast-form") {
		t.Fatal("cast form must be hidden when web cast is disabled")
	}
	// The minimal home page carries exactly one demo video and its poster,
	// with no tabbed stage or extra recordings.
	if strings.Count(html, "<video") != 1 {
		t.Fatalf("expected exactly one demo video, got %d", strings.Count(html, "<video"))
	}
	for _, part := range strings.Split(html, "/static/demos/")[1:] {
		end := strings.IndexAny(part, "\"'<> )")
		if end < 0 {
			end = len(part)
		}
		ref := "/static/demos/" + part[:end]
		if ref != "/static/demos/demo.mp4" && ref != "/static/demos/demo-poster.png" {
			t.Fatalf("unexpected demo asset reference %q", ref)
		}
	}
	// The minimal home page must not carry old marketing clutter or extra demos.
	for _, unwanted := range []string{"tool-card", "Examples:", "commands and", "tools-overview", "data-demo-stage", "data-demo-tab", "data-demo-panel", "demo-tabs", "demo-tab", "demo-frame-gif", "hero-aside", "hero-meta", "Why it stays reliable"} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("home page unexpectedly contains %q", unwanted)
		}
	}
	// Script injection in q must be escaped.
	res = env.do("GET", "/?q=%3Cscript%3Ealert(1)%3C/script%3E", nil, nil)
	html = env.text(res)
	if strings.Contains(html, "<script>alert(1)</script>") {
		t.Fatal("query reflected unescaped")
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Fatalf("expected escaped query in output")
	}
}

func TestInstallPage(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.calls = nil
	res := env.do("GET", "/install", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.StatusCode, html)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type = %q", ct)
	}
	if strings.Count(html, "<h1") != 1 {
		t.Fatalf("expected exactly one h1, got %d", strings.Count(html, "<h1"))
	}
	for _, want := range []string{
		"<h1>Install spell</h1>",
		`aria-label="Primary"`,
		">Ask</a>",
		">Tools</a>",
		">Docs</a>",
		`href="/install" class="active" aria-current="page"`,
		">Privacy</a>",
		`href="/docs"`,
		"https://github.com/spell-cli/spell",
		">GitHub</a>",
		"curl -fsSL https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.sh | sh",
		"irm https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.ps1 | iex",
		`data-copy-target="#install-unix"`,
		`data-copy-target="#install-win"`,
		`id="one-line"`,
		`id="verify"`,
		`id="installer"`,
		`id="options"`,
		`id="platforms"`,
		`id="completion"`,
		`id="source"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("install page missing %q", want)
		}
	}
	if len(env.fake.calls) != 0 {
		t.Fatalf("install page invoked spell: %v", env.fake.calls)
	}
}

func TestDocsPage(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.calls = nil
	res := env.do("GET", "/docs", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%s", res.StatusCode, html)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type = %q", ct)
	}
	if strings.Count(html, "<h1") != 1 {
		t.Fatalf("expected exactly one h1, got %d", strings.Count(html, "<h1"))
	}
	for _, want := range []string{
		"<h1>Documentation</h1>",
		`aria-label="Primary"`,
		`aria-label="On this page"`,
		">Ask</a>",
		">Tools</a>",
		">Install</a>",
		`href="/docs" class="active" aria-current="page"`,
		">Privacy</a>",
		`href="/install"`,
		"https://github.com/spell-cli/spell",
		">GitHub</a>",
		`spell "undo last commit"`,
		"does not invent flags",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("docs page missing %q", want)
		}
	}
	if len(env.fake.calls) != 0 {
		t.Fatalf("docs page invoked spell: %v", env.fake.calls)
	}
}

func TestRobotsTxt(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.calls = nil
	res := env.do("GET", "/robots.txt", nil, nil)
	body := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body=%q", res.StatusCode, body)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content type = %q", ct)
	}
	for _, want := range []string{"User-agent: *", "Allow: /"} {
		if !strings.Contains(body, want) {
			t.Fatalf("robots.txt missing %q: %q", want, body)
		}
	}
	if strings.Contains(body, "Disallow") {
		t.Fatalf("robots.txt must not disallow crawling: %q", body)
	}
	if len(env.fake.calls) != 0 {
		t.Fatalf("robots.txt invoked spell: %v", env.fake.calls)
	}
}

func TestHomePageShowsCastFormWhenEnabled(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.WebCast = true
	})
	res := env.do("GET", "/", nil, nil)
	html := env.text(res)
	for _, want := range []string{
		"data-cast-form",
		"data-cast-result",
		"<h1>A grounded command companion.</h1>",
		`<h2 id="install-title">Install the CLI</h2>`,
		"install.sh | sh",
		"install.ps1 | iex",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("cast-enabled home missing %q", want)
		}
	}
	// Without a query and with cast enabled, no search fallback section.
	if strings.Contains(html, "data-results") {
		t.Fatal("search fallback section must be hidden for a fresh cast-enabled home")
	}
	if strings.Contains(html, "data-search-form") {
		t.Fatal("search fallback form must not render when cast is enabled")
	}
}

func TestHomePageCastEnabledStillRendersSearchResultsForNoJS(t *testing.T) {
	env := newTestEnv(t, func(cfg *Config, opts *Options) {
		cfg.WebCast = true
	})
	res := env.do("GET", "/?q=undo", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if !strings.Contains(html, "data-cast-form") {
		t.Fatal("cast form missing when web cast enabled")
	}
	if !strings.Contains(html, `href="/command/git:commit"`) {
		t.Fatal("server-rendered search results missing for no-JS fallback")
	}
}

func TestHomePageSearchFailureIsInline(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.searchErr = errFakeCast
	res := env.do("GET", "/?q=undo", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if !strings.Contains(html, "Search is unavailable right now.") {
		t.Fatal("inline search error missing")
	}
	if strings.Contains(html, "cast failed") {
		t.Fatal("internal error leaked into page")
	}
}

func TestHomePageRendersWhenSpellListFails(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fake.listErr = errFakeCast
	res := env.do("GET", "/", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if !strings.Contains(html, "<h1>A grounded command companion.</h1>") {
		t.Fatal("home page must render without the tool list")
	}
	if strings.Contains(html, "cast failed") {
		t.Fatal("internal error leaked into page")
	}
}

func TestToolsPage(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/tools", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d logs=%s", res.StatusCode, env.logs.String())
	}
	for _, want := range []string{"git", "docker", "3 commands", "1 command", "Distributed version control", "Container engine", `href="/tools/docker"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("tools page missing %q", want)
		}
	}
	if strings.Contains(html, "1 commands") {
		t.Fatal("tools page must singularize 1 command")
	}
	if strings.Contains(html, ">aws<") {
		t.Fatal("uninstalled tool shown on tools page")
	}
}

func TestToolPageAndFilters(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/tools/git", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	for _, want := range []string{"git commit", "git push", "git log", "3 commands", `href="/command/git:commit"`, "destructive", "2 flags"} {
		if !strings.Contains(html, want) {
			t.Fatalf("tool page missing %q", want)
		}
	}
	// Filter by text matches summary, flag description, and command line.
	res = env.do("GET", "/tools/git?q=amend", nil, nil)
	html = env.text(res)
	if !strings.Contains(html, "git commit") || strings.Contains(html, "/command/git:log") {
		t.Fatalf("q=amend filter wrong:\n%s", html)
	}
	if !strings.Contains(html, "Showing 1 of 1 matching (3 total).") {
		t.Fatalf("expected filtered count line, logs=%s", env.logs.String())
	}
	// Filter by group.
	res = env.do("GET", "/tools/git?group=push", nil, nil)
	html = env.text(res)
	if !strings.Contains(html, "/command/git:push") || strings.Contains(html, "/command/git:commit") {
		t.Fatalf("group filter wrong")
	}
	// No matches.
	res = env.do("GET", "/tools/git?q=zzzzz", nil, nil)
	html = env.text(res)
	if res.StatusCode != http.StatusOK || !strings.Contains(html, "No commands or flags match") {
		t.Fatalf("expected empty state, status=%d", res.StatusCode)
	}
	// Unknown tool.
	res = env.do("GET", "/tools/nope", nil, nil)
	html = env.text(res)
	if res.StatusCode != http.StatusNotFound || !strings.Contains(html, "Something went wrong") {
		t.Fatalf("unknown tool page status=%d", res.StatusCode)
	}
}

func TestToolPagePagination(t *testing.T) {
	env := newTestEnv(t, nil)
	entries := make([]EntrySummary, 0, 130)
	for i := 0; i < 130; i++ {
		id := "git:cmd" + pad3(i)
		entries = append(entries, EntrySummary{ID: id, Tool: "git", Path: []string{"cmd" + pad3(i)}, Summary: "Command " + pad3(i)})
	}
	env.fake.addTool(ToolInfo{Tool: "git", Name: "git", Version: "2.47.0", Entries: 130, Installed: true, Summary: "VCS"}, entries...)

	res := env.do("GET", "/tools/git", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if !strings.Contains(html, "Page 1 of 3") || !strings.Contains(html, "Showing 60 of 130") {
		t.Fatalf("page 1 summary wrong")
	}
	if !strings.Contains(html, `href="/tools/git?page=2"`) {
		t.Fatal("missing next link on page 1")
	}
	if strings.Contains(html, "/command/git:cmd060") {
		t.Fatal("page 1 should not include item 60")
	}
	res = env.do("GET", "/tools/git?page=3", nil, nil)
	html = env.text(res)
	if !strings.Contains(html, "Page 3 of 3") || strings.Contains(html, `href="/tools/git?page=4"`) {
		t.Fatal("page 3 pager wrong")
	}
	if !strings.Contains(html, "/command/git:cmd129") || strings.Contains(html, "/command/git:cmd000") {
		t.Fatal("page 3 content wrong")
	}
	// Out of range pages clamp to the last page.
	res = env.do("GET", "/tools/git?page=99", nil, nil)
	html = env.text(res)
	if !strings.Contains(html, "Page 3 of 3") {
		t.Fatal("out of range page not clamped")
	}
	// Garbage page defaults to 1.
	res = env.do("GET", "/tools/git?page=abc", nil, nil)
	html = env.text(res)
	if !strings.Contains(html, "Page 1 of 3") {
		t.Fatal("garbage page not defaulted to 1")
	}
}

func pad3(n int) string {
	s := "000"
	d := []byte(s)
	for i := 2; i >= 0; i-- {
		d[i] = byte('0' + n%10)
		n /= 10
	}
	return string(d)
}

func TestCommandPage(t *testing.T) {
	env := newTestEnv(t, nil)
	res := env.do("GET", "/command/git:commit", nil, nil)
	html := env.text(res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d logs=%s", res.StatusCode, env.logs.String())
	}
	for _, want := range []string{
		"git commit",
		"Record changes",
		"Create a commit",
		"git commit -m &lt;message&gt;",
		"--amend",
		"--message",
		"git commit -m &#39;initial&#39;",
		"destructive",
		"Related commands",
		"/command/git:push",
		"git-commit(1)",
		`<p class="command-synopsis"><code>git commit [options]</code></p>`,
		"<dd>2 flags</dd>",
		"<dd>1 argument</dd>",
		`data-label="Flag"`,
		"entry git:commit",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("command page missing %q", want)
		}
	}
	// Unknown command renders a 404 error page.
	res = env.do("GET", "/command/git:nope", nil, nil)
	html = env.text(res)
	if res.StatusCode != http.StatusNotFound || !strings.Contains(html, "Something went wrong") {
		t.Fatalf("unknown command status=%d", res.StatusCode)
	}
	// Unknown tool part also 404.
	res = env.do("GET", "/command/nope:x", nil, nil)
	html = env.text(res)
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown tool command status=%d", res.StatusCode)
	}
}

func TestStaticAssets(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, path := range []string{"/static/style.css", "/static/webui.css", "/static/app.js", "/static/demos/demo.mp4", "/static/demos/demo-poster.png"} {
		res := env.do("GET", path, nil, nil)
		body := env.text(res)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", path, res.StatusCode)
		}
		if len(body) == 0 {
			t.Fatalf("%s returned empty body", path)
		}
		if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "max-age") {
			t.Fatalf("%s Cache-Control = %q", path, cc)
		}
	}
	res := env.do("GET", "/static/missing.css", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("missing static status = %d", res.StatusCode)
	}
	res = env.do("GET", "/static/../templates/layout.html", nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("traversal status = %d", res.StatusCode)
	}
}

func TestTemplateFuncs(t *testing.T) {
	if flagToken(Flag{Name: "amend"}) != "--amend" {
		t.Fatal("flagToken double dash")
	}
	if flagToken(Flag{Name: "amend", SingleDash: true}) != "-amend" {
		t.Fatal("flagToken single dash")
	}
	if flagToken(Flag{Name: "v"}) != "-v" {
		t.Fatal("flagToken short name")
	}
	if flagDisplay(Flag{Name: "message", Type: "string"}) != "--message <string>" {
		t.Fatal("flagDisplay typed")
	}
	if flagDisplay(Flag{Name: "force", Type: "bool"}) != "--force" {
		t.Fatal("flagDisplay bool")
	}
	if flagDisplay(Flag{Name: "count", Type: "int"}) != "--count <int>" {
		t.Fatal("flagDisplay int")
	}
	funcs := templateFuncs()
	trunc := funcs["truncate"].(func(string, int) string)
	if trunc("hello world", 8) != "hello..." {
		t.Fatalf("truncate = %q", trunc("hello world", 8))
	}
	if trunc("short", 8) != "short" {
		t.Fatalf("truncate short = %q", trunc("short", 8))
	}
	join := funcs["join"].(func([]string, string) string)
	if join([]string{"a", "b"}, ", ") != "a, b" {
		t.Fatal("join wrong")
	}
	inc := funcs["inc"].(func(int) int)
	dec := funcs["dec"].(func(int) int)
	if inc(2) != 3 || dec(2) != 1 {
		t.Fatal("inc/dec wrong")
	}
	risk := funcs["risk"].(func([]string) bool)
	if risk(nil) || !risk([]string{"x"}) {
		t.Fatal("risk wrong")
	}
}
