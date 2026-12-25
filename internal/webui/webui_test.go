package webui

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"net/url"
	"strings"
	"testing"
)

// --- Test data shapes mirroring the contract the server package fills in. ---

type testToolInfo struct {
	ID         string
	Name       string
	Aliases    []string
	Summary    string
	Version    string
	SourceRef  string
	EntryCount int
}

type testFlag struct {
	Name        string
	Short       string
	Type        string
	Description string
	Required    bool
	Default     string
	Repeatable  bool
	Global      bool
	SingleDash  bool
}

type testArg struct {
	Name        string
	Type        string
	Description string
	Required    bool
	Default     string
	Variadic    bool
}

type testExample struct {
	Command     string
	Description string
}

type testEntry struct {
	ID          string
	Tool        string
	Path        []string
	Summary     string
	Explanation string
	Synopsis    string
	Usage       []string
	Args        []testArg
	Flags       []testFlag
	Examples    []testExample
	RiskHints   []string
	SourceRef   string
}

func (e testEntry) PathString() string { return strings.Join(e.Path, " ") }

type testGroup struct {
	Name  string
	Count int
}

type testRelated struct {
	Entry    testEntry
	ToolName string
}

type testHit struct {
	EntryID  string
	Tool     string
	ToolName string
	Command  string
	Summary  string
	Score    float64
	URL      string
}

type testHomeData struct {
	CastEnabled  bool
	Queried      bool
	SearchFailed bool
	Hits         []testHit
}

type testToolPageData struct {
	Tool       testToolInfo
	Groups     []testGroup
	Total      int
	Filter     string
	Group      string
	Entries    []testEntry
	Page       int
	Pages      int
	TotalMatch int
	PageSize   int
}

type testCommandPageData struct {
	Entry     testEntry
	Tool      testToolInfo
	ToolName  string
	Related   []testRelated
	ArgCount  int
	FlagCount int
}

type testPage struct {
	Title  string
	Query  string
	Active string
	Error  string
	Data   any
	Tools  []testToolInfo
}

// --- Template funcs matching the names and signatures the server provides. ---

func testFuncs() template.FuncMap {
	return template.FuncMap{
		"asset": func(name string) string { return "/static/" + name },
		"join":  func(items []string, sep string) string { return strings.Join(items, sep) },
		"deref": func(s *string) string {
			if s == nil {
				return ""
			}
			return *s
		},
		"add":   func(a, b int) int { return a + b },
		"sub":   func(a, b int) int { return a - b },
		"inc":   func(a int) int { return a + 1 },
		"dec":   func(a int) int { return a - 1 },
		"pathq": func(p []string) string { return url.QueryEscape(strings.Join(p, " ")) },
		"flagToken": func(f testFlag) string {
			prefix := "--"
			if f.SingleDash {
				prefix = "-"
			}
			return prefix + f.Name
		},
		"flagDisplay": func(f testFlag) string {
			prefix := "--"
			if f.SingleDash {
				prefix = "-"
			}
			tok := prefix + f.Name
			if f.Type != "" && !strings.EqualFold(f.Type, "bool") && !strings.EqualFold(f.Type, "boolean") {
				tok += " <" + f.Type + ">"
			}
			return tok
		},
		"cmdline": func(e testEntry, name string) string {
			if len(e.Path) == 0 {
				return name
			}
			return name + " " + strings.Join(e.Path, " ")
		},
		"risk": func(hints []string) bool {
			for _, h := range hints {
				if strings.EqualFold(h, "destructive") {
					return true
				}
			}
			return false
		},
		"truncate": func(s string, max int) string {
			r := []rune(strings.TrimSpace(s))
			if len(r) <= max {
				return string(r)
			}
			if max <= 3 {
				return string(r[:max])
			}
			return string(r[:max-3]) + "..."
		},
		"seq": func(n int) []int {
			out := make([]int, 0, n)
			for i := 1; i <= n; i++ {
				out = append(out, i)
			}
			return out
		},
	}
}

func parseTemplates(t *testing.T) *template.Template {
	t.Helper()
	tmpl, err := template.New("").Funcs(testFuncs()).ParseFS(Templates(), "*.html")
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	return tmpl
}

func execTemplate(t *testing.T, tmpl *template.Template, name string, data any) string {
	t.Helper()
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		t.Fatalf("execute %s: %v", name, err)
	}
	return buf.String()
}

func assertContains(t *testing.T, page, want string) {
	t.Helper()
	if !strings.Contains(page, want) {
		t.Errorf("page missing %q", want)
	}
}

func demoAssetRefs(page string) []string {
	var refs []string
	for _, part := range strings.Split(page, "/static/demos/")[1:] {
		end := strings.IndexAny(part, "\"'<> )")
		if end < 0 {
			end = len(part)
		}
		refs = append(refs, "/static/demos/"+part[:end])
	}
	return refs
}

func assertNotContains(t *testing.T, page, unwanted string) {
	t.Helper()
	if strings.Contains(page, unwanted) {
		t.Errorf("page unexpectedly contains %q", unwanted)
	}
}

