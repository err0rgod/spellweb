package server

import (
	"crypto/sha256"
	"encoding/hex"
	"html/template"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"spellweb/internal/store"
	"spellweb/internal/webui"
)

// pageRender is the data passed to every layout-wrapped page template. The
// layout header uses .Title, .Query, and .Active; each page template reads
// .Data for its body-specific payload.
type pageRender struct {
	Title  string
	Query  string
	Active string
	Data   any
	Error  string

	// Tools is used directly by tools.html, which ranges over .Tools on the
	// top-level page value rather than .Data.
	Tools []ToolInfo
}

// pageSet holds the parsed templates. Each page is parsed together with the
// layout fragments so ExecuteTemplate("head") and ("foot") resolve.
type pageSet struct {
	tmpl map[string]*template.Template // key: template file name
}

func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"asset": func(name string) string {
			data, err := fs.ReadFile(webui.Static(), name)
			if err != nil {
				return "/static/" + name
			}
			sum := sha256.Sum256(data)
			return "/static/" + name + "?v=" + hex.EncodeToString(sum[:6])
		},
		"join": func(items []string, sep string) string { return strings.Join(items, sep) },
		"deref": func(p *string) string {
			if p == nil {
				return ""
			}
			return *p
		},
		"flagToken":   flagToken,
		"flagDisplay": flagDisplay,
		"cmdline": func(e any, toolName string) string {
			switch v := e.(type) {
			case EntrySummary:
				return commandLine(toolName, v.Path)
			case Entry:
				return commandLine(toolName, v.Path)
			case *Entry:
				return commandLine(toolName, v.Path)
			case *EntrySummary:
				return commandLine(toolName, v.Path)
			default:
				return toolName
			}
		},
		"risk": func(hints []string) bool { return len(hints) > 0 },
		"truncate": func(s string, n int) string {
			if n <= 0 || len(s) <= n {
				return s
			}
			if n < 4 {
				return s[:n]
			}
			return strings.TrimRight(s[:n-3], " ") + "..."
		},
		"inc": func(n int) int { return n + 1 },
		"dec": func(n int) int { return n - 1 },
	}
}

// flagToken formats a flag as it is typed on the command line, using one or
// two dashes depending on the tool convention and the flag name length.
func flagToken(f Flag) string {
	prefix := "--"
	if f.SingleDash || len(f.Name) == 1 {
		prefix = "-"
	}
	return prefix + f.Name
}

// flagDisplay is flagToken with a placeholder value for non-boolean flags.
func flagDisplay(f Flag) string {
	tok := flagToken(f)
	if isBoolType(f.Type) {
		return tok
	}
	if f.Type != "" {
		return tok + " <" + f.Type + ">"
	}
	return tok + " <value>"
}

func isBoolType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "bool", "boolean":
		return true
	default:
		return false
	}
}

// parsePages parses every template from internal/webui. The layout fragments
// are parsed with each page so each page can be executed standalone.
func parsePages() (*pages, error) {
	tmplFS := webui.Templates()
	layoutSrc, err := fs.ReadFile(tmplFS, "layout.html")
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(tmplFS, ".")
	if err != nil {
		return nil, err
	}
	pages := &pages{tmpl: make(map[string]*template.Template)}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".html") || name == "layout.html" {
			continue
		}
		src, err := fs.ReadFile(tmplFS, name)
		if err != nil {
			return nil, err
		}
		t, err := template.New("layout.html").Funcs(templateFuncs()).Parse(string(layoutSrc))
		if err != nil {
			return nil, err
		}
		if _, err := t.Parse(string(src)); err != nil {
			return nil, err
		}
		pages.tmpl[name] = t
	}
	return pages, nil
}

// pageSet is an alias so the Server field and helpers read naturally.
type pages = pageSet

// render writes one page template with the given status. A template failure
// after headers are sent is logged; a failure while buffering produces a
// plain 500.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, data pageRender) {
	t, ok := s.pages.tmpl[page]
	if !ok {
		s.logger.Printf("render: unknown page %q", page)
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	var buf strings.Builder
	if err := t.ExecuteTemplate(&buf, page, data); err != nil {
		s.logger.Printf("render %s error: %v", page, err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(buf.String()))
}

// renderError renders the error page with the given status.
func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, message string) {
	s.render(w, r, status, "error.html", pageRender{
		Title:  "spell - " + http.StatusText(status),
		Active: "",
		Error:  message,
	})
}

// staticHandler serves embedded static assets from internal/webui with
// cache headers. Unknown files return 404.
func staticHandler() http.Handler {
	sub, err := fs.Sub(webui.Static(), ".")
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeError(w, http.StatusNotFound, "not found")
		})
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/static/")
		if rel == "" || strings.Contains(rel, "..") {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		if _, err := fs.Stat(sub, rel); err != nil {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=3600")
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + rel
		fileServer.ServeHTTP(w, r2)
	})
}