func TestAccessible(t *testing.T) {
	if err := Accessible(); err != nil {
		t.Fatalf("Accessible: %v", err)
	}
	required := []string{
		"templates/layout.html", "templates/home.html", "templates/tools.html",
		"templates/tool.html", "templates/command.html", "templates/error.html",
		"templates/install.html", "templates/docs.html", "templates/privacy.html",
		"static/style.css", "static/webui.css", "static/app.js", "static/logo.svg",
		"static/demos/demo.mp4", "static/demos/demo-poster.png",
	}
	for _, name := range required {
		info, err := fs.Stat(assets, name)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if info.Size() == 0 {
			t.Errorf("%s is empty", name)
		}
	}
	// Templates() and Static() must expose the same roots.
	for _, name := range []string{"layout.html", "home.html", "tools.html", "tool.html", "command.html", "error.html", "install.html", "docs.html", "privacy.html"} {
		if _, err := fs.Stat(Templates(), name); err != nil {
			t.Errorf("Templates() missing %s: %v", name, err)
		}
	}
	for _, name := range []string{
		"style.css", "webui.css", "app.js", "logo.svg",
		"demos/demo.mp4", "demos/demo-poster.png",
	} {
		if _, err := fs.Stat(Static(), name); err != nil {
			t.Errorf("Static() missing %s: %v", name, err)
		}
	}
	// Only one demo video and its poster are embedded. Legacy GIFs and
	// separate recordings must not return.
	demoEntries, err := fs.ReadDir(assets, "static/demos")
	if err != nil {
		t.Fatalf("read static/demos: %v", err)
	}
	wantDemos := map[string]bool{"demo.mp4": true, "demo-poster.png": true}
	for _, entry := range demoEntries {
		if entry.IsDir() || !wantDemos[entry.Name()] {
			t.Errorf("unexpected demo asset %s", entry.Name())
		}
		delete(wantDemos, entry.Name())
	}
	for name := range wantDemos {
		t.Errorf("missing demo asset %s", name)
	}
}

func TestTemplateDefinitionsExist(t *testing.T) {
	tmpl := parseTemplates(t)
	for _, name := range []string{"head", "foot", "home.html", "tools.html", "tool.html", "command.html", "error.html", "install.html", "docs.html", "privacy.html"} {
		if tmpl.Lookup(name) == nil {
			t.Errorf("template %q is not defined", name)
		}
	}
}

func sampleTool() testToolInfo {
	return testToolInfo{
		ID: "git", Name: "git", Aliases: []string{"git-scm"}, Summary: "Distributed version control",
		Version: "2.45", SourceRef: "https://git-scm.com/docs", EntryCount: 12,
	}
}

func sampleEntry() testEntry {
	return testEntry{
		ID:          "git:commit",
		Tool:        "git",
		Path:        []string{"commit"},
		Summary:     "Record changes to the repository",
		Explanation: "Creates a new commit from staged changes.",
		Synopsis:    "git commit [options]",
		Usage:       []string{"git commit [-a] [-m <msg>]"},
		Args: []testArg{
			{Name: "pathspec", Type: "string", Description: "Files to commit", Variadic: true},
		},
		Flags: []testFlag{
			{Name: "message", Short: "m", Type: "string", Description: "Commit message", Required: true},
			{Name: "amend", Type: "bool", Description: "Amend the previous commit"},
			{Name: "all", Short: "a", Type: "bool", Description: "Stage all modified files", Global: true},
			{Name: "force", Type: "bool", Description: "Skip hooks", Repeatable: true, SingleDash: false},
		},
		Examples: []testExample{
			{Command: "git commit -m \"Initial commit\"", Description: "Create the first commit"},
		},
		SourceRef: "git-commit(1)",
	}
}

func safeSearchPage() testPage {
	return testPage{
		Title:  "spell - ask for a command",
		Query:  "undo last commit",
		Active: "home",
		Data: testHomeData{
			CastEnabled: true,
			Queried:     true,
			Hits: []testHit{
				{EntryID: "git:commit", Tool: "git", ToolName: "git", Command: "git commit", Summary: "Record changes", Score: 12.5, URL: "/command/git:commit"},
			},
		},
	}
}

func TestHomeTemplate(t *testing.T) {
	tmpl := parseTemplates(t)
	page := execTemplate(t, tmpl, "home.html", safeSearchPage())

	assertContains(t, page, `class="band hero hero-compact"`)
	assertContains(t, page, "<h1>A grounded command companion.</h1>")
	assertContains(t, page, `data-cast-form`)
	assertContains(t, page, `data-cast-result`)
	assertContains(t, page, `aria-live="polite"`)
	assertContains(t, page, `value="undo last commit"`)
	assertContains(t, page, `aria-label="Ask for a command"`)
	// Server-rendered fallback search results appear directly below the hero.
	assertContains(t, page, `data-results`)
	assertContains(t, page, "<h2>Results</h2>")
	assertContains(t, page, `data-search-result`)
	assertContains(t, page, `data-entry-id="git:commit"`)
	assertContains(t, page, `data-position="1"`)
	assertContains(t, page, `href="/command/git:commit"`)
	assertContains(t, page, `git commit`)
	assertContains(t, page, "Record changes")
	if strings.Index(page, "data-results") > strings.Index(page, `id="demos"`) {
		t.Errorf("expected results section before demos section")
	}
	// Quick install strip with both one-liners, platform tabs, and copy buttons.
	assertContains(t, page, `<h2 id="install-title">Install the CLI</h2>`)
	assertContains(t, page, `data-os-switcher`)
	assertContains(t, page, "curl -fsSL https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.sh | sh")
	assertContains(t, page, "irm https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.ps1 | iex")
	assertContains(t, page, `class="code-box"`)
	assertContains(t, page, `data-copy-target="#install-unix"`)
	assertContains(t, page, `data-copy-target="#install-win"`)
	assertContains(t, page, `href="/install"`)
	assertContains(t, page, `href="/tools"`)
	assertContains(t, page, "Install guide")
	assertContains(t, page, "Browse tools")
	// Single silent terminal demo video, prompt examples, how-it-works, and supported tools.
	assertContains(t, page, `class="prompt-window"`)
	assertContains(t, page, `class="prompt-examples"`)
	assertContains(t, page, `data-example-fill="undo last commit"`)
	assertContains(t, page, `data-example-fill="purge cloudflare cache"`)
	assertContains(t, page, `data-example-fill="restart a docker container"`)
	assertContains(t, page, `id="demos"`)
	assertContains(t, page, `<h2 id="demos-title">In the terminal</h2>`)
	assertContains(t, page, `<video controls preload="none" playsinline poster="/static/demos/demo-poster.png"`)
	assertContains(t, page, `<source src="/static/demos/demo.mp4" type="video/mp4">`)
	assertContains(t, page, `href="/static/demos/demo.mp4"`)
	assertContains(t, page, `class="demo-figure"`)
	if strings.Count(page, "<video") != 1 {
		t.Errorf("expected exactly one demo video, got %d", strings.Count(page, "<video"))
	}
	refs := demoAssetRefs(page)
	if len(refs) < 2 {
		t.Fatalf("expected demo video and poster references, got %v", refs)
	}
	for _, ref := range refs {
		if ref != "/static/demos/demo.mp4" && ref != "/static/demos/demo-poster.png" {
			t.Errorf("unexpected demo asset reference %q", ref)
		}
	}
	for _, old := range []string{
		`data-demo-stage`, `data-demo-tab`, `data-demo-panel`,
		`demo-tabs`, `demo-tab`, `demo-frame-gif`,
	} {
		assertNotContains(t, page, old)
	}
	assertContains(t, page, "How it works")
	assertContains(t, page, "Local spellbook")
	assertContains(t, page, "Checked flags")
	assertContains(t, page, "Argv execution")
	assertContains(t, page, "Supported tools")
	for _, pack := range []string{
		"aws", "az", "cloudflare", "curl", "docker", "flyctl", "gcloud", "gh",
		"git", "helm", "kubectl", "netlify", "railway", "rclone", "render",
		"stripe", "supabase", "terraform", "vercel",
	} {
		assertContains(t, page, `href="/?q=`+pack+`"`)
	}
	// Layout chrome: TablePro-style header with Install CTA, mobile drawer, 4-column footer, theme switch.
	assertContains(t, page, `<header class="site-header">`)
	assertContains(t, page, `class="btn-accent btn-sm header-cta"`)
	assertContains(t, page, `class="nav-drawer"`)
	assertContains(t, page, `<footer class="site-footer">`)
	assertContains(t, page, `data-theme-switch`)
	assertContains(t, page, `>Tools</a>`)
	assertContains(t, page, `>Privacy</a>`)
	assertContains(t, page, `>GitHub</a>`)
	// No marketing clutter or removed elements.
	for _, unwanted := range []string{
		"tool-card", "Examples:", "commands and", "Built to be trusted",
		"Works with the tools you already use", "hero-meta", "hero-aside",
		"Why it stays reliable", "All recordings on GitHub", "01 / SPELLBOOK",
		"Cast (sound)", "12s MP4 with sound", "Run it locally",
		"Cast output is validated against the spellbook.",
	} {
		assertNotContains(t, page, unwanted)
	}
}

func TestHomeTemplateCastDisabled(t *testing.T) {
	tmpl := parseTemplates(t)
	p := safeSearchPage()
	hd := p.Data.(testHomeData)
	hd.CastEnabled = false
	p.Data = hd
	page := execTemplate(t, tmpl, "home.html", p)

	assertNotContains(t, page, "data-cast-form")
	assertNotContains(t, page, "data-cast-result")
	assertContains(t, page, "data-search-form")
	assertContains(t, page, "data-results")
	assertContains(t, page, "data-result-list")
	assertContains(t, page, "data-result-empty")
	assertContains(t, page, "data-result-loading")
	// Server-rendered hits still render for the fallback query.
	assertContains(t, page, `href="/command/git:commit"`)
	// The install section stays available in fallback mode.
	assertContains(t, page, `<h2 id="install-title">Install the CLI</h2>`)
	assertContains(t, page, `href="/install"`)
	assertContains(t, page, `href="/docs"`)
}

func TestHomeTemplateEmptyQuery(t *testing.T) {
	tmpl := parseTemplates(t)
	p := safeSearchPage()
	p.Query = ""
	hd := p.Data.(testHomeData)
	hd.Queried = false
	hd.Hits = nil
	p.Data = hd
	page := execTemplate(t, tmpl, "home.html", p)
	assertContains(t, page, `class="band hero"`)
	assertNotContains(t, page, `hero-compact`)
	assertContains(t, page, `value=""`)
	assertNotContains(t, page, "<h2>Results</h2>")
	// With cast enabled and no query, no fallback section renders.
	assertNotContains(t, page, "data-results")

	hd.CastEnabled = false
	p.Data = hd
	page = execTemplate(t, tmpl, "home.html", p)
	// With cast disabled and no query, the fallback section waits hidden.
	assertContains(t, page, `data-results`)
	assertContains(t, page, `hidden`)
	assertNotContains(t, page, "Results</h2>\n  <p class=\"note\" data-result-empty>S")
}