// homeSearchLimit is the number of matches the home page fallback search
// renders, mirroring the limit the client-side fallback passes to
// GET /api/search.
const homeSearchLimit = 20

// HomeData is the home page payload consumed by home.html. The page is a
// single-purpose ask box: when CastEnabled the client posts to /api/cast,
// otherwise the same box falls back to deterministic search. When a query
// arrives as GET /?q=..., the server renders the fallback search results so
// the page stays useful without JavaScript.
type HomeData struct {
	CastEnabled  bool
	Queried      bool
	SearchFailed bool
	Hits         []APISearchHit
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	// Only the root path renders the home page; any other unmatched path is
	// a 404 JSON error.
	if r.URL.Path != "/" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > maxQueryChars {
		s.renderError(w, r, http.StatusBadRequest, "Query is too long.")
		return
	}
	data := HomeData{
		CastEnabled: s.cfg.WebCast && s.cfg.ProviderKey != "",
	}
	if q != "" {
		start := time.Now()
		data.Queried = true
		hits, err := s.searchHits(r.Context(), q, homeSearchLimit, "")
		if err != nil {
			s.logger.Printf("home: search failed: %v", err)
			data.SearchFailed = true
			s.recordTelemetry(r, store.TelemetryEvent{
				Event:      "search",
				Surface:    "web",
				Endpoint:   "/",
				AuthMode:   "anonymous",
				Query:      q,
				Success:    false,
				Status:     http.StatusOK,
				DurationMS: msSince(start),
				Detail:     "search failed",
			})
		} else {
			data.Hits = hits
			s.recordTelemetry(r, store.TelemetryEvent{
				Event:       "search",
				Surface:     "web",
				Endpoint:    "/",
				AuthMode:    "anonymous",
				Query:       q,
				ResultCount: len(hits),
				TopEntries:  searchEntryIDs(hits),
				Success:     true,
				Status:      http.StatusOK,
				DurationMS:  msSince(start),
			})
		}
	}
	s.render(w, r, http.StatusOK, "home.html", pageRender{
		Title:  "spell - ask for a command",
		Query:  q,
		Active: "home",
		Data:   data,
	})
}

// handleInstallPage renders the static CLI install guide. It does not
// query the spellbook or call the spell runner.
func (s *Server) handleInstallPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "install.html", pageRender{
		Title:  "spell - install",
		Active: "install",
	})
}

// handleDocsPage renders the static usage guide. It does not query the
// spellbook or call the spell runner.
func (s *Server) handleDocsPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "docs.html", pageRender{
		Title:  "spell - docs",
		Active: "docs",
	})
}

// handlePrivacyPage renders the static privacy policy. It does not query the
// spellbook or call the spell runner.
func (s *Server) handlePrivacyPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "privacy.html", pageRender{
		Title:  "spell - privacy",
		Active: "",
	})
}

// robotsTxt is the crawler policy served at /robots.txt. It allows every user
// agent to fetch the public pages.
const robotsTxt = "User-agent: *\nAllow: /\n"

// handleRobots serves the crawler policy as plain text.
func (s *Server) handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write([]byte(robotsTxt))
}

func (s *Server) handleToolsPage(w http.ResponseWriter, r *http.Request) {
	tools, err := s.installedTools(r.Context())
	if err != nil {
		s.logger.Printf("tools page: %v", err)
		s.renderError(w, r, http.StatusServiceUnavailable, "The spellbook is unavailable right now.")
		return
	}
	s.render(w, r, http.StatusOK, "tools.html", pageRender{
		Title:  "spell - tools",
		Active: "tools",
		Tools:  tools,
	})
}

// pageSize is the number of commands shown per tool page.
const pageSize = 60

// toolPageData is the tool.html payload.
type toolPageData struct {
	Tool       ToolInfo
	Groups     []ToolGroup
	Entries    []EntrySummary
	Total      int
	TotalMatch int
	Pages      int
	Page       int
	Filter     string
	Group      string
}