func TestInstallTemplate(t *testing.T) {
	tmpl := parseTemplates(t)
	page := execTemplate(t, tmpl, "install.html", testPage{
		Title:  "spell - install",
		Active: "install",
		Query:  "dynamic-query-should-not-appear",
		Error:  "dynamic-error-should-not-appear",
	})

	if strings.Count(page, "<h1") != 1 {
		t.Fatalf("expected exactly one h1, got %d", strings.Count(page, "<h1"))
	}
	assertContains(t, page, "<h1>Install spell</h1>")
	assertContains(t, page, `class="page-install"`)
	assertContains(t, page, `aria-label="On this page"`)
	assertContains(t, page, `aria-label="Primary"`)
	assertContains(t, page, `href="/install" class="active" aria-current="page"`)
	assertContains(t, page, ">Ask</a>")
	assertContains(t, page, ">Tools</a>")
	assertContains(t, page, ">Docs</a>")
	assertContains(t, page, ">Privacy</a>")
	assertContains(t, page, ">GitHub</a>")
	assertContains(t, page, `class="code-box"`)
	assertContains(t, page, `id="install-unix"`)
	assertContains(t, page, "curl -fsSL https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.sh | sh")
	assertContains(t, page, `data-copy-target="#install-unix"`)
	assertContains(t, page, `id="install-win"`)
	assertContains(t, page, "irm https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.ps1 | iex")
	assertContains(t, page, `data-copy-target="#install-win"`)
	for _, anchor := range []string{"one-line", "verify", "installer", "options", "platforms", "completion", "source"} {
		assertContains(t, page, `id="`+anchor+`"`)
		assertContains(t, page, `href="#`+anchor+`"`)
	}
	assertContains(t, page, "spell --version")
	assertContains(t, page, "Verifies checksums")
	assertContains(t, page, "SPELL_VERSION")
	assertContains(t, page, "SPELL_INSTALL_DIR")
	assertContains(t, page, "/usr/local/bin")
	assertContains(t, page, "$HOME/.local/bin")
	assertContains(t, page, "SPELL_NO_MODIFY_PATH")
	assertContains(t, page, "SPELL_NO_COMPLETION")
	assertContains(t, page, "SPELL_NO_PREDICTOR")
	assertContains(t, page, "SPELL_NO_ZSH_AUTOCOMPLETE")
	assertContains(t, page, "-Version")
	assertContains(t, page, "-Dir")
	assertContains(t, page, "-NoPath")
	assertContains(t, page, "-NoCompletion")
	assertContains(t, page, "-NoPredictor")
	assertContains(t, page, `%LOCALAPPDATA%\Programs\spell`)
	assertContains(t, page, `scope="col"`)
	assertContains(t, page, `data-label="Platform"`)
	assertContains(t, page, `data-label="Architectures"`)
	assertContains(t, page, `data-label="Archive"`)
	assertContains(t, page, "spell_&lt;tag&gt;_linux_&lt;arch&gt;.tar.gz")
	assertContains(t, page, "spell_&lt;tag&gt;_darwin_&lt;arch&gt;.tar.gz")
	assertContains(t, page, "spell_&lt;tag&gt;_windows_&lt;arch&gt;.zip")
	assertContains(t, page, "Apple Silicon")
	assertContains(t, page, `eval "$(spell completion bash)"`)
	assertContains(t, page, `eval "$(spell completion zsh)"`)
	assertContains(t, page, "~/.zshrc")
	assertContains(t, page, "compinit")
	assertContains(t, page, "spell completion fish &gt; ~/.config/fish/completions/spell.fish")
	assertContains(t, page, "spell completion powershell | Out-String | Invoke-Expression")
	assertContains(t, page, "Go 1.26")
	assertContains(t, page, "CGO_ENABLED=0")
	assertContains(t, page, "git clone https://github.com/spell-cli/spell.git")
	assertContains(t, page, "go build ./cmd/spell")
	assertContains(t, page, "https://github.com/spell-cli/spell/releases/latest")
	assertContains(t, page, "https://github.com/spell-cli/spellweb/blob/master/docs/deploy.md")
	assertContains(t, page, "not the spellweb server")
	assertNotContains(t, page, "upstream README")
	assertNotContains(t, page, "from the install.sh header")
	assertNotContains(t, page, "dynamic-query-should-not-appear")
	assertNotContains(t, page, "dynamic-error-should-not-appear")
	assertNotContains(t, page, "TOKENHARBOR")
	assertNotContains(t, page, "uninstall")
}

func TestDocsTemplate(t *testing.T) {
	tmpl := parseTemplates(t)
	page := execTemplate(t, tmpl, "docs.html", testPage{
		Title:  "spell - docs",
		Active: "docs",
		Query:  "dynamic-query-should-not-appear",
		Error:  "dynamic-error-should-not-appear",
	})

	if strings.Count(page, "<h1") != 1 {
		t.Fatalf("expected exactly one h1, got %d", strings.Count(page, "<h1"))
	}
	assertContains(t, page, "<h1>Documentation</h1>")
	assertContains(t, page, `class="page-docs"`)
	assertContains(t, page, `aria-label="On this page"`)
	assertContains(t, page, `href="/docs" class="active" aria-current="page"`)
	assertContains(t, page, ">Ask</a>")
	assertContains(t, page, ">Tools</a>")
	assertContains(t, page, ">Install</a>")
	assertContains(t, page, ">Privacy</a>")
	assertContains(t, page, ">GitHub</a>")
	for _, anchor := range []string{"about", "web", "cli", "cast", "packs", "safety", "shell", "more"} {
		assertContains(t, page, `id="`+anchor+`"`)
		assertContains(t, page, `href="#`+anchor+`"`)
	}
	assertContains(t, page, "Offline lookup, command anatomy, and grounded cast from one binary.")
	assertContains(t, page, "does not invent flags")
	assertContains(t, page, "hosted cast when enabled on the server, or search otherwise")
	assertContains(t, page, `href="/tools"`)
	assertContains(t, page, `<code>/command/{id}</code>`)
	assertContains(t, page, `href="/privacy"`)
	assertContains(t, page, `spell "undo last commit"`)
	assertContains(t, page, "spell git commit --amend")
	assertContains(t, page, `spell cast "create an ec2 instance and attach an elastic ip"`)
	assertContains(t, page, `spell cast "rollback the deploy" -r`)
	assertContains(t, page, "interactive TUI")
	assertContains(t, page, "https://spell.nirbhay.me")
	assertContains(t, page, "no API key is required")
	assertContains(t, page, "TOKENHARBOR_API_KEY")
	assertContains(t, page, "SPELL_LLM_API_KEY")
	assertContains(t, page, "SPELL_CAST_MODE=direct")
	assertContains(t, page, "SPELL_CAST_MODE=server")
	assertContains(t, page, "spell add gh docker kubectl terraform")
	assertContains(t, page, "Bootstrap packs are <code>git</code> and <code>curl</code>.")
	assertContains(t, page, "spell list")
	assertContains(t, page, "spell update")
	for _, pack := range []string{
		"aws", "az", "cloudflare", "curl", "docker", "flyctl", "gcloud", "gh",
		"git", "helm", "kubectl", "netlify", "railway", "rclone", "render",
		"stripe", "supabase", "terraform", "vercel",
	} {
		assertContains(t, page, `<code>`+pack+`</code>`)
	}
	assertNotContains(t, page, "and others")
	assertContains(t, page, "never through a shell")
	assertContains(t, page, "--allow-destructive")
	assertContains(t, page, "&lt;placeholders&gt;")
	assertContains(t, page, "spell quiet on")
	assertContains(t, page, "spell quiet off")
	assertContains(t, page, "zsh-autocomplete")
	assertContains(t, page, "PowerShell 7.2+")
	assertContains(t, page, "SpellPredictor")
	assertNotContains(t, page, "fish uses its completions")
	assertContains(t, page, "https://github.com/spell-cli/spell/blob/master/docs/reference.md")
	assertContains(t, page, "https://github.com/spell-cli/spell/blob/master/docs/architecture.md")
	assertContains(t, page, "https://github.com/spell-cli/spellweb/blob/master/docs/design.md")
	assertContains(t, page, `href="/install"`)
	assertNotContains(t, page, "dynamic-query-should-not-appear")
	assertNotContains(t, page, "dynamic-error-should-not-appear")
}

func TestPrivacyTemplate(t *testing.T) {
	tmpl := parseTemplates(t)
	page := execTemplate(t, tmpl, "privacy.html", testPage{
		Title: "spell - privacy",
	})
	assertContains(t, page, `<article class="doc-article">`)
	assertContains(t, page, "<h1>Privacy</h1>")
	assertContains(t, page, "SPELLWEB_TELEMETRY=0")
	assertContains(t, page, "90 days")
}

func TestHomeTemplateSearchFailed(t *testing.T) {
	tmpl := parseTemplates(t)
	p := safeSearchPage()
	hd := p.Data.(testHomeData)
	hd.Hits = nil
	hd.SearchFailed = true
	p.Data = hd
	page := execTemplate(t, tmpl, "home.html", p)
	assertContains(t, page, "Search is unavailable right now.")
	assertNotContains(t, page, `href="/command/git:commit"`)
}

func TestToolsTemplate(t *testing.T) {
	tmpl := parseTemplates(t)
	page := execTemplate(t, tmpl, "tools.html", testPage{
		Title: "Tools - Spell", Active: "tools",
		Tools: []testToolInfo{sampleTool(), {ID: "curl", Name: "curl", Summary: "Transfer data", Version: "8.0", EntryCount: 1}},
	})
	assertContains(t, page, "<h1>Tools</h1>")
	assertContains(t, page, `aria-current="page"`)
	assertContains(t, page, `href="/tools/git"`)
	assertContains(t, page, `href="/tools/curl"`)
	assertContains(t, page, "aliases: git-scm")
	assertContains(t, page, "12 commands")
	assertContains(t, page, "1 command")
	assertNotContains(t, page, "1 commands")

	empty := execTemplate(t, tmpl, "tools.html", testPage{Title: "Tools", Active: "tools"})
	assertContains(t, empty, "No tools are installed")
}

func sampleToolPage() testPage {
	t := sampleTool()
	e := sampleEntry()
	e.Flags = nil
	return testPage{
		Title: "git - Spell", Active: "tools",
		Data: testToolPageData{
			Tool:       t,
			Groups:     []testGroup{{Name: "commit", Count: 3}, {Name: "remote", Count: 2}},
			Total:      12,
			Filter:     "commit",
			Group:      "commit",
			Entries:    []testEntry{e},
			Page:       2,
			Pages:      3,
			TotalMatch: 7,
			PageSize:   60,
		},
	}
}