func (s *Server) handleToolPage(w http.ResponseWriter, r *http.Request) {
	tool := strings.TrimSpace(r.PathValue("tool"))
	filter := strings.TrimSpace(r.URL.Query().Get("q"))
	group := strings.TrimSpace(r.URL.Query().Get("group"))
	page, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("page")))
	if page < 1 {
		page = 1
	}
	if len(filter) > maxQueryChars || len(group) > 128 {
		s.renderError(w, r, http.StatusBadRequest, "Query is too long.")
		return
	}
	ctx := r.Context()
	tools, err := s.installedTools(ctx)
	if err != nil {
		s.logger.Printf("tool page: list tools: %v", err)
		s.renderError(w, r, http.StatusServiceUnavailable, "The spellbook is unavailable right now.")
		return
	}
	detail, err := s.toolDetail(ctx, newDetailCache(), tool, tools)
	if err != nil {
		if err == errSpellNotFound {
			s.renderError(w, r, http.StatusNotFound, "That tool is not installed on this server.")
			return
		}
		s.logger.Printf("tool page: detail %s: %v", tool, err)
		s.renderError(w, r, http.StatusServiceUnavailable, "The spellbook is unavailable right now.")
		return
	}
	displayName := displayToolName(detail.Tool)
	matched := make([]EntrySummary, 0, len(detail.Entries))
	needle := strings.ToLower(filter)
	for _, e := range detail.Entries {
		if group != "" {
			groupName := ""
			if len(e.Path) > 0 {
				groupName = e.Path[0]
			}
			if groupName != group {
				continue
			}
		}
		if needle != "" && !entryMatches(e, displayName, needle) {
			continue
		}
		matched = append(matched, e)
	}
	totalMatch := len(matched)
	pages := (totalMatch + pageSize - 1) / pageSize
	if pages < 1 {
		pages = 1
	}
	if page > pages {
		page = pages
	}
	start := (page - 1) * pageSize
	end := start + pageSize
	if start > totalMatch {
		start = totalMatch
	}
	if end > totalMatch {
		end = totalMatch
	}
	entries := matched[start:end]
	groups := detail.Groups
	if groups == nil {
		groups = []ToolGroup{}
	}
	s.render(w, r, http.StatusOK, "tool.html", pageRender{
		Title:  "spell - " + displayName,
		Query:  filter,
		Active: "tools",
		Data: toolPageData{
			Tool:       detail.Tool,
			Groups:     groups,
			Entries:    entries,
			Total:      len(detail.Entries),
			TotalMatch: totalMatch,
			Pages:      pages,
			Page:       page,
			Filter:     filter,
			Group:      group,
		},
	})
}

// entryMatches reports whether the entry path, summary, explanation, or any
// flag name or description contains the lowercase needle.
func entryMatches(e EntrySummary, toolName, needle string) bool {
	if strings.Contains(strings.ToLower(commandLine(toolName, e.Path)), needle) {
		return true
	}
	if strings.Contains(strings.ToLower(e.Summary), needle) || strings.Contains(strings.ToLower(e.Explanation), needle) {
		return true
	}
	for _, f := range e.Flags {
		if strings.Contains(strings.ToLower(f.Name), needle) || strings.Contains(strings.ToLower(f.Description), needle) {
			return true
		}
	}
	for _, a := range e.Args {
		if strings.Contains(strings.ToLower(a.Name), needle) || strings.Contains(strings.ToLower(a.Description), needle) {
			return true
		}
	}
	return false
}

func (s *Server) handleCommandPage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		s.renderError(w, r, http.StatusNotFound, "Command not found.")
		return
	}
	ctx := r.Context()
	cache := newDetailCache()
	entry, tool, err := s.resolveEntry(ctx, id, cache)
	if err != nil {
		if err == errSpellNotFound {
			s.renderError(w, r, http.StatusNotFound, "That command is not in the spellbook.")
			return
		}
		s.logger.Printf("command page: %s: %v", id, err)
		s.renderError(w, r, http.StatusServiceUnavailable, "The spellbook is unavailable right now.")
		return
	}
	detail, err := s.toolDetail(ctx, cache, tool.Tool, nil)
	if err != nil && err != errSpellNotFound {
		s.logger.Printf("command page: tool detail %s: %v", tool.Tool, err)
		s.renderError(w, r, http.StatusServiceUnavailable, "The spellbook is unavailable right now.")
		return
	}
	var related []RelatedEntry
	if detail != nil {
		byID := make(map[string]EntrySummary, len(detail.Entries))
		for _, e := range detail.Entries {
			byID[e.ID] = e
		}
		for _, relID := range entry.Related {
			if rel, ok := byID[relID]; ok {
				related = append(related, RelatedEntry{Entry: rel, ToolName: displayToolName(tool)})
			}
		}
	}
	s.render(w, r, http.StatusOK, "command.html", pageRender{
		Title:  "spell - " + commandLine(displayToolName(tool), entry.Path),
		Active: "tools",
		Data: commandPageData{
			Entry:     *entry,
			Tool:      tool,
			ToolName:  displayToolName(tool),
			Related:   related,
			FlagCount: len(entry.Flags),
			ArgCount:  len(entry.Args),
		},
	})
}

// RelatedEntry is one related command link on the command page.
type RelatedEntry struct {
	Entry    EntrySummary
	ToolName string
}

// commandPageData is the command.html payload.
type commandPageData struct {
	Entry     Entry
	Tool      ToolInfo
	ToolName  string
	Related   []RelatedEntry
	FlagCount int
	ArgCount  int
}