func TestToolTemplateWithFilterAndPages(t *testing.T) {
	tmpl := parseTemplates(t)
	page := execTemplate(t, tmpl, "tool.html", sampleToolPage())

	assertContains(t, page, "<h1>git</h1>")
	assertNotContains(t, page, "git <span class=\"muted\">git</span>")
	assertContains(t, page, "12 commands")
	assertContains(t, page, "7 matching")
	assertContains(t, page, `<details class="group-drawer" open>`)
	assertContains(t, page, "Filter by command group (2)")
	assertContains(t, page, `class="active"`)
	assertContains(t, page, "commit (3)")
	assertContains(t, page, "Showing 1 of 7 matching (12 total).")
	assertContains(t, page, `aria-label="Pagination"`)
	assertContains(t, page, `rel="prev"`)
	assertContains(t, page, `rel="next"`)
	assertContains(t, page, "Page 2 of 3")
	assertContains(t, page, "page=1")
	assertContains(t, page, "page=3")
	assertContains(t, page, "q=commit")
	assertContains(t, page, "group=commit")
	assertContains(t, page, `href="/tools/git?page=3&amp;q=commit&amp;group=commit" rel="next"`)
	assertContains(t, page, "Record changes to the repository")
	assertContains(t, page, "1 arg")
	assertContains(t, page, "1 example")
	assertNotContains(t, page, "1 args")
	assertNotContains(t, page, "1 examples")
}

func TestToolTemplatePaginationEdgesAndEmpty(t *testing.T) {
	tmpl := parseTemplates(t)

	// First page only has a next link; single page has no pager at all.
	p := sampleToolPage()
	d := p.Data.(testToolPageData)
	d.Page = 1
	d.Pages = 2
	d.Filter = ""
	d.Group = ""
	d.TotalMatch = 70
	d.Total = 70
	p.Data = d
	page := execTemplate(t, tmpl, "tool.html", p)
	assertContains(t, page, `rel="next"`)
	assertNotContains(t, page, `rel="prev"`)
	assertContains(t, page, `<details class="group-drawer">`)
	assertContains(t, page, "Showing 1 of 70.")
	assertNotContains(t, page, "70 matching")

	d.Page = 1
	d.Pages = 1
	p.Data = d
	page = execTemplate(t, tmpl, "tool.html", p)
	assertNotContains(t, page, `class="pager"`)

	// Singular command count and empty groups omits drawer.
	d.Groups = nil
	d.Total = 1
	d.TotalMatch = 1
	d.Entries[0].Flags = sampleEntry().Flags[:1]
	p.Data = d
	page = execTemplate(t, tmpl, "tool.html", p)
	assertContains(t, page, "1 command")
	assertNotContains(t, page, "1 commands")
	assertContains(t, page, "1 flag")
	assertNotContains(t, page, "1 flags")
	assertNotContains(t, page, "group-drawer")

	// Empty filtered result.
	d.Entries = nil
	d.TotalMatch = 0
	d.Filter = "zzz"
	p.Data = d
	page = execTemplate(t, tmpl, "tool.html", p)
	assertContains(t, page, "No commands or flags match")
	assertContains(t, page, `"zzz"`)
	assertContains(t, page, ">Clear</a>")
}

func TestCommandTemplate(t *testing.T) {
	tmpl := parseTemplates(t)
	entry := sampleEntry()
	entry.RiskHints = []string{"destructive"}
	rel := sampleEntry()
	rel.ID = "git:revert"
	rel.Path = []string{"revert"}
	rel.Summary = "Revert a commit"
	page := execTemplate(t, tmpl, "command.html", testPage{
		Title: "git commit - Spell", Data: testCommandPageData{
			Entry:     entry,
			Tool:      sampleTool(),
			ToolName:  "git",
			ArgCount:  len(entry.Args),
			FlagCount: len(entry.Flags),
			Related:   []testRelated{{Entry: rel, ToolName: "git"}},
		},
	})

	// Command title and copy button.
	assertContains(t, page, `<code id="command-title" class="command-title">git commit</code>`)
	assertContains(t, page, `data-copy-target="#command-title"`)
	assertContains(t, page, "Copy command")
	assertNotContains(t, page, "<script>")

	// Destructive badge, anatomy, and flag table.
	assertContains(t, page, `<span class="badge badge-danger">destructive</span>`)
	assertContains(t, page, `<p class="command-synopsis"><code>git commit [options]</code></p>`)
	assertContains(t, page, "<h2>Anatomy</h2>")
	assertContains(t, page, "<dd>4 flags</dd>")
	assertContains(t, page, "<dd>1 argument</dd>")
	assertNotContains(t, page, "The binary to run")
	assertNotContains(t, page, "selects the operation inside")
	assertNotContains(t, page, "positional values below tell it what to act on")
	assertNotContains(t, page, `<span class="badge">entry git:commit</span>`)
	assertContains(t, page, "<h2>Flags <span class=\"count\">4</span></h2>")
	assertContains(t, page, `data-filter-target="#flag-table"`)
	assertContains(t, page, `id="flag-table"`)
	assertContains(t, page, `id="flag-message"`)
	assertContains(t, page, `href="#flag-message"`)
	assertContains(t, page, `id="flag-amend"`)
	assertContains(t, page, `href="#flag-amend"`)
	assertContains(t, page, `data-label="Flag"`)
	assertContains(t, page, `data-label="Short"`)
	assertContains(t, page, `data-label="Type"`)
	assertContains(t, page, `data-label="Description"`)
	assertContains(t, page, "<code>--message</code>")
	assertContains(t, page, "<code>-m</code>")
	assertContains(t, page, `<span class="badge badge-danger">required</span>`)
	assertContains(t, page, `<span class="badge">global</span>`)
	assertContains(t, page, "(repeatable)")

	// Arguments, examples, related, source.
	assertContains(t, page, "<h2>Arguments <span class=\"count\">1</span></h2>")
	assertContains(t, page, `data-label="Name"`)
	assertContains(t, page, `data-label="Required"`)
	assertContains(t, page, "<code>pathspec...</code>")
	assertContains(t, page, "git commit -m &#34;Initial commit&#34;")
	assertContains(t, page, `href="/command/git:revert"`)
	assertContains(t, page, "git revert")
	assertContains(t, page, "git-commit(1)")
	assertContains(t, page, "entry git:commit")

	// Active nav: command pages have no active tab, so no aria-current on nav.
	assertNotContains(t, page, `aria-current="page"`)
}

func TestCommandTemplateNonDestructiveAndEscaping(t *testing.T) {
	tmpl := parseTemplates(t)
	entry := sampleEntry()
	entry.RiskHints = []string{"network"}
	entry.Summary = `<script>alert("xss")</script>`
	entry.Flags = entry.Flags[:1]
	entry.Flags[0].Default = `"quoted"`
	page := execTemplate(t, tmpl, "command.html", testPage{
		Title: "git commit - Spell", Data: testCommandPageData{
			Entry: entry, Tool: sampleTool(), ToolName: "git",
			ArgCount: len(entry.Args), FlagCount: len(entry.Flags),
		},
	})
	assertNotContains(t, page, "<script>alert")
	assertContains(t, page, "&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;")
	assertNotContains(t, page, "badge-danger\">destructive")
	assertContains(t, page, "(default: &#34;quoted&#34;)")
}

func TestErrorTemplate(t *testing.T) {
	tmpl := parseTemplates(t)
	page := execTemplate(t, tmpl, "error.html", testPage{
		Title: "Error - Spell", Error: "Unknown tool: <bad>",
	})
	assertContains(t, page, "<h1>Something went wrong</h1>")
	assertContains(t, page, "Unknown tool: &lt;bad&gt;")
	assertContains(t, page, `href="/"`)
	assertContains(t, page, `href="/tools"`)
}

func TestTemplatesEscapeDynamicData(t *testing.T) {
	tmpl := parseTemplates(t)
	payload := `"><img src=x onerror=alert(1)><script>alert(2)</script>`

	home := safeSearchPage()
	home.Query = payload
	home.Title = payload
	hd := home.Data.(testHomeData)
	hd.Hits = []testHit{{EntryID: "git:commit", Tool: "git", ToolName: "git", Command: payload, Summary: payload, URL: "/command/git:commit"}}
	home.Data = hd
	homePage := execTemplate(t, tmpl, "home.html", home)
	if strings.Contains(homePage, "<img src=x") || strings.Contains(homePage, "<script>alert(2)") {
		t.Errorf("home.html did not escape dynamic data")
	}

	toolPage := sampleToolPage()
	td := toolPage.Data.(testToolPageData)
	td.Filter = payload
	td.Group = payload
	td.Tool.Summary = payload
	toolPage.Data = td
	tp := execTemplate(t, tmpl, "tool.html", toolPage)
	if strings.Contains(tp, "<img src=x") || strings.Contains(tp, "<script>alert(2)") {
		t.Errorf("tool.html did not escape dynamic data")
	}

	cmdPage := execTemplate(t, tmpl, "command.html", testPage{
		Title: "x", Data: testCommandPageData{
			Entry: testEntry{
				ID: "git:commit", Tool: "git", Path: []string{"commit"},
				Summary: payload, Explanation: payload, Synopsis: payload,
				Flags: []testFlag{{Name: "x", Description: payload}},
			},
			Tool: testToolInfo{ID: "git", Name: "git", Summary: payload}, ToolName: "git",
			FlagCount: 1,
		},
	})
	if strings.Contains(cmdPage, "<img src=x") || strings.Contains(cmdPage, "<script>alert(2)") {
		t.Errorf("command.html did not escape dynamic data")
	}
}

func TestAllPagesAccessibilityBaseline(t *testing.T) {
	tmpl := parseTemplates(t)
	pages := map[string]string{
		"home.html":    execTemplate(t, tmpl, "home.html", safeSearchPage()),
		"tools.html":   execTemplate(t, tmpl, "tools.html", testPage{Title: "Tools", Active: "tools", Tools: []testToolInfo{sampleTool()}}),
		"tool.html":    execTemplate(t, tmpl, "tool.html", sampleToolPage()),
		"error.html":   execTemplate(t, tmpl, "error.html", testPage{Title: "Error", Error: "nope"}),
		"command.html": execTemplate(t, tmpl, "command.html", testPage{Title: "cmd", Data: testCommandPageData{Entry: sampleEntry(), Tool: sampleTool(), ToolName: "git", FlagCount: 4, ArgCount: 1}}),
		"install.html": execTemplate(t, tmpl, "install.html", testPage{Title: "spell - install", Active: "install"}),
		"docs.html":    execTemplate(t, tmpl, "docs.html", testPage{Title: "spell - docs", Active: "docs"}),
		"privacy.html": execTemplate(t, tmpl, "privacy.html", testPage{Title: "spell - privacy"}),
	}
	for name, page := range pages {
		if !strings.Contains(page, `<html lang="en">`) {
			t.Errorf("%s: missing html lang", name)
		}
		if !strings.Contains(page, `name="viewport"`) {
			t.Errorf("%s: missing viewport meta", name)
		}
		if !strings.Contains(page, `name="theme-color"`) {
			t.Errorf("%s: missing theme-color meta", name)
		}
		if strings.Count(page, "<h1") != 1 {
			t.Errorf("%s: expected exactly one h1, got %d", name, strings.Count(page, "<h1"))
		}
		if !strings.Contains(page, `href="#main"`) || !strings.Contains(page, `id="main"`) {
			t.Errorf("%s: missing skip link target", name)
		}
		if !strings.Contains(page, "https://github.com/spell-cli/spell") {
			t.Errorf("%s: missing spell repo footer link", name)
		}
		if !strings.Contains(page, `src="/static/app.js"`) {
			t.Errorf("%s: missing app.js script", name)
		}
		if !strings.Contains(page, `href="/static/style.css"`) || !strings.Contains(page, `href="/static/webui.css"`) {
			t.Errorf("%s: missing stylesheet link", name)
		}
		if !strings.Contains(page, `src="/static/logo.svg"`) {
			t.Errorf("%s: missing header logo", name)
		}
		if !strings.Contains(page, `rel="icon" href="/static/logo.svg"`) {
			t.Errorf("%s: missing SVG favicon", name)
		}
	}
}

func TestStaticAssets(t *testing.T) {
	read := func(fsys fs.FS, name string) string {
		t.Helper()
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if len(b) == 0 {
			t.Fatalf("%s is empty", name)
		}
		return string(b)
	}

	appJS := read(Static(), "app.js")
	styleCSS := read(Static(), "style.css")
	webuiCSS := read(Static(), "webui.css")

	// ASCII only everywhere in the embedded assets.
	err := fs.WalkDir(assets, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		lower := strings.ToLower(path)
		if strings.HasSuffix(lower, ".mp4") || strings.HasSuffix(lower, ".png") {
			return nil
		}
		b, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
		for i, c := range b {
			if c > 127 {
				return fmt.Errorf("%s has non-ASCII byte 0x%02x at offset %d", path, c, i)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ASCII scan failed: %v", err)
	}

	// app.js: every innerHTML assignment must be a clear or go through esc().
	for i, line := range strings.Split(appJS, "\n") {
		if !strings.Contains(line, "innerHTML =") {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasSuffix(trimmed, "innerHTML = '';") || strings.HasSuffix(trimmed, "innerHTML = \"\";") {
			continue
		}
		if strings.Contains(line, "esc(") {
			// Concatenated innerHTML spans multiple lines; ensure esc( appears
			// on the same assignment chunk below.
			continue
		}
		// Multi-line assignments: look ahead within the same statement for esc(.
		rest := strings.Join(strings.Split(appJS, "\n")[i:], "\n")
		end := strings.Index(rest, ";")
		if end < 0 || !strings.Contains(rest[:end], "esc(") {
			t.Errorf("app.js:%d innerHTML assignment without esc(): %s", i+1, trimmed)
		}
	}

	// No inline event handlers or javascript: URLs in app.js.
	for _, bad := range []string{"javascript:", "document.write(", "eval("} {
		if strings.Contains(appJS, bad) {
			t.Errorf("app.js contains %q", bad)
		}
	}
	// API shapes used by app.js stay in sync with the design contract.
	for _, want := range []string{"/api/search?limit=", "/api/complete?line=", "/api/cast", "data-copy-target", "data-results", "data-example-fill", "Flags checked against the spellbook. Review before running."} {
		if !strings.Contains(appJS, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
	if strings.Contains(appJS, "placeholderGoals") {
		t.Errorf("app.js unexpectedly contains placeholderGoals typing loop")
	}
	if !strings.Contains(appJS, "suggestions") || !strings.Contains(appJS, "hits") {
		t.Errorf("app.js does not reference API response fields")
	}

	// style.css: dark mode, focus outlines, table overflow, print styles.
	for _, want := range []string{"prefers-color-scheme: dark", ":focus-visible", "overflow-x: auto", "@media print", "prefers-reduced-motion"} {
		if !strings.Contains(styleCSS, want) {
			t.Errorf("style.css missing %q", want)
		}
	}
	// Ensure no background glow, grid gradients, or glass blur remain in CSS.
	for _, banned := range []string{"radial-gradient", "linear-gradient", "backdrop-filter"} {
		if strings.Contains(styleCSS, banned) {
			t.Errorf("style.css unexpectedly contains %q", banned)
		}
	}
	// style.css: dark charcoal surface with warm amber accent.
	for _, want := range []string{"--bg: #141414", "--accent: #f08214"} {
		if strings.Count(styleCSS, want) < 1 {
			t.Errorf("style.css must define %q", want)
		}
	}

	if strings.TrimSpace(webuiCSS) == "" {
		t.Errorf("webui.css is empty")
	}
	for _, want := range []string{".ask-form", ".answer", ".install"} {
		if !strings.Contains(webuiCSS, want) {
			t.Errorf("webui.css missing %q", want)
		}
	}
}

func TestTemplatesNoInlineScriptOrHandlers(t *testing.T) {
	err := fs.WalkDir(Templates(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(Templates(), path)
		if err != nil {
			return err
		}
		content := string(b)
		if strings.Contains(content, "onclick=") || strings.Contains(content, "onerror=") || strings.Contains(content, "onsubmit=") {
			t.Errorf("%s contains an inline event handler", path)
		}
		if strings.Contains(content, "javascript:") {
			t.Errorf("%s contains a javascript: URL", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk templates: %v", err)
	}
}
